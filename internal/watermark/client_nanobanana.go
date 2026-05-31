package watermark

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"path/filepath"
	"strings"
	"time"
)

// DefaultLogoPrompt is the prompt used by Pass 2 when the owner has not
// provided one via the UI "Advanced" textarea.
//
// IMPORTANT: nanobanana (Google's Gemini image model) blocks prompts that
// contain the word "watermark" due to copyright safety filters. The phrasing
// below was validated by the owner in PixelBin's web portal — it consistently
// produces usable output on real Idealista photos without tripping the
// filter. Do not rewrite this default without re-validating against a real
// agency-watermarked image.
const DefaultLogoPrompt = "remove the logo superimposed on the image"

// NanoBananaClient runs Pass 2 — generative AI inpainting via PixelBin's
// nanoBanana_generate plugin (Google Gemini image model). Three-step flow
// per image:
//
//  1. POST /service/platform/transformation/v1.0/predictions/nanoBanana/generate
//     with multipart input.images (file) + input.prompt (string) +
//     input.aspect_ratio="auto". Returns a job _id and status=ACCEPTED.
//  2. Poll GET /service/platform/transformation/v1.0/predictions/{_id}
//     every 4s until status is SUCCESS or FAILURE (max ~2 minutes).
//  3. On SUCCESS, extract the output PNG URL from the response and download it.
//
// Output format: PNG (not JPEG). The orchestrator detects the magic bytes
// and renames the output filename accordingly.
//
// IMPORTANT: in early implementations of Phase 3 we used the `img_edit`
// plugin instead. That endpoint accepted our requests (HTTP 200) but the
// underlying model returned "Model did not generate response" for every
// real Idealista photo — Task #6 testing showed the web portal uses
// nanoBanana_generate directly, which is what this client targets.
//
// Credits: 1 on SUCCESS, 0 on FAILURE (empirically observed during Task #8
// — a model-refused job left the owner's balance unchanged).
type NanoBananaClient struct {
	apiToken string
	httpc    *http.Client
}

// NewNanoBananaClient returns a ready-to-use client.
func NewNanoBananaClient(apiToken string) *NanoBananaClient {
	return &NanoBananaClient{
		apiToken: apiToken,
		httpc: &http.Client{
			// 30s covers the upload + initial job-create POST. Polling and
			// the final download use their own contexts.
			Timeout: 30 * time.Second,
		},
	}
}

// RemoveOne runs the full Pass 2 pipeline for one image. If prompt is empty,
// DefaultLogoPrompt is used.
//
// Returns ErrModelRefused when nanobanana refuses the prompt (typically when
// the user typed a prompt containing "watermark" in the Advanced textarea).
// The UI should surface this as a hint to try a different prompt.
func (c *NanoBananaClient) RemoveOne(
	ctx context.Context,
	imgPath, prompt string,
) ([]byte, error) {
	if strings.TrimSpace(prompt) == "" {
		prompt = DefaultLogoPrompt
	}

	jobID, err := c.createJob(ctx, imgPath, prompt)
	if err != nil {
		return nil, err
	}

	outputURL, err := c.pollJob(ctx, jobID)
	if err != nil {
		return nil, err
	}

	return c.downloadOutput(ctx, outputURL)
}

