package photoclean

import (
	"math"
	"sort"
)

// Detection thresholds, calibrated on 54 real photos from two listings
// (Barcelona, 2026-12): true placements score NCC ≥ 0.30 with amplitude
// 0.20–0.28; photos without the mark score NCC ≤ 0.25 with amplitude ≤ 0.06.
const (
	ampLo = 0.13 // ≈ α 0.12
	ampHi = 0.40 // ≈ α 0.33

	// canonicalMinNCC applies to the canonical (centred, width-proportional)
	// placement, where the strong prior lets us accept a lower correlation.
	canonicalMinNCC = 0.22
	// searchMinNCC applies to the free multi-scale search fallback.
	searchMinNCC = 0.45

	// Free search range relative to the canonical size.
	searchMinScale = 0.4
	searchMaxScale = 2.0
	searchSteps    = 18
	searchDown     = 6 // coarse search runs on a 1/6-resolution map
	// searchRefineTop coarse candidates are refined at full resolution.
	searchRefineTop = 5
)

// darkMap holds D = boxmean(L) − L with L = ln(luma + 8). A black overlay of
// opacity α·T lowers L by −ln(1−α·T) whatever the brightness underneath, so D
// carries the watermark shape at a near-constant amplitude on any background.
type darkMap struct {
	w, h int
	d    []float64
	// luma source, kept so the search can build a second map with a
	// larger box radius on demand.
	luma   []uint8
	stride int
	// integral images of D and D² (size (w+1)×(h+1)) for O(1) window sums.
	s1, s2 []float64
}

// darkBoxRadius suits the canonical size (letters ~65 px tall at 1500 px).
// Bigger watermarks have thicker strokes, so the free search also builds a
// map with twice the radius for scales above largeScale.
const (
	darkBoxRadius      = 12
	darkBoxRadiusLarge = 24
	largeScale         = 1.3
)

func newDarkMap(luma []uint8, stride, w, h int) *darkMap {
	return newDarkMapR(luma, stride, w, h, darkBoxRadius)
}

func newDarkMapR(luma []uint8, stride, w, h, radius int) *darkMap {
	L := make([]float64, w*h)
	for y := 0; y < h; y++ {
		row := luma[y*stride:]
		for x := 0; x < w; x++ {
			L[y*w+x] = math.Log(float64(row[x]) + 8)
		}
	}
	mean := boxMean(L, w, h, radius)
	d := make([]float64, w*h)
	for i := range d {
		d[i] = mean[i] - L[i]
	}
	dm := finishDarkMap(d, w, h)
	dm.luma, dm.stride = luma, stride
	return dm
}

func finishDarkMap(d []float64, w, h int) *darkMap {
	dm := &darkMap{w: w, h: h, d: d}
	dm.s1, dm.s2 = integral2(d, w, h)
	return dm
}

// downsample returns the map box-averaged by an integer factor f.
func (dm *darkMap) downsample(f int) *darkMap {
	w, h := dm.w/f, dm.h/f
	out := make([]float64, w*h)
	inv := 1 / float64(f*f)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var acc float64
			for j := 0; j < f; j++ {
				row := (y*f + j) * dm.w
				for i := 0; i < f; i++ {
					acc += dm.d[row+x*f+i]
				}
			}
			out[y*w+x] = acc * inv
		}
	}
	return finishDarkMap(out, w, h)
}

// windowSums returns Σd and Σd² over the w×h window at (x,y).
func (dm *darkMap) windowSums(x, y, w, h int) (float64, float64) {
	W := dm.w + 1
	a := y*W + x
	b := y*W + x + w
	c := (y+h)*W + x
	d := (y+h)*W + x + w
	return dm.s1[d] - dm.s1[b] - dm.s1[c] + dm.s1[a],
		dm.s2[d] - dm.s2[b] - dm.s2[c] + dm.s2[a]
}

