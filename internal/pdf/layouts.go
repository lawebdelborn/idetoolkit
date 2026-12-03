// Package pdf — page layouts, Nordic minimalist (Sprint C, 24-05-2026).
//
// Each page starts with a fixed-height "top label slot" row (LabelSlotHeight
// mm) — even on continuation gallery pages where it is rendered empty so the
// content below always aligns to the same baseline across the whole PDF.
//
// Hard page breaks between sections are still implemented as
// `m.AddPages(page.New())` per the post-mortem from 2026-05-10 — that
// approach was proven stable in the previous editorial design and remains
// the safest way to force a break with maroto v2.
package pdf

import (
	"regexp"
	"strings"
	"unicode"

	"github.com/johnfercher/maroto/v2/pkg/components/col"
	mimage "github.com/johnfercher/maroto/v2/pkg/components/image"
	"github.com/johnfercher/maroto/v2/pkg/components/line"
	"github.com/johnfercher/maroto/v2/pkg/components/page"
	"github.com/johnfercher/maroto/v2/pkg/components/text"
	"github.com/johnfercher/maroto/v2/pkg/consts/align"
	"github.com/johnfercher/maroto/v2/pkg/consts/linestyle"
	"github.com/johnfercher/maroto/v2/pkg/consts/orientation"
	"github.com/johnfercher/maroto/v2/pkg/core"
	"github.com/johnfercher/maroto/v2/pkg/props"

	yamlpkg "IdealistaToolkit/internal/yaml"
)

// addAllContent is the entry point used by GeneratePDF. It dispatches to the
// page-specific helpers below in the canonical order.
func addAllContent(m core.Maroto, p *yamlpkg.PropertyData, images []string, gallery []galleryPhoto) {
	// ---- PAGE 1: cover ----
	addCoverPage(m, p, images)

	// ---- PAGE 2: description (only if present) ----
	if d := strings.TrimSpace(p.Descripcion); d != "" {
		m.AddPages(page.New())
		addDescriptionPage(m, p, d)
	}

	// ---- PAGES 3+: gallery (images[1:] pre-cropped, cover excluded) ----
	if len(gallery) > 0 {
		addGalleryPages(m, p, gallery)
	}

	// ---- Notes (optional, always its own page) ----
	if notas := strings.TrimSpace(p.NotasFinales); notas != "" {
		m.AddPages(page.New())
		addNotesPage(m, p, notas)
	}
}

// =====================================================================
// Cover page (page 1)
// =====================================================================
//
// Layout (top → bottom):
//   1. Top label slot       — small caps "PISO EN ALQUILER" (cabecera.etiqueta)
//   2. Photo area           — adaptive height per aspect ratio, no crop
//   3. Address title        — cabecera.direccion (large)
//   4. Address subtitle     — barrio · ciudad (muted)
//   5. Horizontal rule      — thin
//   6. Characteristics grid — auto 2 cols (≤6) / 3 cols (7+)

func addCoverPage(m core.Maroto, p *yamlpkg.PropertyData, images []string) {
	addLabelSlot(m, p.Cabecera.Etiqueta)

	if len(images) > 0 {
		areaH := coverPhotoArea(images[0])
		m.AddRow(areaH, mimage.NewFromFileCol(12, images[0], props.Rect{
			Center:  true,
			Percent: 100,
		}))
		m.AddRow(GapAfterCoverPhoto, col.New(12))
	}

	// Release 2026-12 (owner spec 2.1): the big title is cabecera.titulo.
	// Fallback to direccion for old YAMLs without titulo.
	title := coverTitle(p.Cabecera)
	if title != "" {
		m.AddAutoRow(text.NewCol(12, title, propsAddress()))
	}

	sub := joinLocationParts(p.Cabecera)
	if title != "" && sub != "" {
		m.AddRow(GapTitleToSub, col.New(12))
	}
	if sub != "" {
		m.AddAutoRow(text.NewCol(12, sub, propsAddressSub()))
	}

	if title != "" || sub != "" {
		m.AddRow(GapAddressToRule, col.New(12))
		addRule(m)
		m.AddRow(GapRuleToGrid, col.New(12))
	}

	addCharacteristicsGrid(m, p)
}

// coverTitle returns the cover's main title: cabecera.titulo, or
// cabecera.direccion when titulo is empty (owner spec 2.1, release 2026-12).
func coverTitle(c yamlpkg.Cabecera) string {
	return defaultIfEmpty(c.Titulo, strings.TrimSpace(c.Direccion))
}

