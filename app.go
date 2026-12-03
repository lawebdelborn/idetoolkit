// IdealistaToolkit — App struct and methods exposed to the Wails frontend.
//
// All methods declared on (a *App) with capitalised names are auto-bound to
// `window.go.main.App.*` in the JS layer. Keep return types JSON-friendly:
// strings, numbers, booleans, slices, plain structs.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"go.uber.org/zap"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"IdealistaToolkit/internal/activation"
	"IdealistaToolkit/internal/config"
	"IdealistaToolkit/internal/logger"
	"IdealistaToolkit/internal/pdf"
	"IdealistaToolkit/internal/photoclean"
	"IdealistaToolkit/internal/scraper"
	"IdealistaToolkit/internal/updater"
	"IdealistaToolkit/internal/version"
	"IdealistaToolkit/internal/watermark"
)

// safeDir returns p if it exists as a directory on disk, otherwise "".
//
// Wails' OpenDirectoryDialog / OpenFileDialog / SaveFileDialog throw a hard
// error when DefaultDirectory points to a non-existent path — typical when
// a user deletes a folder that was persisted in config.lastUsedFolder_*.
// Falling back to "" lets the native dialog open on the user's home folder
// instead of crashing the IPC call.
func safeDir(p string) string {
	if p == "" {
		return ""
	}
	info, err := os.Stat(p)
	if err != nil || !info.IsDir() {
		return ""
	}
	return p
}

// App is the Wails application struct. It is constructed once per process.
type App struct {
	ctx context.Context
}

// NewApp returns a fresh App instance. The Wails framework calls this in main.go.
func NewApp() *App {
	return &App{}
}

// startup is called once the Wails event loop is ready. We initialise the
// shared logger and pre-load the user config here so subsequent method calls
// are cheap.
func (a *App) startup(ctx context.Context) {
	a.ctx = ctx

	if err := logger.Init(); err != nil {
		// Logger failures should not stop the app — emit to stdout as a
		// last resort. Wails captures stdout in dev mode.
		println("logger init failed:", err.Error())
	}
	logger.L().Info("app starting", zap.String("version", AppVersion))

	if cfg, err := config.Load(); err != nil {
		logger.L().Warn("config load failed (using defaults)", zap.Error(err))
	} else {
		scraper.SetDebugMode(cfg.DebugMode)
	}
}

// GetDebugMode reports whether debug mode is on (Settings → Activity Log
// "debug" checkbox, release 2026-12).
func (a *App) GetDebugMode() bool {
	return scraper.DebugMode()
}

// SetDebugMode turns debug mode on/off and persists it. In debug mode the
// scraper saves the raw listing HTML as `_debug_raw.html` next to the YAML.
func (a *App) SetDebugMode(on bool) error {
	scraper.SetDebugMode(on)
	logger.L().Info("debug mode changed", zap.Bool("on", on))
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	cfg.DebugMode = on
	return config.Save(cfg)
}

// shutdown is wired in main.go via OnShutdown; flush logs.
func (a *App) shutdown(ctx context.Context) {
	logger.L().Info("app shutting down")
	logger.Sync()
}

// =====================================================================
// Function 1 — Idealista scraper
// =====================================================================

// ValidateHARCookie parses the HAR at the given path and probes the idealista
// homepage to confirm cookies are alive.
func (a *App) ValidateHARCookie(harPath string) scraper.ValidateHARResult {
	result, err := scraper.ValidateHAR(harPath)
	if err != nil {
		logger.L().Error("validate har failed", zap.Error(err))
		return scraper.ValidateHARResult{Valid: false, Reason: err.Error()}
	}
	logger.L().Info("har validation",
		zap.Bool("valid", result.Valid),
		zap.Int("cookies", result.Cookies),
		zap.String("reason", result.Reason),
	)
	return *result
}

