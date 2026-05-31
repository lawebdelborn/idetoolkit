package watermark

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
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

// WmRemoveClient runs Pass 1 — classical inpainting via PixelBin's
// wm.remove(rem_text:true) transformation. Two-step flow per image:
//
//  1. Upload the file to PixelBin storage (single multipart POST to
//     /service/platform/assets/v1.0/upload/direct, returns a public CDN URL).
//  2. GET the URL with /original/ swapped for /wm.remove(rem_text:true)/, plus
//     a cache-bust ?v=<unix_ns> query parameter (see gotcha #21).
//
// Credits: 1 per call (the transformation GET — uploads are free storage).
type WmRemoveClient struct {
	apiToken string       // raw, not base64
	httpc    *http.Client // shared, NewWmRemoveClient sets a sane timeout
}

// NewWmRemoveClient returns a ready-to-use client. apiToken must be the raw
// token retrieved from the keyring (the client base64-encodes it for the
// Authorization header internally).
func NewWmRemoveClient(apiToken string) *WmRemoveClient {
	return &WmRemoveClient{
		apiToken: apiToken,
		httpc: &http.Client{
			// 60s is generous — uploads of ~250KB typically take 1-2s,
			// transformations 3-4s. Both run sequentially here.
			Timeout: 60 * time.Second,
		},
	}
}

// RemoveOne uploads the image at imgPath, applies wm.remove(rem_text:true),
// and returns the cleaned image bytes. Errors are typed (see errors.go) so
// the orchestrator can decide between aborting the batch and skipping the
// current image.
//
// Credits consumed on success: 1.
func (c *WmRemoveClient) RemoveOne(ctx context.Context, imgPath string) ([]byte, error) {
	uploadedURL, err := c.uploadDirect(ctx, imgPath)
	if err != nil {
		return nil, err
	}

	transformURL := buildTransformURL(uploadedURL)

	body, err := c.download(ctx, transformURL)
	if err != nil {
		return nil, err
	}
	return body, nil
}

// uploadDirect uploads imgPath via the (deprecated but still supported)
// File Upload API. Single multipart POST, no presigned-URL dance. The name
// is derived from sha1(abs lowercased path) to avoid CDN cache collisions
// when two different folders happen to share a filename (see gotcha #21).
func (c *WmRemoveClient) uploadDirect(ctx context.Context, imgPath string) (string, error) {
	imgBytes, err := readFile(imgPath)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", imgPath, err)
	}

	// Detect content-type by extension. PixelBin rejects application/octet-stream.
	ext := strings.ToLower(filepath.Ext(imgPath))
	contentType := imageContentType(ext)
	format := imageFormatForUpload(ext) // pixelbin's `format` field expects "jpeg"/"png"/etc

	uniqueName := uploadName(imgPath)
	filename := uniqueName + ext // pixelbin uses the part filename verbatim

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)

	// file part with explicit Content-Type (CreateFormFile would set
	// application/octet-stream, which the server rejects).
	fileHdr := textproto.MIMEHeader{}
	fileHdr.Set("Content-Disposition",
		fmt.Sprintf(`form-data; name="file"; filename=%q`, filename))
	fileHdr.Set("Content-Type", contentType)
	filePart, err := mw.CreatePart(fileHdr)
	if err != nil {
		return "", fmt.Errorf("multipart file part: %w", err)
	}
	if _, err := filePart.Write(imgBytes); err != nil {
		return "", fmt.Errorf("multipart write: %w", err)
	}

	_ = mw.WriteField("name", uniqueName)
	_ = mw.WriteField("path", "idealista_toolkit")
	_ = mw.WriteField("format", format)
	_ = mw.WriteField("overwrite", "true")
	_ = mw.WriteField("filenameOverride", "false")
	_ = mw.Close()

	url := apiBase + "/service/platform/assets/v1.0/upload/direct"
	respBody, status, err := c.doWithRateLimit(ctx, "POST", url, mw.FormDataContentType(), &body)
	if err != nil {
		return "", err
	}
	if status != 200 {
		return "", classifyUploadError(status, respBody)
	}

	// The response includes a `url` field shaped like
	//   https://cdn.pixelbin.io/v2/{cloud}/original/{path}/{name}.{format}
	// which is what we need to construct the transformation URL.
	var resp struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(respBody, &resp); err != nil {
		return "", fmt.Errorf("%w: parse upload response: %v", ErrEmptyResponse, err)
	}
	if resp.URL == "" || !strings.Contains(resp.URL, "/original/") {
		return "", fmt.Errorf("%w: missing /original/ in upload URL: %s",
			ErrEmptyResponse, snippet(respBody))
	}
	return resp.URL, nil
}