// joinLocationParts builds "Dirección · Barrio · Ciudad", skipping empties.
// Dirección is included since release 2026-12 (it is no longer the big
// title) unless it is already being used as the title (fallback case).
func joinLocationParts(c yamlpkg.Cabecera) string {
	parts := make([]string, 0, 3)
	title := coverTitle(c)
	if d := strings.TrimSpace(c.Direccion); d != "" && !strings.EqualFold(d, title) {
		parts = append(parts, d)
	}
	if b := strings.TrimSpace(c.Barrio); b != "" {
		parts = append(parts, b)
	}
	if ci := strings.TrimSpace(c.Ciudad); ci != "" {
		parts = append(parts, ci)
	}
	return strings.Join(parts, " · ")
}

// addCharacteristicsGrid renders the cover's characteristics block. Auto
// column count by item count: 1-6 → 2 cols, 7+ → 3 cols. Price is always
// first cell (same size as the others, per owner spec).
func addCharacteristicsGrid(m core.Maroto, p *yamlpkg.PropertyData) {
	type kv struct{ k, v string }
	items := make([]kv, 0, 1+len(p.Caracteristicas))

	// Price first (if set).
	if pr := strings.TrimSpace(p.Cabecera.Precio); pr != "" {
		items = append(items, kv{k: "Precio", v: pr})
	}

	// Then characteristics in CaracteristicasOrder.
	seen := make(map[string]bool, len(p.Caracteristicas))
	for _, k := range p.CaracteristicasOrder {
		if seen[k] {
			continue
		}
		seen[k] = true
		v := strings.TrimSpace(p.Caracteristicas[k])
		if v == "" {
			continue
		}
		items = append(items, kv{k: charLabel(k), v: v})
	}
	for k, v := range p.Caracteristicas {
		if seen[k] {
			continue
		}
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		items = append(items, kv{k: charLabel(k), v: v})
	}

	if len(items) == 0 {
		return
	}

	// Auto column count.
	cols := 2
	if len(items) > 6 {
		cols = 3
	}
	colSpan := 12 / cols // 6 (for 2 cols) or 4 (for 3 cols)

	// Emit rows of `cols` items each.
	for i := 0; i < len(items); i += cols {
		// Each cell is a vertical stack of key (small caps muted) + value.
		// maroto's row API takes columns, so we build colSpan-wide columns
		// and stack key/value inside each via two consecutive AddAutoRow
		// calls — but only ONE outer row per visual row. So we render two
		// passes: first the keys row, then the values row, both at colSpan.
		keys := make([]core.Col, 0, cols)
		vals := make([]core.Col, 0, cols)
		for c := 0; c < cols; c++ {
			idx := i + c
			if idx >= len(items) {
				keys = append(keys, col.New(colSpan))
				vals = append(vals, col.New(colSpan))
				continue
			}
			keys = append(keys, text.NewCol(colSpan, strings.ToUpper(items[idx].k), propsCharKey()))
			vals = append(vals, text.NewCol(colSpan, items[idx].v, propsCharVal()))
		}
		m.AddAutoRow(keys...)
		// Small breath between the small-caps key row and its value row
		// (owner feedback 24-05-2026 — antes salían pegados).
		m.AddRow(GapCharKeyVal, col.New(12))
		m.AddAutoRow(vals...)
		if i+cols < len(items) {
			m.AddRow(GapCharRow, col.New(12))
		}
	}
}

// =====================================================================
// Description page (page 2)
// =====================================================================
//
// Layout:
//   1. Top label slot      — "DESCRIPCIÓN" (titulo_descripcion)
//   2. (rule under label — kept thin and subtle)
//   3. Lead paragraph      — first sentence, slightly larger
//   4. Body paragraphs     — rest of the description

