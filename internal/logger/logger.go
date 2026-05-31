// Package logger provides a shared zap logger configured for the IdealistaToolkit application.
//
// The logger writes to two sinks simultaneously:
//   - Console (stdout) — for development with `wails dev`.
//   - File: %APPDATA%\IdealistaToolkit\logs\app-YYYY-MM-DD.log — for production runs.
//
// A new file is created every day. Old log files (>7 days) are pruned on startup.
//
// Usage:
//
//	logger.Init() // call once at app startup
//	defer logger.Sync()
//
//	logger.L().Info("started", zap.String("url", url))
package logger

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

var (
	once    sync.Once
	logger  *zap.Logger
	logFile *os.File
)

// Init initialises the global logger. Safe to call multiple times: only the
// first call has effect. Returns an error if the log directory cannot be
// created or the log file cannot be opened.
func Init() error {
	var initErr error
	once.Do(func() {
		logDir, err := logsDir()
		if err != nil {
			initErr = fmt.Errorf("resolve logs dir: %w", err)
			return
		}
		if err := os.MkdirAll(logDir, 0o755); err != nil {
			initErr = fmt.Errorf("mkdir logs dir: %w", err)
			return
		}

		// Prune old log files (>7 days) — best-effort, do not fail init.
		_ = pruneOldLogs(logDir, 7*24*time.Hour)

		// Daily-rotated log file. We open the file for the current date; for a
		// long-running daemon you would re-open at midnight, but this app is
		// short-lived per session so the file at startup is enough.
		logPath := filepath.Join(logDir, "app-"+time.Now().Format("2006-01-02")+".log")
		f, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			initErr = fmt.Errorf("open log file: %w", err)
			return
		}
		logFile = f

		fileEncoder := zapcore.NewConsoleEncoder(prodEncoderConfig())
		consoleEncoder := zapcore.NewConsoleEncoder(devEncoderConfig())

		level := zap.NewAtomicLevelAt(zapcore.InfoLevel)

		core := zapcore.NewTee(
			zapcore.NewCore(fileEncoder, zapcore.AddSync(f), level),
			zapcore.NewCore(consoleEncoder, zapcore.AddSync(os.Stdout), level),
		)

		logger = zap.New(core, zap.AddCaller(), zap.AddStacktrace(zapcore.ErrorLevel))
	})
	return initErr
}

// L returns the global logger. If Init has not been called or failed, returns
// a no-op logger so callers never need a nil-check.
func L() *zap.Logger {
	if logger == nil {
		return zap.NewNop()
	}
	return logger
}

// Sync flushes any buffered log entries. Call this on app shutdown.
func Sync() {
	if logger != nil {
		_ = logger.Sync()
	}
	if logFile != nil {
		_ = logFile.Close()
	}
}

// SetLevel dynamically changes the logger level (useful for a debug toggle in
// the UI). Accepted: "debug", "info", "warn", "error".
func SetLevel(name string) error {
	lvl, err := zapcore.ParseLevel(name)
	if err != nil {
		return err
	}
	// Rebuild logger with the new level. zap supports AtomicLevel for live
	// changes; we keep this implementation simple.
	if logger != nil {
		logger = logger.WithOptions(zap.IncreaseLevel(lvl))
	}
	return nil
}

// logsDir returns %APPDATA%\IdealistaToolkit\logs on Windows, falling back to
// the OS user config dir on other platforms (development on macOS/Linux).
func logsDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "IdealistaToolkit", "logs"), nil
}

func prodEncoderConfig() zapcore.EncoderConfig {
	cfg := zap.NewProductionEncoderConfig()
	cfg.EncodeTime = zapcore.TimeEncoderOfLayout("2006-01-02 15:04:05")
	cfg.EncodeLevel = zapcore.CapitalLevelEncoder
	cfg.EncodeCaller = zapcore.ShortCallerEncoder
	cfg.ConsoleSeparator = " "
	return cfg
}

func devEncoderConfig() zapcore.EncoderConfig {
	cfg := zap.NewDevelopmentEncoderConfig()
	cfg.EncodeTime = zapcore.TimeEncoderOfLayout("15:04:05")
	cfg.EncodeLevel = zapcore.CapitalColorLevelEncoder
	cfg.EncodeCaller = zapcore.ShortCallerEncoder
	cfg.ConsoleSeparator = " "
	return cfg
}

// pruneOldLogs removes app-*.log files older than maxAge from logDir. Returns
// the first error encountered (best-effort).
func pruneOldLogs(logDir string, maxAge time.Duration) error {
	entries, err := os.ReadDir(logDir)
	if err != nil {
		return err
	}
	cutoff := time.Now().Add(-maxAge)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if len(name) < 4 || name[:4] != "app-" {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(logDir, name))
		}
	}
	return nil
}
