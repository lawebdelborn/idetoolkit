// Package pdf — design tokens, Nordic minimalist style.
//
// Sprint C (24-05-2026, Salvatore): replaced the previous "editorial moderno
// adaptado" with a Nordic / Scandinavian minimalist look (Bjurfors / Stadshem
// reference). Key principles:
//
//   - Tipografía sans única, dos pesos (regular + ligeramente más grueso solo
//     vía Bold en cabeceras puntuales si hace falta — por defecto todo regular).
//   - Mucho espacio en blanco, líneas finas, sin overlays sobre imágenes.
//   - Slot de etiqueta superior consistente en todas las páginas (small caps
//     grises, letter-spacing simulado vía text-transform a mayúsculas).
//   - Imagen de portada SIN recorte, caja adaptativa según aspect ratio:
//     landscape 50% / square 58% / portrait 65% de la altura útil.
//   - Galería = 2 fotos verticales apiladas por página, paginación
//     discreta abajo centrada.
//
// Roboto sigue "en espera" (ver layouts.go header). Helvetica de maroto por
// defecto cubre bien el look Nordic — es un grotesque limpio.
package pdf

import "github.com/johnfercher/maroto/v2/pkg/props"

// --- Page geometry (mm). A4 vertical = 210 × 297 mm. -----------------------
const (
	PageMarginTop    = 18.0
	PageMarginBottom = 16.0
	PageMarginLeft   = 18.0
	PageMarginRight  = 18.0

	// ContentWidth = 210 - 18 - 18.
	ContentWidth = 174.0
	// ContentHeight = 297 - 18 - 16. Used to compute the photo-area slice.
	ContentHeight = 263.0
)

// --- Top label slot (every page) ------------------------------------------
//
// Sprint C: a fixed-height row at the top of every page that holds the small
// caps grey label ("PISO EN ALQUILER", "DESCRIPCIÓN", "GALERÍA DE IMÁGENES",
// …). On continuation gallery pages the slot is emitted but its content is
// blank — same height so the content below always starts at the same Y.
const (
	LabelSlotHeight = 8.0
	LabelGapAfter   = 4.0
)

// --- Cover image (page 1). -------------------------------------------------
//
// Sprint C: the photo area's height depends on the source aspect ratio so
// the image fits without cropping AND without leaving an awkward strip in
// the middle of the page. Photo is centered within the area (maroto's
// Rect{Center: true, Percent: 100} preserves aspect inside the cell).
const (
	CoverAreaLandscape = 0.50 // aspect >= 1.30 (wider than 4:3)
	CoverAreaSquare    = 0.58 // 0.85 <= aspect < 1.30
	CoverAreaPortrait  = 0.65 // aspect < 0.85
)

// --- Gallery (page after the description). --------------------------------
//
// Sprint C: 2 photos vertically stacked per page (previous: 2 cols × N
// rows). Hard page break after each pair. Page-number footer is registered
// at the maroto config level (see generator.go).
const (
	GalleryPhotosPerPage = 2
	GalleryRowGap        = 6.0
	// GalleryAspect fallback when image dims can't be read.
	GalleryAspect = 0.75
)

// --- Type sizes (Nordic minimalist, slightly smaller and more refined) ---
//
// SizeLabel    : top-slot small-caps label (uppercase via Go strings.ToUpper)
// SizeAddress  : main cover address (street, line below the photo)
// SizeAddressSub: barrio · ciudad subtitle on cover
// SizeCharKey  : characteristic label in the grid (small caps)
// SizeCharVal  : characteristic value
// SizeBody     : default body size for description + notes — owner spec v3
//                (25-05-2026): IDENTICAL to SizeCharVal so the description text
//                matches the characteristic values in visual weight.
// SizePage     : page-number footer
const (
	SizeLabel      = 8.0
	SizeAddress    = 16.0
	SizeAddressSub = 9.0
	SizeCharKey    = 7.0
	SizeCharVal    = 9.5
	SizeBody       = 9.5 // match SizeCharVal (owner spec v3)
	SizePage       = 8.0
)

