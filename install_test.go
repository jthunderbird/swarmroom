package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestShouldInstall(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("paths below are Unix ones")
	}
	base := t.TempDir() // itself under the temp folder: point that elsewhere, beside home
	home := filepath.Join(base, "home")
	t.Setenv("TMPDIR", filepath.Join(base, "tmp"))
	_ = os.MkdirAll(filepath.Join(home, ".config"), 0o755)
	_ = os.WriteFile(filepath.Join(home, ".config", "user-dirs.dirs"), []byte(`XDG_DOWNLOAD_DIR="$HOME/Téléchargements"`+"\n"), 0o644)
	cases := []struct {
		ver, self string
		want      bool
	}{
		{"v0.0.26", filepath.Join(home, "Downloads", "swarmroom-linux-amd64"), true},
		{"v0.0.26", filepath.Join(home, "Téléchargements", "swarmroom-linux-amd64"), true},
		{"v0.0.26", filepath.Join(os.TempDir(), "x", "swarmroom"), true},
		{"v0.0.26", filepath.Join(home, "git", "scratch", "swarmroom-linux-amd64"), false}, // placed on purpose: runs there
		{"v0.0.26", installPath(home), false},
		{"v0.0.26-2-gabc", filepath.Join(home, "Downloads", "swarmroom"), false}, // development build
		{"dev", filepath.Join(home, "Downloads", "swarmroom"), false},
	}
	for _, c := range cases {
		if got := shouldInstall(c.ver, c.self, home); got != c.want {
			t.Errorf("shouldInstall(%s, %s) = %v, want %v", c.ver, c.self, got, c.want)
		}
	}
}

func TestInstallCopiesAndAddsLauncher(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("launcher check is the Linux one")
	}
	home := t.TempDir()
	src := filepath.Join(home, "Downloads", "swarmroom-linux-amd64")
	_ = os.MkdirAll(filepath.Dir(src), 0o755)
	_ = os.WriteFile(src, []byte("build"), 0o644)
	dst, err := install(src, "v0.0.26", home)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dst); string(b) != "build" {
		t.Fatal("not copied")
	}
	if st, _ := os.Stat(dst); st.Mode().Perm()&0o100 == 0 {
		t.Fatal("installed copy is not executable")
	}
	if _, err := os.Stat(filepath.Join(home, ".local/share/applications/swarmroom.desktop")); err != nil {
		t.Fatal("no menu entry")
	}
}

func TestInstallKeepsNewerInstalledCopy(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("uses a shell script as the installed copy")
	}
	home := t.TempDir()
	dst := installPath(home)
	_ = os.MkdirAll(filepath.Dir(dst), 0o755)
	installed := "#!/bin/sh\necho swarmroom v0.0.30\n"
	_ = os.WriteFile(dst, []byte(installed), 0o755)
	src := filepath.Join(home, "Downloads", "swarmroom-linux-amd64")
	_ = os.MkdirAll(filepath.Dir(src), 0o755)
	_ = os.WriteFile(src, []byte("old download"), 0o755)
	if _, err := install(src, "v0.0.26", home); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dst); string(b) != installed {
		t.Fatal("an older download replaced the newer installed copy")
	}
	if _, err := install(src, "v0.0.31", home); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dst); string(b) != "old download" {
		t.Fatal("a newer download did not replace the installed copy")
	}
}
