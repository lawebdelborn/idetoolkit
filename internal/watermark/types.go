// Package watermark implements Function 3 of IdealistaToolkit: a two-pass
// watermark removal pipeline backed by PixelBin.
//
// Pass 1 ("text") — classical inpainting via wm.remove(rem_text:true) on the
// PixelBin CDN. Sync. Fast (~5s/image). Removes text watermarks well; struggles
// with graphic logos.
//
// Pass 2 ("ai") — generative AI via the img_edit plugin (nanobanana backend)
// using the Prediction API. Async (POST + poll). Slow (~60-90s/image). Removes
// graphic logos that Pass 1 misses. Costs 1 credit/image like Pass 1, but the
// owner typically runs Pass 2 only on a manually-selected subset of Pass 1's
// output rather than on every image.
//
// Both flows are orchestrated by internal/watermark/orchestrator.go which
// emits "watermark:progress" Wails events per image.
package watermark

import "time"

// Pass identifies which removal pass produced a Result or a ProgressEvent.
type Pass string

const (
	// PassText = wm.remove(rem_text:true), CDN URL flow, ~5s/image.
	PassText Pass = "text"
	// PassAI = img_edit Prediction API + nanobanana, ~60-90s/image.
	PassAI Pass = "ai"
)

// Status is the per-image outcome reported via ProgressEvent and aggregated
// into Result.
type Status string

const (
	StatusOK      Status = "ok"
	StatusFailed  Status = "failed"
	StatusSkipped Status = "skipped"
)

// Result is returned by the orchestrator at the end of a batch. It mirrors the
// summary the frontend shows after Pass 1 or Pass 2 finishes.
type Result struct {
	Pass        Pass          `json:"pass"`
	Total       int           `json:"total"`
	Success     int           `json:"success"`
	Failed      int           `json:"failed"`
	Skipped     int           `json:"skipped"`
	OutputDir   string        `json:"outputDir"`
	FailedList  []FailedImage `json:"failedList,omitempty"`
	Duration    time.Duration `json:"duration"`
	CreditsUsed int           `json:"creditsUsed"` // best-effort estimate (= Success for both passes)
}

// FailedImage describes a single image that the batch could not process.
type FailedImage struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// ProgressEvent is the payload of the "watermark:progress" Wails event. The
// frontend filters by Pass to update the correct progress bar.
type ProgressEvent struct {
	Pass    Pass   `json:"pass"`
	Current int    `json:"current"`
	Total   int    `json:"total"`
	Image   string `json:"image"`
	Status  Status `json:"status"`
	Msg     string `json:"msg,omitempty"`
}

// Emitter is the callback signature used by the orchestrator to report
// progress. It is invoked once per image with a fully-populated event. The app
// layer wires this to runtime.EventsEmit(ctx, "watermark:progress", ev).
type Emitter func(ProgressEvent)
