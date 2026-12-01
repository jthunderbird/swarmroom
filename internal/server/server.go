// Package server is swarmroom's HTTP API, terminal websockets and embedded web UI.
package server

import (
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/jthunderbird/swarmroom/internal/claude"
	"github.com/jthunderbird/swarmroom/internal/config"
	"github.com/jthunderbird/swarmroom/internal/hive"
	"github.com/jthunderbird/swarmroom/internal/hosts"
	"github.com/jthunderbird/swarmroom/internal/pad"
	"github.com/jthunderbird/swarmroom/internal/term"
)

//go:embed all:dist
var dist embed.FS

// Version is set at build time.
var Version = "dev"

// Server ties everything together.
type Server struct {
	cfg   *config.Store
	terms *term.Manager
	hive  *hive.Hive
	pad   *pad.Pad

	mu    sync.Mutex
	snaps map[string]claude.Snapshot
	kick  chan struct{}
}

// New builds a server and starts polling hosts.
func New(cfg *config.Store, h *hive.Hive, p *pad.Pad) *Server {
	s := &Server{cfg: cfg, terms: term.NewManager(), hive: h, pad: p, snaps: map[string]claude.Snapshot{}, kick: make(chan struct{}, 1)}
	go s.pollLoop()
	return s
}

// Close stops terminals.
func (s *Server) Close() { s.terms.CloseAll() }

// ---- polling ----

func (s *Server) pollLoop() {
	busy := map[string]bool{}
	var mu sync.Mutex
	tick := time.NewTicker(2500 * time.Millisecond)
	defer tick.Stop()
	for {
		for _, h := range s.cfg.AllHosts() {
			mu.Lock()
			if busy[h.ID] {
				mu.Unlock()
				continue
			}
			busy[h.ID] = true
			mu.Unlock()
			go func(h hosts.Host) {
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				snap := claude.Probe(ctx, h)
				cancel()
				s.mu.Lock()
				if !snap.Reachable {
					// keep the last known sessions, marked offline
					prev := s.snaps[h.ID]
					for _, x := range prev.Sessions {
						if x.Running {
							x.UI = "offline"
							x.RC = false
							snap.Sessions = append(snap.Sessions, x)
						}
					}
				}
				s.snaps[h.ID] = snap
				s.mu.Unlock()
				mu.Lock()
				busy[h.ID] = false
				mu.Unlock()
			}(h)
		}
		select {
		case <-tick.C:
		case <-s.kick:
		}
	}
}

func (s *Server) poke() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// ---- HTTP ----

// Handler returns the full HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/state", s.state)
	mux.HandleFunc("POST /api/sessions", s.newSession)
	mux.HandleFunc("POST /api/sessions/action", s.sessionAction)
	mux.HandleFunc("POST /api/terms", s.newTerm)
	mux.HandleFunc("DELETE /api/terms", s.killTerm)
	mux.HandleFunc("GET /api/ws", s.ws)
	mux.HandleFunc("GET /api/hosts/ssh-config", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, hosts.SSHConfigHosts()) })
	mux.HandleFunc("POST /api/hosts", s.addHost)
	mux.HandleFunc("DELETE /api/hosts", s.delHost)
	mux.HandleFunc("PUT /api/settings", s.settings)
	mux.Handle("/hivewire/", http.StripPrefix("/hivewire", s.hive))
	mux.Handle("/promptpad/", http.StripPrefix("/promptpad", s.pad))
	sub, _ := fs.Sub(dist, "dist")
	files := http.FileServerFS(sub)
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" || r.URL.Path == "/index.html" {
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	}))
	return s.auth(mux)
}

const cookie = "swarmroom_token"

