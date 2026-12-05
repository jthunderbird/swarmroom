// Package update keeps a release build of swarmroom up to date. It looks for a newer GitHub release
// now and then, downloads the build for this computer next to the running file, checks it against
// the release's SHA256SUMS, and keeps it ready. Apply swaps it in; the caller then restarts.
//
// Development builds (anything but an exact vX.Y.Z) never update.
package update

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Repo is where releases come from. Downloads are accepted only from its release assets.
const Repo = "jthunderbird/swarmroom"

var releaseRe = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)

// IsRelease tells whether v is an exact release tag (not a development build).
func IsRelease(v string) bool { return releaseRe.MatchString(v) }

// AssetName is this computer's build in a release.
func AssetName() string {
	n := "swarmroom-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		n += ".exe"
	}
	return n
}

// Compare orders release strings like v0.0.12 or v0.0.12-3-gabcdef (git describe).
func Compare(a, b string) int {
	parse := func(s string) []int {
		s = strings.TrimPrefix(s, "v")
		var out []int
		head, rest, _ := strings.Cut(s, "-")
		for _, f := range strings.Split(head, ".") {
			n, _ := strconv.Atoi(f)
			out = append(out, n)
		}
		for len(out) < 3 {
			out = append(out, 0)
		}
		n, _ := strconv.Atoi(strings.SplitN(rest, "-", 2)[0]) // commits since the tag
		return append(out[:3], n)
	}
	x, y := parse(a), parse(b)
	for i := range x {
		if x[i] != y[i] {
			if x[i] < y[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

// Status is what the UI shows.
type Status struct {
	Current string `json:"current"`
	// Enabled: this build updates itself (a release build in a folder it can write).
	Enabled bool   `json:"enabled"`
	Latest  string `json:"latest,omitempty"`
	// Ready: Latest is downloaded and checked; Apply plus a restart installs it.
	Ready bool `json:"ready"`
	// Downloading: Latest is newer and its download is under way (Ready follows).
	Downloading bool   `json:"downloading,omitempty"`
	Error       string `json:"error,omitempty"`
	Checked     string `json:"checked,omitempty"` // RFC 3339
	// Note says why a release build does not update itself (it runs from a container image).
	Note string `json:"note,omitempty"`
}

// Updater checks for and fetches new releases of the program at Exe.
type Updater struct {
	Current string
	Exe     string // the running program's file (symlinks resolved)
	API     string // GitHub API base; tests point it elsewhere
	Client  *http.Client

	mu   sync.Mutex
	st   Status
	tmp  string // downloaded and checked build
	kick chan struct{}
}

// New returns an updater for the running program at version current.
func New(current, exe string) *Updater {
	u := &Updater{Current: current, Exe: exe, API: "https://api.github.com", Client: &http.Client{Timeout: 5 * time.Minute}, kick: make(chan struct{}, 1)}
	u.st = Status{Current: current}
	if api := os.Getenv("SWARMROOM_UPDATE_API"); api != "" { // tests: a fake GitHub
		u.API = strings.TrimSuffix(api, "/")
	}
	if os.Getenv("SWARMROOM_NO_UPDATE") == "1" { // a container: a new image updates it
		u.st.Note = "Updated by pulling a new container image"
		return u
	}
	if IsRelease(current) && exe != "" {
		if err := writable(filepath.Dir(exe)); err != nil {
			u.st.Error = "cannot update: " + err.Error()
		} else {
			u.st.Enabled = true
		}
	}
	return u
}

func writable(dir string) error {
	f, err := os.CreateTemp(dir, ".swarmroom-write-test-*")
	if err != nil {
		return fmt.Errorf("%s is not writable", dir)
	}
	f.Close()
	return os.Remove(f.Name())
}

// Status returns the current state.
func (u *Updater) Status() Status {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.st
}

// Check asks for a check soon (the UI's "check now").
func (u *Updater) Check() {
	select {
	case u.kick <- struct{}{}:
	default:
	}
}

// Every is how often Run looks for a new release (one small GitHub API call).
const Every = time.Hour

// Run checks a minute after start and then every hour (or when asked) until ctx ends.
func (u *Updater) Run(ctx context.Context) {
	if !u.Status().Enabled {
		return
	}
	cleanup(u.Exe)
	t := time.NewTimer(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-u.kick:
		}
		if err := u.check(ctx); err != nil && ctx.Err() == nil {
			log.Printf("update: %v", err)
			u.mu.Lock()
			u.st.Error = err.Error()
			u.mu.Unlock()
		}
		t.Reset(Every)
	}
}

type release struct {
	Tag    string `json:"tag_name"`
	Assets []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}

func (u *Updater) check(ctx context.Context) error {
	var rel release
	if err := u.getJSON(ctx, u.API+"/repos/"+Repo+"/releases/latest", &rel); err != nil {
		return err
	}
	u.mu.Lock()
	u.st.Checked = time.Now().UTC().Format(time.RFC3339)
	u.st.Error = ""
	ready := u.st.Ready && u.st.Latest == rel.Tag
	u.st.Latest = rel.Tag
	u.mu.Unlock()
	if !IsRelease(rel.Tag) || Compare(u.Current, rel.Tag) >= 0 || ready {
		return nil
	}
	var bin, sums string
	for _, a := range rel.Assets {
		switch a.Name {
		case AssetName():
			bin = a.URL
		case "SHA256SUMS":
			sums = a.URL
		}
	}
	if bin == "" {
		return fmt.Errorf("release %s has no %s", rel.Tag, AssetName())
	}
	if sums == "" {
		return fmt.Errorf("release %s has no SHA256SUMS", rel.Tag)
	}
	want, err := u.sum(ctx, sums)
	if err != nil {
		return err
	}
	tmp := filepath.Join(filepath.Dir(u.Exe), ".swarmroom-update-"+rel.Tag+filepath.Ext(u.Exe))
	// Checked is already set: until Ready, the UI must not read that as "up to date"
	u.mu.Lock()
	u.st.Downloading = true
	u.mu.Unlock()
	err = u.download(ctx, bin, tmp, want)
	u.mu.Lock()
	u.st.Downloading = false
	if err == nil {
		u.tmp = tmp
		u.st.Ready = true
	}
	u.mu.Unlock()
	if err != nil {
		os.Remove(tmp)
		return err
	}
	log.Printf("update: %s downloaded and checked; restart to install it", rel.Tag)
	return nil
}

func (u *Updater) allowed(url string) bool {
	return strings.HasPrefix(url, "https://github.com/"+Repo+"/releases/download/") || (u.API != "https://api.github.com" && strings.HasPrefix(url, u.API))
}

func (u *Updater) getJSON(ctx context.Context, url string, out any) error {
	req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	res, err := u.Client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("%s: %s", url, res.Status)
	}
	return json.NewDecoder(res.Body).Decode(out)
}

func (u *Updater) get(ctx context.Context, url string) (*http.Response, error) {
	if !u.allowed(url) {
		return nil, fmt.Errorf("refusing to download %s", url)
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	res, err := u.Client.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != 200 {
		res.Body.Close()
		return nil, fmt.Errorf("%s: %s", url, res.Status)
	}
	return res, nil
}

// sum finds this computer's build in a SHA256SUMS file ("<hex>  <name>" per line).
func (u *Updater) sum(ctx context.Context, url string) (string, error) {
	res, err := u.get(ctx, url)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	sc := bufio.NewScanner(io.LimitReader(res.Body, 1<<20))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == AssetName() && len(f[0]) == 64 {
			return strings.ToLower(f[0]), nil
		}
	}
	return "", fmt.Errorf("SHA256SUMS lists no %s", AssetName())
}

func (u *Updater) download(ctx context.Context, url, dst, want string) error {
	res, err := u.get(ctx, url)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, h), res.Body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return fmt.Errorf("download of %s does not match SHA256SUMS (got %s)", AssetName(), got)
	}
	return os.Chmod(dst, 0o755)
}

