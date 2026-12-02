// Package pad serves promptpad (https://github.com/jthunderbird/promptpad) inside swarmroom.
//
// promptpad's single-file web build is compiled into the binary (`make promptpad` downloads the
// latest release into bundle/ before the build). swarmroom loads it with ?host=1, which makes
// promptpad keep its workspaces as real files on this machine (api/file, api/sig), so a loaded
// workspace survives restarts and is the same on every device. promptpad's own browser settings
// (GitHub sign-in, sync state, preferences) are mirrored here too (api/kv) by a small script
// added to the page.
package pad

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

//go:embed all:bundle
var bundle embed.FS

var (
	page, _     = bundle.ReadFile("bundle/promptpad.html")
	versionB, _ = bundle.ReadFile("bundle/VERSION")
	version     = string(versionB)
)

// Status is shown in the UI.
type Status struct {
	Version string `json:"version,omitempty"`
	Error   string `json:"error,omitempty"`
}

// Pad serves the embedded promptpad page and its storage.
type Pad struct {
	dir string // workspace files and kv.json
	mu  sync.Mutex

	leaseMu sync.Mutex
	leases  map[string]lease
}

// lease: which promptpad window syncs a GitHub-linked workspace (see Pad.lease).
type lease struct {
	id    string
	until time.Time
}

// leaseTTL: the holder renews on every sync (at least every 15 s while it runs, about once a minute
// in a background browser tab); a window that closed without giving it up loses it after this.
const leaseTTL = 75 * time.Second

// New returns the embedded promptpad keeping its files in dir.
func New(dir string) *Pad {
	_ = os.MkdirAll(dir, 0o700)
	return &Pad{dir: dir}
}

// Status reports the bundled promptpad version.
func (p *Pad) Status() Status {
	if len(page) < 1000 {
		return Status{Error: "promptpad is not bundled in this build (run make promptpad)"}
	}
	return Status{Version: strings.TrimSpace(version)}
}

// ServeHTTP serves promptpad; mount it with the /promptpad prefix stripped.
func (p *Pad) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/api/file":
		p.file(w, r)
	case "/api/sig":
		p.sig(w, r)
	case "/api/kv":
		p.kv(w, r)
	case "/api/lease":
		p.lease(w, r)
	case "/api/ghpost":
		ghPost(w, r)
	default:
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		if r.URL.Query().Has("host") {
			_, _ = w.Write(withShim(page))
			return
		}
		_, _ = w.Write(page)
	}
}

// resolve maps a promptpad host path (relative, forward slashes) into the storage folder.
func (p *Pad) resolve(rel string) (string, error) {
	rel = filepath.FromSlash(strings.TrimSpace(rel))
	if rel == "" || filepath.IsAbs(rel) || strings.HasPrefix(filepath.Clean(rel), "..") || strings.Contains(rel, ":") {
		return "", errors.New("bad path")
	}
	return filepath.Join(p.dir, "files", filepath.Clean(rel)), nil
}

func sigOf(st os.FileInfo) string { return fmt.Sprintf("%d:%d", st.ModTime().UnixNano(), st.Size()) }

func (p *Pad) file(w http.ResponseWriter, r *http.Request) {
	path, err := p.resolve(r.URL.Query().Get("path"))
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	switch r.Method {
	case http.MethodGet:
		b, err := os.ReadFile(path)
		if err != nil {
			http.Error(w, "not found", 404)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(b)
	case http.MethodPut:
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<20))
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		if err := writeAtomic(path, b); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		st, _ := os.Stat(path)
		_, _ = w.Write([]byte(sigOf(st)))
	default:
		http.Error(w, "method", 405)
	}
}

func (p *Pad) sig(w http.ResponseWriter, r *http.Request) {
	path, err := p.resolve(r.URL.Query().Get("path"))
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	st, err := os.Stat(path)
	if err != nil {
		http.Error(w, "not found", 404)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(sigOf(st)))
}

// kv stores promptpad's localStorage entries (keys starting with "promptpad.").
func (p *Pad) kv(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	file := filepath.Join(p.dir, "kv.json")
	m := map[string]string{}
	if b, err := os.ReadFile(file); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	if r.Method == http.MethodGet {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(m)
		return
	}
	key := r.URL.Query().Get("key")
	if !strings.HasPrefix(key, "promptpad.") {
		http.Error(w, "bad key", 400)
		return
	}
	switch r.Method {
	case http.MethodPut:
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<20))
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		m[key] = string(b)
	case http.MethodDelete:
		delete(m, key)
	default:
		http.Error(w, "method", 405)
		return
	}
	b, _ := json.Marshal(m)
	if err := writeAtomic(file, b); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// lease hands out which promptpad window syncs a GitHub-linked workspace with GitHub. Every window
