// Package scraper — HTML parser.
//
// Idealista's DOM evolves frequently, so this parser is intentionally
// defensive: every field is tried against several CSS-selector candidates and
// any miss returns an empty string instead of an error. The orchestrator can
// still produce a usable YAML even if a few fields are blank, and the user
// can edit them afterwards.
//
// Image URLs are extracted with a regex against the raw HTML — they live in
// JSON blobs embedded in <script> tags and the keys vary
// ("src", "url", "imageDataService", "fullScreenImage"…), so a single regex
// is more robust than DOM walking.
package scraper

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/PuerkitoBio/goquery"

	yamlmodel "IdealistaToolkit/internal/yaml"
)

// imageDataServicePattern is the *single* source-of-truth pattern.
//
// Idealista renders the full gallery as a JavaScript object literal called
// `adMultimediasInfo.fullScreenGalleryPics`. Each entry has multiple URL
// fields (imageDataServiceWebp, imageDataService, …); only `imageDataService`
// gives us a JPG URL at the WEB_DETAIL size token (typ. 1500x1125), which is
// exactly what we want before the resize-to-1600 step. Note that the keys are
// JS-style (unquoted) so the regex does NOT require a leading double-quote.
var imageDataServicePattern = regexp.MustCompile(`imageDataService:"(https?://[^"]+?\.jpg)"`)

// multimediaIDFromPath captures the numeric multimedia id at the end of an
// idealista CDN URL. Used to dedupe the same photo across different size
// tokens (defensive — the gallery is already homogeneous in size).
var multimediaIDFromPath = regexp.MustCompile(`/(\d+)\.jpg$`)

// refPattern extracts the numeric reference from an idealista listing URL.
var refPattern = regexp.MustCompile(`/inmueble/(\d+)/?`)

// blacklistedImagePaths drops icons, logos, sprites and similar.
var blacklistedImagePaths = []string{
	"/static/", "/assets/", "/icons/", "/logos/", "/sprite",
	"placeholder", "user-photo", "avatar", "favicon",
}

// titleSelectors are tried in order until one yields a non-empty result.
var titleSelectors = []string{
	".main-info__title-main",
	"h1.main-info__title-main",
	"h1.main-info__title",
	".main-info h1",
	"h1",
}

var priceSelectors = []string{
	".info-data-price",
	".info-data-price span",
	".price-row .info-data-price",
	"[data-test-id=\"price\"]",
}

var summarySelectors = []string{
	".info-features",
	".main-info__title-info .info-features",
	".details-property-feature-one",
}

var locationSelectors = []string{
	".main-info__title-minor",
	"#headerMap .main-info__title-minor",
	".main-info__title-minor span",
}

var descriptionSelectors = []string{
	".comment .adCommentsLanguage",
	".comment",
	"div.commentsContainer .comment",
	"#description .comment",
}

// ExtractRef returns the numeric reference present in the listing URL, or ""
// if it cannot be found.
func ExtractRef(listingURL string) string {
	m := refPattern.FindStringSubmatch(listingURL)
	if len(m) < 2 {
		return ""
	}
	return m[1]
}

// ParseProperty parses an Idealista listing HTML into a PropertyData struct.
// It also returns the deduplicated image URLs (full size) found in the page.
//
// The function never panics on missing fields — callers should check the
// returned struct and decide whether to treat partial data as an error.
func ParseProperty(html, sourceURL string) (*yamlmodel.PropertyData, []string, error) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(html))
	if err != nil {
		return nil, nil, fmt.Errorf("parse html: %w", err)
	}

	p := &yamlmodel.PropertyData{
		URL: sourceURL,
		Ref: ExtractRef(sourceURL),
	}

	// --- Header block ---
	p.Cabecera.Titulo = firstSelectorText(doc, titleSelectors)
	p.Cabecera.Precio = normalisePrice(firstSelectorText(doc, priceSelectors))
	p.Cabecera.Resumen = parseSummary(doc, summarySelectors)

	// Direccion / barrio / ciudad come from the location header, which
	// renders multiple <span> children. We split conservatively.
	addr, barrio, ciudad := parseLocation(doc, locationSelectors)
	p.Cabecera.Direccion = addr
	p.Cabecera.Barrio = barrio
	p.Cabecera.Ciudad = ciudad

	// --- Characteristics ---
	caract, order := parseCaracteristicas(doc)
	if len(caract) > 0 {
		p.Caracteristicas = caract
		p.CaracteristicasOrder = order
	}

	// --- Description ---
	p.Descripcion = parseDescription(doc, descriptionSelectors)

	// --- Customisable defaults (Sprint C, owner spec 24-05-2026) ---
	// Etiqueta + titulo_notas + notas_finales se escriben siempre al YAML
	// (también vacíos) para que el usuario los vea y los pueda rellenar
	// con un editor antes de generar el PDF. titulo_descripcion y
	// titulo_galeria llevan default visible.
	p.Cabecera.Etiqueta = ""
	p.TituloDescripcion = "Descripción"
	p.TituloGaleria = "Galería de imágenes"
	p.TituloNotas = ""
	p.NotasFinales = ""

	// --- Images ---
	imgs := extractImageURLs(html)

	if p.Cabecera.Titulo == "" && len(imgs) == 0 {
		return p, nil, fmt.Errorf("page parsed but no title and no images found — DOM likely changed")
	}

	return p, imgs, nil
}

