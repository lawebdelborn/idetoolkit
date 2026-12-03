// Package pdf implements the IdealistaToolkit Function 2 (PDF generator).
//
// Public API:
//
//	pdf.GeneratePDF(sourceFolder, outputPDF, opts...) (Result, error)
//	pdf.SuggestPDFOutput(sourceFolder) string
//	pdf.WithLogger(*zap.Logger) Option
//
// The generator:
//
//  1. Locates `{ref}.yaml` inside sourceFolder and parses it.
//  2. Lists JPEGs in `media/` (numeric sort).
//  3. Defensively transcodes any non-JPEG bytes to JPEG (Idealista
//     occasionally serves WebP under a `.jpg` URL — see imageprep.go).
//  4. Adds all content inline via maroto's AddRow/AddAutoRow, with hard page
//     breaks between sections implemented as `m.AddPages(page.New())`.
//
// Roboto status (Task #38, 2026-05-26):
//
//	Roboto-Regular.ttf is embedded via go:embed and registered with maroto
//	via WithCustomFonts using the in-memory Bytes field of
//	entity.CustomFont (Family, Style, Bytes — no temp file needed). This
//	closes the previous workaround documented on 2026-05-10. If loading
//	fails for any reason, the generator falls back transparently to
//	maroto's default Helvetica and logs a warning — the PDF is never
//	blocked by a font issue. Only the Regular weight is registered; the
//	Nordic design uses a single weight, so Bold/Italic substitution by
//	maroto is acceptable.
package pdf

import (
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/johnfercher/maroto/v2"
	"github.com/johnfercher/maroto/v2/pkg/config"
	"github.com/johnfercher/maroto/v2/pkg/consts/fontstyle"
	"github.com/johnfercher/maroto/v2/pkg/consts/orientation"
	"github.com/johnfercher/maroto/v2/pkg/consts/pagesize"
	"github.com/johnfercher/maroto/v2/pkg/core/entity"
	"github.com/johnfercher/maroto/v2/pkg/props"
	"go.uber.org/zap"

	yamlpkg "IdealistaToolkit/internal/yaml"
)

// embeddedFonts holds the Roboto TTF served to maroto at runtime. Embedding
// keeps the binary self-contained — no external font dependency on the host.
// See loadRobotoFont() for the read path.
//
//go:embed assets/fonts
var embeddedFonts embed.FS

// activeMetrics holds Roboto's advance widths while a PDF is being built
// (nil when falling back to Helvetica). Set by GeneratePDF.
var activeMetrics *fontMetrics

// Result is what GeneratePDF returns to the frontend.
type Result struct {
	OutputPath string `json:"outputPath"`
	Images     int    `json:"images"`
	SizeBytes  int64  `json:"sizeBytes"`
	DurationMS int64  `json:"durationMs"`
	FontUsed   string `json:"fontUsed"`
}

// Option configures GeneratePDF.
type Option func(*options)

type options struct {
	logger   *zap.Logger
	mediaDir string
}

// WithMediaDir overrides the photo folder (default: `{sourceFolder}/media`).
// Used by the "Clear watermarks" option, which feeds the generator the
// cleaned copies in `media_clean/` (release 2026-12).
func WithMediaDir(dir string) Option {
	return func(o *options) {
		if dir != "" {
			o.mediaDir = dir
		}
	}
}

// WithLogger plugs an existing zap logger into the generator.
func WithLogger(l *zap.Logger) Option {
	return func(o *options) {
		if l != nil {
			o.logger = l
		}
	}
}

