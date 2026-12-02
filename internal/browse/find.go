package browse

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
)

func itoa(n int) string { return strconv.Itoa(n) }

// Find returns the browser to run: SWARMROOM_BROWSER if set, else an installed Chrome, Edge or
// Chromium, else one swarmroom downloaded, else a Playwright or Puppeteer copy. "" if none.
func Find(cacheDir string) string {
	if p := os.Getenv("SWARMROOM_BROWSER"); p != "" {
		return p
	}
	home, _ := os.UserHomeDir()
	var c []string
	switch runtime.GOOS {
	case "windows":
		pf, pf86, local := os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("LocalAppData")
		c = []string{
			filepath.Join(pf, `Google\Chrome\Application\chrome.exe`),
			filepath.Join(pf86, `Google\Chrome\Application\chrome.exe`),
			filepath.Join(local, `Google\Chrome\Application\chrome.exe`),
			filepath.Join(pf86, `Microsoft\Edge\Application\msedge.exe`),
			filepath.Join(pf, `Microsoft\Edge\Application\msedge.exe`),
		}
	case "darwin":
		c = []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
		}
	default:
		for _, n := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "microsoft-edge"} {
			if p, err := exec.LookPath(n); err == nil {
				c = append(c, p)
			}
		}
	}
	c = append(c, newest(filepath.Join(cacheDir, "browser", "*", "*", shellName()))...)
	for _, pat := range []string{
		filepath.Join(home, ".cache", "ms-playwright", "chromium_headless_shell-*", "*", shellName()),
		filepath.Join(home, ".cache", "ms-playwright", "chromium-*", "*", chromeName()),
		filepath.Join(home, "Library", "Caches", "ms-playwright", "chromium_headless_shell-*", "*", shellName()),
		filepath.Join(os.Getenv("LocalAppData"), "ms-playwright", "chromium_headless_shell-*", "*", shellName()),
		filepath.Join(home, ".cache", "puppeteer", "chrome-headless-shell", "*", "*", shellName()),
	} {
		c = append(c, newest(pat)...)
	}
	for _, p := range c {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

func shellName() string {
	if runtime.GOOS == "windows" {
		return "chrome-headless-shell.exe"
	}
	return "chrome-headless-shell"
}

func chromeName() string {
	if runtime.GOOS == "windows" {
		return "chrome.exe"
	}
	return "chrome"
}

// newest lists the matches of a glob, highest version folder first.
func newest(pat string) []string {
	m, _ := filepath.Glob(pat)
	sort.Sort(sort.Reverse(sort.StringSlice(m)))
	return m
}

// platform is Chrome for Testing's name for this computer, or "" if it has no build for it.
func platform() string {
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "linux/amd64":
		return "linux64"
	case "linux/arm64":
		return "linux-arm64"
	case "darwin/arm64":
		return "mac-arm64"
	case "darwin/amd64":
		return "mac-x64"
	case "windows/amd64", "windows/arm64":
		return "win64"
	}
	return ""
}

// CanInstall tells whether Install has a build for this computer.
func CanInstall() bool { return platform() != "" }

var installMu sync.Mutex

const cftIndex = "https://googlechromelabs.github.io/chrome-for-testing/last-known-good-versions-with-downloads.json"

// Install downloads Chrome for Testing's headless shell (Google's own build for automation,
// about 100 MB unpacked) into cacheDir/browser/<version>.
func Install(ctx context.Context, cacheDir string) (string, error) {
	installMu.Lock()
	defer installMu.Unlock()
	plat := platform()
	if plat == "" {
		return "", fmt.Errorf("no Chrome build for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	var idx struct {
		Channels map[string]struct {
			Version   string `json:"version"`
			Downloads map[string][]struct {
				Platform string `json:"platform"`
				URL      string `json:"url"`
			} `json:"downloads"`
		} `json:"channels"`
	}
	if err := getJSON(ctx, cftIndex, &idx); err != nil {
		return "", err
	}
	st := idx.Channels["Stable"]
	url := ""
	for _, d := range st.Downloads["chrome-headless-shell"] {
		if d.Platform == plat {
			url = d.URL
		}
	}
	if url == "" || st.Version == "" {
		return "", errors.New("no download listed for " + plat)
	}
	dir := filepath.Join(cacheDir, "browser", st.Version)
	if p := newest(filepath.Join(dir, "*", shellName())); len(p) > 0 {
		return p[0], nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, "download-*.zip")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		tmp.Close()
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		tmp.Close()
		return "", fmt.Errorf("download: %s", res.Status)
	}
	if _, err := io.Copy(tmp, res.Body); err != nil {
		tmp.Close()
		return "", err
	}
	tmp.Close()
	if err := unzip(tmp.Name(), dir); err != nil {
		return "", err
	}
	p := newest(filepath.Join(dir, "*", shellName()))
	if len(p) == 0 {
		return "", errors.New("the download has no " + shellName())
	}
	return p[0], nil
}

func getJSON(ctx context.Context, url string, out any) error {
	req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("%s: %s", url, res.Status)
	}
	return json.NewDecoder(res.Body).Decode(out)
}

func unzip(src, dst string) error {
	z, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer z.Close()
	root, _ := filepath.Abs(dst)
	for _, f := range z.File {
		p := filepath.Join(root, filepath.FromSlash(f.Name))
		if !strings.HasPrefix(p, root+string(filepath.Separator)) {
			return errors.New("bad path in zip: " + f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(p, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if f.Mode()&os.ModeSymlink != 0 {
			r, err := f.Open()
			if err != nil {
				return err
			}
			t, _ := io.ReadAll(r)
			r.Close()
			_ = os.Symlink(string(t), p)
			continue
		}
		r, err := f.Open()
		if err != nil {
			return err
		}
		w, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, f.Mode().Perm()|0o600)
		if err != nil {
			r.Close()
			return err
		}
		_, err = io.Copy(w, r)
		r.Close()
		if cerr := w.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
	}
	return nil
}
