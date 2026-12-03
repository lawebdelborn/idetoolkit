// Package updater implements the auto-update flow for IdealistaToolkit.
//
// Flow at a glance:
//
//  1. CheckLatestRelease() hits the GitHub Releases API for the configured
//     public repo and returns the latest tag, asset URL, and checksum URL.
//  2. The caller compares the tag against the embedded version string from
//     `internal/version`. Comparison is lexicographic — versions follow the
//     `YYYY-MM-DD` convention so this works without parsing.
//  3. DownloadAndApply() fetches the checksums.txt asset, parses the SHA256
//     of the .exe, downloads the .exe, and asks `minio/selfupdate.Apply`
//     to verify the checksum and replace the running binary in-place.
//  4. The caller surfaces a "restart required" message to the user. The
//     updater never auto-restarts — restarting mid-task is hostile.
//
// Why public repo, no token:
//
//	The owner moved the GitHub repo to public (2026-05-30) so the API call
//	requires no Authorization header. This removes the entire token-storage
//	complexity that would otherwise be needed for a private repo.
package updater

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/minio/selfupdate"
)

// Config identifies the GitHub repo and the asset names we expect.
//
// AssetName must match the .exe attached to each release (Wails produces
// `idealistatoolkit.exe` by default — we keep that name even though the
// public repo is called `idetoolkit` so the binary doesn't need renaming
// in the Wails config).
//
// ChecksumName is the plain-text file that lives next to the .exe in the
// release and contains one line per asset, in `sha256sum`-compatible
// format:  `<hex-sha256>  <filename>`.
type Config struct {
	Owner        string
	Repo         string
	AssetName    string
	ChecksumName string
	// InstallerName is the NSIS installer attached to each release. Used as
	// the fallback when the running .exe can't replace itself (installed in
	// Program Files without admin rights — release 2026-12-04).
	InstallerName string
}

// DefaultConfig is what the running binary uses out of the box. It is
// declared as a var (not const) so tests can swap it in-place.
var DefaultConfig = Config{
	Owner:         "lawebdelborn",
	Repo:          "idetoolkit",
	AssetName:     "idealistatoolkit.exe",
	ChecksumName:  "checksums.txt",
	InstallerName: "IdealistaToolkit-amd64-installer.exe",
}

// Release is the minimal subset of the GitHub Releases payload we care
// about. The full payload is large; we only consume what we use.
type Release struct {
	TagName     string  `json:"tag_name"`
	Name        string  `json:"name"`
	Body        string  `json:"body"`
	PublishedAt string  `json:"published_at"`
	Assets      []Asset `json:"assets"`
}

// Asset is one binary attached to a GitHub Release.
type Asset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
}

// FindAsset returns the asset whose Name matches `wanted` (exact match)
// or an error if no such asset is attached to the release. Surfacing an
// explicit error is more debuggable than a silent empty URL.
func (r Release) FindAsset(wanted string) (Asset, error) {
	for _, a := range r.Assets {
		if a.Name == wanted {
			return a, nil
		}
	}
	return Asset{}, fmt.Errorf("asset %q not found in release %s (have: %s)",
		wanted, r.TagName, joinAssetNames(r.Assets))
}

func joinAssetNames(as []Asset) string {
	names := make([]string, 0, len(as))
	for _, a := range as {
		names = append(names, a.Name)
	}
	return strings.Join(names, ", ")
}

// httpClient is the package-level client. A 30s overall timeout is plenty
// for both the JSON API call and the binary download — the .exe is ~30 MB
// and the user clicked a button, they're already waiting.
var httpClient = &http.Client{Timeout: 30 * time.Second}

// downloadClient is used for the binaries (30 MB .exe, 14 MB installer):
// a 30 s overall timeout is too tight on slow connections.
var downloadClient = &http.Client{Timeout: 10 * time.Minute}

// ErrNeedsElevation means the new binary was downloaded and verified but
// could not be written next to the running .exe (typically Program Files
// without admin rights). Nothing was changed; the caller should fall back
// to DownloadInstaller + launching the installer, which asks Windows for
// permission itself.
var ErrNeedsElevation = errors.New("install folder is not writable without admin rights")

