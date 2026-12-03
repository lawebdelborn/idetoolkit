// Package scraper — Orchestrator.
//
// ScrapeProperty wires HAR parsing, the TLS-fingerprinted client, the HTML
// parser and the image downloader/optimiser into a single call usable from
// the Wails layer (app.go) or from CLI tests.
package scraper

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // register JPEG decoder
	_ "image/png"  // register PNG decoder (idealista occasionally serves PNG)
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/disintegration/imaging"
	"go.uber.org/zap"

	"IdealistaToolkit/internal/logger"
	yamlmodel "IdealistaToolkit/internal/yaml"
)

// MaxImageSidePx is the longest-side cap when re-encoding photos.
const MaxImageSidePx = 1600

// JPEGQuality is the JPEG quality factor used when re-encoding photos.
const JPEGQuality = 85

// ProgressEvent is what the orchestrator emits to its caller via the
// progress callback.
type ProgressEvent struct {
	Stage   string `json:"stage"`             // "parse_har" | "fetch_html" | "parse_html" | "download_image" | "write_yaml" | "done"
	Current int    `json:"current"`           // for image download progress
	Total   int    `json:"total"`             // total image count
	Message string `json:"message"`           // human-readable description
	Detail  string `json:"detail,omitempty"`  // optional extra (e.g. URL)
}

// ProgressFn receives ProgressEvents during the scrape. It must be non-blocking
// or scrapes will be slow. Pass nil if no progress is needed.
type ProgressFn func(ProgressEvent)

// ScrapeResult summarises a successful (or partially successful) scrape.
type ScrapeResult struct {
	Ref            string   `json:"ref"`
	OutputFolder   string   `json:"outputFolder"`   // {outputFolder}/{ref}
	YAMLPath       string   `json:"yamlPath"`       // {outputFolder}/{ref}/{ref}.yaml
	MediaFolder    string   `json:"mediaFolder"`    // {outputFolder}/{ref}/media
	ImageCount     int      `json:"imageCount"`     // images successfully written
	ImageFailures  []string `json:"imageFailures,omitempty"`
	DurationMillis int64    `json:"durationMillis"`
}

// ValidateHARResult is what ValidateHAR returns to the UI.
type ValidateHARResult struct {
	Valid   bool     `json:"valid"`
	Reason  string   `json:"reason"`
	Cookies int      `json:"cookies"`
	Missing []string `json:"missingCritical,omitempty"`
}

// ValidateHAR parses the HAR, builds a temporary client, and probes the
// idealista homepage. It does not download anything.
func ValidateHAR(harPath string) (*ValidateHARResult, error) {
	cookies, err := ParseHAR(harPath)
	if err != nil {
		return &ValidateHARResult{Valid: false, Reason: err.Error()}, nil
	}

	missing := MissingCritical(cookies)
	c, err := NewClient(cookies)
	if err != nil {
		return &ValidateHARResult{Valid: false, Reason: "build client: " + err.Error(), Cookies: len(cookies), Missing: missing}, nil
	}
	ok, reason := c.TestConnection()
	return &ValidateHARResult{
		Valid:   ok,
		Reason:  reason,
		Cookies: len(cookies),
		Missing: missing,
	}, nil
}

// ScrapeProperty is the main entry point. It downloads everything for a
// single listing into {outputFolder}/{ref}/ and returns a ScrapeResult.
//
// The progress callback is called for each significant stage and on every
// image download (current/total). It may be nil.
//
// The function honours ctx cancellation: if the context is cancelled the
// in-flight HTTP request is aborted (best-effort) and a context error is
// returned.
// debugMode gates debug-only artefacts such as _debug_raw.html. Toggled
// from the UI (Settings → Activity Log → "debug"), persisted in config.
var debugMode atomic.Bool

// SetDebugMode turns debug artefacts on/off.
func SetDebugMode(on bool) { debugMode.Store(on) }

// DebugMode reports whether debug artefacts are enabled.
func DebugMode() bool { return debugMode.Load() }

