# IdealistaToolkit

A local Windows utility for processing structured property data into PDF reports.

Personal use, distributed as a desktop application built on Wails (Go + web frontend).

---

## Requirements

- Windows 10 or later (x64)
- WebView2 runtime (installed automatically by the bundled installer when missing)

## Install

Download the latest installer from the [Releases page](https://github.com/lawebdelborn/idetoolkit/releases) and run it. The installer adds the program to the Start Menu, creates a desktop shortcut, and registers an uninstaller in the Windows "Add or remove programs" panel.

## Update

The program checks GitHub Releases on demand: open the application, scroll to the footer, click **"Check for updates"**. If a newer release is available, the program will download it, verify its SHA256 against the published `checksums.txt`, replace the running binary, and prompt you to restart manually.

## Build from source

```powershell
# Prerequisites: Go 1.26+, Node.js 18+, Wails v2 CLI, NSIS (only for installer build)

# Develop with hot-reload frontend
wails dev

# Build a release .exe
wails build -clean

# Build .exe + NSIS installer
wails build -clean -nsis
```

The build outputs land in `build/bin/`.

## Architecture

- **Backend**: Go, modular packages under `internal/` for each domain
- **Frontend**: Vanilla HTML/CSS/JS (no framework), Vite bundled
- **Desktop runtime**: Wails v2 (Chromium-based WebView2)
- **PDF generation**: `johnfercher/maroto v2.4` with embedded Roboto font
- **Auto-update**: `minio/selfupdate` over the GitHub Releases API
- **Installer**: NSIS via Wails native packager

## License

Copyright © 2026 Salvatore. All rights reserved.

The accompanying End-User Licence Agreement is shown by the installer and again at first launch of the application.