// extractImageURLs returns the gallery photo URLs in source order.
//
// Source: every `imageDataService:"URL"` occurrence inside the page. The
// fullScreenGalleryPics array uses one such field per photo and orders them
// by absolutePosition. The HTML emits them in that order so a simple regex
// pass preserves the gallery sequence.
//
// We dedupe by multimediaId (the numeric id at the end of the URL path) so
// the same photo at different sizes never produces two entries — the gallery
// in practice is homogeneous in size, so the dedupe is defensive.
//
// We do NOT rewrite the size token: the WEB_DETAIL variant (~1500px) is
// already at or below the 1600px cap we apply downstream. Earlier attempts
// to "upgrade" to BIG_LANDSCAPE produced 404s for many assets.
func extractImageURLs(html string) []string {
	seen := make(map[string]struct{})
	out := make([]string, 0, 64)

	for _, m := range imageDataServicePattern.FindAllStringSubmatch(html, -1) {
		if len(m) < 2 {
			continue
		}
		u := m[1]
		if isBlacklistedImage(u) {
			continue
		}
		key := dedupeKey(u)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, u)
	}

	return out
}

// dedupeKey returns the multimediaId from the URL when present, otherwise
// the full URL. Two URLs sharing the same multimediaId are the same photo
// regardless of the path.
func dedupeKey(u string) string {
	if m := multimediaIDFromPath.FindStringSubmatch(u); len(m) >= 2 {
		return m[1]
	}
	return u
}

func isBlacklistedImage(u string) bool {
	low := strings.ToLower(u)
	for _, p := range blacklistedImagePaths {
		if strings.Contains(low, p) {
			return true
		}
	}
	return false
}

// firstSelectorText returns the first non-empty trimmed text content from any
// of the candidate selectors.
func firstSelectorText(doc *goquery.Document, selectors []string) string {
	for _, sel := range selectors {
		s := doc.Find(sel).First()
		if s.Length() == 0 {
			continue
		}
		text := strings.TrimSpace(s.Text())
		if text != "" {
			return collapseWhitespace(text)
		}
	}
	return ""
}

// parseSummary collects the <span> chips under .info-features into a single
// summary string like "130 m² | 1 hab. | Planta 6ª".
func parseSummary(doc *goquery.Document, selectors []string) string {
	for _, sel := range selectors {
		container := doc.Find(sel).First()
		if container.Length() == 0 {
			continue
		}
		var parts []string
		container.Find("span").Each(func(_ int, s *goquery.Selection) {
			t := strings.TrimSpace(s.Text())
			if t != "" {
				parts = append(parts, collapseWhitespace(t))
			}
		})
		if len(parts) > 0 {
			return strings.Join(parts, " | ")
		}
		text := strings.TrimSpace(container.Text())
		if text != "" {
			return collapseWhitespace(text)
		}
	}
	return ""
}

// parseLocation returns (direccion, barrio, ciudad) extracted from the
// location header. Idealista renders this as a list of <li>/<span> items;
// we treat the first as direccion, the last as ciudad and any middle item
// as barrio.
func parseLocation(doc *goquery.Document, selectors []string) (string, string, string) {
	for _, sel := range selectors {
		container := doc.Find(sel).First()
		if container.Length() == 0 {
			continue
		}
		var parts []string
		container.Find("li, span").Each(func(_ int, s *goquery.Selection) {
			t := strings.TrimSpace(s.Text())
			if t != "" {
				parts = append(parts, collapseWhitespace(t))
			}
		})
		if len(parts) == 0 {
			text := strings.TrimSpace(container.Text())
			if text == "" {
				continue
			}
			// Try splitting by comma as a last resort.
			parts = splitByComma(text)
		}
		switch len(parts) {
		case 1:
			return parts[0], "", ""
		case 2:
			return parts[0], "", parts[1]
		default:
			return parts[0], parts[1], parts[len(parts)-1]
		}
	}
	return "", "", ""
}