// DownloadProperty runs the full Function 1 pipeline. Progress is forwarded
// to the frontend via the "scrape:progress" Wails event.
func (a *App) DownloadProperty(listingURL, outputFolder, harPath string) (scraper.ScrapeResult, error) {
	progress := func(ev scraper.ProgressEvent) {
		runtime.EventsEmit(a.ctx, "scrape:progress", ev)
	}

	logger.L().Info("download property requested",
		zap.String("url", listingURL),
		zap.String("output", outputFolder),
	)
	res, err := scraper.ScrapeProperty(a.ctx, listingURL, outputFolder, harPath, progress)
	if err != nil {
		logger.L().Error("scrape failed", zap.Error(err))
		if res != nil {
			return *res, err
		}
		return scraper.ScrapeResult{}, err
	}
	// Persist last-used folders.
	if cfg, cfgErr := config.Load(); cfgErr == nil {
		cfg.LastUsedFolderF1 = outputFolder
		cfg.LastHARFile = harPath
		_ = config.Save(cfg)
	}
	return *res, nil
}

// =====================================================================
// Function 2 — PDF generator
// =====================================================================

// GeneratePDF runs the Function 2 pipeline: read the YAML in sourceFolder,
// load the JPEGs in `media/`, and write a polished editorial-style A4 PDF
// to outputPDF. Returns a structured result for the frontend.
//
// clearWatermarks (release 2026-12, "Clear watermarks" checkbox): before
// building the PDF, remove the Idealista watermark locally from every photo
// in `media/`, REPLACING the originals (owner decision 2026-12-03), then
// build the PDF from them. Free, offline — see internal/photoclean.
func (a *App) GeneratePDF(sourceFolder, outputPDF string, clearWatermarks bool) (pdf.Result, error) {
	logger.L().Info("generate pdf requested",
		zap.String("source", sourceFolder),
		zap.String("output", outputPDF),
		zap.Bool("clear_watermarks", clearWatermarks),
	)

	pdfOpts := []pdf.Option{pdf.WithLogger(logger.L())}
	if clearWatermarks {
		if err := a.clearWatermarksForPDF(sourceFolder); err != nil {
			logger.L().Error("clear watermarks failed", zap.Error(err))
			runtime.EventsEmit(a.ctx, "pdf:progress", map[string]any{
				"stage":   "error",
				"message": "Clear watermarks failed: " + err.Error(),
			})
			return pdf.Result{}, err
		}
	}

	runtime.EventsEmit(a.ctx, "pdf:progress", map[string]any{
		"stage":   "start",
		"message": "Generating PDF...",
	})

	res, err := pdf.GeneratePDF(sourceFolder, outputPDF, pdfOpts...)
	if err != nil {
		logger.L().Error("pdf generation failed", zap.Error(err))
		runtime.EventsEmit(a.ctx, "pdf:progress", map[string]any{
			"stage":   "error",
			"message": err.Error(),
		})
		return res, err
	}

	runtime.EventsEmit(a.ctx, "pdf:progress", map[string]any{
		"stage":      "done",
		"message":    "PDF ready",
		"outputPath": res.OutputPath,
		"sizeBytes":  res.SizeBytes,
		"images":     res.Images,
		"durationMs": res.DurationMS,
	})

	// Persist last-used source folder so the picker remembers it.
	if cfg, cfgErr := config.Load(); cfgErr == nil {
		cfg.LastUsedFolderF2 = sourceFolder
		_ = config.Save(cfg)
	}
	return res, nil
}

// clearWatermarksForPDF removes the Idealista watermark from the photos in
// `{sourceFolder}/media` IN PLACE (cleaned photos replace the originals).
// Progress goes to the frontend as "pdf:progress" events with stage "clean".
func (a *App) clearWatermarksForPDF(sourceFolder string) error {
	media := filepath.Join(sourceFolder, "media")
	runtime.EventsEmit(a.ctx, "pdf:progress", map[string]any{
		"stage":   "clean",
		"message": "Clearing watermarks...",
	})
	res, err := photoclean.CleanFolder(media, media, func(done, total int, rep photoclean.ImageReport) {
		ev := map[string]any{"stage": "clean", "current": done, "total": total, "image": rep.Name, "status": rep.Status}
		if rep.Status == "failed" {
			ev["message"] = "Clear watermarks: " + rep.Name + " failed — " + rep.Error + " (photo left as is)"
		}
		runtime.EventsEmit(a.ctx, "pdf:progress", ev)
		logger.L().Debug("photoclean",
			zap.String("image", rep.Name), zap.String("status", rep.Status),
			zap.Float64("alpha", rep.Alpha), zap.Float64("scale", rep.Scale), zap.Float64("score", rep.Score))
	})
	if err != nil {
		return err
	}
	logger.L().Info("watermarks cleared",
		zap.Int("total", res.Total), zap.Int("cleaned", res.Cleaned),
		zap.Int("no_watermark", res.NoWatermark), zap.Int("failed", res.Failed))
	runtime.EventsEmit(a.ctx, "pdf:progress", map[string]any{
		"stage": "clean-done",
		"message": fmt.Sprintf("Watermarks cleared — %d of %d photos (%d without watermark, %d failed)",
			res.Cleaned, res.Total, res.NoWatermark, res.Failed),
	})
	return nil
}