func addDescriptionPage(m core.Maroto, p *yamlpkg.PropertyData, desc string) {
	label := defaultIfEmpty(p.TituloDescripcion, "Descripción")
	addSectionHeader(m, label, true)

	// Owner spec v3 (25-05-2026):
	// 1. Estilo del texto idéntico a los valores de características (mismo
	//    tamaño 9.5pt y mismo color Ink).
	// 2. Más espacio entre líneas WRAP DENTRO de un mismo párrafo (no más
	//    espacio entre párrafos).
	// Solución: maroto no expone control de line-height. Por eso aquí
	// pre-partimos cada párrafo en líneas a ~DescriptionWrapChars en
	// frontera de palabra, y emitimos cada línea como su propia auto-row
	// con GapDescLine entre ellas. Eso da control total del interlineado.
	//
	// Release 2026-12: justified. With Roboto metrics we wrap at the real
	// measured width and justify every line except the last of each
	// paragraph (which stays left-aligned, like any book). Without metrics
	// (Helvetica fallback) we keep the old char-count wrap, left-aligned.
	paragraphs := smartParagraphs(desc)
	for i, par := range paragraphs {
		var lines []string
		if activeMetrics != nil {
			lines = activeMetrics.wrapByWidth(par, SizeBody, DescriptionWrapMM)
		} else {
			lines = wrapAtWordBoundary(par, DescriptionWrapChars)
		}
		for j, ln := range lines {
			pr := propsBody()
			if activeMetrics != nil && j < len(lines)-1 {
				pr.Align = align.Justify
			}
			m.AddAutoRow(text.NewCol(12, ln, pr))
			if j < len(lines)-1 {
				m.AddRow(GapDescLine, col.New(12))
			}
		}
		if i < len(paragraphs)-1 {
			m.AddRow(GapDescParagraph, col.New(12))
		}
	}
}

// wrapAtWordBoundary returns s broken into lines that never exceed maxChars,
// preferring to break at spaces. Words longer than maxChars stay intact on
// their own line. Used by the description renderer to gain control of
// inter-line spacing that maroto's auto-wrap doesn't expose.
func wrapAtWordBoundary(s string, maxChars int) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	if maxChars <= 0 {
		return []string{s}
	}
	words := strings.Fields(s)
	if len(words) == 0 {
		return []string{s}
	}
	var lines []string
	var cur strings.Builder
	for _, w := range words {
		if cur.Len() == 0 {
			cur.WriteString(w)
			continue
		}
		// +1 for the separating space.
		if cur.Len()+1+len(w) > maxChars {
			lines = append(lines, cur.String())
			cur.Reset()
			cur.WriteString(w)
		} else {
			cur.WriteString(" ")
			cur.WriteString(w)
		}
	}
	if cur.Len() > 0 {
		lines = append(lines, cur.String())
	}
	return lines
}

// smartParagraphs splits the body into "logical paragraphs" so the
// description renders with comfortable breathing room (owner feedback
// 24-05-2026 — antes salía como un bloque denso de una sola tirada).
//
// Strategy:
//  1. If the source has explicit blank-line breaks, honour them.
//  2. Otherwise, split on sentence boundaries (". ", "! ", "? " followed
//     by an uppercase letter) and group every ~2 sentences into one
//     visual paragraph. The result is a few short paragraphs instead of
//     one wall of text — same content, much better rhythm in Nordic
//     minimalist style.
func smartParagraphs(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	// Normalise single newlines (YAML wrapping artifact from |) to spaces —
	// we only honour blank-line paragraph breaks.
	s = strings.ReplaceAll(s, "\r\n", "\n")
	if strings.Contains(s, "\n\n") {
		return splitParagraphs(s)
	}
	flat := strings.ReplaceAll(s, "\n", " ")
	// Collapse runs of whitespace.
	for strings.Contains(flat, "  ") {
		flat = strings.ReplaceAll(flat, "  ", " ")
	}

	sentences := splitSentences(flat)
	if len(sentences) <= 1 {
		return []string{flat}
	}

	const group = 2
	out := make([]string, 0, (len(sentences)+group-1)/group)
	for i := 0; i < len(sentences); i += group {
		end := i + group
		if end > len(sentences) {
			end = len(sentences)
		}
		out = append(out, strings.TrimSpace(strings.Join(sentences[i:end], " ")))
	}
	return out
}

// splitSentences splits flat text on sentence-terminator + space + uppercase.
// Returns slices that INCLUDE the terminator (so "Hello world. Foo." →
// ["Hello world.", "Foo."]).
func splitSentences(s string) []string {
	var out []string
	runes := []rune(s)
	start := 0
	for i := 0; i < len(runes)-2; i++ {
		c := runes[i]
		if c != '.' && c != '!' && c != '?' {
			continue
		}
		// Need: terminator + space + uppercase letter (start of next sentence).
		if runes[i+1] != ' ' {
			continue
		}
		next := runes[i+2]
		if !unicode.IsUpper(next) {
			continue
		}
		out = append(out, strings.TrimSpace(string(runes[start:i+1])))
		start = i + 2
	}
	if start < len(runes) {
		tail := strings.TrimSpace(string(runes[start:]))
		if tail != "" {
			out = append(out, tail)
		}
	}
	return out
}