// auth requires the token (from ?token= once, then a cookie) on every request.
func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		want := []byte(s.cfg.Get().Token)
		if t := r.URL.Query().Get("token"); t != "" {
			if subtle.ConstantTimeCompare([]byte(t), want) == 1 {
				http.SetCookie(w, &http.Cookie{Name: cookie, Value: t, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 400 * 24 * 3600})
				q := r.URL.Query()
				q.Del("token")
				r.URL.RawQuery = q.Encode()
				http.Redirect(w, r, r.URL.String(), http.StatusSeeOther)
				return
			}
		}
		if c, err := r.Cookie(cookie); err == nil && subtle.ConstantTimeCompare([]byte(c.Value), want) == 1 {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`<body style="font:14px system-ui;background:#0b0e13;color:#aab;padding:40px"><h3 style="color:#e8eaef">swarmroom</h3>Open the link swarmroom printed when it started (it ends in <code>?token=…</code>).</body>`))
	})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

func (s *Server) host(id string) (hosts.Host, bool) {
	for _, h := range s.cfg.AllHosts() {
		if h.ID == id {
			return h, true
		}
	}
	return hosts.Host{}, false
}

type hostState struct {
	hosts.Host
	Local bool `json:"local"`
	claude.Snapshot
	Polled bool `json:"polled"`
}

func (s *Server) state(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	var hs []hostState
	for _, h := range s.cfg.AllHosts() {
		snap, ok := s.snaps[h.ID]
		if snap.Sessions == nil {
			snap.Sessions = []claude.Session{}
		}
		hs = append(hs, hostState{Host: h, Local: h.Local(), Snapshot: snap, Polled: ok})
	}
	s.mu.Unlock()
	terms := s.terms.List()
	sort.Slice(terms, func(i, j int) bool { return terms[i].Started.Before(terms[j].Started) })
	c := s.cfg.Get()
	writeJSON(w, map[string]any{
		"version":  Version,
		"hosts":    hs,
		"terms":    terms,
		"hivewire": s.hive.Status(),
		"pad":      s.pad.Status(),
		"settings": map[string]any{"remoteControlDefault": c.RemoteControlDefault},
	})
}

func decode(r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(nil, r.Body, 1<<20)
	return json.NewDecoder(r.Body).Decode(v)
}