// download GETs the transformation URL and returns the response body. A
// transformation that the upstream model cannot apply still returns HTTP 200
// with a body — the orchestrator is responsible for any visual evaluation.
func (c *WmRemoveClient) download(ctx context.Context, url string) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(cctx, "GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("User-Agent", "IdealistaToolkit/1.2.0")

	resp, err := c.httpc.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, ErrTimeout
		}
		return nil, fmt.Errorf("GET %s: %w", url, err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)

	switch {
	case resp.StatusCode == 200:
		if len(body) < 1024 {
			return nil, fmt.Errorf("%w: tiny body (%d bytes) from %s",
				ErrEmptyResponse, len(body), url)
		}
		return body, nil
	case resp.StatusCode == 401:
		return nil, ErrInvalidKey
	case resp.StatusCode == 403:
		return nil, ErrQuotaExhausted
	case resp.StatusCode == 429:
		return nil, ErrRateLimited
	case resp.StatusCode >= 500:
		return nil, fmt.Errorf("%w: %d %s", ErrServerError, resp.StatusCode, snippet(body))
	default:
		return nil, fmt.Errorf("unexpected HTTP %d from %s: %s",
			resp.StatusCode, url, snippet(body))
	}
}

// doWithRateLimit performs a request and, on HTTP 429, retries once after 5s
// (per decision C). Returns the final body, status code, and any transport
// error.
func (c *WmRemoveClient) doWithRateLimit(
	ctx context.Context,
	method, url, contentType string,
	body io.Reader,
) ([]byte, int, error) {
	// We need to retry, so buffer the body — Reader can't be rewound.
	var buf []byte
	if body != nil {
		var err error
		buf, err = io.ReadAll(body)
		if err != nil {
			return nil, 0, fmt.Errorf("read body: %w", err)
		}
	}

	tryOnce := func() ([]byte, int, error) {
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()

		var r io.Reader
		if buf != nil {
			r = bytes.NewReader(buf)
		}
		req, err := http.NewRequestWithContext(cctx, method, url, r)
		if err != nil {
			return nil, 0, fmt.Errorf("build request: %w", err)
		}
		req.Header.Set("Authorization", bearerHeader(c.apiToken))
		req.Header.Set("Accept", "application/json")
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}

		resp, err := c.httpc.Do(req)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				return nil, 0, ErrTimeout
			}
			return nil, 0, fmt.Errorf("HTTP: %w", err)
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

	// Single 5s retry on 429.
	select {
	case <-ctx.Done():
		return respBody, status, ctx.Err()
	case <-time.After(5 * time.Second):
	}
	return tryOnce()
}

// buildTransformURL turns the upload response URL
//
//	https://cdn.pixelbin.io/v2/{cloud}/original/{path}/{name}.{format}
//
// into the transformation URL
//
//	https://cdn.pixelbin.io/v2/{cloud}/wm.remove(rem_text:true)/{path}/{name}.{format}?v={ns}
//
// The ?v= cache-bust is critical: PixelBin's CDN caches per-URL, and a rerun
// on the same name (which our deterministic uniqueName produces) would
// otherwise serve a stale result (gotcha #21).
func buildTransformURL(uploadedURL string) string {
	out := strings.Replace(uploadedURL, "/original/", "/wm.remove(rem_text:true)/", 1)
	sep := "?"
	if strings.Contains(out, "?") {
		sep = "&"
	}
	return fmt.Sprintf("%s%sv=%d", out, sep, time.Now().UnixNano())
}

// uploadName returns a stable but path-unique name for the upload, derived
// from a sha1 of the absolute lowercased path plus the original basename.
// Same source path → same name → idempotent re-uploads (with overwrite=true).
// Different paths that happen to share a basename → different names.
func uploadName(imgPath string) string {
	abs := strings.ToLower(imgPath) // best-effort; if abs resolution fails we use raw
	if a, err := filepath.Abs(imgPath); err == nil {
		abs = strings.ToLower(a)
	}
	h := sha1.Sum([]byte(abs))
	short := hex.EncodeToString(h[:])[:10]
	base := strings.TrimSuffix(filepath.Base(imgPath), filepath.Ext(imgPath))
	return "idealista_" + short + "_" + base
}

// imageContentType maps an extension (with leading dot) to the MIME type that
// PixelBin accepts. Unknown extensions default to image/jpeg.
func imageContentType(ext string) string {
	switch strings.ToLower(ext) {
	case ".png":
		return "image/png"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	case ".bmp":
		return "image/bmp"
	default:
		return "image/jpeg"
	}
}

// imageFormatForUpload returns the value PixelBin's `format` upload field
// expects, given an extension.
func imageFormatForUpload(ext string) string {
	switch strings.ToLower(ext) {
	case ".png":
		return "png"
	case ".webp":
		return "webp"
	case ".gif":
		return "gif"
	case ".bmp":
		return "bmp"
	default:
		return "jpeg"
	}
}

// classifyUploadError maps a non-200 upload response to a typed error.
func classifyUploadError(status int, respBody []byte) error {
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
		return fmt.Errorf("upload HTTP %d: %s", status, snippet(respBody))
	}
}

// readFile is a thin wrapper kept separate for future swapping with a
// memory-mapped read on very large files.
func readFile(p string) ([]byte, error) {
	f, err := openForRead(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}
