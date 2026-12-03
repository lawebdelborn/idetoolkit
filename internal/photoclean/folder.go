package photoclean

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
)

// FolderResult summarises a CleanFolder run.
type FolderResult struct {
	Total       int           `json:"total"`
	Cleaned     int           `json:"cleaned"`
	NoWatermark int           `json:"noWatermark"`
	Failed      int           `json:"failed"`
	DestFolder  string        `json:"destFolder"`
	Items       []ImageReport `json:"items"`
}

// ProgressFunc is called after each photo (done = photos finished so far).
// Calls are serialised; it is safe to emit UI events from it.
type ProgressFunc func(done, total int, rep ImageReport)

// CleanFolder cleans every JPEG in srcDir into dstDir (created if needed),
// keeping file names. Photos where no watermark is detected — or that fail
// to process — are copied unchanged so the destination always holds the
// full photo set.
//
// In-place mode (srcDir == dstDir, release 2026-12 owner decision): cleaned
// photos REPLACE the originals (written to a temp file, then renamed over
// the original, so a crash never leaves a half-written photo); photos
// without a watermark are left untouched. Re-running is safe: an already
// cleaned photo is detected as "no watermark" and not modified again.
func CleanFolder(srcDir, dstDir string, progress ProgressFunc) (FolderResult, error) {
	res := FolderResult{DestFolder: dstDir}
	inPlace := filepath.Clean(srcDir) == filepath.Clean(dstDir)
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return res, fmt.Errorf("read %s: %w", srcDir, err)
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		l := strings.ToLower(e.Name())
		if strings.HasSuffix(l, ".jpg") || strings.HasSuffix(l, ".jpeg") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	res.Total = len(names)
	res.Items = make([]ImageReport, len(names))
	if len(names) == 0 {
		return res, nil
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return res, err
	}
	if _, err := loadBaseMask(); err != nil {
		return res, err
	}

	workers := runtime.NumCPU()
	if workers > 4 {
		workers = 4 // keep the UI responsive
	}
	jobs := make(chan int)
	var mu sync.Mutex
	done := 0
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				src := filepath.Join(srcDir, names[i])
				dst := filepath.Join(dstDir, names[i])
				rep, err := CleanImage(src, dst)
				switch {
				case err == nil:
					rep.Status = "cleaned"
				case errors.Is(err, ErrNoWatermark):
					rep.Status = "no_watermark"
					if !inPlace {
						if cerr := copyFile(src, dst); cerr != nil {
							rep.Status, rep.Error = "failed", cerr.Error()
						}
					}
				default:
					rep.Status, rep.Error = "failed", err.Error()
					if !inPlace {
						_ = copyFile(src, dst) // keep the photo set complete
					}
				}
				mu.Lock()
				res.Items[i] = rep
				switch rep.Status {
				case "cleaned":
					res.Cleaned++
				case "no_watermark":
					res.NoWatermark++
				default:
					res.Failed++
				}
				done++
				if progress != nil {
					progress(done, res.Total, rep)
				}
				mu.Unlock()
			}
		}()
	}
	for i := range names {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	return res, nil
}