// ErrNotReady: there is nothing downloaded to install.
var ErrNotReady = errors.New("no update is ready")

// Apply puts the downloaded build in place of Exe. The running program keeps running (its file is
// renamed, not overwritten) until the caller restarts it.
func (u *Updater) Apply() error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if !u.st.Ready || u.tmp == "" {
		return ErrNotReady
	}
	if err := Replace(u.Exe, u.tmp); err != nil {
		return err
	}
	u.st.Ready = false
	u.tmp = ""
	return nil
}

// Replace moves the file at src over dst, which may be the running program. Windows does not let
// a running program's file be overwritten or deleted, but it can be renamed: dst moves aside to
// dst.old first (removed at the next start, see cleanup).
func Replace(dst, src string) error {
	if runtime.GOOS == "windows" {
		old := dst + ".old"
		_ = os.Remove(old)
		if _, err := os.Stat(dst); err == nil {
			if err := os.Rename(dst, old); err != nil {
				return err
			}
		}
		if err := os.Rename(src, dst); err != nil {
			_ = os.Rename(old, dst)
			return err
		}
		return nil
	}
	return os.Rename(src, dst)
}

// cleanup removes what an earlier update left next to exe: the previous build (Windows) and
// downloads that were never installed.
func cleanup(exe string) {
	_ = os.Remove(exe + ".old")
	m, _ := filepath.Glob(filepath.Join(filepath.Dir(exe), ".swarmroom-update-*"))
	for _, p := range m {
		_ = os.Remove(p)
	}
}
