// Package pdf — image preparation: defensive transcoding to JPEG.
//
// Why this exists:
//
//	The Function 1 scraper saves whatever bytes the Idealista CDN returns
//	with a `.jpg` extension, but Idealista occasionally serves WebP under a
//	URL ending in `.jpg`. Maroto's image component reads bytes through
//	gofpdf, which only knows JPEG / PNG — fed a WebP it logs
//	"could not add image to document" and skips. The PDF then comes out
//	with missing photos and a broken layout.
//
// What we do:
//
//	Before passing each image path to maroto we sniff its magic bytes.
//	If it's already a JPEG (most cases) we return the path as-is — zero
//	overhead. Otherwise we decode with the stdlib `image` package
//	(WebP/PNG support is registered via blank imports below) and re-encode
//	as JPEG into a temp directory. Maroto receives a clean JPEG every time.
//
//	The temp directory is created per-call by GeneratePDF and removed at
//	the end. We never mutate the user's source files.
package pdf

import (
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"os"
	"path/filepath"
	"strings"

	// Register decoders. The blank imports add support for the formats
	// listed below to image.Decode / image.DecodeConfig:
	_ "image/jpeg" // baseline + progressive JPEG
	_ "image/png"  // PNG (rarely used by Idealista, but cheap to support)

	_ "golang.org/x/image/webp" // WebP — the actual culprit behind the bug
)

// prepareImage returns a path to a JPEG-encoded version of imgPath:
//
//   - JPEG already → returns imgPath unchanged.
//   - Anything else (WebP, PNG, …) → decoded and re-encoded as JPEG inside
//     tmpDir, returning the new path.
//
// On any decode/encode failure prepareImage returns an error so the caller
// can decide whether to skip that image (preferred) or abort the build.
func prepareImage(imgPath, tmpDir string) (string, error) {
	if imgPath == "" {
		return "", errors.New("empty image path")
	}
	f, err := os.Open(imgPath)
	if err != nil {
		return "", fmt.Errorf("open image: %w", err)
	}
	defer f.Close()

	head := make([]byte, 16)
	n, _ := io.ReadFull(f, head)
	head = head[:n]

	if isJPEG(head) {
		return imgPath, nil
	}

	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", fmt.Errorf("rewind image: %w", err)
	}
	img, format, err := image.Decode(f)
	if err != nil {
		return "", fmt.Errorf("decode %s: %w", filepath.Base(imgPath), err)
	}

	// Compose a sibling filename inside tmpDir, force the .jpg extension.
	base := filepath.Base(imgPath)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	out := filepath.Join(tmpDir, stem+".jpg")

	if err := encodeJPEG(out, img, JPEGQuality); err != nil {
		return "", fmt.Errorf("re-encode (%s -> jpeg) %s: %w", format, base, err)
	}
	return out, nil
}

// isJPEG returns true if head starts with the JPEG SOI marker (`FF D8 FF`).
func isJPEG(head []byte) bool {
	return len(head) >= 3 && head[0] == 0xFF && head[1] == 0xD8 && head[2] == 0xFF
}

// encodeJPEG writes img to outPath at the given JPEG quality (1..100).
func encodeJPEG(outPath string, img image.Image, quality int) error {
	out, err := os.Create(outPath)
	if err != nil {
		return err
	}
	defer out.Close()
	return jpeg.Encode(out, img, &jpeg.Options{Quality: quality})
}

// readImageDimensions returns (width, height) of the image at imgPath, or
// (0, 0) if the file cannot be decoded. Cheap — only reads the header.
func readImageDimensions(imgPath string) (int, int) {
	f, err := os.Open(imgPath)
	if err != nil {
		return 0, 0
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}

// coverPhotoArea returns the (height_mm) of the photo-area row on the cover
// page, sized by the source aspect ratio per the Nordic minimalist spec
// (owner 24-05-2026):
//
//	aspect >= 1.30 (landscape, ≥4:3)  → 50% of the post-label content height
//	0.85 <= aspect < 1.30 (square)    → 58%
//	aspect <  0.85 (portrait)         → 65%
//
// The post-label content height is ContentHeight minus the top label slot
// plus its trailing gap. The actual image is centred and aspect-preserved
// inside the row via Rect{Center: true, Percent: 100} — no crop, ever.
//
// Fallback (degenerate / unreadable image): landscape budget.
func coverPhotoArea(imgPath string) float64 {
	availableHeight := ContentHeight - LabelSlotHeight - LabelGapAfter
	w, h := readImageDimensions(imgPath)
	if w == 0 || h == 0 {
		return availableHeight * CoverAreaLandscape
	}
	aspect := float64(w) / float64(h)
	switch {
	case aspect >= 1.30:
		return availableHeight * CoverAreaLandscape
	case aspect >= 0.85:
		return availableHeight * CoverAreaSquare
	default:
		return availableHeight * CoverAreaPortrait
	}
}

// galleryPhotoHeight returns the (height_mm) for one vertically-stacked
// gallery photo. The gallery shows GalleryPhotosPerPage photos per page
// (currently 2), each occupying half the post-label content area minus the
// inter-photo gap and the bottom page-number space. Image is aspect-fit
// inside the row.
func galleryPhotoHeight() float64 {
	available := ContentHeight - LabelSlotHeight - LabelGapAfter - GalleryRowGap
	// Leave 6mm at the bottom for the page-number footer area.
	available -= 6.0
	per := available / float64(GalleryPhotosPerPage)
	if per < 30 {
		per = 30
	}
	return per
}

// galleryCellHeight — kept for backward compatibility with any caller that
// still references it, but the new gallery layout (Sprint C) uses
// galleryPhotoHeight() directly and lets maroto fit each image inside a
// fixed-height row (Rect{Center, Percent}).
func galleryCellHeight(imgPath string, cellWidth float64) float64 {
	w, h := readImageDimensions(imgPath)
	if w == 0 || h == 0 {
		return cellWidth * GalleryAspect
	}
	return cellWidth * float64(h) / float64(w)
}
