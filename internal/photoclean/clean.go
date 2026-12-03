package photoclean

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
)

// Opacity limits. Measured α on real photos: 0.19–0.28 (typ. 0.235).
const (
	defaultAlpha = 0.235
	minAlpha     = 0.15
	maxAlpha     = 0.32
	jpegQuality  = 92
)

// ErrNoWatermark is returned by CleanImage when no watermark was detected.
// The caller decides what to do (CleanFolder copies the original).
var ErrNoWatermark = errors.New("no idealista watermark detected")

// ImageReport describes what happened to one photo.
type ImageReport struct {
	Name   string  `json:"name"`
	Status string  `json:"status"` // "cleaned" | "no_watermark" | "failed"
	Alpha  float64 `json:"alpha,omitempty"`
	Scale  float64 `json:"scale,omitempty"`
	Score  float64 `json:"score,omitempty"`
	X      int     `json:"x,omitempty"`
	Y      int     `json:"y,omitempty"`
	Error  string  `json:"error,omitempty"`
}

// CleanImage removes the watermark from srcPath and writes a JPEG to
// dstPath. Returns ErrNoWatermark (and writes nothing) if not detected.
func CleanImage(srcPath, dstPath string) (ImageReport, error) {
	rep := ImageReport{Name: filepath.Base(srcPath)}

	base, err := loadBaseMask()
	if err != nil {
		return rep, err
	}

	f, err := os.Open(srcPath)
	if err != nil {
		return rep, err
	}
	img, _, err := image.Decode(f)
	f.Close()
	if err != nil {
		return rep, fmt.Errorf("decode %s: %w", rep.Name, err)
	}

	ycc := toYCbCr(img)
	b := ycc.Rect
	w, h := b.Dx(), b.Dy()

	dm := newDarkMap(ycc.Y[ycc.YOffset(b.Min.X, b.Min.Y):], ycc.YStride, w, h)
	p := detect(dm, base)
	if p == nil {
		return rep, ErrNoWatermark
	}
	rep.Scale, rep.Score, rep.X, rep.Y = p.Scale, p.NCC, p.X, p.Y

	alpha, measured := estimateAlpha(ycc, p)
	if p.searched && (!measured || alpha <= minAlpha || alpha >= maxAlpha) {
		// Free-search hit whose opacity doesn't look like Idealista's
		// overlay: treat as a false positive and leave the photo alone.
		return rep, ErrNoWatermark
	}
	rep.Alpha = alpha
	invert(ycc, p, alpha)

	if err := writeJPEG(dstPath, ycc); err != nil {
		return rep, err
	}
	return rep, nil
}

// estimateAlpha measures the overlay opacity on this photo: in the core of
// the letters observed = (1−α)·background, so α = 1 − median(obs/bg). The
// background under each letter pixel is the average of nearby pixels that
// are NOT covered by the mask (normalised box convolution).
//
// measured=false means there weren't enough usable pixels and the value is a
// fallback derived from the detection amplitude.
func estimateAlpha(ycc *image.YCbCr, p *placement) (float64, bool) {
	m := p.tpl
	b := ycc.Rect
	r := maxInt(4, m.h/5)
	pad := r + 4
	x0, y0 := maxInt(0, p.X-pad), maxInt(0, p.Y-pad)
	x1, y1 := minInt(b.Dx(), p.X+m.w+pad), minInt(b.Dy(), p.Y+m.h+pad)
	rw, rh := x1-x0, y1-y0
	if rw <= 0 || rh <= 0 {
		return defaultAlpha, false
	}

	tAt := func(x, y int) float32 { // mask value at region coords
		mx, my := x+x0-p.X, y+y0-p.Y
		if mx < 0 || my < 0 || mx >= m.w || my >= m.h {
			return 0
		}
		return m.at(mx, my)
	}

	// Weight 0 on (mask dilated by 2 px), 1 elsewhere.
	wt := make([]float64, rw*rh)
	val := make([]float64, rw*rh)
	for y := 0; y < rh; y++ {
		for x := 0; x < rw; x++ {
			val[y*rw+x] = float64(ycc.Y[ycc.YOffset(b.Min.X+x+x0, b.Min.Y+y+y0)])
			covered := false
			for dy := -2; dy <= 2 && !covered; dy++ {
				for dx := -2; dx <= 2; dx++ {
					if tAt(x+dx, y+dy) > 0.03 {
						covered = true
						break
					}
				}
			}
			if !covered {
				wt[y*rw+x] = 1
			}
		}
	}
	num := make([]float64, rw*rh)
	for i := range num {
		num[i] = val[i] * wt[i]
	}
	S, _ := integral2(num, rw, rh)
	Wt, _ := integral2(wt, rw, rh)
	W := rw + 1

	var ratios []float64
	for y := 1; y < rh-1; y++ {
		for x := 1; x < rw-1; x++ {
			// eroded core: the pixel and its 4 neighbours are ≥ 0.9
			if tAt(x, y) < 0.9 || tAt(x-1, y) < 0.9 || tAt(x+1, y) < 0.9 || tAt(x, y-1) < 0.9 || tAt(x, y+1) < 0.9 {
				continue
			}
			ya, yb := maxInt(0, y-r), minInt(rh, y+r+1)
			xa, xb := maxInt(0, x-r), minInt(rw, x+r+1)
			sw := Wt[yb*W+xb] - Wt[ya*W+xb] - Wt[yb*W+xa] + Wt[ya*W+xa]
			if sw < 4 {
				continue
			}
			bg := (S[yb*W+xb] - S[ya*W+xb] - S[yb*W+xa] + S[ya*W+xa]) / sw
			if bg < 20 { // too dark to measure reliably
				continue
			}
			ratios = append(ratios, val[y*rw+x]/bg)
		}
	}
	if len(ratios) < 50 {
		return clampAlpha(1 - math.Exp(-p.Amp)), false
	}
	sort.Float64s(ratios)
	return clampAlpha(1 - ratios[len(ratios)/2]), true
}

