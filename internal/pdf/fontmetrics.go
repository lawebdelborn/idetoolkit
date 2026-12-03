// Package pdf — minimal TrueType metrics reader (release 2026-12).
//
// Used to wrap the description at the REAL text width so lines can be
// justified (owner spec: "justifica el texto de la descripción"). maroto
// justifies every line of a multi-line text — including the last one of a
// paragraph, which then looks stretched — so we pre-wrap by measured width
// and justify each line ourselves (all but the last of each paragraph).
//
// Only the tables needed for advance widths are parsed: head (unitsPerEm),
// hhea (numberOfHMetrics), hmtx (advance widths) and cmap (format 4 / 12,
// Unicode BMP / full). gofpdf measures strings with the same hmtx widths and
// no kerning, so our measurements match what ends up on the page.
package pdf

import (
	"encoding/binary"
	"errors"
)

type fontMetrics struct {
	unitsPerEm float64
	advances   []uint16        // by glyph index
	cmap       map[rune]uint16 // rune → glyph index
}

func be16(b []byte, off int) uint16 { return binary.BigEndian.Uint16(b[off:]) }
func be32(b []byte, off int) uint32 { return binary.BigEndian.Uint32(b[off:]) }

// parseFontMetrics reads a TrueType/OpenType (glyf or CFF) font file.
func parseFontMetrics(data []byte) (*fontMetrics, error) {
	if len(data) < 12 {
		return nil, errors.New("font too short")
	}
	numTables := int(be16(data, 4))
	tables := map[string][]byte{}
	for i := 0; i < numTables; i++ {
		rec := 12 + i*16
		if rec+16 > len(data) {
			return nil, errors.New("bad table directory")
		}
		tag := string(data[rec : rec+4])
		off, ln := int(be32(data, rec+8)), int(be32(data, rec+12))
		if off < 0 || ln < 0 || off+ln > len(data) {
			return nil, errors.New("bad table bounds: " + tag)
		}
		tables[tag] = data[off : off+ln]
	}
	head, hhea, hmtx, cmap := tables["head"], tables["hhea"], tables["hmtx"], tables["cmap"]
	if len(head) < 20 || len(hhea) < 36 || hmtx == nil || len(cmap) < 4 {
		return nil, errors.New("missing head/hhea/hmtx/cmap")
	}
	fm := &fontMetrics{unitsPerEm: float64(be16(head, 18)), cmap: map[rune]uint16{}}
	if fm.unitsPerEm == 0 {
		return nil, errors.New("unitsPerEm = 0")
	}
	nh := int(be16(hhea, 34))
	if nh == 0 || nh*4 > len(hmtx) {
		return nil, errors.New("bad hmtx")
	}
	fm.advances = make([]uint16, nh)
	for i := 0; i < nh; i++ {
		fm.advances[i] = be16(hmtx, i*4)
	}

	// Pick the best Unicode subtable: format 12 (full) > format 4 (BMP).
	n := int(be16(cmap, 2))
	var sub4, sub12 []byte
	for i := 0; i < n; i++ {
		rec := 4 + i*8
		if rec+8 > len(cmap) {
			break
		}
		pid, eid := be16(cmap, rec), be16(cmap, rec+2)
		off := int(be32(cmap, rec+4))
		if off+4 > len(cmap) {
			continue
		}
		unicode := pid == 0 || (pid == 3 && (eid == 1 || eid == 10))
		if !unicode {
			continue
		}
		switch be16(cmap, off) {
		case 4:
			sub4 = cmap[off:]
		case 12:
			sub12 = cmap[off:]
		}
	}
	switch {
	case sub12 != nil:
		if err := fm.readCmap12(sub12); err != nil {
			return nil, err
		}
	case sub4 != nil:
		if err := fm.readCmap4(sub4); err != nil {
			return nil, err
		}
	default:
		return nil, errors.New("no unicode cmap")
	}
	return fm, nil
}

func (fm *fontMetrics) readCmap4(t []byte) error {
	if len(t) < 14 {
		return errors.New("cmap4 short")
	}
	segX2 := int(be16(t, 6))
	ends := 14
	starts := ends + segX2 + 2
	deltas := starts + segX2
	ranges := deltas + segX2
	if ranges+segX2 > len(t) {
		return errors.New("cmap4 bounds")
	}
	for s := 0; s < segX2/2; s++ {
		end := int(be16(t, ends+2*s))
		start := int(be16(t, starts+2*s))
		delta := int(int16(be16(t, deltas+2*s)))
		ro := int(be16(t, ranges+2*s))
		for c := start; c <= end && c != 0xFFFF; c++ {
			var g int
			if ro == 0 {
				g = (c + delta) & 0xFFFF
			} else {
				p := ranges + 2*s + ro + 2*(c-start)
				if p+2 > len(t) {
					continue
				}
				g = int(be16(t, p))
				if g != 0 {
					g = (g + delta) & 0xFFFF
				}
			}
			if g != 0 {
				fm.cmap[rune(c)] = uint16(g)
			}
		}
	}
	return nil
}

func (fm *fontMetrics) readCmap12(t []byte) error {
	if len(t) < 16 {
		return errors.New("cmap12 short")
	}
	ng := int(be32(t, 12))
	if 16+ng*12 > len(t) {
		return errors.New("cmap12 bounds")
	}
	for i := 0; i < ng; i++ {
		p := 16 + i*12
		start, end, g := be32(t, p), be32(t, p+4), be32(t, p+8)
		if end-start > 0x10000 { // sanity
			continue
		}
		for c := start; c <= end; c++ {
			if c < 0x30000 {
				fm.cmap[rune(c)] = uint16(g + (c - start))
			}
		}
	}
	return nil
}

// advance returns the advance width of r in font units (glyph 0 if absent).
func (fm *fontMetrics) advance(r rune) float64 {
	g := int(fm.cmap[r])
	if g >= len(fm.advances) {
		g = len(fm.advances) - 1
	}
	return float64(fm.advances[g])
}

// widthMM returns the width of s set at sizePt points, in millimetres.
func (fm *fontMetrics) widthMM(s string, sizePt float64) float64 {
	var u float64
	for _, r := range s {
		u += fm.advance(r)
	}
	return u / fm.unitsPerEm * sizePt * 25.4 / 72
}

// wrapByWidth breaks text into lines no wider than maxMM at sizePt,
// breaking at spaces. A single word longer than maxMM stays on its own line.
func (fm *fontMetrics) wrapByWidth(text string, sizePt, maxMM float64) []string {
	words := splitWords(text)
	if len(words) == 0 {
		return nil
	}
	space := fm.widthMM(" ", sizePt)
	var lines []string
	cur := words[0]
	curW := fm.widthMM(cur, sizePt)
	for _, w := range words[1:] {
		ww := fm.widthMM(w, sizePt)
		if curW+space+ww > maxMM {
			lines = append(lines, cur)
			cur, curW = w, ww
			continue
		}
		cur += " " + w
		curW += space + ww
	}
	return append(lines, cur)
}

func splitWords(s string) []string {
	var out []string
	start := -1
	for i, r := range s {
		isSpace := r == ' ' || r == '\t' || r == '\n' || r == '\r'
		if isSpace {
			if start >= 0 {
				out = append(out, s[start:i])
				start = -1
			}
		} else if start < 0 {
			start = i
		}
	}
	if start >= 0 {
		out = append(out, s[start:])
	}
	return out
}
