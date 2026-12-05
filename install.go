package main

import (
	"bufio"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/jthunderbird/swarmroom/internal/hosts"
	"github.com/jthunderbird/swarmroom/internal/update"
)

// selfExe is the running program's file, symlinks resolved.
func selfExe() string {
	p, err := os.Executable()
	if err != nil {
		return ""
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return p
}

// installPath is where swarmroom keeps itself: %LocalAppData%\Programs\swarmroom\swarmroom.exe on
// Windows, ~/.local/bin/swarmroom elsewhere.
func installPath(home string) string {
	if runtime.GOOS == "windows" {
		base := os.Getenv("LocalAppData")
		if base == "" {
			base = filepath.Join(home, "AppData", "Local")
		}
		return filepath.Join(base, "Programs", "swarmroom", "swarmroom.exe")
	}
	return filepath.Join(home, ".local", "bin", "swarmroom")
}

// downloadDirs are the folders a browser saves to, and the temp folder (a file opened straight from
// a zip, or "open" in a browser's download list).
func downloadDirs(home string) []string {
	ds := []string{filepath.Join(home, "Downloads"), os.TempDir()}
	if runtime.GOOS == "linux" {
		// the localized name, from ~/.config/user-dirs.dirs: XDG_DOWNLOAD_DIR="$HOME/Téléchargements"
		if f, err := os.Open(filepath.Join(home, ".config", "user-dirs.dirs")); err == nil {
			sc := bufio.NewScanner(f)
			for sc.Scan() {
				if v, ok := strings.CutPrefix(strings.TrimSpace(sc.Text()), "XDG_DOWNLOAD_DIR="); ok {
					ds = append(ds, strings.Replace(strings.Trim(v, `"`), "$HOME", home, 1))
				}
			}
			f.Close()
		}
	}
	return ds
}

func within(dir, root string) bool {
	if root == "" {
		return false
	}
	if runtime.GOOS == "windows" {
		dir, root = strings.ToLower(dir), strings.ToLower(root)
	}
	rel, err := filepath.Rel(root, dir)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// shouldInstall: a release build run from a download folder installs itself; anything else (a
// development build, or a file the user placed somewhere on purpose) runs where it is.
func shouldInstall(ver, self, home string) bool {
	if !update.IsRelease(ver) || self == "" || home == "" || os.Getenv("SWARMROOM_NO_INSTALL") == "1" {
		return false
	}
	if same(self, installPath(home)) {
		return false
	}
	for _, d := range downloadDirs(home) {
		if within(filepath.Dir(self), d) {
			return true
		}
	}
	return false
}

func same(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// install copies the program at self to its install location (replacing an older copy, even a
// running one), adds the application menu entry or shortcuts, and returns the installed path.
func install(self, ver, home string) (string, error) {
	dst := installPath(home)
	if v := installedVersion(dst); v != "" && update.Compare(v, ver) >= 0 {
		return dst, nil // an old download opened again: the installed copy is as new or newer (it updates itself)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", err
	}
	tmp := dst + ".installing"
	if err := copyFile(self, tmp); err != nil {
		os.Remove(tmp)
		return "", err
	}
	if err := update.Replace(dst, tmp); err != nil {
		os.Remove(tmp)
		return "", err
	}
	var err error
	switch runtime.GOOS {
	case "linux":
		_, err = writeLinuxLauncher(home, dst)
	case "darwin":
		_, err = writeMacApp(home, dst)
	case "windows":
		err = windowsShortcuts(dst)
		refreshIcons()
	}
	if err != nil {
		log.Printf("install: menu entry: %v", err)
	}
	return dst, nil
}

// installedVersion asks the installed copy at path for its version ("" if there is none).
func installedVersion(path string) string {
	if _, err := os.Stat(path); err != nil {
		return ""
	}
	cmd := exec.Command(path, "-version")
	hosts.NoWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	f := strings.Fields(string(out)) // "swarmroom v0.0.26"
	if len(f) == 2 && f[0] == "swarmroom" {
		return f[1]
	}
	return ""
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// windowsShortcuts adds swarmroom to the Start menu and the desktop (through the Windows Script
// Host's shortcut object, which every Windows has).
func windowsShortcuts(exe string) error {
	ps := `$w = New-Object -ComObject WScript.Shell
foreach ($d in @([Environment]::GetFolderPath('Programs'), [Environment]::GetFolderPath('Desktop'))) {
  $s = $w.CreateShortcut((Join-Path $d 'swarmroom.lnk'))
  $s.TargetPath = $env:SWARMROOM_EXE
  $s.WorkingDirectory = Split-Path $env:SWARMROOM_EXE
  $s.Description = 'swarmroom'
  $s.Save()
}`
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", ps)
	cmd.Env = append(os.Environ(), "SWARMROOM_EXE="+exe)
	hosts.NoWindow(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