func clampAlpha(a float64) float64 {
	if math.IsNaN(a) {
		return defaultAlpha
	}
	return math.Max(minAlpha, math.Min(maxAlpha, a))
}

// invert divides out the black overlay. Luma uses the mask at full
// resolution; chroma planes (usually 4:2:0 subsampled by the JPEG encoder)
// use the mask averaged over each chroma sample's luma footprint, which is
// how the overlay ended up in those planes in the first place.
func invert(ycc *image.YCbCr, p *placement, alpha float64) {
	m := p.tpl
	b := ycc.Rect
	type acc struct{ sum, n float64 }
	chroma := make(map[int]*acc)

	for my := 0; my < m.h; my++ {
		y := p.Y + my
		if y < 0 || y >= b.Dy() {
			continue
		}
		for mx := 0; mx < m.w; mx++ {
			x := p.X + mx
			if x < 0 || x >= b.Dx() {
				continue
			}
			t := float64(m.at(mx, my))
			px, py := b.Min.X+x, b.Min.Y+y
			ci := ycc.COffset(px, py)
			a := chroma[ci]
			if a == nil {
				a = &acc{}
				chroma[ci] = a
			}
			a.sum += t
			a.n++
			if t <= 0 {
				continue
			}
			yi := ycc.YOffset(px, py)
			ycc.Y[yi] = clamp8(float64(ycc.Y[yi]) / (1 - alpha*t))
		}
	}
	for ci, a := range chroma {
		if a.sum <= 0 {
			continue
		}
		t := a.sum / a.n
		k := 1 / (1 - alpha*t)
		ycc.Cb[ci] = clamp8(128 + (float64(ycc.Cb[ci])-128)*k)
		ycc.Cr[ci] = clamp8(128 + (float64(ycc.Cr[ci])-128)*k)
	}
}

func clamp8(v float64) uint8 {
	v = math.Round(v)
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v)
}

// toYCbCr returns img as *image.YCbCr (JPEGs already decode to that; other
// formats are converted to 4:4:4).
func toYCbCr(img image.Image) *image.YCbCr {
	if y, ok := img.(*image.YCbCr); ok {
		return y
	}
	b := img.Bounds()
	out := image.NewYCbCr(b, image.YCbCrSubsampleRatio444)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, _ := img.At(x, y).RGBA()
			yy, cb, cr := color.RGBToYCbCr(uint8(r>>8), uint8(g>>8), uint8(bl>>8))
			out.Y[out.YOffset(x, y)] = yy
			ci := out.COffset(x, y)
			out.Cb[ci], out.Cr[ci] = cb, cr
		}
	}
	return out
}

func writeJPEG(path string, img image.Image) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if err := jpeg.Encode(f, img, &jpeg.Options{Quality: jpegQuality}); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

func copyFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