// CheckLatestRelease fetches the latest release metadata for cfg.Owner/
// cfg.Repo. Returns the release or an error. Network failures and HTTP
// non-200 responses are NEVER fatal at the program level — the caller
// converts them into a user-visible "couldn't check for updates" cookie.
func CheckLatestRelease(cfg Config) (Release, error) {
	url := fmt.Sprintf("https://api.github.com/repos/%s/%s/releases/latest",
		cfg.Owner, cfg.Repo)

	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return Release{}, fmt.Errorf("build request: %w", err)
	}
	// GitHub recommends this Accept header for the Releases API and
	// includes a User-Agent so unauthenticated requests aren't blocked
	// by their abuse heuristics.
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "IdealistaToolkit-Updater")

	resp, err := httpClient.Do(req)
	if err != nil {
		return Release{}, fmt.Errorf("github api unreachable: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		// 404 here means the repo has no releases yet — common during the
		// owner's first cut. Treat it as "no update" rather than a hard error.
		return Release{}, ErrNoReleasesYet
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return Release{}, fmt.Errorf("github api %d: %s", resp.StatusCode, body)
	}

	var rel Release
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return Release{}, fmt.Errorf("decode release json: %w", err)
	}
	if rel.TagName == "" {
		return Release{}, errors.New("github api: empty tag_name in response")
	}
	return rel, nil
}

// ErrNoReleasesYet is returned by CheckLatestRelease when the repo exists
// but has no published releases. The frontend should treat this as "you're
// up to date" rather than as an error.
var ErrNoReleasesYet = errors.New("repository has no releases yet")

// IsNewer returns true if latestTag is strictly greater than currentTag.
// Both are expected to be `YYYY-MM-DD` strings; lexicographic comparison
// matches chronological order. Whitespace and an optional leading `v` are
// stripped so `v2026-05-30` and `2026-05-30` compare equal — defensive
// against the user accidentally tagging with a `v` prefix.
func IsNewer(latestTag, currentTag string) bool {
	return normalizeTag(latestTag) > normalizeTag(currentTag)
}

func normalizeTag(tag string) string {
	return strings.TrimPrefix(strings.TrimSpace(tag), "v")
}

// DownloadAndApply fetches the .exe and checksum, verifies the SHA256,
// and atomically replaces the running binary. On success the caller
// MUST tell the user to restart the program — the in-memory process
// keeps running the OLD code until exit.
//
// progress is called repeatedly during the download with a 0..1 ratio.
// Pass nil to skip progress reporting.
func DownloadAndApply(cfg Config, rel Release, progress func(float64)) error {
	asset, err := rel.FindAsset(cfg.AssetName)
	if err != nil {
		return err
	}
	checksumAsset, err := rel.FindAsset(cfg.ChecksumName)
	if err != nil {
		return fmt.Errorf("checksum asset missing — refuse to update without integrity check: %w", err)
	}

	expected, err := fetchExpectedChecksum(checksumAsset.BrowserDownloadURL, cfg.AssetName)
	if err != nil {
		return fmt.Errorf("read checksum: %w", err)
	}

	binaryBytes, err := fetchBinary(asset.BrowserDownloadURL, asset.Size, progress)
	if err != nil {
		return fmt.Errorf("download binary: %w", err)
	}

	if err := selfupdate.Apply(strings.NewReader(string(binaryBytes)), selfupdate.Options{
		Checksum: expected, // selfupdate computes SHA256 of bytes and compares
	}); err != nil {
		// minio/selfupdate writes the new binary to a sibling `.new` file
		// and atomically renames it over the running .exe. If that fails,
		// it tries to roll back to the original .exe. If even the rollback
		// fails, the file system is left inconsistent — log loud here
		// so the user knows to reinstall manually.
		if rerr := selfupdate.RollbackError(err); rerr != nil {
			return fmt.Errorf("apply update AND rollback failed (manual reinstall needed): %w", rerr)
		}
		if isPermissionError(err) {
			return fmt.Errorf("%w: %v", ErrNeedsElevation, err)
		}
		return fmt.Errorf("apply update (rolled back to previous binary): %w", err)
	}
	return nil
}