func ScrapeProperty(ctx context.Context, listingURL, outputFolder, harPath string, progress ProgressFn) (*ScrapeResult, error) {
	if listingURL == "" {
		return nil, errors.New("listing URL is empty")
	}
	if outputFolder == "" {
		return nil, errors.New("output folder is empty")
	}
	if harPath == "" {
		return nil, errors.New("HAR file path is empty")
	}

	start := time.Now()
	emit := func(ev ProgressEvent) {
		if progress != nil {
			progress(ev)
		}
		logger.L().Info("progress",
			zap.String("stage", ev.Stage),
			zap.Int("current", ev.Current),
			zap.Int("total", ev.Total),
			zap.String("message", ev.Message),
		)
	}

	// 1. Parse HAR ----------------------------------------------------------
	emit(ProgressEvent{Stage: "parse_har", Message: "Parsing HAR file"})
	cookies, err := ParseHAR(harPath)
	if err != nil {
		return nil, fmt.Errorf("parse har: %w", err)
	}

	// 2. Determine reference -----------------------------------------------
	ref := ExtractRef(listingURL)
	if ref == "" {
		return nil, fmt.Errorf("could not extract reference from URL: %s", listingURL)
	}

	// 3. Create folder layout ----------------------------------------------
	propertyDir := filepath.Join(outputFolder, ref)
	mediaDir := filepath.Join(propertyDir, "media")
	if err := os.MkdirAll(mediaDir, 0o755); err != nil {
		return nil, fmt.Errorf("create folders: %w", err)
	}

	// 4. Build TLS client and fetch HTML -----------------------------------
	emit(ProgressEvent{Stage: "fetch_html", Message: "Fetching listing HTML"})
	client, err := NewClient(cookies)
	if err != nil {
		return nil, fmt.Errorf("build client: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	html, err := client.GetHTML(listingURL)
	if err != nil {
		return nil, fmt.Errorf("fetch html: %w", err)
	}

	// 5. Parse HTML --------------------------------------------------------
	emit(ProgressEvent{Stage: "parse_html", Message: "Extracting listing data"})

	// Debug mode only (release 2026-12): persist the raw HTML so the user
	// (or Coco) can inspect it if the parser missed something. Best-effort:
	// errors here do not abort.
	if DebugMode() {
		debugHTMLPath := filepath.Join(propertyDir, "_debug_raw.html")
		if werr := os.WriteFile(debugHTMLPath, []byte(html), 0o644); werr != nil {
			logger.L().Warn("could not write _debug_raw.html", zap.Error(werr))
		}
	}

	property, imageURLs, err := ParseProperty(html, listingURL)
	if err != nil {
		return nil, fmt.Errorf("parse html: %w", err)
	}
	logger.L().Info("images found in HTML", zap.Int("count", len(imageURLs)))
	property.Ref = ref
	property.URL = listingURL
	property.FechaDescarga = time.Now().Format("2006-01-02")

	// 6. Download images ---------------------------------------------------
	result := &ScrapeResult{
		Ref:          ref,
		OutputFolder: propertyDir,
		MediaFolder:  mediaDir,
	}
	total := len(imageURLs)
	if total == 0 {
		logger.L().Warn("no images found in listing")
	}
	imageIndex := 0
	for _, u := range imageURLs {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		imageIndex++
		emit(ProgressEvent{
			Stage:   "download_image",
			Current: imageIndex,
			Total:   total,
			Message: fmt.Sprintf("Downloading image %d of %d", imageIndex, total),
			Detail:  u,
		})

		raw, err := client.GetImage(u)
		if err != nil {
			logger.L().Warn("image download failed", zap.String("url", u), zap.Error(err))
			result.ImageFailures = append(result.ImageFailures, u)
			continue
		}
		dstPath := filepath.Join(mediaDir, fmt.Sprintf("%d.jpg", result.ImageCount+1))
		if err := optimiseAndSaveJPEG(raw, dstPath); err != nil {
			logger.L().Warn("image save failed", zap.String("dst", dstPath), zap.Error(err))
			result.ImageFailures = append(result.ImageFailures, u)
			continue
		}
		result.ImageCount++
	}

	// 7. Persist YAML ------------------------------------------------------
	emit(ProgressEvent{Stage: "write_yaml", Message: "Writing YAML"})
	yamlPath := filepath.Join(propertyDir, ref+".yaml")
	if err := yamlmodel.Write(yamlPath, property); err != nil {
		return result, fmt.Errorf("write yaml: %w", err)
	}
	result.YAMLPath = yamlPath
	result.DurationMillis = time.Since(start).Milliseconds()

	emit(ProgressEvent{
		Stage:   "done",
		Current: result.ImageCount,
		Total:   total,
		Message: fmt.Sprintf("Done — %d/%d images, %d failures", result.ImageCount, total, len(result.ImageFailures)),
	})

	return result, nil
}

// optimiseAndSaveJPEG decodes raw bytes (any common format), resizes the
// image so the longest side is at most MaxImageSidePx, and re-encodes as
// JPEG with quality JPEGQuality at dstPath.
//
// We do NOT preserve EXIF — these images go to a YAML/PDF pipeline, not back
// to a camera roll.
func optimiseAndSaveJPEG(raw []byte, dstPath string) error {
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		// Fall back: write the raw bytes as-is so the user does not lose the
		// photo; downstream PDF generation will try its luck.
		if writeErr := os.WriteFile(dstPath, raw, 0o644); writeErr != nil {
			return fmt.Errorf("decode (%v) and raw write (%v) both failed", err, writeErr)
		}
		return nil
	}

	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	resized := img
	if w > MaxImageSidePx || h > MaxImageSidePx {
		if w >= h {
			resized = imaging.Resize(img, MaxImageSidePx, 0, imaging.Lanczos)
		} else {
			resized = imaging.Resize(img, 0, MaxImageSidePx, imaging.Lanczos)
		}
	}

	if err := imaging.Save(resized, dstPath, imaging.JPEGQuality(JPEGQuality)); err != nil {
		return fmt.Errorf("encode jpeg: %w", err)
	}
	return nil
}

// CookieDebug returns a short description of the cookies (names only) for
// debug logging without leaking values.
func CookieDebug(cookies []*http.Cookie) string {
	names := make([]string, 0, len(cookies))
	for _, c := range cookies {
		names = append(names, c.Name)
	}
	return strings.Join(names, ", ")
}