// parseCaracteristicas walks the .details-property feature blocks and turns
// every <li> into a (key, value) pair. Returns a (map, order) pair so the
// writer can serialise the keys in source order.
func parseCaracteristicas(doc *goquery.Document) (map[string]string, []string) {
	out := make(map[string]string)
	var order []string
	add := func(key, value string) {
		if key == "" || value == "" {
			return
		}
		if _, dup := out[key]; dup {
			return
		}
		out[key] = value
		order = append(order, key)
	}

	// Each feature block on idealista is rendered as a <ul> of <li>. The <li>
	// often contains "<key>: <value>" or the value is a child <span>.
	doc.Find(".details-property-feature-one li, .details-property-feature-two li, .details-property_features li, .info-features-list li").Each(func(_ int, s *goquery.Selection) {
		text := strings.TrimSpace(s.Text())
		text = collapseWhitespace(text)
		if text == "" {
			return
		}
		k, v := splitFeatureLine(text)
		if k != "" {
			add(slugifyKey(k), v)
			return
		}
		// As a fallback, try `data-test` or fixed siblings.
		k = strings.TrimSpace(s.Find(".feature-key").Text())
		v = strings.TrimSpace(s.Find(".feature-value").Text())
		if k != "" || v != "" {
			add(slugifyKey(k), v)
			return
		}
		// Fallback: store the raw line under "_extra_N" keys so nothing is
		// lost; downstream the user can rename them.
		add(fmt.Sprintf("extra_%d", len(order)+1), text)
	})

	if len(order) == 0 {
		return nil, nil
	}
	// Stable order based on first encounter.
	sort.SliceStable(order, func(i, j int) bool { return false })
	return out, order
}

// splitFeatureLine splits a feature line like
// "Construidos: 130 m²" → ("Construidos", "130 m²").
// If no separator is present, returns ("", "").
func splitFeatureLine(line string) (string, string) {
	for _, sep := range []string{":", " - ", " — ", "·"} {
		if i := strings.Index(line, sep); i > 0 {
			k := strings.TrimSpace(line[:i])
			v := strings.TrimSpace(line[i+len(sep):])
			return k, v
		}
	}
	return "", ""
}

// slugifyKey turns "Aire acondicionado" into "aire_acondicionado".
func slugifyKey(k string) string {
	k = strings.ToLower(strings.TrimSpace(k))
	if k == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range k {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == ' ' || r == '-' || r == '_' || r == '/':
			b.WriteRune('_')
		case r == 'á':
			b.WriteRune('a')
		case r == 'é':
			b.WriteRune('e')
		case r == 'í':
			b.WriteRune('i')
		case r == 'ó':
			b.WriteRune('o')
		case r == 'ú':
			b.WriteRune('u')
		case r == 'ñ':
			b.WriteRune('n')
		}
	}
	// Collapse repeated underscores.
	out := b.String()
	for strings.Contains(out, "__") {
		out = strings.ReplaceAll(out, "__", "_")
	}
	return strings.Trim(out, "_")
}

// parseDescription returns the description text with paragraphs separated by
// a single newline, replicating the visible layout of the idealista comment
// box.
func parseDescription(doc *goquery.Document, selectors []string) string {
	for _, sel := range selectors {
		s := doc.Find(sel).First()
		if s.Length() == 0 {
			continue
		}
		// Replace <br> with newlines so SetText loses no structure.
		html, err := s.Html()
		if err != nil || html == "" {
			continue
		}
		// Normalise <br> tags to newlines.
		html = brToNewline(html)
		// Convert the resulting HTML back to text via goquery.
		clean, err := goquery.NewDocumentFromReader(strings.NewReader("<div>" + html + "</div>"))
		if err != nil {
			continue
		}
		text := clean.Find("div").First().Text()
		text = strings.ReplaceAll(text, "\r", "")
		// Trim trailing whitespace from each line.
		lines := strings.Split(text, "\n")
		for i, ln := range lines {
			lines[i] = strings.TrimRight(ln, " \t")
		}
		text = strings.TrimSpace(strings.Join(lines, "\n"))
		if text != "" {
			return text
		}
	}
	return ""
}

// brToNewline replaces <br>, <br/>, <br /> (any case, optional attrs) with \n.
var brTagPattern = regexp.MustCompile(`(?i)<br\s*/?>`)

func brToNewline(s string) string {
	return brTagPattern.ReplaceAllString(s, "\n")
}

// collapseWhitespace replaces runs of spaces/tabs/newlines with a single
// space and trims the ends.
var wsPattern = regexp.MustCompile(`[ \t\r\n]+`)

func collapseWhitespace(s string) string {
	return strings.TrimSpace(wsPattern.ReplaceAllString(s, " "))
}

// normalisePrice removes line breaks and stray spaces but keeps the format
// the page uses (e.g. "2.200€/mes").
func normalisePrice(s string) string {
	return collapseWhitespace(s)
}

func splitByComma(s string) []string {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}
