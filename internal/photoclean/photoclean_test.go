package photoclean

import (
	"image"
	"math"
	"math/rand"
	"testing"
)

// synthPhoto builds a textured 1500×1000 YCbCr "photo" and optionally
// stamps the Idealista overlay (black, opacity alpha) at scale s, (x,y).
func synthPhoto(t *testing.T, stamp bool, s float64, x, y int, alpha float64) (*image.YCbCr, *image.YCbCr) {
	t.Helper()
	const w, h = 1500, 1000
	rng := rand.New(rand.NewSource(7))
	clean := image.NewYCbCr(image.Rect(0, 0, w, h), image.YCbCrSubsampleRatio444)
	for yy := 0; yy < h; yy++ {
		for xx := 0; xx < w; xx++ {
			v := 150 + 60*math.Sin(float64(xx)/37)*math.Cos(float64(yy)/53) + rng.Float64()*10
			clean.Y[clean.YOffset(xx, yy)] = clamp8(v)
			ci := clean.COffset(xx, yy)
			clean.Cb[ci], clean.Cr[ci] = 120, 135
		}
	}
	obs := image.NewYCbCr(clean.Rect, image.YCbCrSubsampleRatio444)
	copy(obs.Y, clean.Y)
	copy(obs.Cb, clean.Cb)
	copy(obs.Cr, clean.Cr)
	if stamp {
		base, err := loadBaseMask()
		if err != nil {
			t.Fatal(err)
		}
		m := base.scaled(float64(w) / refWidth * s)
		for my := 0; my < m.h; my++ {
			for mx := 0; mx < m.w; mx++ {
				k := 1 - alpha*float64(m.at(mx, my))
				i := obs.YOffset(x+mx, y+my)
				obs.Y[i] = clamp8(float64(obs.Y[i]) * k)
				ci := obs.COffset(x+mx, y+my)
				obs.Cb[ci] = clamp8(128 + (float64(obs.Cb[ci])-128)*k)
				obs.Cr[ci] = clamp8(128 + (float64(obs.Cr[ci])-128)*k)
			}
		}
	}
	return clean, obs
}

func TestDetectAndInvertAtVariousSizes(t *testing.T) {
	base, _ := loadBaseMask()
	cases := []struct {
		s    float64
		x, y int
	}{{1.0, -1, -1}, {0.6, 200, 150}, {1.5, 600, 700}, {0.45, 1100, 850}}
	for _, c := range cases {
		x, y := c.x, c.y
		if x < 0 { // canonical: centred
			m := base.scaled(c.s)
			x, y = (1500-m.w)/2, (1000-m.h)/2
		}
		clean, obs := synthPhoto(t, true, c.s, x, y, 0.235)
		dm := newDarkMap(obs.Y, obs.YStride, 1500, 1000)
		p := detect(dm, base)
		if p == nil {
			t.Fatalf("scale %.2f: watermark not detected", c.s)
		}
		if abs(p.X-x) > 2 || abs(p.Y-y) > 2 || math.Abs(p.Scale-c.s)/c.s > 0.03 {
			t.Fatalf("scale %.2f: got (%d,%d,s=%.2f) want (%d,%d)", c.s, p.X, p.Y, p.Scale, x, y)
		}
		a, _ := estimateAlpha(obs, p)
		invert(obs, p, a)
		// Mean absolute luma error over the watermark box (before cleaning
		// it is ~alpha·T·luma ≈ 10–35 on the letters).
		var sum, n float64
		for yy := p.Y; yy < p.Y+p.tpl.h; yy++ {
			for xx := p.X; xx < p.X+p.tpl.w; xx++ {
				i := obs.YOffset(xx, yy)
				sum += math.Abs(float64(obs.Y[i]) - float64(clean.Y[i]))
				n++
			}
		}
		if mae := sum / n; mae > 1.5 {
			t.Fatalf("scale %.2f: mean luma error after cleaning %.2f (alpha %.3f)", c.s, mae, a)
		} else {
			t.Logf("scale %.2f: found at (%d,%d) s=%.3f ncc=%.2f alpha=%.3f MAE=%.2f", c.s, p.X, p.Y, p.Scale, p.NCC, a, mae)
		}
	}
}

func TestNoFalsePositiveOnCleanPhoto(t *testing.T) {
	base, _ := loadBaseMask()
	_, obs := synthPhoto(t, false, 0, 0, 0, 0)
	if p := detect(newDarkMap(obs.Y, obs.YStride, 1500, 1000), base); p != nil && !p.searched {
		t.Fatalf("false positive at (%d,%d) ncc=%.2f", p.X, p.Y, p.NCC)
	} else if p != nil {
		if a, ok := estimateAlpha(obs, p); ok && a > minAlpha && a < maxAlpha {
			t.Fatalf("false positive survived alpha check: a=%.3f", a)
		}
	}
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