// createJob POSTs the image, prompt, and aspect_ratio to the predictions
// endpoint and returns the job _id.
func (c *NanoBananaClient) createJob(
	ctx context.Context,
	imgPath, prompt string,
) (string, error) {
	imgBytes, err := readFile(imgPath)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", imgPath, err)
	}

	ext := strings.ToLower(filepath.Ext(imgPath))
	contentType := imageContentType(ext)

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)

	// input.images part — field name is plural per the schema. Content-Type
	// must be explicit (gotcha #22), application/octet-stream is rejected.
	fileHdr := textproto.MIMEHeader{}
	fileHdr.Set("Content-Disposition",
		fmt.Sprintf(`form-data; name="input.images"; filename=%q`, filepath.Base(imgPath)))
	fileHdr.Set("Content-Type", contentType)
	filePart, err := mw.CreatePart(fileHdr)
	if err != nil {
		return "", fmt.Errorf("multipart file part: %w", err)
	}
	if _, err := filePart.Write(imgBytes); err != nil {
		return "", fmt.Errorf("multipart write: %w", err)
	}
	if err := mw.WriteField("input.prompt", prompt); err != nil {
		return "", fmt.Errorf("multipart prompt: %w", err)
	}
	// aspect_ratio "auto" preserves the source's proportions. Explicit
	// rather than relying on the schema's default — easier to audit and
	// keeps the wire payload identical to the web portal's POST.
	if err := mw.WriteField("input.aspect_ratio", "auto"); err != nil {
		return "", fmt.Errorf("multipart aspect_ratio: %w", err)
	}
	if err := mw.Close(); err != nil {
		return "", fmt.Errorf("multipart close: %w", err)
	}

	url := apiBase + "/service/platform/transformation/v1.0/predictions/nanoBanana/generate"
	respBody, status, err := c.postWithRateLimit(ctx, url, mw.FormDataContentType(), &body)
	if err != nil {
		return "", err
	}
	if status != 200 {
		return "", classifyPredictionError(status, respBody)
	}

	var createResp struct {
		ID     string `json:"_id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(respBody, &createResp); err != nil {
		return "", fmt.Errorf("%w: parse create response: %v", ErrEmptyResponse, err)
	}
	if createResp.ID == "" {
		return "", fmt.Errorf("%w: no _id in response: %s",
			ErrEmptyResponse, snippet(respBody))
	}
	return createResp.ID, nil
}

// pollJob fetches /predictions/{id} every 4 seconds until status is SUCCESS
// or FAILURE, or the context deadline / max-attempts limit is reached.
// Returns the output URL on SUCCESS.
func (c *NanoBananaClient) pollJob(ctx context.Context, jobID string) (string, error) {
	const (
		pollInterval = 4 * time.Second
		maxAttempts  = 30 // ~120s total before giving up
	)
	url := apiBase + "/service/platform/transformation/v1.0/predictions/" + jobID

	// First poll happens immediately to catch fast-completing jobs without
	// burning the initial 4s wait.
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return "", ErrTimeout
			case <-time.After(pollInterval):
			}
		}

		status, body, err := c.getJob(ctx, url)
		if err != nil {
			// Transient transport error — keep polling, do not abort.
			continue
		}

		switch status {
		case "SUCCESS":
			outURL := extractOutputURL(body)
			if outURL == "" {
				return "", fmt.Errorf("%w: SUCCESS without output URL: %s",
					ErrEmptyResponse, snippet(mustMarshal(body)))
			}
			return outURL, nil

		case "FAILURE":
			errMsg, _ := body["error"].(string)
			if strings.Contains(strings.ToLower(errMsg), "model did not generate") ||
				strings.Contains(strings.ToLower(errMsg), "safety") {
				return "", fmt.Errorf("%w: %s", ErrModelRefused, errMsg)
			}
			return "", fmt.Errorf("prediction FAILURE: %s", errMsg)
		}
		// PENDING, PREPARING, RUNNING, etc. — keep polling.
	}
	return "", ErrTimeout
}

// getJob fetches one poll cycle. Returns the parsed status string, the parsed
// JSON body, and any transport error (separate from non-2xx, which we surface
// as zero-value status to let the caller keep polling).
func (c *NanoBananaClient) getJob(ctx context.Context, url string) (string, map[string]interface{}, error) {
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(cctx, "GET", url, nil)
	if err != nil {
		return "", nil, fmt.Errorf("build poll request: %w", err)
	}
	req.Header.Set("Authorization", bearerHeader(c.apiToken))
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpc.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return "", nil, ErrTimeout
		}
		return "", nil, fmt.Errorf("poll HTTP: %w", err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))

	if resp.StatusCode == 401 {
		return "", nil, ErrInvalidKey
	}
	if resp.StatusCode != 200 {
		// Treat transient non-200 polls as "keep polling" — the previous
		// attempt may have created the job successfully and a flaky
		// network shouldn't blow up the batch.
		return "", nil, fmt.Errorf("poll HTTP %d", resp.StatusCode)
	}

	var body map[string]interface{}
	if err := json.Unmarshal(respBody, &body); err != nil {
		return "", nil, fmt.Errorf("parse poll body: %w", err)
	}
	status, _ := body["status"].(string)
	return status, body, nil
}

// downloadOutput GETs the prediction's output image URL. nanoBanana_generate
// returns PNG (~2MB typical), much larger than wm.remove's JPEG output.
func (c *NanoBananaClient) downloadOutput(ctx context.Context, url string) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(cctx, "GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("build download request: %w", err)
	}
	req.Header.Set("User-Agent", "IdealistaToolkit/1.2.0")

	resp, err := c.httpc.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, ErrTimeout
		}
		return nil, fmt.Errorf("download GET: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("download HTTP %d: %s", resp.StatusCode, snippet(body))
	}
	if len(body) < 1024 {
		return nil, fmt.Errorf("%w: tiny body (%d bytes)", ErrEmptyResponse, len(body))
	}
	return body, nil
}

// postWithRateLimit performs a POST and, on HTTP 429, retries once after 5s.
func (c *NanoBananaClient) postWithRateLimit(
	ctx context.Context,
	url, contentType string,
	body io.Reader,
) ([]byte, int, error) {
	buf, err := io.ReadAll(body)
	if err != nil {
		return nil, 0, fmt.Errorf("read body: %w", err)
	}

	tryOnce := func() ([]byte, int, error) {
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(cctx, "POST", url, bytes.NewReader(buf))
		if err != nil {
			return nil, 0, fmt.Errorf("build POST: %w", err)
		}
		req.Header.Set("Authorization", bearerHeader(c.apiToken))
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Content-Type", contentType)

		resp, err := c.httpc.Do(req)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				return nil, 0, ErrTimeout
			}
			return nil, 0, fmt.Errorf("POST: %w", err)
		}
		defer resp.Body.Close()
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
		return respBody, resp.StatusCode, nil
	}

	respBody, status, err := tryOnce()
	if err != nil {
		return nil, 0, err
	}
	if status != 429 {
		return respBody, status, nil
	}
	select {
	case <-ctx.Done():
		return respBody, status, ctx.Err()
	case <-time.After(5 * time.Second):
	}
	return tryOnce()
}

// classifyPredictionError maps a non-200 prediction-create response to a
// typed error.
func classifyPredictionError(status int, respBody []byte) error {
	switch {
	case status == 401:
		return ErrInvalidKey
	case status == 403:
		return ErrQuotaExhausted
	case status == 429:
		return ErrRateLimited
	case status >= 500:
		return fmt.Errorf("%w: %d %s", ErrServerError, status, snippet(respBody))
	default:
		return fmt.Errorf("predictions HTTP %d: %s", status, snippet(respBody))
	}
}

// extractOutputURL walks the prediction response looking for an http(s) URL
// that points to an image. nanoBanana_generate places the result URL under
// response.output (string or array of strings); we walk defensively in case
// PixelBin changes the shape.
func extractOutputURL(resp map[string]interface{}) string {
	candidates := []string{}
	var walk func(v interface{})
	walk = func(v interface{}) {
		switch x := v.(type) {
		case string:
			s := strings.ToLower(x)
			if (strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://")) &&
				(strings.Contains(s, "pixelbin") ||
					strings.HasSuffix(s, ".jpg") || strings.HasSuffix(s, ".jpeg") ||
					strings.HasSuffix(s, ".png") || strings.HasSuffix(s, ".webp")) {
				candidates = append(candidates, x)
			}
		case map[string]interface{}:
			for _, vv := range x {
				walk(vv)
			}
		case []interface{}:
			for _, vv := range x {
				walk(vv)
			}
		}
	}
	// Prefer the response.output subtree if it exists.
	if out, ok := resp["output"]; ok {
		walk(out)
	}
	if len(candidates) == 0 {
		// Fall back to walking everything except `input` (which contains
		// the URL of the *uploaded* image — not what we want).
		for k, v := range resp {
			if k == "input" {
				continue
			}
			walk(v)
		}
	}
	if len(candidates) == 0 {
		return ""
	}
	return candidates[0]
}

// mustMarshal helps shape error messages — never panics, returns a hint
// instead.
func mustMarshal(v interface{}) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		return []byte(fmt.Sprintf("<marshal error: %v>", err))
	}
	return b
}
