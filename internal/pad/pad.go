// Package pad serves promptpad (https://github.com/jthunderbird/promptpad) inside swarmroom.
// It uses promptpad's single-file web build from the latest GitHub release, cached on disk and
// refreshed in the background, so swarmroom always offers the current promptpad.
package pad

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const releases = "https://api.github.com/repos/jthunderbird/promptpad/releases/latest"

// Pad caches and serves promptpad.html.
type Pad struct {
	dir     string
	mu      sync.Mutex
	version string
	err     string
}

// Status is shown in the UI.
type Status struct {
	Version string `json:"version,omitempty"`
	Error   string `json:"error,omitempty"`
}

// New returns a Pad caching into dir and starts a background refresh.
func New(dir string) *Pad {
	p := &Pad{dir: dir}
	_ = os.MkdirAll(dir, 0o755)
	if b, err := os.ReadFile(filepath.Join(dir, "version")); err == nil {
		p.version = strings.TrimSpace(string(b))
	}
	go func() {
		for {
			p.refresh()
			time.Sleep(6 * time.Hour)
		}
	}()
	return p
}

// Status returns the cached version or the last error.
func (p *Pad) Status() Status {
	p.mu.Lock()
	defer p.mu.Unlock()
	return Status{Version: p.version, Error: p.err}
}

func (p *Pad) refresh() {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	err := p.fetch(ctx)
	p.mu.Lock()
	if err != nil {
		p.err = err.Error()
		log.Printf("promptpad: %v", err)
	} else {
		p.err = ""
	}
	p.mu.Unlock()
}

func (p *Pad) fetch(ctx context.Context) error {
	req, _ := http.NewRequestWithContext(ctx, "GET", releases, nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("GitHub releases: %s", res.Status)
	}
	var rel struct {
		Tag    string `json:"tag_name"`
		Assets []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(res.Body).Decode(&rel); err != nil {
		return err
	}
	p.mu.Lock()
	have := p.version
	p.mu.Unlock()
	if have == rel.Tag && p.cached() {
		return nil
	}
	for _, a := range rel.Assets {
		if !strings.HasSuffix(a.Name, ".html") {
			continue
		}
		req, _ := http.NewRequestWithContext(ctx, "GET", a.URL, nil)
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		defer r.Body.Close()
		if r.StatusCode != 200 {
			return fmt.Errorf("download %s: %s", a.Name, r.Status)
		}
		tmp := filepath.Join(p.dir, "promptpad.html.tmp")
		f, err := os.Create(tmp)
		if err != nil {
			return err
		}
		if _, err := io.Copy(f, r.Body); err != nil {
			f.Close()
			return err
		}
		f.Close()
		if err := os.Rename(tmp, filepath.Join(p.dir, "promptpad.html")); err != nil {
			return err
		}
		_ = os.WriteFile(filepath.Join(p.dir, "version"), []byte(rel.Tag), 0o644)
		p.mu.Lock()
		p.version = rel.Tag
		p.mu.Unlock()
		log.Printf("promptpad %s ready", rel.Tag)
		return nil
	}
	return fmt.Errorf("no .html asset in promptpad %s", rel.Tag)
}

func (p *Pad) cached() bool {
	_, err := os.Stat(filepath.Join(p.dir, "promptpad.html"))
	return err == nil
}

// ServeHTTP serves the cached promptpad page.
func (p *Pad) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !p.cached() {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<body style="font:14px system-ui;background:#0b0e13;color:#aab;padding:40px">Downloading promptpad from GitHub… reload in a moment.<br><small>%s</small><script>setTimeout(()=>location.reload(),4000)</script></body>`, p.Status().Error)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFile(w, r, filepath.Join(p.dir, "promptpad.html"))
}