// --- Ink colours. ----------------------------------------------------------
//
// Two greys total, plus pure-near-black ink. Nordic style is restrained.
var (
	Ink   = &props.Color{Red: 26, Green: 26, Blue: 26} // #1A1A1A — body, address, values
	Muted = &props.Color{Red: 119, Green: 119, Blue: 119} // #777777 — labels, subtitles, page numbers
	Rule  = &props.Color{Red: 26, Green: 26, Blue: 26} // #1A1A1A — thin horizontal rule
)

// --- Spacing (mm). --------------------------------------------------------
//
// Owner feedback 24-05-2026 (PDF v1 review):
//   - Más aire entre líneas de la descripción → GapDescParagraph subido.
//   - Más aire entre key y value de cada característica → nuevo GapCharKeyVal.
//   - Más separación entre rows de características → GapCharRow subido.
const (
	GapAfterCoverPhoto = 6.0  // breath between photo and address title
	GapAddressToRule   = 4.0  // address subtitle → horizontal rule
	GapRuleToGrid      = 4.0  // rule → first characteristics row
	GapCharKeyVal      = 1.5  // tiny breath between a key row and its value row
	GapCharRow         = 4.5  // between characteristics rows
	// Description spacing (owner spec v3 — 25-05-2026):
	//   - GapDescLine: spacing BETWEEN wrapped lines OF THE SAME paragraph.
	//     Maroto can't change CSS-style line-height, so the description
	//     rendering pre-wraps each paragraph into lines at word boundaries
	//     and emits one row per line; this gap goes between them, giving
	//     controllable intra-paragraph "leading".
	//   - GapDescParagraph: bigger gap BETWEEN logical paragraphs.
	GapDescLine        = 1.2
	GapDescParagraph   = 3.5
	GapGalleryRow      = 6.0
	RuleThickness      = 0.3
)

// DescriptionWrapChars is the approximate max chars per visual line at the
// current SizeBody/ContentWidth combo. Pre-wrapping the description text at
// this width lets us insert GapDescLine between lines for the line-height
// effect maroto doesn't expose natively. Slightly conservative so wider
// characters don't overshoot the content edge.
const DescriptionWrapChars = 105

// --- JPEG quality used when transcoding non-JPEG sources. ----------------
const JPEGQuality = 85

// --- Active font family. --------------------------------------------------
//
// Same convention as before: set at runtime, "" means default Helvetica.
var ActiveFontFamily = ""

// --- Reusable text props. -------------------------------------------------

// propsLabel: small-caps grey label for the top slot of every page.
func propsLabel() props.Text {
	return props.Text{
		Family: ActiveFontFamily,
		Size:   SizeLabel,
		Color:  Muted,
	}
}

// propsAddress: large address title under the cover photo.
func propsAddress() props.Text {
	return props.Text{
		Family: ActiveFontFamily,
		Size:   SizeAddress,
		Color:  Ink,
	}
}

// propsAddressSub: barrio · ciudad line under the address.
func propsAddressSub() props.Text {
	return props.Text{
		Family: ActiveFontFamily,
		Size:   SizeAddressSub,
		Color:  Muted,
	}
}

// propsCharKey: characteristic label (small caps, muted).
func propsCharKey() props.Text {
	return props.Text{
		Family: ActiveFontFamily,
		Size:   SizeCharKey,
		Color:  Muted,
	}
}

// propsCharVal: characteristic value (regular body size, ink).
func propsCharVal() props.Text {
	return props.Text{
		Family: ActiveFontFamily,
		Size:   SizeCharVal,
		Color:  Ink,
	}
}

// propsBody: default body text.
func propsBody() props.Text {
	return props.Text{
		Family: ActiveFontFamily,
		Size:   SizeBody,
		Color:  Ink,
	}
}

// Note (2026-05-26, Task #30): the page-number footer is configured directly
// on the maroto builder via `WithPageNumber(props.PageNumber{...})` in
// generator.go — it's not a regular props.Text component, so there is no
// reusable helper here. SizePage / Muted / ActiveFontFamily above are the
// design tokens that struct consumes.
