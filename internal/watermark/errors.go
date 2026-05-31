package watermark

import "errors"

// Typed errors returned by the watermark clients. The orchestrator and the
// app layer compare via errors.Is to decide whether to:
//   - abort the whole batch (ErrInvalidKey, ErrQuotaExhausted)
//   - skip the current image and continue (ErrServerError, ErrTimeout,
//     ErrModelRefused, ErrEmptyResponse)
//   - retry once after a delay (ErrRateLimited)
var (
	// ErrInvalidKey is returned on HTTP 401 from any PixelBin endpoint.
	// The app layer must surface a clear "API key invalid" message and
	// stop the batch.
	ErrInvalidKey = errors.New("invalid PixelBin API key")

	// ErrQuotaExhausted is returned on HTTP 403. Plan limit reached. Stop
	// the batch and tell the user to upgrade or wait for refresh.
	ErrQuotaExhausted = errors.New("PixelBin quota exhausted")

	// ErrRateLimited is returned on HTTP 429. The client retries once
	// after a 5s sleep before bubbling this up.
	ErrRateLimited = errors.New("PixelBin rate limited")

	// ErrServerError is returned on HTTP 5xx. Transient. Skip image and
	// continue with the batch.
	ErrServerError = errors.New("PixelBin server error")

	// ErrTimeout is returned when an HTTP request or job polling exceeds
	// its deadline. Skip and continue.
	ErrTimeout = errors.New("PixelBin request timeout")

	// ErrModelRefused is returned by the Pass 2 client when a Prediction
	// job reaches status=FAILURE with error="Model did not generate
	// response" — typical when the prompt trips Gemini safety filters
	// (e.g. mentions "watermark"). The UI should suggest changing the
	// prompt via "Advanced".
	ErrModelRefused = errors.New("PixelBin AI model rejected the prompt")

	// ErrEmptyResponse is returned when an upstream response shape does
	// not contain an output URL. Should not happen in practice; logged as
	// a bug.
	ErrEmptyResponse = errors.New("PixelBin returned empty or unexpected body")
)