// SuggestPDFOutput returns a sensible default output path for the given
// source folder: `{sourceFolder}\{ref}.pdf`. Returns empty string if the
// YAML cannot be located or has no `ref`.
func (a *App) SuggestPDFOutput(sourceFolder string) string {
	return pdf.SuggestPDFOutput(sourceFolder)
}

// OpenPath opens a file or folder with the OS default application
// (Sprint C follow-up, 24-05-2026 — used by the "Open PDF" button in
// Phase 2). Cross-platform via os/exec: Windows uses "start", macOS
// "open", Linux "xdg-open". Returns an error if the path doesn't exist
// or the launch fails.
func (a *App) OpenPath(path string) error {
	if path == "" {
		return errors.New("empty path")
	}
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("path not found: %w", err)
	}
	return openWithDefaultApp(path)
}

// =====================================================================
// Folder dialogs
// =====================================================================

// SelectFolder opens a native folder picker rooted at defaultPath (or the
// user's home if empty) and returns the selected path. An empty string is
// returned if the user cancels.
func (a *App) SelectFolder(title, defaultPath string) (string, error) {
	return runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{
		Title:            title,
		DefaultDirectory: safeDir(defaultPath),
	})
}

// SelectSaveFile opens the native "Save As" dialog and returns the chosen
// destination path. defaultName is the suggested filename (e.g. "109751095.pdf").
// extensions filter the displayed file types; pass nil for any.
func (a *App) SelectSaveFile(title, defaultDir, defaultName string, extensions []string) (string, error) {
	var filters []runtime.FileFilter
	if len(extensions) > 0 {
		display := make([]string, 0, len(extensions))
		for _, e := range extensions {
			display = append(display, "*"+e)
		}
		filters = []runtime.FileFilter{{
			DisplayName: "Allowed files (" + joinWithComma(display) + ")",
			Pattern:     joinWithSemicolon(display),
		}}
	}
	return runtime.SaveFileDialog(a.ctx, runtime.SaveDialogOptions{
		Title:            title,
		DefaultDirectory: safeDir(defaultDir),
		DefaultFilename:  defaultName,
		Filters:          filters,
	})
}

// SelectFile opens a native file picker filtered to the given extension list
// (e.g. []string{".har"}). Pass nil filters for any file.
func (a *App) SelectFile(title, defaultPath string, extensions []string) (string, error) {
	var filters []runtime.FileFilter
	if len(extensions) > 0 {
		display := make([]string, 0, len(extensions))
		for _, e := range extensions {
			display = append(display, "*"+e)
		}
		filters = []runtime.FileFilter{{
			DisplayName: "Allowed files (" + joinWithComma(display) + ")",
			Pattern:     joinWithSemicolon(display),
		}}
	}
	return runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{
		Title:            title,
		DefaultDirectory: safeDir(defaultPath),
		Filters:          filters,
	})
}

func joinWithComma(parts []string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += ", "
		}
		out += p
	}
	return out
}

func joinWithSemicolon(parts []string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += ";"
		}
		out += p
	}
	return out
}

// =====================================================================
// Configuration / metadata
// =====================================================================

// GetConfig returns the on-disk user config (or defaults on first run).
func (a *App) GetConfig() (config.Config, error) {
	return config.Load()
}

// SaveConfig persists the supplied config to disk.
func (a *App) SaveConfig(c config.Config) error {
	return config.Save(c)
}

// =====================================================================
// Function 3 — Watermark Remover (PixelBin)
// =====================================================================

// PixelbinTestResult is the JSON-friendly shape the frontend's "Test" button
// receives. OK true means the key was accepted by PixelBin; false means
// either an auth or a transport failure, with a human-readable reason.
type PixelbinTestResult struct {
	OK     bool   `json:"ok"`
	Reason string `json:"reason"`
}

