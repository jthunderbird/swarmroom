package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestCompareAndIsRelease(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{{"v0.0.9", "v0.0.10", -1}, {"v0.1.0", "v0.0.99", 1}, {"v0.0.24", "v0.0.24", 0}, {"v0.0.24", "v0.0.24-2-gabc", -1}} {
		if got := Compare(c.a, c.b); got != c.want {
			t.Errorf("Compare(%s, %s) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
	for v, want := range map[string]bool{"v0.0.24": true, "dev": false, "v0.0.24-2-gabc": false, "v0.0.24-dirty": false} {
		if IsRelease(v) != want {
			t.Errorf("IsRelease(%q) = %v", v, !want)
		}
	}
}

// fakeGitHub serves a latest release whose build for this computer is body, with SHA256SUMS
// listing sum.
func fakeGitHub(t *testing.T, tag string, body []byte, sum string) *httptest.Server {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/" + Repo + "/releases/latest":
			fmt.Fprintf(w, `{"tag_name":%q,"assets":[{"name":%q,"browser_download_url":"%s/bin"},{"name":"SHA256SUMS","browser_download_url":"%s/sums"}]}`, tag, AssetName(), srv.URL, srv.URL)
		case "/bin":
			_, _ = w.Write(body)
		case "/sums":
			fmt.Fprintf(w, "%s  swarmroom-other-os\n%s  %s\n", sum, sum, AssetName())
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func setup(t *testing.T, current, tag string, body []byte, sum string) (*Updater, string) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "swarmroom")
	if err := os.WriteFile(exe, []byte("old build"), 0o755); err != nil {
		t.Fatal(err)
	}
	u := New(current, exe)
	u.API = fakeGitHub(t, tag, body, sum).URL
	return u, exe
}

func hash(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func TestUpdateDownloadsChecksAndApplies(t *testing.T) {
	body := []byte("new build v0.0.30")
	u, exe := setup(t, "v0.0.29", "v0.0.30", body, hash(body))
	if !u.Status().Enabled {
		t.Fatalf("release build in a writable folder should update: %+v", u.Status())
	}
	if err := u.check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if st := u.Status(); !st.Ready || st.Latest != "v0.0.30" {
		t.Fatalf("want ready v0.0.30, got %+v", st)
	}
	if b, _ := os.ReadFile(exe); string(b) != "old build" {
		t.Fatal("the running file changed before Apply")
	}
	if err := u.Apply(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(exe); string(b) != string(body) {
		t.Fatalf("after Apply the file holds %q", b)
	}
	if st, _ := os.Stat(exe); st.Mode().Perm()&0o100 == 0 {
		t.Fatal("the new build is not executable")
	}
	if err := u.Apply(); err != ErrNotReady {
		t.Fatalf("second Apply: %v", err)
	}
}

func TestUpdateRejectsBadChecksum(t *testing.T) {
	u, exe := setup(t, "v0.0.29", "v0.0.30", []byte("tampered"), hash([]byte("the real build")))
	if err := u.check(context.Background()); err == nil {
		t.Fatal("a build that does not match SHA256SUMS was accepted")
	}
	if u.Status().Ready {
		t.Fatal("ready after a bad download")
	}
	m, _ := filepath.Glob(filepath.Join(filepath.Dir(exe), ".swarmroom-update-*"))
	if len(m) != 0 {
		t.Fatalf("bad download left behind: %v", m)
	}
}

func TestUpdateNothingNewer(t *testing.T) {
	body := []byte("x")
	u, _ := setup(t, "v0.0.30", "v0.0.30", body, hash(body))
	if err := u.check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if st := u.Status(); st.Ready || st.Latest != "v0.0.30" || st.Checked == "" {
		t.Fatalf("up to date: %+v", st)
	}
}

func TestDevBuildNeverUpdates(t *testing.T) {
	if New("v0.0.30-3-gabc", "/tmp/x").Status().Enabled || New("dev", "/tmp/x").Status().Enabled {
		t.Fatal("a development build updates itself")
	}
}

func TestOnlyProjectReleaseURLs(t *testing.T) {
	u := New("v0.0.1", "")
	if u.allowed("https://example.com/swarmroom") || !u.allowed("https://github.com/"+Repo+"/releases/download/v0.0.2/"+AssetName()) {
		t.Fatal("download URL check is wrong")
	}
}