// =====================================================================
// Gallery pages (page 3+)
// =====================================================================
//
// Release 2026-12 (owner feedback v3): landscapes first, 6 per page
// (3 rows × 2), then all portraits at the end, 4 per page (2 × 2); the two
// orientations never share a page and keep their original order. Photos
// were centre-cropped to 4:3 / 3:4 (cropForGallery) and are centred in
// equal cells. The section header shows on the first gallery page only and
// is repeated INVISIBLY on the others so the grid always starts at the
// same Y.

func addGalleryPages(m core.Maroto, p *yamlpkg.PropertyData, gallery []galleryPhoto) {
	if len(gallery) == 0 {
		return
	}
	var landscapes, portraits []galleryPhoto
	for _, gp := range gallery {
		if gp.portrait {
			portraits = append(portraits, gp)
		} else {
			landscapes = append(landscapes, gp)
		}
	}
	label := defaultIfEmpty(p.TituloGaleria, "Galería de imágenes")
	first := true
	emit := func(photos []galleryPhoto, rows int, portrait bool) {
		perPage := GalleryCols * rows
		for i := 0; i < len(photos); i += perPage {
			end := i + perPage
			if end > len(photos) {
				end = len(photos)
			}
			m.AddPages(page.New()) // hard page break before each gallery page
			addSectionHeader(m, label, first)
			first = false
			addGalleryGrid(m, photos[i:end], rows, portrait)
		}
	}
	emit(landscapes, GalleryLandscapeRows, false)
	emit(portraits, GalleryPortraitRows, true)
}

// addGalleryGrid lays out up to GalleryCols×rows photos of ONE orientation
// as a compact block (release 2026-12, owner feedback v4): the gap between
// rows equals the gap between columns (GalleryGutter) and the block is
// centred vertically in the gallery area. The offset is computed for a FULL
// page, so a half-filled last page starts at the same Y as the others.
func addGalleryGrid(m core.Maroto, photos []galleryPhoto, rows int, portrait bool) {
	colSpan := 12 / GalleryCols
	cellW := ContentWidth / GalleryCols
	frameW := cellW - GalleryGutter
	frameH := frameW * 3 / 4
	if portrait {
		frameH = frameW * 4 / 3
	}
	avail := ContentHeight - SectionHeaderHeight - GalleryFooterSpace
	if maxH := (avail - float64(rows-1)*GalleryGutter) / float64(rows); frameH > maxH {
		frameH = maxH // safety: never overflow the page
	}
	block := float64(rows)*frameH + float64(rows-1)*GalleryGutter
	if top := (avail - block) / 2; top > 0 {
		m.AddRow(top, col.New(12))
	}
	for r := 0; r < len(photos); r += GalleryCols {
		rowEnd := r + GalleryCols
		if rowEnd > len(photos) {
			rowEnd = len(photos)
		}
		cols := make([]core.Col, 0, GalleryCols)
		for _, gp := range photos[r:rowEnd] {
			// Row height = frame height, so the 4:3 / 3:4 photo fits by
			// height at exactly frameW wide, centred in its cellW column
			// (half a gutter each side → one gutter between columns).
			pct := 100.0
			if gp.graphic {
				pct = graphicFitPercent(gp, cellW, frameW, frameH)
			}
			cols = append(cols, mimage.NewFromFileCol(colSpan, gp.path, props.Rect{
				Center:  true,
				Percent: pct,
			}))
		}
		for len(cols) < GalleryCols { // odd photo out → empty right cell
			cols = append(cols, col.New(colSpan))
		}
		if r > 0 {
			m.AddRow(GalleryGutter, col.New(12))
		}
		m.AddRow(frameH, cols...)
	}
}

