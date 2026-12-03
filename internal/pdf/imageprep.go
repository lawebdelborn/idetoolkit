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
		// Release 2026-12 (owner feedback): landscape covers span the full
		// content width, aligned with the rule and the text below — the row
		// is exactly as tall as the photo at that width.
		hh := ContentWidth / aspect
		if limit := availableHeight * 0.60; hh > limit {
			hh = limit
		}
		return hh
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
	available := ContentHeight - SectionHeaderHeight - GalleryRowGap
	// Leave 6mm at the bottom for the page-number footer area.
	available -= 6.0
	per := available / float64(GalleryPortraitRows) // legacy helper, unused
	if per < 30 {
		per = 30
	}
	return per
}

// galleryPhoto is a gallery image already centre-cropped to its frame ratio.
type galleryPhoto struct {
	path     string
	portrait bool
	// graphic = floor plan / energy label / other flat graphic: never
	// cropped, fitted whole inside its frame (release 2026-12).
	graphic bool
	w, h    int // pixel size of the file at path (for fitting graphics)
}

// cropForGallery centre-crops imgPath to 4:3 (landscape/square) or 3:4
// (portrait) into tmpDir (release 2026-12). Images already within 1 px of
// the target ratio are returned unchanged. On decode errors the original is
// returned uncropped so the photo still appears.
func cropForGallery(imgPath, tmpDir string, idx int) (galleryPhoto, error) {
	f, err := os.Open(imgPath)
	if err != nil {
		return galleryPhoto{path: imgPath}, err
	}
	img, _, err := image.Decode(f)
	f.Close()
	if err != nil {
		return galleryPhoto{path: imgPath}, err
	}
	// Idealista sometimes letterboxes photos inside white bars; trim them
	// first so the crop works on the real picture (release 2026-12).
	b := trimWhiteBorders(img)
	w, h := b.Dx(), b.Dy()
	portrait := h > w

	// Floor plans / certificates: no ratio crop, only the white-bar trim.
	if isGraphic(img) {
		gp := galleryPhoto{path: imgPath, portrait: portrait, graphic: true, w: w, h: h}
		if b == img.Bounds() {
			return gp, nil
		}
		if sub, ok := img.(interface {
			SubImage(r image.Rectangle) image.Image
		}); ok {
			out := filepath.Join(tmpDir, fmt.Sprintf("gallery_%03d.jpg", idx))
			if err := encodeJPEG(out, sub.SubImage(b), JPEGQuality); err == nil {
				gp.path = out
				return gp, nil
			}
		}
		ob := img.Bounds()
		gp.w, gp.h = ob.Dx(), ob.Dy()
		return gp, nil
	}

	target := 4.0 / 3.0 // w/h
	if portrait {
		target = 3.0 / 4.0
	}
	crop := b
	if float64(w)/float64(h) > target {
		nw := int(float64(h)*target + 0.5)
		x0 := b.Min.X + (w-nw)/2
		crop = image.Rect(x0, b.Min.Y, x0+nw, b.Max.Y)
	} else {
		nh := int(float64(w)/target + 0.5)
		y0 := b.Min.Y + (h-nh)/2
		crop = image.Rect(b.Min.X, y0, b.Max.X, y0+nh)
	}
	if crop.Dx() >= w-1 && crop.Dy() >= h-1 && b == img.Bounds() {
		return galleryPhoto{path: imgPath, portrait: portrait}, nil
	}
	sub, ok := img.(interface {
		SubImage(r image.Rectangle) image.Image
	})
	if !ok {
		return galleryPhoto{path: imgPath, portrait: portrait}, nil
	}
	out := filepath.Join(tmpDir, fmt.Sprintf("gallery_%03d.jpg", idx))
	if err := encodeJPEG(out, sub.SubImage(crop), JPEGQuality); err != nil {
		return galleryPhoto{path: imgPath, portrait: portrait}, err
	}
	return galleryPhoto{path: out, portrait: portrait}, nil
}

// trimCover removes letterbox white bars from the cover photo (no ratio
// crop). Returns the original path when there is nothing to trim or on any
// error, so the cover never disappears.
func trimCover(imgPath, tmpDir string) string {
	f, err := os.Open(imgPath)
	if err != nil {
		return imgPath
	}
	img, _, err := image.Decode(f)
	f.Close()
	if err != nil {
		return imgPath
	}
	tb := trimWhiteBorders(img)
	if tb == img.Bounds() {
		return imgPath
	}
	sub, ok := img.(interface {
		SubImage(r image.Rectangle) image.Image
	})
	if !ok {
		return imgPath
	}
	out := filepath.Join(tmpDir, "cover_trimmed.jpg")
	if err := encodeJPEG(out, sub.SubImage(tb), JPEGQuality); err != nil {
		return imgPath
	}
	return out
}

// trimWhiteBorders returns the bounds of img without uniform near-white
// bars along its edges. A row/column counts as "bar" when ≥ 98 % of its
// pixels are near-white (all channels ≥ 240). Never trims more than 30 % per
// side, so bright photos (white walls, sky) are left alone.
func trimWhiteBorders(img image.Image) image.Rectangle {
	b := img.Bounds()
	isWhite := func(x, y int) bool {
		r, g, bl, _ := img.At(x, y).RGBA()
		return r >= 240*257 && g >= 240*257 && bl >= 240*257
	}
	rowWhite := func(y int) bool {
		n := 0
		for x := b.Min.X; x < b.Max.X; x += 2 {
			if !isWhite(x, y) {
				n++
			}
		}
		return float64(n) <= 0.02*float64(b.Dx()/2)
	}
	colWhite := func(x int, y0, y1 int) bool {
		n := 0
		for y := y0; y < y1; y += 2 {
			if !isWhite(x, y) {
				n++
			}
		}
		return float64(n) <= 0.02*float64((y1-y0)/2)
	}
	maxV, maxH := b.Dy()*3/10, b.Dx()*3/10
	top, bottom := b.Min.Y, b.Max.Y
	for top < b.Min.Y+maxV && rowWhite(top) {
		top++
	}
	for bottom > b.Max.Y-maxV && rowWhite(bottom-1) {
		bottom--
	}
	left, right := b.Min.X, b.Max.X
	for left < b.Min.X+maxH && colWhite(left, top, bottom) {
		left++
	}
	for right > b.Max.X-maxH && colWhite(right-1, top, bottom) {
		right--
	}
	// Ignore trims of a few pixels (JPEG edge noise / thin frames).
	if top-b.Min.Y < 4 {
		top = b.Min.Y
	}
	if b.Max.Y-bottom < 4 {
		bottom = b.Max.Y
	}
	if left-b.Min.X < 4 {
		left = b.Min.X
	}
	if b.Max.X-right < 4 {
		right = b.Max.X
	}
	return image.Rect(left, top, right, bottom)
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
