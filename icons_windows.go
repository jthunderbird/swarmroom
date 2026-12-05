package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/jthunderbird/swarmroom/internal/hosts"
)

// refreshIcons makes Explorer drop the icons it has cached for swarmroom.exe. The taskbar
// (pinned or not) and the Start menu draw the exe's icon from the shell's icon cache, keyed by
// the file's path, so after an update with a new icon they kept showing the old picture until
// the cache happened to be rebuilt; the tray and the window title read the new exe directly.
// ie4uinit -show rebuilds the cached icons (Windows 10 and 11), and SHChangeNotify tells
// Explorer that file icons changed so it redraws them.
func refreshIcons() {
	sys := os.Getenv("SystemRoot")
	if sys == "" {
		sys = `C:\Windows`
	}
	cmd := exec.Command(filepath.Join(sys, "System32", "ie4uinit.exe"), "-show")
	hosts.NoWindow(cmd)
	_ = cmd.Run()
	const shcneAssocChanged, shcnfIDList = 0x08000000, 0
	_, _, _ = syscall.NewLazyDLL("shell32.dll").NewProc("SHChangeNotify").Call(shcneAssocChanged, shcnfIDList, 0, 0)
}