// TestPixelbinAPI pings PixelBin with the supplied (raw) API token. The
// underlying call hits an authenticated endpoint that does NOT consume
// transformation credits (see watermark.Validate). Use this to power the
// "Test API" button in the sidebar.
//
// The token is NOT persisted by this method — call SavePixelbinAPIKey
// separately after the user is satisfied with the test result.
func (a *App) TestPixelbinAPI(apiKey string) PixelbinTestResult {
	if apiKey == "" {
		return PixelbinTestResult{OK: false, Reason: "API key is empty"}
	}
	err := watermark.Validate(a.ctx, apiKey)
	if err == nil {
		logger.L().Info("pixelbin key validated")
		return PixelbinTestResult{OK: true, Reason: "Connected"}
	}
	reason := mapPixelbinError(err)
	logger.L().Warn("pixelbin validation failed",
		zap.String("reason", reason), zap.Error(err))
	return PixelbinTestResult{OK: false, Reason: reason}
}

// SavePixelbinAPIKey stores the supplied token in the OS keyring (DPAPI on
// Windows). Pass empty to delete the existing key (same as
// DeletePixelbinAPIKey).
func (a *App) SavePixelbinAPIKey(apiKey string) error {
	if err := config.SetPixelbinAPIKey(apiKey); err != nil {
		logger.L().Error("save pixelbin key failed", zap.Error(err))
		return err
	}
	if apiKey == "" {
		logger.L().Info("pixelbin key deleted from keyring")
	} else {
		logger.L().Info("pixelbin key saved to keyring")
	}
	return nil
}

// DeletePixelbinAPIKey removes the stored PixelBin token from the keyring.
// The frontend should subsequently re-disable card 3.
func (a *App) DeletePixelbinAPIKey() error {
	return a.SavePixelbinAPIKey("")
}

// HasPixelbinAPIKey reports whether a PixelBin token is currently stored in
// the keyring. Used by the frontend on boot to decide whether to enable
// card 3 (decision H).
func (a *App) HasPixelbinAPIKey() bool {
	v, err := config.GetPixelbinAPIKey()
	if err != nil {
		logger.L().Warn("read pixelbin key failed", zap.Error(err))
		return false
	}
	return v != ""
}

// =====================================================================
// Activation (Sprint D — 25-05-2026)
//
// Final activation system. Replaces the provisional `123456` JS code
// from Sprint B. State is stored DPAPI-encrypted in the OS keyring under
// the same service the PixelBin key uses (IdealistaToolkit).
//
// Flow: frontend calls GetActivationState() at boot → shows the current
// MainCode and whatever flags. User enters a derived code → frontend calls
// TestActivationCode() (validation only) or SaveActivationCode() (validate
// + persist). DeleteActivation() cancels the current activation but keeps
// the SAME MainCode visible (owner spec — only natural expiry rotates).
// SecretUnlock() clears the 3-attempt lock.
// =====================================================================

// GetActivationState returns the public-safe activation snapshot for the
// frontend (current main code, activated bool, period, time remaining,
// attempts, locked flag). Lazily creates a fresh state on first call.
// Auto-handles expiry: if the period has elapsed, the state is rotated
// to a new random main BEFORE this call returns.
func (a *App) GetActivationState() (activation.PublicState, error) {
	return activation.Public()
}

// TestActivationCode validates `code` against the current main group's
// derived codes WITHOUT persisting activation. Returns the matched period
// if valid, or a reason string if not. Decrements the attempt counter on
// failure (and locks at 0).
func (a *App) TestActivationCode(code string) (activation.TestResult, error) {
	return activation.Test(code)
}

// SaveActivationCode validates `code` AND persists activation. On success
// the program is unlocked until ActivatedAt + Period.
func (a *App) SaveActivationCode(code string) (activation.TestResult, error) {
	return activation.Save(code)
}

// DeleteActivation cancels the current activation. The same MainCode
// stays visible so the user can request another derivative period from
// Salvatore — only natural expiry rotates to a different MainCode.
func (a *App) DeleteActivation() error {
	return activation.Delete()
}

