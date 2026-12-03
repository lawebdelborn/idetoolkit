// Package pdf — "graphic" detection (release 2026-12).
//
// Floor plans and energy-certificate labels must NOT be cropped to 4:3 /
// 3:4 like photos (owner feedback: a cropped plan is useless). They are
// recognised by two properties photos don't share:
//
//  1. Few colours: the 8 most frequent colours (4 bits per channel) cover
//     ≥ 80 % of the image (plans ~94–98 %, energy labels ~83–85 %, photos
//     ≤ 79 % in the 148-image test set from 6 listings).
//  2. Hard edges instead of gradients: among pixels that are not flat, the
//     ratio sharp(>40)/smooth(3..20) of the luma gradient is ≥ 0.12 (plans
//     ~0.9, labels ~0.14–0.16, flat-looking photos ≤ 0.11).
//
// Either a very strong colour signal alone (≥ 90 %) or both signals together
// classify the image as a graphic.
package pdf

import (
	"image"
	"image/color"
	"sort"
)

const (
	graphicTop8Strong = 0.90
	graphicTop8       = 0.80
	graphicEdgeRatio  = 0.12
)

// graphicStats returns (top8 colour coverage, sharp/smooth edge ratio).
func graphicStats(img image.Image) (top8, edgeRatio float64) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 4 || h < 4 {
		return 0, 0
	}
	// Luma at full resolution (fast path for JPEG's YCbCr).
	luma := make([]uint8, w*h)
	if y, ok := img.(*image.YCbCr); ok {
		for yy := 0; yy < h; yy++ {
			copy(luma[yy*w:(yy+1)*w], y.Y[y.YOffset(b.Min.X, b.Min.Y+yy):])
		}
	} else {
		for yy := 0; yy < h; yy++ {
			for xx := 0; xx < w; xx++ {
				g := color.GrayModel.Convert(img.At(b.Min.X+xx, b.Min.Y+yy)).(color.Gray)
				luma[yy*w+xx] = g.Y
			}
		}
	}

	var smooth, sharp float64
	for yy := 0; yy < h-1; yy++ {
		row := luma[yy*w:]
		next := luma[(yy+1)*w:]
		for xx := 0; xx < w-1; xx++ {
			gx := absDiff(row[xx+1], row[xx])
			gy := absDiff(next[xx], row[xx])
			g := gx
			if gy > g {
				g = gy
			}
			switch {
			case g > 40:
				sharp++
			case g > 2 && g <= 20:
				smooth++
			}
		}
	}
	if smooth > 0 {
		edgeRatio = sharp / smooth
	}

	// Colour histogram on a 2-px grid, 4 bits per channel.
	hist := make([]int, 4096)
	n := 0
	for yy := 0; yy < h; yy += 2 {
		for xx := 0; xx < w; xx += 2 {
			r, g, bl, _ := img.At(b.Min.X+xx, b.Min.Y+yy).RGBA()
			hist[(r>>12)<<8|(g>>12)<<4|(bl>>12)]++
			n++
		}
	}
	sort.Sort(sort.Reverse(sort.IntSlice(hist)))
	var s int
	for _, c := range hist[:8] {
		s += c
	}
	top8 = float64(s) / float64(n)
	return top8, edgeRatio
}

// isGraphic reports whether img looks like a floor plan / certificate /
// other flat graphic rather than a photo.
func isGraphic(img image.Image) bool {
	top8, edge := graphicStats(img)
	return top8 >= graphicTop8Strong || (top8 >= graphicTop8 && edge >= graphicEdgeRatio)
}

func absDiff(a, b uint8) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}