// isPermissionError reports whether err is an "access denied" kind of error
// (Windows reports it as "Access is denied." wrapped in *fs.PathError).
func isPermissionError(err error) bool {
	if errors.Is(err, fs.ErrPermission) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "access is denied") || strings.Contains(msg, "permission denied")
}

// DownloadInstaller downloads the release's installer to the temp folder,
// verifies its SHA256 against checksums.txt and returns its path. The
// checksums file MUST contain a line for the installer — we refuse to run
// an unverified installer.
func DownloadInstaller(cfg Config, rel Release, progress func(float64)) (string, error) {
	asset, err := rel.FindAsset(cfg.InstallerName)
	if err != nil {
		return "", err
	}
	checksumAsset, err := rel.FindAsset(cfg.ChecksumName)
	if err != nil {
		return "", fmt.Errorf("checksum asset missing — refuse to run installer without integrity check: %w", err)
	}
	expected, err := fetchExpectedChecksum(checksumAsset.BrowserDownloadURL, cfg.InstallerName)
	if err != nil {
		return "", fmt.Errorf("read checksum: %w", err)
	}
	data, err := fetchBinary(asset.BrowserDownloadURL, asset.Size, progress)
	if err != nil {
		return "", fmt.Errorf("download installer: %w", err)
	}
	sum := sha256.Sum256(data)
	if !bytes.Equal(sum[:], expected) {
		return "", errors.New("installer checksum mismatch — update aborted")
	}
	name := fmt.Sprintf("IdealistaToolkit-setup-%s.exe", normalizeTag(rel.TagName))
	path := filepath.Join(os.TempDir(), name)
	if err := os.WriteFile(path, data, 0o755); err != nil {
		return "", fmt.Errorf("save installer: %w", err)
	}
	return path, nil
}

// fetchExpectedChecksum downloads the checksums.txt file from the release
// and returns the SHA256 bytes for assetName. The file is in standard
// sha256sum format:
//
//	<64-hex>  <filename>
//	<64-hex>  <other-filename>
func fetchExpectedChecksum(url, assetName string) ([]byte, error) {
	resp, err := httpClient.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("checksum http %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// Accept both `sha256  filename` (two-space sha256sum default) and
		// `sha256 *filename` (binary mode) and `sha256\tfilename`.
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		hexStr := fields[0]
		name := strings.TrimPrefix(fields[len(fields)-1], "*")
		if name != assetName {
			continue
		}
		raw, err := hex.DecodeString(hexStr)
		if err != nil {
			return nil, fmt.Errorf("bad hex for %s: %w", assetName, err)
		}
		if len(raw) != sha256.Size {
			return nil, fmt.Errorf("unexpected checksum length: got %d, want %d", len(raw), sha256.Size)
		}
		return raw, nil
	}
	return nil, fmt.Errorf("no checksum line for %q in checksums file", assetName)
}

// fetchBinary downloads the .exe and reports progress while reading. We
// buffer the whole thing in memory because selfupdate.Apply needs an
// io.Reader and a binary of ~30 MB is fine — Go's GC will reclaim it
// after Apply returns.
func fetchBinary(url string, expectedSize int64, progress func(float64)) ([]byte, error) {
	resp, err := downloadClient.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download http %d", resp.StatusCode)
	}

	// Stream-read so we can call progress() periodically.
	const chunk = 256 * 1024
	var buf []byte
	if expectedSize > 0 {
		buf = make([]byte, 0, expectedSize)
	}
	tmp := make([]byte, chunk)
	var read int64
	for {
		n, err := resp.Body.Read(tmp)
		if n > 0 {
			buf = append(buf, tmp[:n]...)
			read += int64(n)
			if progress != nil && expectedSize > 0 {
				progress(float64(read) / float64(expectedSize))
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	if progress != nil {
		progress(1.0)
	}
	return buf, nil
}
