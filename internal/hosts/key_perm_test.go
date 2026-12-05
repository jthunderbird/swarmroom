package hosts

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// A key left group-readable (as a Kubernetes fsGroup volume does) is made private again before use.
func TestKeyMadePrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no unix permissions")
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	if _, err := EnsureKey(); err != nil {
		t.Fatal(err)
	}
	k := KeyPath()
	if err := os.Chmod(k, 0o660); err != nil {
		t.Fatal(err)
	}
	Host{SSH: "u@h", Key: true}.sshArgs(false, true)
	fi, err := os.Stat(k)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("%s mode %v %v", filepath.Base(k), fi.Mode().Perm(), err)
	}
}