// on this host (a pane per workspace, browser tabs, other devices) edits the same file, so only one
// may sync it: two would each merge against their own base and turn a paragraph that one pushed
// half-typed into a conflict in the other. POST ?key=&id= answers "held" (this window syncs; the
// lease is renewed) or "other"; &release=1 gives it up.
func (p *Pad) lease(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", 405)
		return
	}
	q := r.URL.Query()
	key, id := q.Get("key"), q.Get("id")
	if key == "" || id == "" {
		http.Error(w, "key and id", 400)
		return
	}
	p.leaseMu.Lock()
	defer p.leaseMu.Unlock()
	if p.leases == nil {
		p.leases = map[string]lease{}
	}
	now := time.Now()
	cur, ok := p.leases[key]
	w.Header().Set("Cache-Control", "no-store")
	if q.Has("release") {
		if ok && cur.id == id {
			delete(p.leases, key)
		}
		_, _ = w.Write([]byte("other"))
		return
	}
	if ok && cur.id != id && now.Before(cur.until) {
		_, _ = w.Write([]byte("other"))
		return
	}
	p.leases[key] = lease{id: id, until: now.Add(leaseTTL)}
	_, _ = w.Write([]byte("held"))
}

// ghPost makes promptpad's GitHub sign-in (OAuth device flow) requests for it: those two
// endpoints refuse requests from browsers. Only those endpoints, over https, are allowed.
func ghPost(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", 405)
		return
	}
	var req struct{ URL, Body string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	u, err := url.Parse(req.URL)
	if err != nil || u.Scheme != "https" || (u.Path != "/login/device/code" && u.Path != "/login/oauth/access_token") || u.User != nil {
		http.Error(w, "only GitHub's sign-in endpoints are allowed", 400)
		return
	}
	out, err := http.NewRequestWithContext(r.Context(), http.MethodPost, u.String(), strings.NewReader(req.Body))
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	out.Header.Set("Content-Type", "application/json")
	out.Header.Set("Accept", "application/json")
	res, err := http.DefaultClient.Do(out)
	if err != nil {
		http.Error(w, "cannot reach GitHub: "+err.Error(), 502)
		return
	}
	defer res.Body.Close()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(res.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(res.Body, 1<<20))
}

func writeAtomic(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// shim restores promptpad's settings from swarmroom before promptpad starts, and mirrors every
// later change back. The unsaved-workspace recovery copy stays per browser: with ?host=1 the
// workspace is always a file here anyway.
const shim = `<script>(function(){var P='promptpad.',SKIP={'promptpad.recovery':1};
function put(k,v){try{fetch('api/kv?key='+encodeURIComponent(k),{method:v===null?'DELETE':'PUT',body:v===null?undefined:v,keepalive:true})}catch(e){}}
var m={};try{var x=new XMLHttpRequest();x.open('GET','api/kv',false);x.send();if(x.status===200)m=JSON.parse(x.responseText||'{}')}catch(e){}
try{for(var i=localStorage.length-1;i>=0;i--){var k=localStorage.key(i);if(k&&k.indexOf(P)===0&&!SKIP[k]&&!(k in m))put(k,localStorage.getItem(k))}
for(var k2 in m)localStorage.setItem(k2,m[k2])}catch(e){}
var set=Storage.prototype.setItem,rem=Storage.prototype.removeItem;
Storage.prototype.setItem=function(k,v){set.call(this,k,v);if(this===localStorage&&String(k).indexOf(P)===0&&!SKIP[k])put(k,String(v))};
Storage.prototype.removeItem=function(k){rem.call(this,k);if(this===localStorage&&String(k).indexOf(P)===0&&!SKIP[k])put(k,null)};})();</script>`

func withShim(b []byte) []byte {
	if i := bytes.Index(b, []byte("<head>")); i >= 0 {
		out := append([]byte{}, b[:i+6]...)
		out = append(out, shim...)
		return append(out, b[i+6:]...)
	}
	return append([]byte(shim), b...)
}
