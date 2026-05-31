// openpath.go — cross-platform helper to open a file/folder with the OS
// default application. Used by App.OpenPath (Sprint C follow-up, button
// "Open PDF" in Phase 2).
//
// Why a separate file: keeping the platform-switch logic out of app.go so
// the main file stays focused on Wails-bound methods. Single function, easy
// to swap later (e.g., use Wails runtime if it ever ships a file-open API).
package main

import (
	"fmt"
	"os/exec"
	"runtime"
)

// openWithDefaultApp launches the system's default handler for the given
// path. On Windows the canonical incantation is `cmd /c start "" "<path>"`
// — the empty quoted title is required so Windows doesn't interpret a
// quoted path as the window title.
func openWithDefaultApp(path string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("cmd", "/c", "start", "", path)
	case "darwin":
		cmd = exec.Command("open", path)
	case "linux":
		cmd = exec.Command("xdg-open", path)
	default:
		return fmt.Errorf("unsupported platform: %s", runtime.GOOS)
	}
	return cmd.Start()
}
