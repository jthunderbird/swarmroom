// Package server is swarmroom's HTTP API, terminal websockets and embedded web UI.
package server

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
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

	mu        sync.Mutex
	snaps     map[string]claude.Snapshot
	titlesAt  map[string]time.Time
	takeovers map[string]bool // host|sessionId being taken over
	kick      chan struct{}
	uiMu      sync.Mutex
}

// New builds a server and starts polling hosts.
func New(cfg *config.Store, h *hive.Hive, p *pad.Pad) *Server {
	s := &Server{cfg: cfg, terms: term.NewManager(), hive: h, pad: p, snaps: map[string]claude.Snapshot{}, titlesAt: map[string]time.Time{}, takeovers: map[string]bool{}, kick: make(chan struct{}, 1)}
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
				// Titles are read from transcripts: always cheap locally (cached by file size),
				// every 20 s over ssh.
				s.mu.Lock()
				prev := s.snaps[h.ID].Titles
				titles := h.Local() || prev == nil || time.Since(s.titlesAt[h.ID]) > 20*time.Second
				s.mu.Unlock()
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				snap := claude.Probe(ctx, h, titles, prev)
				cancel()
				s.mu.Lock()
				if titles && snap.Reachable {
					s.titlesAt[h.ID] = time.Now()
				}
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
	mux.HandleFunc("POST /api/sessions/takeover", s.takeOver)
	mux.HandleFunc("POST /api/terms", s.newTerm)
	mux.HandleFunc("DELETE /api/terms", s.killTerm)
	mux.HandleFunc("GET /api/ws", s.ws)
	mux.HandleFunc("GET /api/hosts/ssh-config", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, hosts.SSHConfigHosts()) })
	mux.HandleFunc("POST /api/hosts", s.addHost)
	mux.HandleFunc("DELETE /api/hosts", s.delHost)
	mux.HandleFunc("PUT /api/settings", s.settings)
	mux.HandleFunc("GET /api/ui", s.getUI)
	mux.HandleFunc("PUT /api/ui", s.putUI)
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
	return open(mux)
}

// open allows any origin. swarmroom has no login yet (a login page is planned); it is meant
// to be opened from other machines, so access is controlled by who can reach the port.
func open(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("X-Swarmroom", Version)
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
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

func (s *Server) takeOver(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Host, SessionID string
		Force           bool // take over even in the middle of a turn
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
	key := req.Host + "|" + req.SessionID
	s.mu.Lock()
	var sess *claude.Session
	for _, x := range s.snaps[h.ID].Sessions {
		if x.SessionID == req.SessionID {
			x := x
			sess = &x
		}
	}
	busy := s.takeovers[key]
	if sess != nil && !busy {
		s.takeovers[key] = true
	}
	s.mu.Unlock()
	if sess == nil {
		fail(w, 404, errors.New("session not found"))
		return
	}
	if busy {
		fail(w, 409, errors.New("already taking this session over"))
		return
	}
	defer func() { s.mu.Lock(); delete(s.takeovers, key); s.mu.Unlock() }()
	if sess.Kind != "background" && sess.Status == "busy" && !req.Force {
		fail(w, 409, errors.New("the session is in the middle of a turn"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	id, err := claude.TakeOver(ctx, h, *sess)
	if err != nil {
		fail(w, 500, err)
		return
	}
	s.poke()
	writeJSON(w, map[string]string{"id": id})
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
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true}) // any origin, like the API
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

// The UI's own state (each session's workspace: its splits, terminals and panes) is kept here
// rather than in one browser, so it survives restarts and is the same on every device. It is an
// opaque JSON document owned by the web UI.
func (s *Server) uiPath() string { return filepath.Join(config.Dir(), "ui.json") }

func (s *Server) getUI(w http.ResponseWriter, r *http.Request) {
	s.uiMu.Lock()
	b, err := os.ReadFile(s.uiPath())
	s.uiMu.Unlock()
	if err != nil {
		b = []byte("{}")
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(b)
}

func (s *Server) putUI(w http.ResponseWriter, r *http.Request) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
	if err != nil || !json.Valid(b) {
		fail(w, 400, errors.New("expected a JSON document"))
		return
	}
	s.uiMu.Lock()
	defer s.uiMu.Unlock()
	tmp := s.uiPath() + ".tmp"
	if err := os.MkdirAll(filepath.Dir(tmp), 0o700); err == nil {
		if err = os.WriteFile(tmp, b, 0o600); err == nil {
			err = os.Rename(tmp, s.uiPath())
		}
		if err != nil {
			fail(w, 500, err)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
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
