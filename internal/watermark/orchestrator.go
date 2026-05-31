package watermark

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ProcessOptions bundles the inputs every batch needs. The orchestrator
// guarantees DestFolder exists before processing the first image.
type ProcessOptions struct {
	// SourceFolder is searched for supported image files (.jpg, .jpeg, .png,
	// .webp, .gif, .bmp) at the top level. Subfolders are NOT recursed.
	SourceFolder string

	// DestFolder receives the cleaned outputs. Created if missing. Existing
	// files with the same name are overwritten.
	DestFolder string

	// Emitter, if non-nil, is invoked once per image with progress info. The
	// app layer wires this to runtime.EventsEmit(ctx, "watermark:progress", ev).
	Emitter Emitter

	// Prompt is only used by ProcessAI. Empty falls back to DefaultLogoPrompt.
	Prompt string
}

// ProcessText runs Pass 1 (wm.remove) on every supported image found at the
// top level of opts.SourceFolder, writing cleaned outputs to opts.DestFolder
// under the same filenames.
//
// Returns Result with totals + per-image failures. The returned error is
// non-nil only when the batch was aborted for a reason that would also abort
// future calls (ErrInvalidKey, ErrQuotaExhausted, missing source folder).
// Individual image failures populate Result.FailedList but do not return an
// error from the function.
func ProcessText(ctx context.Context, apiToken string, opts ProcessOptions) (Result, error) {
	client := NewWmRemoveClient(apiToken)
	proc := func(ctx context.Context, imgPath string) ([]byte, error) {
		return client.RemoveOne(ctx, imgPath)
	}
	return processBatch(ctx, PassText, opts, proc)
}

// ProcessAI runs Pass 2 (nanoBanana_generate) on every supported image in
// opts.SourceFolder. Each image triggers a separate Prediction job; the
// orchestrator awaits them sequentially.
//
// Output is PNG (nanoBanana returns PNG, not JPEG like wm.remove). The
// orchestrator detects the magic bytes after the client returns and renames
// the output file extension accordingly — e.g. source "11.jpg" produces
// "11.png" in destFolder.
//
// When opts.Prompt is empty, DefaultLogoPrompt is used. ErrModelRefused for
// individual images is recorded in Result.FailedList; the batch continues.
// This means: a user-supplied bad prompt may produce N consecutive failures.
// The UI is expected to show the per-image reason so the user can tweak the
// prompt and rerun.
func ProcessAI(ctx context.Context, apiToken string, opts ProcessOptions) (Result, error) {
	client := NewNanoBananaClient(apiToken)
	prompt := opts.Prompt
	proc := func(ctx context.Context, imgPath string) ([]byte, error) {
		return client.RemoveOne(ctx, imgPath, prompt)
	}
	return processBatch(ctx, PassAI, opts, proc)
}

// imageProcessor is the per-image function each Pass plugs into the shared
// orchestrator.
type imageProcessor func(ctx context.Context, imgPath string) ([]byte, error)

// processBatch is the shared loop. It lists images, creates the dest folder,
// loops with progress events, classifies errors, and assembles Result.
func processBatch(
	ctx context.Context,
	pass Pass,
	opts ProcessOptions,
	proc imageProcessor,
) (Result, error) {
	started := time.Now()

	if strings.TrimSpace(opts.SourceFolder) == "" {
		return Result{Pass: pass}, fmt.Errorf("source folder is required")
	}
	if strings.TrimSpace(opts.DestFolder) == "" {
		return Result{Pass: pass}, fmt.Errorf("destination folder is required")
	}

	images, err := listSupportedImages(opts.SourceFolder)
	if err != nil {
		return Result{Pass: pass}, err
	}
	if len(images) == 0 {
		return Result{
			Pass:      pass,
			OutputDir: opts.DestFolder,
			Duration:  time.Since(started),
		}, nil
	}

	if err := os.MkdirAll(opts.DestFolder, 0o755); err != nil {
		return Result{Pass: pass}, fmt.Errorf("create dest folder: %w", err)
	}

	total := len(images)
	res := Result{
		Pass:      pass,
		Total:     total,
		OutputDir: opts.DestFolder,
	}

	for i, imgPath := range images {
		// Honour cancellation between images.
		if err := ctx.Err(); err != nil {
			res.Duration = time.Since(started)
			return res, nil
		}

		current := i + 1
		name := filepath.Base(imgPath)

		body, perImgErr := proc(ctx, imgPath)

		// Hard-abort errors: stop the batch and bubble up.
		if perImgErr != nil &&
			(errors.Is(perImgErr, ErrInvalidKey) ||
				errors.Is(perImgErr, ErrQuotaExhausted)) {
			res.Failed++
			res.FailedList = append(res.FailedList, FailedImage{
				Name:   name,
				Reason: perImgErr.Error(),
			})
			emit(opts.Emitter, ProgressEvent{
				Pass: pass, Current: current, Total: total,
				Image: name, Status: StatusFailed, Msg: perImgErr.Error(),
			})
			res.Duration = time.Since(started)
			return res, perImgErr
		}

		// Soft-failure errors: record, emit, continue.
		if perImgErr != nil {
			res.Failed++
			res.FailedList = append(res.FailedList, FailedImage{
				Name:   name,
				Reason: perImgErr.Error(),
			})
			emit(opts.Emitter, ProgressEvent{
				Pass: pass, Current: current, Total: total,
				Image: name, Status: StatusFailed, Msg: perImgErr.Error(),
			})
			continue
		}

		// Success path: write to dest under the same basename, but with the
		// extension matched to the actual response content (Pass 2's
		// nanoBanana_generate returns PNG even from a JPEG input).
		outName := nameWithDetectedExt(name, body)
		outPath := filepath.Join(opts.DestFolder, outName)
		if err := writeAtomic(outPath, body); err != nil {
			res.Failed++
			res.FailedList = append(res.FailedList, FailedImage{
				Name:   name,
				Reason: fmt.Sprintf("write %s: %v", outPath, err),
			})
			emit(opts.Emitter, ProgressEvent{
				Pass: pass, Current: current, Total: total,
				Image: name, Status: StatusFailed, Msg: err.Error(),
			})
			continue
		}

		res.Success++
		res.CreditsUsed++
		emit(opts.Emitter, ProgressEvent{
			Pass: pass, Current: current, Total: total,
			Image: name, Status: StatusOK,
		})
	}

	res.Duration = time.Since(started)
	return res, nil
}