func (s *Server) newSession(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Host string `json:"host"`
		claude.NewSession
	}
	if err := decode(r, &req); err != nil {
		fail(w, 400, err)
		return
	}
	h, ok := s.host(req.Host)
	if !ok {
		fail(w, 404, errors.New("unknown host"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	id, err := claude.Start(ctx, h, req.NewSession)
	if err != nil {
		fail(w, 500, err)
		return
	}
	s.poke()
	writeJSON(w, map[string]string{"id": id})
}

func (s *Server) sessionAction(w http.ResponseWriter, r *http.Request) {
	var req struct{ Host, ID, Verb string }
	if err := decode(r, &req); err != nil {
		fail(w, 400, err)
		return
	}
	h, ok := s.host(req.Host)
	if !ok {
		fail(w, 404, errors.New("unknown host"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	if err := claude.Action(ctx, h, req.Verb, req.ID); err != nil {
		fail(w, 500, err)
		return
	}
	s.poke()
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) newTerm(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Host, Kind, Cwd, Session string
		Cols, Rows               int
	}
	if err := decode(r, &req); err != nil {
		fail(w, 400, err)
		return
	}
	h, ok := s.host(req.Host)
	if !ok {
		fail(w, 404, errors.New("unknown host"))
		return
	}
	if req.Kind != "shell" && req.Kind != "attach" {
		fail(w, 400, errors.New("kind must be shell or attach"))
		return
	}
	if req.Kind == "attach" {
		if t := s.terms.FindAttach(h.ID, req.Session); t != nil {
			writeJSON(w, t.Info)
			return
		}
	}
	name, args, dir := h.TermCommand(req.Kind, req.Cwd, req.Session)
	if h.Local() && req.Kind == "shell" && req.Cwd != "" {
		dir = req.Cwd
	}
	title := h.Name
	if req.Kind == "attach" {
		title = req.Session
	}
	t, err := s.terms.Start(term.Info{Host: h.ID, Kind: req.Kind, Session: req.Session, Title: title, Cwd: req.Cwd}, name, args, dir, req.Cols, req.Rows)
	if err != nil {
		fail(w, 500, err)
		return
	}
	writeJSON(w, t.Info)
}

func (s *Server) killTerm(w http.ResponseWriter, r *http.Request) {
	s.terms.Kill(r.URL.Query().Get("id"))
	writeJSON(w, map[string]bool{"ok": true})
}

// ws streams a terminal: binary frames carry bytes both ways, text frames carry
// {"type":"resize","cols":N,"rows":N} from the browser.
func (s *Server) ws(w http.ResponseWriter, r *http.Request) {
	t := s.terms.Get(r.URL.Query().Get("id"))
	if t == nil {
		http.Error(w, "no such terminal", 404)
		return
	}
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	c.SetReadLimit(1 << 20)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	snap, ch := t.Subscribe()
	defer t.Unsubscribe(ch)
	if len(snap) > 0 {
		if err := c.Write(ctx, websocket.MessageBinary, snap); err != nil {
			return
		}
	}
	go func() {
		defer cancel()
		for {
			typ, data, err := c.Read(ctx)
			if err != nil {
				return
			}
			if typ == websocket.MessageBinary {
				t.Write(data)
				continue
			}
			var m struct {
				Type       string
				Cols, Rows int
				Data       string
			}
			if json.Unmarshal(data, &m) == nil {
				switch m.Type {
				case "resize":
					t.Resize(m.Cols, m.Rows)
				case "input":
					t.Write([]byte(m.Data))
				}
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			c.Close(websocket.StatusNormalClosure, "")
			return
		case b, ok := <-ch:
			if !ok {
				c.Close(websocket.StatusNormalClosure, "exited")
				return
			}
			if err := c.Write(ctx, websocket.MessageBinary, b); err != nil {
				return
			}
		}
	}
}

func (s *Server) addHost(w http.ResponseWriter, r *http.Request) {
	var req struct{ Name, SSH string }
	if err := decode(r, &req); err != nil {
		fail(w, 400, err)
		return
	}
	req.SSH = strings.TrimSpace(req.SSH)
	if req.SSH == "" || strings.HasPrefix(req.SSH, "-") || strings.ContainsAny(req.SSH, " \t'\"") {
		fail(w, 400, errors.New("enter an ssh destination like devbox or user@host"))
		return
	}
	if req.Name == "" {
		req.Name = req.SSH
		if i := strings.Index(req.Name, "@"); i >= 0 {
			req.Name = req.Name[i+1:]
		}
	}
	id := strings.ToLower(strings.NewReplacer("@", "-", ":", "-", ".", "-").Replace(req.SSH))
	err := s.cfg.Update(func(c *config.Config) {
		for _, h := range c.Hosts {
			if h.ID == id {
				return
			}
		}
		c.Hosts = append(c.Hosts, hosts.Host{ID: id, Name: req.Name, SSH: req.SSH})
	})
	if err != nil {
		fail(w, 500, err)
		return
	}
	s.poke()
	writeJSON(w, map[string]string{"id": id})
}

func (s *Server) delHost(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	_ = s.cfg.Update(func(c *config.Config) {
		out := c.Hosts[:0]
		for _, h := range c.Hosts {
			if h.ID != id {
				out = append(out, h)
			}
		}
		c.Hosts = out
	})
	s.mu.Lock()
	delete(s.snaps, id)
	s.mu.Unlock()
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) settings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RemoteControlDefault *bool `json:"remoteControlDefault"`
	}
	if err := decode(r, &req); err != nil {
		fail(w, 400, err)
		return
	}
	_ = s.cfg.Update(func(c *config.Config) {
		if req.RemoteControlDefault != nil {
			c.RemoteControlDefault = *req.RemoteControlDefault
		}
	})
	writeJSON(w, map[string]bool{"ok": true})
}

// LogRequests wraps h with simple error logging (kept quiet by default).
func LogRequests(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				log.Printf("panic %s %s: %v", r.Method, r.URL.Path, v)
				http.Error(w, "internal error", 500)
			}
		}()
		h.ServeHTTP(w, r)
	})
}
