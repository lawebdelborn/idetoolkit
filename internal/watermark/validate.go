package watermark

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Validate performs a 0-credit ping against the PixelBin platform API to
// verify that the provided API token is accepted. It does NOT consume
// transformation quota.
//
// Strategy: POST /service/platform/assets/v2.0/upload/signed-url with a
// minimal body. This endpoint requires authentication but does not upload or
// transform anything by itself (we discard the returned presigned URL). The
// response is interpreted as:
//
//	HTTP 200 or 400  → token is valid (a 400 means body validation failed,
//	                    but auth passed — that's enough for our check).
//	HTTP 401         → token invalid → ErrInvalidKey.
//	HTTP 403         → quota exhausted → ErrQuotaExhausted.
//	HTTP 5xx         → transient server error → ErrServerError.
//	timeout          → ErrTimeout.
//
// apiToken must be the raw token string (NOT base64-encoded). Validate
// does the base64 encoding internally.
func Validate(ctx context.Context, apiToken string) error {
	if strings.TrimSpace(apiToken) == "" {
		return ErrInvalidKey
	}

	url := apiBase + "/service/platform/assets/v2.0/upload/signed-url"
	// Minimal but well-formed body — name is required by the schema.
	body := []byte(`{"name":"_idealistatoolkit_validate","expiry":60}`)

	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(cctx, "POST", url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Authorization", bearerHeader(apiToken))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return ErrTimeout
		}
		return fmt.Errorf("request: %w", err)
	}
	defer resp.Body.Close()

	// Drain a bounded portion of the body — useful for richer error messages
	// in debug logs, but we don't surface it to the user.
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))

	switch {
	case resp.StatusCode == 401:
		return ErrInvalidKey
	case resp.StatusCode == 403:
		return ErrQuotaExhausted
	case resp.StatusCode >= 500:
		return fmt.Errorf("%w: %s", ErrServerError, snippet(respBody))
	case resp.StatusCode == 200 || resp.StatusCode == 400:
		// Either the presigned URL was generated (200) or our minimal body
		// missed a field (400). In both cases the bearer token was accepted.
		return nil
	default:
		// Unexpected — but if it's not 4xx-with-auth-error, treat as OK to
		// avoid blocking legitimate keys on unknown error codes.
		_ = json.Marshal // keep import alive when we extend this later
		return nil
	}
}

// apiBase is the PixelBin platform API root. Centralised so a future config
// or env-var override has a single point to wire.
const apiBase = "https://api.pixelbin.io"

// bearerHeader returns the Authorization header value for the platform API,
// which is "Bearer " + base64(apiToken). The base64 encoding is required by
// the API (see PixelBin docs on authentication).
func bearerHeader(apiToken string) string {
	return "Bearer " + base64.StdEncoding.EncodeToString([]byte(apiToken))
}

// snippet trims a body to a short fragment for error messages.
func snippet(b []byte) string {
	const max = 240
	s := string(bytes.TrimSpace(b))
	if len(s) > max {
		return s[:max] + "…"
	}
	return s
}
