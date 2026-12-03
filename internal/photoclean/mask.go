// Package photoclean removes the Idealista portal watermark (the grey
// pixel-font "idealista" word) from listing photos, locally and for free.
//
// How it works (release 2026-12):
//
//	Idealista stamps a BLACK overlay shaped like the word "idealista" at a
//	fixed opacity (~23.5 %) on top of every photo before JPEG encoding:
//
//	    observed = original × (1 − α·T)
//
//	where T is the 0..1 shape of the word (embedded below as a mask PNG,
//	measured at a reference image width of 1500 px from 54 real photos) and
//	α the opacity. Because the overlay is pure black, the operation is a
//	per-pixel multiplication and can be inverted exactly:
//
//	    original = observed / (1 − α·T)
//
//	The work is therefore: (1) find WHERE and at WHAT SIZE the word is,
//	(2) measure α on that photo, (3) divide. No AI, no network, no credits.
//
// Size/position: the canonical placement is centred in the frame with a
// width proportional to the image width. That is tried first (fast, very
// robust). If it doesn't match, a full multi-scale search over the whole
// image (0.4×–2× the canonical size) runs as a fallback, with a stricter
// acceptance threshold. Photos where no watermark is detected are copied
// unchanged — the cleaner never "invents" a correction.
//
// The package only depends on the Go standard library.
package photoclean

import (
	"bytes"
	_ "embed"
	"fmt"
	"image/png"
	"math"
	"sync"
)

//go:embed assets/idealista_mask.png
var maskPNG []byte

// refWidth is the image width at which the embedded mask has scale 1.
const refWidth = 1500.0

// mask is a float32 0..1 raster of the watermark shape.
type mask struct {
	w, h int
	v    []float32
}

func (m *mask) at(x, y int) float32 { return m.v[y*m.w+x] }

var (
	baseMaskOnce sync.Once
	baseMask     *mask
	baseMaskErr  error
)

// loadBaseMask decodes the embedded mask once.
func loadBaseMask() (*mask, error) {
	baseMaskOnce.Do(func() {
		img, err := png.Decode(bytes.NewReader(maskPNG))
		if err != nil {
			baseMaskErr = fmt.Errorf("decode embedded mask: %w", err)
			return
		}
		b := img.Bounds()
		m := &mask{w: b.Dx(), h: b.Dy(), v: make([]float32, b.Dx()*b.Dy())}
		for y := 0; y < m.h; y++ {
			for x := 0; x < m.w; x++ {
				r, _, _, _ := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
				m.v[y*m.w+x] = float32(r) / 65535
			}
		}
		baseMask = m
	})
	return baseMask, baseMaskErr
}

// scaled returns the mask resampled by factor s (>0). Each output pixel is
// the average of a 4×4 grid of bilinear samples over its footprint, which
// behaves well both when enlarging and when shrinking (anti-aliased).
func (m *mask) scaled(s float64) *mask {
	ow := int(math.Round(float64(m.w) * s))
	oh := int(math.Round(float64(m.h) * s))
	if ow < 1 {
		ow = 1
	}
	if oh < 1 {
		oh = 1
	}
	out := &mask{w: ow, h: oh, v: make([]float32, ow*oh)}
	sx := float64(m.w) / float64(ow)
	sy := float64(m.h) / float64(oh)
	const k = 4
	for oy := 0; oy < oh; oy++ {
		for ox := 0; ox < ow; ox++ {
			var acc float64
			for j := 0; j < k; j++ {
				fy := (float64(oy)+(float64(j)+0.5)/k)*sy - 0.5
				for i := 0; i < k; i++ {
					fx := (float64(ox)+(float64(i)+0.5)/k)*sx - 0.5
					acc += m.bilinear(fx, fy)
				}
			}
			out.v[oy*ow+ox] = float32(acc / (k * k))
		}
	}
	return out
}

func (m *mask) bilinear(fx, fy float64) float64 {
	if fx < 0 {
		fx = 0
	}
	if fy < 0 {
		fy = 0
	}
	if fx > float64(m.w-1) {
		fx = float64(m.w - 1)
	}
	if fy > float64(m.h-1) {
		fy = float64(m.h - 1)
	}
	x0, y0 := int(fx), int(fy)
	x1, y1 := x0+1, y0+1
	if x1 >= m.w {
		x1 = m.w - 1
	}
	if y1 >= m.h {
		y1 = m.h - 1
	}
	ax, ay := fx-float64(x0), fy-float64(y0)
	a := float64(m.at(x0, y0))*(1-ax) + float64(m.at(x1, y0))*ax
	b := float64(m.at(x0, y1))*(1-ax) + float64(m.at(x1, y1))*ax
	return a*(1-ay) + b*ay
}

// tplStats holds the zero-mean form of a (scaled) mask used by the matcher.
type tplStats struct {
	m      *mask
	mean   float64
	ssTz   float64 // Σ (T − mean)²
	n      float64
	sparse []sparsePx // pixels with T > 0.02 (for the fast Σ T·D)
}

type sparsePx struct {
	off int // y*w + x inside the template
	x   int
	y   int
	t   float64
}

func newTplStats(m *mask) *tplStats {
	ts := &tplStats{m: m, n: float64(m.w * m.h)}
	var sum float64
	for _, v := range m.v {
		sum += float64(v)
	}
	ts.mean = sum / ts.n
	for i, v := range m.v {
		d := float64(v) - ts.mean
		ts.ssTz += d * d
		if v > 0.02 {
			ts.sparse = append(ts.sparse, sparsePx{off: i, x: i % m.w, y: i / m.w, t: float64(v)})
		}
	}
	return ts
}

// placement is where (and how big) the watermark sits in a photo.
type placement struct {
	X, Y  int     // top-left, full-resolution pixels
	Scale float64 // relative to the canonical (width-proportional) size
	NCC   float64 // normalised cross-correlation of the darkening map
	Amp   float64 // fitted log-darkening amplitude (≈ −ln(1−α))
	tpl   *mask   // mask at the placement's pixel size
	// searched is true when the placement came from the free search; its
	// opacity must then pass an extra plausibility check (see CleanImage).
	searched bool
}