// listSupportedImages returns absolute paths of files at the top level of
// folder whose extension is in supportedExts, sorted naturally (so "1.jpg",
// "2.jpg", "10.jpg" come out in that order rather than 1, 10, 2).
func listSupportedImages(folder string) ([]string, error) {
	entries, err := os.ReadDir(folder)
	if err != nil {
		return nil, fmt.Errorf("read folder %s: %w", folder, err)
	}
	var paths []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		if !isSupportedExt(strings.ToLower(filepath.Ext(name))) {
			continue
		}
		paths = append(paths, filepath.Join(folder, name))
	}
	sort.SliceStable(paths, func(i, j int) bool {
		return naturalLess(filepath.Base(paths[i]), filepath.Base(paths[j]))
	})
	return paths, nil
}

// supportedExts is the set the orchestrator accepts. PixelBin actually
// supports a wider range (cr2/nef/etc.), but for IdealistaToolkit's use case
// (Idealista downloads + manual selections) these cover essentially
// everything we'll see in practice.
var supportedExts = map[string]struct{}{
	".jpg":  {},
	".jpeg": {},
	".png":  {},
	".webp": {},
	".gif":  {},
	".bmp":  {},
}

func isSupportedExt(ext string) bool {
	_, ok := supportedExts[ext]
	return ok
}

// naturalLess orders filenames so that an optional leading numeric prefix is
// compared as an integer rather than lexicographically. "9.jpg" < "10.jpg".
// Files without numeric prefixes fall through to standard string compare.
func naturalLess(a, b string) bool {
	an, aok := leadingInt(a)
	bn, bok := leadingInt(b)
	if aok && bok && an != bn {
		return an < bn
	}
	return a < b
}

// leadingInt parses any leading sequence of ASCII digits from s. Returns the
// integer value and true if at least one digit was found.
func leadingInt(s string) (int, bool) {
	n := 0
	found := false
	for _, c := range s {
		if c < '0' || c > '9' {
			break
		}
		n = n*10 + int(c-'0')
		found = true
	}
	return n, found
}

// nameWithDetectedExt swaps the extension of sourceName for the extension
// implied by the actual bytes of body. Used because Pass 2's
// nanoBanana_generate returns PNG even when fed a JPEG — naming the output
// "11.jpg" would lie about the content. If the magic bytes are unfamiliar
// the source extension is preserved.
func nameWithDetectedExt(sourceName string, body []byte) string {
	detected := detectImageExt(body)
	if detected == "" {
		return sourceName
	}
	stem := strings.TrimSuffix(sourceName, filepath.Ext(sourceName))
	return stem + detected
}

// detectImageExt returns the file extension (including the dot, lowercase)
// that matches the magic bytes at the start of body. Returns "" when the
// signature is not one of the formats this toolkit handles.
func detectImageExt(body []byte) string {
	if len(body) < 12 {
		return ""
	}
	switch {
	case body[0] == 0xFF && body[1] == 0xD8 && body[2] == 0xFF:
		return ".jpg"
	case body[0] == 0x89 && body[1] == 0x50 && body[2] == 0x4E && body[3] == 0x47:
		return ".png"
	case body[0] == 0x52 && body[1] == 0x49 && body[2] == 0x46 && body[3] == 0x46 &&
		body[8] == 0x57 && body[9] == 0x45 && body[10] == 0x42 && body[11] == 0x50:
		return ".webp"
	case body[0] == 0x47 && body[1] == 0x49 && body[2] == 0x46:
		return ".gif"
	case body[0] == 0x42 && body[1] == 0x4D:
		return ".bmp"
	}
	return ""
}

// writeAtomic writes body to path via a tmp + rename. Avoids leaving a
// half-written file if the process is killed mid-write.
func writeAtomic(path string, body []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, body, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// emit invokes the optional callback safely.
func emit(em Emitter, ev ProgressEvent) {
	if em == nil {
		return
	}
	em(ev)
}
