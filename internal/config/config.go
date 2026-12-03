// Package config persists IdealistaToolkit user configuration.
//
//   - Non-secret config (folders, last HAR path, log level…) is stored in
//     %APPDATA%\IdealistaToolkit\config.json.
//   - The PixelBin API key is stored in the OS keyring (DPAPI on Windows) via
//     github.com/zalando/go-keyring, never in plaintext on disk.
package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/zalando/go-keyring"
)

const (
	// Service is the keyring service name used for all secrets.
	Service = "IdealistaToolkit"
	// keyPixelbinAPIKey is the keyring entry name for the PixelBin API key.
	keyPixelbinAPIKey = "pixelbin_api_key"
	// fileName is the JSON file under %APPDATA%\IdealistaToolkit\.
	fileName = "config.json"
)

// Config is the on-disk JSON shape. It is intentionally a flat struct so
// users can hand-edit it if needed.
type Config struct {
	Version             string `json:"version"`
	DefaultOutputFolder string `json:"defaultOutputFolder,omitempty"`
	LastHARFile         string `json:"lastHARFile,omitempty"`
	LastUsedFolderF1    string `json:"lastUsedFolder_F1,omitempty"`
	LastUsedFolderF2    string `json:"lastUsedFolder_F2,omitempty"`
	// Pass 1 (text watermark removal) last folders.
	LastUsedFolderF3Src string `json:"lastUsedFolder_F3_source,omitempty"`
	LastUsedFolderF3Dst string `json:"lastUsedFolder_F3_dest,omitempty"`
	// Pass 2 (AI logo cleanup) last folders. Separate from Pass 1 because
	// the owner typically targets a hand-picked subset of media_clean/.
	LastUsedFolderF3AISrc string `json:"lastUsedFolder_F3_ai_source,omitempty"`
	LastUsedFolderF3AIDst string `json:"lastUsedFolder_F3_ai_dest,omitempty"`
	LogLevel            string `json:"logLevel,omitempty"`
	AutoCheckUpdates    bool   `json:"autoCheckUpdates"`
	// DebugMode (release 2026-12): when on, the scraper keeps the raw
	// listing HTML as _debug_raw.html. Off by default.
	DebugMode bool `json:"debugMode,omitempty"`
}

// Default returns the zero-value config used on first run.
func Default() Config {
	return Config{
		Version:          "1.0.0",
		LogLevel:         "info",
		AutoCheckUpdates: true,
	}
}

// Path returns the absolute path of config.json (creating parents on demand
// is not done here — Save handles that).
func Path() (string, error) {
	dir, err := dataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, fileName), nil
}

// Load reads and parses the config. If the file does not exist, returns
// Default() with no error so the app can run on first launch.
func Load() (Config, error) {
	p, err := Path()
	if err != nil {
		return Config{}, err
	}
	b, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Default(), nil
		}
		return Config{}, err
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return Config{}, err
	}
	if c.Version == "" {
		c.Version = "1.0.0"
	}
	return c, nil
}

// Save writes the config atomically: write to a temp file then rename.
func Save(c Config) error {
	p, err := Path()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// SetPixelbinAPIKey stores the PixelBin API key in the OS keyring (DPAPI on
// Windows). Pass "" to delete the stored key.
func SetPixelbinAPIKey(key string) error {
	if key == "" {
		err := keyring.Delete(Service, keyPixelbinAPIKey)
		// "secret not found" is fine — caller wanted it gone.
		if err == nil || errors.Is(err, keyring.ErrNotFound) {
			return nil
		}
		return err
	}
	return keyring.Set(Service, keyPixelbinAPIKey, key)
}

// GetPixelbinAPIKey reads the PixelBin API key from the OS keyring. Returns
// ("", nil) if no key has been stored yet.
func GetPixelbinAPIKey() (string, error) {
	v, err := keyring.Get(Service, keyPixelbinAPIKey)
	if err != nil {
		if errors.Is(err, keyring.ErrNotFound) {
			return "", nil
		}
		return "", err
	}
	return v, nil
}

// dataDir returns %APPDATA%\IdealistaToolkit on Windows, falling back to the
// OS user config dir on other platforms.
func dataDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "IdealistaToolkit"), nil
}