// SecretActivationUnlock releases the 3-attempt lock and resets the
// counter. Called by the invisible 8×8 button in the bottom-left corner.
func (a *App) SecretActivationUnlock() error {
	return activation.SecretUnlock()
}

// SuggestDestFolderF3 derives a default destination folder from sourceFolder
// by appending suffix. Examples:
//
//	src = "C:\D\IdealistaToolkit_KIT\Output\104447736\media", suffix = "_clean"
//	  → "C:\D\IdealistaToolkit_KIT\Output\104447736\media_clean"
//
//	src = "C:\D\Photos", suffix = "_ai"
//	  → "C:\D\Photos_ai"
//
// The frontend wires this to autopopulate the dest input after the user
// picks a source. Returns "" when sourceFolder is empty so the UI can
// fall back to its placeholder.
func (a *App) SuggestDestFolderF3(sourceFolder, suffix string) string {
	if sourceFolder == "" {
		return ""
	}
	return filepath.Clean(sourceFolder) + suffix
}

// RemoveTextWatermarks runs Pass 1 — wm.remove(rem_text:true) on every
// supported image in sourceFolder, writing cleaned outputs to destFolder.
// Progress is forwarded to the frontend via the "watermark:progress" event.
//
// Returns a watermark.Result with totals + a per-image failure list. The
// returned error is non-nil only when the batch was aborted (invalid key or
// quota exhausted) or when prerequisites failed (no key configured, source
// folder missing, etc.). Individual image errors are in Result.FailedList.
func (a *App) RemoveTextWatermarks(sourceFolder, destFolder string) (watermark.Result, error) {
	apiKey, err := a.loadPixelbinKeyOrError()
	if err != nil {
		return watermark.Result{Pass: watermark.PassText}, err
	}

	logger.L().Info("watermark pass 1 starting",
		zap.String("source", sourceFolder),
		zap.String("dest", destFolder),
	)

	emitter := func(ev watermark.ProgressEvent) {
		runtime.EventsEmit(a.ctx, "watermark:progress", ev)
	}

	res, err := watermark.ProcessText(a.ctx, apiKey, watermark.ProcessOptions{
		SourceFolder: sourceFolder,
		DestFolder:   destFolder,
		Emitter:      emitter,
	})

	logger.L().Info("watermark pass 1 done",
		zap.Int("total", res.Total),
		zap.Int("success", res.Success),
		zap.Int("failed", res.Failed),
		zap.Int("credits", res.CreditsUsed),
		zap.Duration("duration", res.Duration),
		zap.Error(err),
	)

	a.persistF3TextFolders(sourceFolder, destFolder)
	return res, err
}

// RemoveLogosAI runs Pass 2 — img_edit (Prediction API, nanobanana backend)
// on every supported image in sourceFolder. When prompt is empty, the client
// falls back to watermark.DefaultLogoPrompt ("remove the logo superimposed
// on the image").
//
// Pass 2 is async per image (POST + 4s-interval poll, ~60-90s typical), so
// large batches take minutes. The orchestrator emits one progress event per
// image; the frontend filters by ev.Pass == "ai" to update the right bar.
func (a *App) RemoveLogosAI(sourceFolder, destFolder, prompt string) (watermark.Result, error) {
	apiKey, err := a.loadPixelbinKeyOrError()
	if err != nil {
		return watermark.Result{Pass: watermark.PassAI}, err
	}

	logger.L().Info("watermark pass 2 starting",
		zap.String("source", sourceFolder),
		zap.String("dest", destFolder),
		zap.Bool("custom_prompt", prompt != ""),
	)

	emitter := func(ev watermark.ProgressEvent) {
		runtime.EventsEmit(a.ctx, "watermark:progress", ev)
	}

	res, err := watermark.ProcessAI(a.ctx, apiKey, watermark.ProcessOptions{
		SourceFolder: sourceFolder,
		DestFolder:   destFolder,
		Emitter:      emitter,
		Prompt:       prompt,
	})

	logger.L().Info("watermark pass 2 done",
		zap.Int("total", res.Total),
		zap.Int("success", res.Success),
		zap.Int("failed", res.Failed),
		zap.Int("credits", res.CreditsUsed),
		zap.Duration("duration", res.Duration),
		zap.Error(err),
	)

	a.persistF3AIFolders(sourceFolder, destFolder)
	return res, err
}