// graphicFitPercent returns the props.Rect Percent that fits a graphic
// (plan, certificate) WHOLE inside the frameW×frameH frame. maroto first
// fits the image into the cell (cellW wide × frameH tall), then scales it by
// Percent — so the ratio between the two fits is what we need.
func graphicFitPercent(gp galleryPhoto, cellW, frameW, frameH float64) float64 {
	if gp.w <= 0 || gp.h <= 0 {
		return 100
	}
	w, h := float64(gp.w), float64(gp.h)
	fitted := minF(cellW/w, frameH/h)
	desired := minF(frameW/w, frameH/h)
	if fitted <= 0 {
		return 100
	}
	p := desired / fitted * 100
	if p > 100 {
		p = 100
	}
	return p
}

func minF(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

// =====================================================================
// Notes page (optional)
// =====================================================================

func addNotesPage(m core.Maroto, p *yamlpkg.PropertyData, notas string) {
	label := defaultIfEmpty(p.TituloNotas, "Notas")
	addSectionHeader(m, label, true)

	for i, par := range splitParagraphs(notas) {
		m.AddAutoRow(text.NewCol(12, par, propsBody()))
		if i < len(splitParagraphs(notas))-1 {
			m.AddRow(GapDescParagraph, col.New(12))
		}
	}
}

// =====================================================================
// Reusable primitives
// =====================================================================

// addLabelSlot emits the fixed-height top label row used on every page.
// label = "" → row is rendered but blank (continuation gallery pages).
func addLabelSlot(m core.Maroto, label string) {
	label = strings.TrimSpace(label)
	if label == "" {
		m.AddRow(LabelSlotHeight, col.New(12))
	} else {
		m.AddRow(LabelSlotHeight, text.NewCol(12, strings.ToUpper(label), propsLabel()))
	}
	m.AddRow(LabelGapAfter, col.New(12))
}

// addSectionHeader renders a section title (Descripción / Galería /
// Notas): 12 pt muted uppercase title, then a rule at the same distance as
// cover address → rule, then the same gap as rule → characteristics grid
// (release 2026-12). visible=false draws the identical block in white so
// continuation pages keep the content starting at the same Y.
func addSectionHeader(m core.Maroto, label string, visible bool) {
	tp := propsSectionLabel()
	ruleColor := Rule
	if !visible {
		white := &props.Color{Red: 255, Green: 255, Blue: 255}
		tp.Color = white
		ruleColor = white
	}
	m.AddAutoRow(text.NewCol(12, strings.ToUpper(strings.TrimSpace(label)), tp))
	m.AddRow(GapAddressToRule, col.New(12))
	addRuleColor(m, ruleColor) // full width (half-width tried and rejected by owner)
	m.AddRow(GapRuleToGrid, col.New(12))
}

// addRule emits a thin horizontal line spanning the content width.
func addRule(m core.Maroto) { addRuleColor(m, Rule) }

func addRuleColor(m core.Maroto, c *props.Color) {
	m.AddRow(RuleThickness+0.5, line.NewCol(12, props.Line{
		Color:         c,
		Thickness:     RuleThickness,
		Orientation:   orientation.Horizontal,
		Style:         linestyle.Solid,
		OffsetPercent: 50,
		SizePercent:   100,
	}))
}

// defaultIfEmpty returns s if non-empty (after trim), else fallback.
func defaultIfEmpty(s, fallback string) string {
	if t := strings.TrimSpace(s); t != "" {
		return t
	}
	return fallback
}

// placeholderKey matches the generic keys Function 1 writes when it can't
// name a characteristic: extra_1, extra_2, … (also "extra 3", "Extra-4").
var placeholderKey = regexp.MustCompile(`(?i)^\s*extra[\s_-]*\d+\s*$`)

// charLabel returns the label shown above a characteristic value. Keys the
// user did not customise (extra_N) render as a plain "-" (owner spec 2.2,
// release 2026-12); anything else is prettified as before.
func charLabel(k string) string {
	if placeholderKey.MatchString(k) {
		return "-"
	}
	return prettifyKey(k)
}

// prettifyKey turns "calefaccion_central" into "Calefaccion central".
func prettifyKey(k string) string {
	s := strings.ReplaceAll(k, "_", " ")
	if s == "" {
		return ""
	}
	runes := []rune(s)
	runes[0] = unicode.ToUpper(runes[0])
	return string(runes)
}

// splitParagraphs normalises CRLF and splits on blank lines, dropping
// pure-whitespace paragraphs.
func splitParagraphs(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	parts := strings.Split(s, "\n\n")
	out := make([]string, 0, len(parts))
	for _, par := range parts {
		par = strings.TrimSpace(par)
		if par == "" {
			continue
		}
		out = append(out, par)
	}
	return out
}