// score computes NCC and amplitude of template ts at (x,y). Returns ok=false
// if the window is out of bounds or flat (no texture to correlate).
func (dm *darkMap) score(ts *tplStats, x, y int) (ncc, amp float64, ok bool) {
	tw, th := ts.m.w, ts.m.h
	if x < 0 || y < 0 || x+tw > dm.w || y+th > dm.h {
		return 0, 0, false
	}
	s1, s2 := dm.windowSums(x, y, tw, th)
	varW := s2 - s1*s1/ts.n
	if varW <= 1e-9 || ts.ssTz <= 1e-12 {
		return 0, 0, false
	}
	var sTD float64
	base := y*dm.w + x
	for _, p := range ts.sparse {
		sTD += p.t * dm.d[base+p.y*dm.w+p.x]
	}
	cov := sTD - ts.mean*s1 // Σ (T−mean)·D
	ncc = cov / math.Sqrt(ts.ssTz*varW)
	amp = cov / ts.ssTz
	return ncc, amp, true
}

func ampOK(a float64) bool { return a >= ampLo && a <= ampHi }

// detect finds the watermark in the dark map of a w×h photo. Returns nil
// when no confident placement is found.
func detect(dm *darkMap, base *mask) *placement {
	if p := detectCanonical(dm, base); p != nil {
		return p
	}
	return detectSearch(dm, base)
}

// detectCanonical tries the centred, width-proportional placement with a
// small local refinement (±3 % size, ±8 px).
func detectCanonical(dm *darkMap, base *mask) *placement {
	var best *placement
	baseScale := float64(dm.w) / refWidth
	for k := -3; k <= 3; k++ {
		s := 1 + float64(k)*0.01
		m := base.scaled(baseScale * s)
		ts := newTplStats(m)
		x0 := (dm.w - m.w) / 2
		y0 := (dm.h - m.h) / 2
		for dy := -8; dy <= 8; dy++ {
			for dx := -8; dx <= 8; dx++ {
				ncc, amp, ok := dm.score(ts, x0+dx, y0+dy)
				if !ok || !ampOK(amp) {
					continue
				}
				if best == nil || ncc > best.NCC {
					best = &placement{X: x0 + dx, Y: y0 + dy, Scale: s, NCC: ncc, Amp: amp, tpl: m}
				}
			}
		}
	}
	if best == nil || best.NCC < canonicalMinNCC {
		return nil
	}
	return best
}

// searchAmpMin is the (relaxed) darkening floor used during the free search.
// The amplitude is attenuated on the coarse map and for big watermarks, so
// the strict ampLo..ampHi gate would reject true hits; final acceptance is
// done on full-resolution NCC plus the measured opacity (see CleanImage).
const searchAmpMin = 0.05