// loadPixelbinKeyOrError fetches the stored key and returns a clear error if
// none is configured. Used by both Pass methods.
func (a *App) loadPixelbinKeyOrError() (string, error) {
	key, err := config.GetPixelbinAPIKey()
	if err != nil {
		return "", fmt.Errorf("read keyring: %w", err)
	}
	if key == "" {
		return "", fmt.Errorf("no PixelBin API key configured — open Settings and add one")
	}
	return key, nil
}

// persistF3TextFolders saves the Pass 1 source/dest so the next session
// reopens them by default. Failures are silently logged.
func (a *App) persistF3TextFolders(src, dst string) {
	cfg, err := config.Load()
	if err != nil {
		logger.L().Warn("config load failed", zap.Error(err))
		return
	}
	cfg.LastUsedFolderF3Src = src
	cfg.LastUsedFolderF3Dst = dst
	if err := config.Save(cfg); err != nil {
		logger.L().Warn("config save failed", zap.Error(err))
	}
}

// persistF3AIFolders saves the Pass 2 source/dest.
func (a *App) persistF3AIFolders(src, dst string) {
	cfg, err := config.Load()
	if err != nil {
		logger.L().Warn("config load failed", zap.Error(err))
		return
	}
	cfg.LastUsedFolderF3AISrc = src
	cfg.LastUsedFolderF3AIDst = dst
	if err := config.Save(cfg); err != nil {
		logger.L().Warn("config save failed", zap.Error(err))
	}
}

// mapPixelbinError translates a typed watermark error into a short,
// user-friendly string suitable for showing in the sidebar status indicator
// or the F3 progress log.
func mapPixelbinError(err error) string {
	switch {
	case errors.Is(err, watermark.ErrInvalidKey):
		return "Invalid API key — re-check and try again"
	case errors.Is(err, watermark.ErrQuotaExhausted):
		return "Quota exhausted on your PixelBin plan"
	case errors.Is(err, watermark.ErrRateLimited):
		return "PixelBin rate limit hit — retry in a few seconds"
	case errors.Is(err, watermark.ErrServerError):
		return "PixelBin server error — try again later"
	case errors.Is(err, watermark.ErrTimeout):
		return "Request timed out — check your internet"
	case errors.Is(err, watermark.ErrModelRefused):
		return "AI model rejected the prompt — try a different one"
	default:
		return err.Error()
	}
}

// AppVersion is the displayed version, pulled from the single source of
// truth in internal/version. Bumping a release = editing version.go +
// re-running wails build.
const AppVersion = version.Version

// GetVersion returns AppVersion to the frontend.
func (a *App) GetVersion() string {
	return AppVersion
}

// =====================================================================
// Function 4 — auto-update via GitHub Releases (Task #36, 2026-05-30)
// =====================================================================

// UpdateResult is the JSON-friendly payload returned to the frontend when
// the user clicks "Check for updates". The frontend renders a different
// cookie message for each Status value.
type UpdateResult struct {
	Status         string `json:"status"`         // "up_to_date" | "available" | "no_releases" | "error"
	CurrentVersion string `json:"currentVersion"` // always the embedded version
	LatestVersion  string `json:"latestVersion"`  // "" when none / on error
	ReleaseNotes   string `json:"releaseNotes"`   // GitHub release body, may be empty
	ErrorMessage   string `json:"errorMessage"`   // "" unless Status == "error"
}

// CheckForUpdates queries GitHub Releases and tells the frontend whether
// a newer build is available. Never panics, never returns a Go error to
// the frontend — failures are encoded as Status="error" with a user-
// readable ErrorMessage so the cookie can be rendered uniformly.
func (a *App) CheckForUpdates() UpdateResult {
	cur := version.Version
	log := logger.L()

	rel, err := updater.CheckLatestRelease(updater.DefaultConfig)
	if errors.Is(err, updater.ErrNoReleasesYet) {
		log.Info("updater: repo has no releases yet")
		return UpdateResult{
			Status:         "no_releases",
			CurrentVersion: cur,
		}
	}
	if err != nil {
		log.Warn("updater: check failed", zap.Error(err))
		return UpdateResult{
			Status:         "error",
			CurrentVersion: cur,
			ErrorMessage:   "Could not reach update server",
		}
	}

	if !updater.IsNewer(rel.TagName, cur) {
		return UpdateResult{
			Status:         "up_to_date",
			CurrentVersion: cur,
			LatestVersion:  rel.TagName,
		}
	}

	return UpdateResult{
		Status:         "available",
		CurrentVersion: cur,
		LatestVersion:  rel.TagName,
		ReleaseNotes:   rel.Body,
	}
}

