package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// installLauncher makes swarmroom start like an app: an entry in the Linux application menu, or a
// swarmroom.app in ~/Applications on macOS. (On Windows swarmroom.exe already is the app.)
func installLauncher() (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	if self, err = filepath.EvalSymlinks(self); err != nil {
		return "", err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	switch runtime.GOOS {
	case "linux":
		return writeLinuxLauncher(home, self)
	case "darwin":
		return writeMacApp(home, self)
	case "windows":
		err := windowsShortcuts(self)
		refreshIcons()
		return "Start menu and desktop shortcuts", err
	}
	return "", fmt.Errorf("no launcher for %s", runtime.GOOS)
}

func writeLinuxLauncher(home, self string) (string, error) {
	icon := filepath.Join(home, ".local/share/icons/hicolor/512x512/apps/swarmroom.png")
	desktop := filepath.Join(home, ".local/share/applications/swarmroom.desktop")
	if err := os.MkdirAll(filepath.Dir(icon), 0o755); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(desktop), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(icon, iconPNG, 0o644); err != nil {
		return "", err
	}
	entry := fmt.Sprintf("[Desktop Entry]\nType=Application\nName=swarmroom\nComment=Claude Code and other coding agents, terminals and files in one window\nExec=\"%s\"\nIcon=swarmroom\nTerminal=false\nCategories=Development;\n", self)
	return desktop, os.WriteFile(desktop, []byte(entry), 0o755)
}

func writeMacApp(home, self string) (string, error) {
	app := filepath.Join(home, "Applications", "swarmroom.app", "Contents")
	for _, d := range []string{"MacOS", "Resources"} {
		if err := os.MkdirAll(filepath.Join(app, d), 0o755); err != nil {
			return "", err
		}
	}
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleName</key><string>swarmroom</string>
<key>CFBundleIdentifier</key><string>com.github.jthunderbird.swarmroom</string>
<key>CFBundleExecutable</key><string>swarmroom</string>
<key>CFBundleIconFile</key><string>swarmroom</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>LSUIElement</key><true/>
</dict></plist>
`
	if err := os.WriteFile(filepath.Join(app, "Info.plist"), []byte(plist), 0o644); err != nil {
		return "", err
	}
	script := fmt.Sprintf("#!/bin/sh\nexec \"%s\"\n", self)
	if err := os.WriteFile(filepath.Join(app, "MacOS", "swarmroom"), []byte(script), 0o755); err != nil {
		return "", err
	}
	return filepath.Dir(app), os.WriteFile(filepath.Join(app, "Resources", "swarmroom.icns"), icnsFromPNG(iconPNG), 0o644)
}

// icnsFromPNG wraps a 512x512 PNG as a macOS icon (the "ic09" entry is a PNG).
func icnsFromPNG(png []byte) []byte {
	var b bytes.Buffer
	b.WriteString("icns")
	binary.Write(&b, binary.BigEndian, uint32(8+8+len(png)))
	b.WriteString("ic09")
	binary.Write(&b, binary.BigEndian, uint32(8+len(png)))
	b.Write(png)
	return b.Bytes()
}