// detectSearch is the fallback: coarse multi-scale search over the whole
// image on a downsampled map, then refinement at full resolution.
func detectSearch(dm *darkMap, base *mask) *placement {
	dmLarge := newDarkMapR(dm.luma, dm.stride, dm.w, dm.h, darkBoxRadiusLarge)
	small := dm.downsample(searchDown)
	smallLarge := dmLarge.downsample(searchDown)
	baseScale := float64(dm.w) / refWidth

	type cand struct {
		ncc  float64
		s    float64
		x, y int
	}
	// Best coarse hit per scale; the top few are refined at full res (a
	// tiny template can win on the coarse map by matching noise, so taking
	// only the single best would be fragile).
	var cands []cand
	ratio := math.Pow(searchMaxScale/searchMinScale, 1/float64(searchSteps-1))
	for i := 0; i < searchSteps; i++ {
		s := searchMinScale * math.Pow(ratio, float64(i))
		sm := small
		if s > largeScale {
			sm = smallLarge
		}
		m := base.scaled(baseScale * s / searchDown)
		if m.h < 4 || m.w >= sm.w || m.h >= sm.h {
			continue
		}
		ts := newTplStats(m)
		var best *cand
		for y := 0; y+m.h <= sm.h; y++ {
			for x := 0; x+m.w <= sm.w; x++ {
				ncc, amp, ok := sm.score(ts, x, y)
				if !ok || amp < searchAmpMin {
					continue
				}
				if best == nil || ncc > best.ncc {
					best = &cand{ncc: ncc, s: s, x: x, y: y}
				}
			}
		}
		if best != nil && best.ncc >= searchMinNCC*0.6 {
			cands = append(cands, *best)
		}
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].ncc > cands[j].ncc })
	if len(cands) > searchRefineTop {
		cands = cands[:searchRefineTop]
	}

	// Full-resolution refinement around each coarse hit.
	var out *placement
	for _, c := range cands {
		for k := -6; k <= 6; k++ {
			s := c.s * (1 + float64(k)*0.01)
			fm := dm
			if s > largeScale {
				fm = dmLarge
			}
			m := base.scaled(baseScale * s)
			ts := newTplStats(m)
			cx, cy := c.x*searchDown, c.y*searchDown
			for dy := -searchDown; dy <= searchDown; dy++ {
				for dx := -searchDown; dx <= searchDown; dx++ {
					ncc, amp, ok := fm.score(ts, cx+dx, cy+dy)
					if !ok || amp < searchAmpMin {
						continue
					}
					if out == nil || ncc > out.NCC {
						out = &placement{X: cx + dx, Y: cy + dy, Scale: s, NCC: ncc, Amp: amp, tpl: m, searched: true}
					}
				}
			}
		}
	}
	if out == nil || out.NCC < searchMinNCC {
		return nil
	}
	return refineFine(dm, dmLarge, base, out)
}

// refineFine polishes a search hit with 0.2 % size steps and ±2 px, so the
// mask edges line up with the real overlay (misaligned edges leave halos).
func refineFine(dm, dmLarge *darkMap, base *mask, p *placement) *placement {
	baseScale := float64(dm.w) / refWidth
	best := p
	for k := -6; k <= 6; k++ {
		s := p.Scale * (1 + float64(k)*0.002)
		fm := dm
		if s > largeScale {
			fm = dmLarge
		}
		m := base.scaled(baseScale * s)
		ts := newTplStats(m)
		for dy := -2; dy <= 2; dy++ {
			for dx := -2; dx <= 2; dx++ {
				ncc, amp, ok := fm.score(ts, p.X+dx, p.Y+dy)
				if ok && amp >= searchAmpMin && ncc > best.NCC {
					best = &placement{X: p.X + dx, Y: p.Y + dy, Scale: s, NCC: ncc, Amp: amp, tpl: m, searched: true}
				}
			}
		}
	}
	return best
}

// --- small numeric helpers --------------------------------------------------

// integral2 returns (w+1)×(h+1) integral images of v and v².
func integral2(v []float64, w, h int) ([]float64, []float64) {
	W := w + 1
	s1 := make([]float64, W*(h+1))
	s2 := make([]float64, W*(h+1))
	for y := 0; y < h; y++ {
		var r1, r2 float64
		for x := 0; x < w; x++ {
			a := v[y*w+x]
			r1 += a
			r2 += a * a
			s1[(y+1)*W+x+1] = s1[y*W+x+1] + r1
			s2[(y+1)*W+x+1] = s2[y*W+x+1] + r2
		}
	}
	return s1, s2
}

// boxMean returns the mean of v over a (2r+1)² box (clamped at borders).
func boxMean(v []float64, w, h, r int) []float64 {
	s1, _ := integral2(v, w, h)
	W := w + 1
	out := make([]float64, w*h)
	for y := 0; y < h; y++ {
		y0, y1 := maxInt(0, y-r), minInt(h, y+r+1)
		for x := 0; x < w; x++ {
			x0, x1 := maxInt(0, x-r), minInt(w, x+r+1)
			sum := s1[y1*W+x1] - s1[y0*W+x1] - s1[y1*W+x0] + s1[y0*W+x0]
			out[y*w+x] = sum / float64((y1-y0)*(x1-x0))
		}
	}
	return out
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