// GeneratePDF runs the full pipeline. See package doc for the steps.
func GeneratePDF(sourceFolder, outputPDF string, opts ...Option) (Result, error) {
	start := time.Now()

	o := &options{logger: zap.NewNop()}
	for _, fn := range opts {
		fn(o)
	}
	log := o.logger

	if strings.TrimSpace(sourceFolder) == "" || strings.TrimSpace(outputPDF) == "" {
		return Result{}, fmt.Errorf("sourceFolder and outputPDF are both required")
	}

	// 1. Locate YAML.
	yamlPath, err := findYAMLInFolder(sourceFolder)
	if err != nil {
		return Result{}, err
	}
	log.Info("pdf: yaml located", zap.String("path", yamlPath))

	// 2. Parse YAML.
	data, err := yamlpkg.Read(yamlPath)
	if err != nil {
		return Result{}, fmt.Errorf("read yaml %s: %w", yamlPath, err)
	}

	// 3. List images. Missing media/ is non-fatal — the ficha can still
	//    render without photos.
	mediaDir := filepath.Join(sourceFolder, "media")
	if o.mediaDir != "" {
		mediaDir = o.mediaDir
	}
	rawImages, err := listImagesSorted(mediaDir)
	if err != nil {
		log.Warn("pdf: media folder unavailable, continuing with no images",
			zap.String("dir", mediaDir), zap.Error(err))
		rawImages = nil
	}

	// 4. Transcode non-JPEG bytes to JPEG (defensive).
	tmpDir, err := os.MkdirTemp("", "idtoolkit-pdf-*")
	if err != nil {
		return Result{}, fmt.Errorf("create temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	images := make([]string, 0, len(rawImages))
	transcoded := 0
	for _, src := range rawImages {
		out, err := prepareImage(src, tmpDir)
		if err != nil {
			log.Warn("pdf: skipping image (decode/encode failed)",
				zap.String("path", src), zap.Error(err))
			continue
		}
		if out != src {
			transcoded++
		}
		images = append(images, out)
	}
	log.Info("pdf: images ready",
		zap.Int("total", len(rawImages)),
		zap.Int("usable", len(images)),
		zap.Int("transcoded", transcoded),
	)

	// 5. Try to load Roboto-Regular from embedded assets. If it works we
	//    register it as the default font; otherwise we fall back to
	//    maroto's built-in Helvetica. ActiveFontFamily is read by every
	//    propsX() helper in styles.go and by the page-number config
	//    literal below, so it has to be set BEFORE the builder runs.
	robotoFont := loadRobotoFont(log)
	fontUsed := "Helvetica (default)"
	activeMetrics = nil
	if robotoFont != nil {
		ActiveFontFamily = "Roboto"
		fontUsed = "Roboto"
		// Release 2026-12: Roboto metrics for the justified description.
		if fm, err := parseFontMetrics(robotoFont.Bytes); err == nil {
			activeMetrics = fm
		} else {
			log.Warn("pdf: roboto metrics unavailable, description left-aligned", zap.Error(err))
		}
	} else {
		ActiveFontFamily = ""
	}

	builder := config.NewBuilder().
		WithPageSize(pagesize.A4).
		WithOrientation(orientation.Vertical).
		WithLeftMargin(PageMarginLeft).
		WithRightMargin(PageMarginRight).
		WithTopMargin(PageMarginTop).
		WithBottomMargin(PageMarginBottom).
		WithCompression(true).
		WithCreator("IdealistaToolkit", true).
		WithAuthor("IdealistaToolkit", true).
		// Task #30 (2026-05-26): page numbers, Nordic style.
		// Note re prior "consts/place" red herring: in maroto v2.4 the
		// Place type and its constants live in pkg/props (page.go), not in
		// a separate consts/place package. props.Bottom centers the number
		// horizontally at the bottom of every page.
		WithPageNumber(props.PageNumber{
			Pattern: "{current} / {total}",
			Place:   props.Bottom,
			Family:  ActiveFontFamily, // "" → Helvetica default; "Roboto" when registered
			Size:    SizePage,
			Color:   Muted,
		})

	// Release 2026-12 (owner spec 2.1): PDF document title (viewer tab /
	// window title, file properties) = cabecera.titulo.
	if t := coverTitle(data.Cabecera); t != "" {
		builder = builder.WithTitle(t, true)
	}

	if robotoFont != nil {
		// Task #38 (2026-05-26): register Roboto-Regular from embedded
		// bytes. entity.CustomFont.Bytes is the in-memory equivalent of
		// the (path-based) .File field, so no temp file is required and
		// the binary remains self-contained.
		builder = builder.
			WithCustomFonts([]*entity.CustomFont{robotoFont}).
			WithDefaultFont(&props.Font{
				Family: "Roboto",
				Size:   SizeBody,
				Style:  fontstyle.Normal,
				Color:  Ink,
			})
	}

	cfg := builder.Build()
	m := maroto.New(cfg)

	// 6a. Cover without letterbox bars (so a landscape cover really spans
	//     the content width).
	if len(images) > 0 {
		images[0] = trimCover(images[0], tmpDir)
	}

	// 6b. Gallery photos (all but the cover) centre-cropped to 4:3 / 3:4.
	var gallery []galleryPhoto
	if len(images) > 1 {
		for i, src := range images[1:] {
			gp, err := cropForGallery(src, tmpDir, i)
			if err != nil {
				log.Warn("pdf: gallery crop failed, using original", zap.String("path", src), zap.Error(err))
			}
			gallery = append(gallery, gp)
		}
	}

	// 7. Inline rows + forced page breaks (m.AddPages(page.New())).
	addAllContent(m, data, images, gallery)

	// 7. Generate + save.
	doc, err := m.Generate()
	if err != nil {
		return Result{}, fmt.Errorf("generate pdf: %w", err)
	}
	if err := doc.Save(outputPDF); err != nil {
		return Result{}, fmt.Errorf("save pdf %s: %w", outputPDF, err)
	}

	var size int64
	if info, err := os.Stat(outputPDF); err == nil {
		size = info.Size()
	}

	res := Result{
		OutputPath: outputPDF,
		Images:     len(images),
		SizeBytes:  size,
		DurationMS: time.Since(start).Milliseconds(),
		FontUsed:   fontUsed,
	}
	log.Info("pdf: generated",
		zap.String("output", outputPDF),
		zap.Int("images", res.Images),
		zap.Int64("size_bytes", res.SizeBytes),
		zap.Int64("duration_ms", res.DurationMS),
		zap.String("font", res.FontUsed),
	)
	return res, nil
}

// SuggestPDFOutput returns `{sourceFolder}\{ref}.pdf` as the default output.
// Returns "" if the YAML can't be located or has no `ref`.
func SuggestPDFOutput(sourceFolder string) string {
	yamlPath, err := findYAMLInFolder(sourceFolder)
	if err != nil {
		return ""
	}
	data, err := yamlpkg.Read(yamlPath)
	if err != nil || data == nil {
		return ""
	}
	ref := strings.TrimSpace(data.Ref)
	if ref == "" {
		return ""
	}
	return filepath.Join(sourceFolder, ref+".pdf")
}

// --- helpers ---------------------------------------------------------------

// findYAMLInFolder returns the first non-debug *.yaml / *.yml in dir.
func findYAMLInFolder(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", fmt.Errorf("read dir %s: %w", dir, err)
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasPrefix(strings.ToLower(name), "_debug") {
			continue
		}
		lower := strings.ToLower(name)
		if strings.HasSuffix(lower, ".yaml") || strings.HasSuffix(lower, ".yml") {
			return filepath.Join(dir, name), nil
		}
	}
	return "", fmt.Errorf("no .yaml file found in %s", dir)
}

var numericPrefix = regexp.MustCompile(`^(\d+)`)

// listImagesSorted lists *.jpg / *.jpeg files in mediaDir, sorted by numeric
// prefix so the photo sequence matches Function 1's output.
func listImagesSorted(mediaDir string) ([]string, error) {
	entries, err := os.ReadDir(mediaDir)
	if err != nil {
		return nil, fmt.Errorf("read dir %s: %w", mediaDir, err)
	}

	type item struct {
		path  string
		idx   int
		named string
	}
	var items []item
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		lower := strings.ToLower(e.Name())
		if !(strings.HasSuffix(lower, ".jpg") || strings.HasSuffix(lower, ".jpeg")) {
			continue
		}
		idx := -1
		if m := numericPrefix.FindStringSubmatch(e.Name()); len(m) >= 2 {
			if n, err := strconv.Atoi(m[1]); err == nil {
				idx = n
			}
		}
		items = append(items, item{
			path:  filepath.Join(mediaDir, e.Name()),
			idx:   idx,
			named: e.Name(),
		})
	}

	sort.Slice(items, func(i, j int) bool {
		if items[i].idx >= 0 && items[j].idx >= 0 {
			return items[i].idx < items[j].idx
		}
		if items[i].idx >= 0 {
			return true
		}
		if items[j].idx >= 0 {
			return false
		}
		return items[i].named < items[j].named
	})

	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.path)
	}
	return out, nil
}

// loadRobotoFont reads Roboto-Regular.ttf from the embedded asset bundle and
// returns an entity.CustomFont ready for maroto's WithCustomFonts. Returning
// nil signals "fall back to default Helvetica" — the caller is responsible
// for handling that path. We deliberately log a warning rather than an error
// here because a missing font should NEVER block PDF generation.
func loadRobotoFont(log *zap.Logger) *entity.CustomFont {
	const path = "assets/fonts/Roboto-Regular.ttf"
	data, err := embeddedFonts.ReadFile(path)
	if err != nil {
		log.Warn("pdf: roboto load failed, falling back to Helvetica",
			zap.String("path", path), zap.Error(err))
		return nil
	}
	if len(data) < 1024 {
		log.Warn("pdf: roboto font file looks too small, falling back to Helvetica",
			zap.String("path", path), zap.Int("bytes", len(data)))
		return nil
	}
	return &entity.CustomFont{
		Family: "Roboto",
		Style:  fontstyle.Normal,
		Bytes:  data,
	}
}