// ApplyUpdate runs the download + self-replace step. The frontend calls
// this after the user confirms in the "update available" modal. Returns
// a JSON-friendly status struct rather than a raw error.
//
// On success the user must restart the program manually — the in-memory
// process keeps running the old code until exit. We deliberately do NOT
// auto-restart: the user may be mid-task with unsaved state in the UI.
type ApplyResult struct {
	OK           bool   `json:"ok"`
	RestartHint  string `json:"restartHint"`  // friendly "restart to apply" text
	ErrorMessage string `json:"errorMessage"` // "" unless OK == false
	// InstallerLaunched (release 2026-12-04): the program could not replace
	// itself (Program Files without admin rights), so the release installer
	// was downloaded, verified and launched. The frontend must close the app
	// so the installer can overwrite the .exe.
	InstallerLaunched bool `json:"installerLaunched"`
}

func (a *App) ApplyUpdate() ApplyResult {
	log := logger.L()

	rel, err := updater.CheckLatestRelease(updater.DefaultConfig)
	if err != nil {
		log.Warn("updater: re-check before apply failed", zap.Error(err))
		return ApplyResult{
			ErrorMessage: "Could not reach update server — try again later",
		}
	}

	// Progress callback emits an event the frontend can listen to for a
	// progress bar. The event name matches the convention used elsewhere
	// (lower-snake), and the payload is 0..100 as a rounded int.
	progress := func(ratio float64) {
		runtime.EventsEmit(a.ctx, "updater:progress", int(ratio*100+0.5))
	}

	err = updater.DownloadAndApply(updater.DefaultConfig, rel, progress)
	if errors.Is(err, updater.ErrNeedsElevation) {
		// Installed in a protected folder (Program Files): hand over to the
		// installer, which asks Windows for permission and overwrites us.
		log.Info("updater: install folder not writable, falling back to installer", zap.Error(err))
		path, ierr := updater.DownloadInstaller(updater.DefaultConfig, rel, progress)
		if ierr != nil {
			log.Error("updater: installer download failed", zap.Error(ierr))
			return ApplyResult{ErrorMessage: friendlyUpdaterError(ierr)}
		}
		if lerr := openWithDefaultApp(path); lerr != nil {
			log.Error("updater: could not launch installer", zap.String("path", path), zap.Error(lerr))
			return ApplyResult{ErrorMessage: "Couldn't start the installer — download it from the GitHub releases page"}
		}
		log.Info("updater: installer launched", zap.String("path", path), zap.String("to", rel.TagName))
		return ApplyResult{
			OK:                true,
			InstallerLaunched: true,
			RestartHint:       fmt.Sprintf("The installer for %s is starting. The program will now close — accept the Windows prompt and follow the installer to finish the update.", rel.TagName),
		}
	}
	if err != nil {
		log.Error("updater: apply failed", zap.Error(err))
		return ApplyResult{
			ErrorMessage: friendlyUpdaterError(err),
		}
	}

	log.Info("updater: update applied, restart required",
		zap.String("from", version.Version),
		zap.String("to", rel.TagName))
	return ApplyResult{
		OK:          true,
		RestartHint: fmt.Sprintf("Updated to %s — restart the program to use the new version.", rel.TagName),
	}
}

// friendlyUpdaterError turns updater errors into something a non-technical
// user can read. Keeps the message neutral so we don't leak internal paths.
func friendlyUpdaterError(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "checksum"):
		return "Downloaded binary failed integrity check — update aborted"
	case strings.Contains(msg, "rollback failed"):
		return "Update failed AND rollback failed — please reinstall manually"
	case strings.Contains(msg, "download"):
		return "Couldn't download the update — check your internet"
	case strings.Contains(msg, "github api"):
		return "GitHub returned an error — try again later"
	default:
		return "Update failed — see logs for details"
	}
}
