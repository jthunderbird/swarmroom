package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLaunchers(t *testing.T) {
	home := t.TempDir()
	d, err := writeLinuxLauncher(home, "/opt/swarmroom")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(d)
	if !strings.Contains(string(b), `Exec="/opt/swarmroom"`) || !strings.Contains(string(b), "Icon=swarmroom") {
		t.Fatalf("desktop file:\n%s", b)
	}
	if st, err := os.Stat(filepath.Join(home, ".local/share/icons/hicolor/512x512/apps/swarmroom.png")); err != nil || st.Size() < 1000 {
		t.Fatal("icon not written")
	}
	app, err := writeMacApp(home, "/opt/swarmroom")
	if err != nil {
		t.Fatal(err)
	}
	icns, _ := os.ReadFile(filepath.Join(app, "Contents/Resources/swarmroom.icns"))
	if string(icns[:4]) != "icns" || string(icns[8:12]) != "ic09" {
		t.Fatal("icns header")
	}
	if st, _ := os.Stat(filepath.Join(app, "Contents/MacOS/swarmroom")); st.Mode()&0o100 == 0 {
		t.Fatal("launcher script not executable")
	}
}
