// Package server is swarmroom's HTTP API, terminal websockets and embedded web UI.
package server

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"github.com/jthunderbird/swarmroom/internal/update"
	"github.com/jthunderbird/swarmroom/internal/usage"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/jthunderbird/swarmroom/internal/claude"
	"github.com/jthunderbird/swarmroom/internal/config"
	"github.com/jthunderbird/swarmroom/internal/harness"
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
	ag    agentConns
	hp    hiveProxies

	mu        sync.Mutex
	snaps     map[string]claude.Snapshot
	titlesAt  map[string]time.Time
	tools     map[string][]usage.Tool // per host: coding tools installed there and their plan usage
	takeovers map[string]bool         // host|sessionId being taken over
	harn      map[string]harness.Result
	ocAt      map[string]time.Time   // last OpenCode session list per host
	branches  map[string]branchCache // git branch of each session folder, per remote host
	kick      chan struct{}
	uiMu      sync.Mutex
	pwMu      sync.Mutex
	passwords map[string]string // host id -> password used until swarmroom restarts

	upd     *update.Updater
	restart func() // installs a ready update: swarmroom starts again as the new build
}

// SetUpdater lets the UI see and install updates; restart is called after the new build is in place.
func (s *Server) SetUpdater(u *update.Updater, restart func()) { s.upd, s.restart = u, restart }

// allHosts is the configured hosts with any in-memory password filled in.
func (s *Server) allHosts() []hosts.Host {
	hs := s.cfg.AllHosts()
	s.pwMu.Lock()
	defer s.pwMu.Unlock()
	for i := range hs {
		if hs[i].Password == "" {
			hs[i].Password = s.passwords[hs[i].ID]
		}
	}
	return hs
}

// New builds a server and starts polling hosts.
func New(cfg *config.Store, h *hive.Hive, p *pad.Pad) *Server {
	s := &Server{cfg: cfg, terms: term.NewManager(), hive: h, pad: p, snaps: map[string]claude.Snapshot{}, titlesAt: map[string]time.Time{}, tools: map[string][]usage.Tool{}, harn: map[string]harness.Result{}, ocAt: map[string]time.Time{}, branches: map[string]branchCache{}, takeovers: map[string]bool{}, passwords: map[string]string{}, kick: make(chan struct{}, 1)}
	go s.pollLoop()
	go s.toolsLoop()
	return s
}

// Close stops terminals.
func (s *Server) Close() { s.terms.CloseAll() }

// ---- polling ----

func (s *Server) pollLoop() {
	busy := map[string]bool{}
	// A host costs an ssh login per probe when its agent is not connected (Windows OpenSSH cannot
	// share a connection), so such a host is probed every 10 s, and an unreachable one backs off
	// to once a minute instead of every 2.5 s.
	next := map[string]time.Time{}
	fails := map[string]int{}
	var mu sync.Mutex
	tick := time.NewTicker(2500 * time.Millisecond)
	defer tick.Stop()
	for {
		for _, h := range s.allHosts() {
			mu.Lock()
			if busy[h.ID] || time.Now().Before(next[h.ID]) {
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
				snap := claude.Probe(ctx, h, titles, prev, s.agentScript(h))
				cancel()
				if snap.Reachable {
					snap.Sessions = append(snap.Sessions, s.probeHarnesses(h)...)
					claude.SortSessions(snap.Sessions)
					s.setBranches(h, snap.Sessions)
				}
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
				// keep every reachable host's agent connected, so terminals held there are
				// listed (also right after swarmroom restarts) and polls go through it
				if (snap.Reachable || h.Local()) && s.connectedAgent(h.ID) == nil && !agentsOff() {
					_, _ = s.agentFor(h)
				}
				mu.Lock()
				busy[h.ID] = false
				switch {
				case h.Local() || (snap.Reachable && s.connectedAgent(h.ID) != nil):
					fails[h.ID], next[h.ID] = 0, time.Time{}
				case !snap.Reachable:
					fails[h.ID]++
					d := 5 * time.Second << min(fails[h.ID], 4) // 10 s, 20 s, 40 s, 80 s, capped below
					next[h.ID] = time.Now().Add(min(d, time.Minute))
				default:
					fails[h.ID], next[h.ID] = 0, time.Now().Add(10*time.Second)
				}
				mu.Unlock()
			}(h)
		}
		select {
		case <-tick.C:
		case <-s.kick:
		}
	}
}

func nonNil(t []usage.Tool) []usage.Tool {
	if t == nil {
		return []usage.Tool{}
	}
	return t
}

// toolsLoop keeps each host's list of coding tools and their plan usage fresh: this computer's
// directly, a remote host's through its agent (which reads that host's own files).
func (s *Server) toolsLoop() {
	for {
		for _, h := range s.allHosts() {
			go func(h hosts.Host) {
				var t []usage.Tool
				ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
				defer cancel()
				if h.Local() {
					t = usage.Collect(ctx)
				} else if c := s.connectedAgent(h.ID); c != nil {
					var err error
					if t, err = c.Tools(); err != nil {
						return // an older agent without this: keep what we had
					}
				} else {
					return
				}
				s.mu.Lock()
				s.tools[h.ID] = t
				s.mu.Unlock()
			}(h)
		}
		time.Sleep(20 * time.Second)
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
	mux.HandleFunc("GET /api/history", s.history)
	mux.HandleFunc("POST /api/history/resume", s.resumeHistory)
	mux.HandleFunc("POST /api/sessions/rc", s.remoteControl)
	mux.HandleFunc("GET /api/sessions/reply", s.sessionReply)
	mux.HandleFunc("GET /api/fs/list", s.fsList)
	mux.HandleFunc("POST /api/fs/op", s.fsOp)
	mux.HandleFunc("GET /api/fs/get", s.fsGet)
	mux.HandleFunc("PUT /api/fs/put", s.fsPut)
	mux.HandleFunc("POST /api/fs/copy", s.fsCopy)
	mux.HandleFunc("POST /api/terms", s.newTerm)
	mux.HandleFunc("DELETE /api/terms", s.killTerm)
	mux.HandleFunc("GET /api/ws", s.ws)
	mux.HandleFunc("/api/browser/", s.browserAPI)
	mux.HandleFunc("GET /promptpad/api/targets", s.sendTargets)
	mux.HandleFunc("POST /promptpad/api/send", s.sendText)
	mux.HandleFunc("GET /api/hosts/ssh-config", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, append([]string{}, hosts.SSHConfigHosts()...))
	})
	mux.HandleFunc("POST /api/hosts", s.addHost)
	mux.HandleFunc("POST /api/hosts/test", s.testHost)
	mux.HandleFunc("DELETE /api/hosts", s.delHost)
	mux.HandleFunc("PUT /api/settings", s.settings)
	mux.HandleFunc("POST /api/update", s.updateAction)
	mux.HandleFunc("GET /api/ui", s.getUI)
	mux.HandleFunc("PUT /api/ui", s.putUI)
	mux.Handle("/hivewire/", http.StripPrefix("/hivewire", s.hive))
	mux.HandleFunc("/hivewire-at/", s.remoteHive)
	mux.Handle("/promptpad/", http.StripPrefix("/promptpad", s.pad))
	sub, _ := fs.Sub(dist, "dist")
	files := http.FileServerFS(sub)
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/", "/index.html", "/sw.js":
			w.Header().Set("Cache-Control", "no-cache")
		case "/manifest.webmanifest":
			w.Header().Set("Content-Type", "application/manifest+json")
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	}))
	return open(mux)
}

var uiAsset = regexp.MustCompile(`assets/(index-[^"]+\.js)`)

// uiBuild names the page script this swarmroom serves (its file name carries a hash of its
// content). A page loaded from an older swarmroom sees a different name and reloads: an
// installed app's window (a PWA, a phone's) can stay open for days across updates and would
// keep running the old page, while showing the new version number.
func uiBuild() string {
	b, err := dist.ReadFile("dist/index.html")
	if err != nil {
		return ""
	}
	if m := uiAsset.FindSubmatch(b); m != nil {
		return string(m[1])
	}
	return ""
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
	for _, h := range s.allHosts() {
		if h.ID == id {
			return h, true
		}
	}
	return hosts.Host{}, false
}

type hostState struct {
	hosts.Host
	Auth       string `json:"auth"`
	NeedsLogin bool   `json:"needsLogin"`
	Local      bool   `json:"local"`
	claude.Snapshot
	Polled bool `json:"polled"`
	// Tools are the coding tools installed on the host (Claude Code, Codex, ...) and their plan usage.
	Tools []usage.Tool `json:"tools"`
	// ToolsKnown says Tools has been read: an empty list then means no coding tool is installed.
	ToolsKnown bool `json:"toolsKnown"`
	// Agent is true when swarmroom's agent there is connected (remote hivewire needs it).
	Agent bool `json:"agent"`
	// AgentError says the agent there stopped answering (terminals and sessions there hang).
	AgentError string `json:"agentError,omitempty"`
	// AgentPending: swarmroom just started and is still connecting to the agent there, so the
	// terminals it holds are not known yet (a session in one would look like it runs elsewhere).
	AgentPending bool `json:"agentPending,omitempty"`
}

// heldNames names a harness session that has no title of its own (Codex keeps none where
// swarmroom reads; it would show its folder's name) after the name its terminal was started
// with, such as the title of an older session resumed from the sidebar.
func heldNames(ss []claude.Session, terms []term.Info) []claude.Session {
	for i := range ss {
		if ss[i].Harness == "" || ss[i].Held == "" || ss[i].Name != filepath.Base(ss[i].Cwd) {
			continue
		}
		for _, t := range terms {
			if t.ID == ss[i].Held && t.Title != "" {
				ss[i].Name = t.Title
			}
		}
	}
	return ss
}

// withHeld fills in which sessions run in a terminal of swarmroom's agent (m: pid -> terminal).
func withHeld(in []claude.Session, m map[int]string) []claude.Session {
	ss := append([]claude.Session{}, in...) // not nil: it must be [] in the JSON, not null
	for i := range ss {
		ss[i].Held = m[ss[i].PID]
		if ss[i].Held == "" && ss[i].Harness != "" && m[ss[i].PPID] != "" {
			// the agent started a wrapper (a node launcher) that runs the harness: name
			// the session after the agent's process, as the start and takeover replies did
			ss[i].Held = m[ss[i].PPID]
			ss[i].ID = harness.ID(ss[i].Harness, ss[i].PPID)
			ss[i].SessionID = ss[i].ID
		}
	}
	return ss
}

func (s *Server) state(w http.ResponseWriter, r *http.Request) {
	aterms, held := s.agentTerms()
	s.mu.Lock()
	var hs []hostState
	for _, h := range s.allHosts() {
		snap, ok := s.snaps[h.ID]
		if snap.Sessions == nil {
			snap.Sessions = []claude.Session{}
		}
		if m := held[h.ID]; len(m) > 0 {
			snap.Sessions = heldNames(withHeld(snap.Sessions, m), aterms)
		}
		_, toolsKnown := s.tools[h.ID]
		auth := h.Auth()
		h.Password = "" // never sent to the browser
		low := strings.ToLower(snap.Error)
		needs := !snap.Reachable && ok && (strings.Contains(low, "permission denied") || strings.Contains(low, "authentication"))
		pending := !agentsOff() && s.connectedAgent(h.ID) == nil && agentError(h.ID) == "" && (snap.Reachable || h.Local()) && time.Since(serverStart) < 90*time.Second
		hs = append(hs, hostState{AgentPending: pending, Host: h, Auth: auth, NeedsLogin: needs, Local: h.Local(), Snapshot: snap, Polled: ok, Agent: s.connectedAgent(h.ID) != nil, AgentError: agentError(h.ID), Tools: nonNil(s.tools[h.ID]), ToolsKnown: toolsKnown})
	}
	s.mu.Unlock()
	terms := append(s.terms.List(), aterms...)
	sort.Slice(terms, func(i, j int) bool { return terms[i].Started.Before(terms[j].Started) })
	c := s.cfg.Get()
	writeJSON(w, map[string]any{
		"version":  Version,
		"ui":       uiBuild(),
		"hosts":    hs,
		"terms":    terms,
		"hivewire": s.hive.Status(),
		"pad":      s.pad.Status(),
		"settings": map[string]any{"remoteControlDefault": c.RemoteControlDefault, "padSendSubmits": c.PadSendSubmits},
		"update":   s.updateStatus(),
	})
}

var serverStart = time.Now()

func decode(r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(nil, r.Body, 1<<20)
	return json.NewDecoder(r.Body).Decode(v)
}

func (s *Server) newSession(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Host string `json:"host"`
		// Harness is "" or "claude" for Claude Code, else codex, opencode or omp.
		Harness string `json:"harness"`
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
	if req.Harness != "" && req.Harness != "claude" {
		s.newHarnessSession(w, h, req.Harness, req.NewSession)
		return
	}
	if !agentsOff() {
		if _, err := s.agentFor(h); err == nil {
			// an interactive session in the host's agent: we pick its id, so the UI can show it
			// before claude has registered it
			sid := newUUID()
			args, err := req.NewSession.InteractiveArgs(sid)
			if err != nil {
				fail(w, 400, err)
				return
			}
			bin := "claude"
			if h.Local() {
				bin = hosts.ClaudeBin()
			}
			t, err := s.startHeld(h, "claude", sid, req.Name, req.Cwd, append([]string{bin}, args...), 120, 32)
			if err != nil {
				fail(w, 500, err)
				return
			}
			s.poke()
			writeJSON(w, map[string]string{"id": sid, "term": t.ID})
			return
		}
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
		RC              bool // and turn Remote Control on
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
		if x.SessionID == req.SessionID || x.ID == req.SessionID {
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
	if req.RC {
		sess.RC = true // the session comes back up with Remote Control
	}
	if sess.Kind != "background" && sess.Status == "busy" && !req.Force {
		fail(w, 409, errors.New("the session is in the middle of a turn"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	if sess.Harness != "" {
		s.takeOverHarness(ctx, w, h, *sess)
		return
	}
	if sess.Kind != "background" && !agentsOff() {
		if _, err := s.agentFor(h); err == nil {
			t0 := time.Now()
			resume := sess.SessionID
			if !claude.HasTranscript(ctx, h, sess.SessionID) {
				resume = ""
			}
			if err := claude.EndOutside(ctx, h, *sess); err != nil {
				fail(w, 500, err)
				return
			}
			bin := "claude"
			if h.Local() {
				bin = hosts.ClaudeBin()
			}
			t, err := s.startHeld(h, "claude", sess.SessionID, sess.Name, sess.Cwd, append([]string{bin}, claude.InteractiveArgs(*sess, resume)...), 120, 32)
			if err != nil {
				fail(w, 500, err)
				return
			}
			log.Printf("takeover %s into agent: %s", sess.SessionID[:8], time.Since(t0).Round(time.Millisecond))
			s.poke()
			writeJSON(w, map[string]string{"id": sess.ID, "term": t.ID})
			return
		}
	}
	id, err := claude.TakeOver(ctx, h, *sess)
	if err != nil {
		fail(w, 500, err)
		return
	}
	s.poke()
	writeJSON(w, map[string]string{"id": id})
}

// remoteControl turns Remote Control on in a Claude Code session that runs in swarmroom's agent,
// by typing /remote-control into its terminal. Any other session is taken over with Remote
// Control instead (takeover with rc).
func (s *Server) remoteControl(w http.ResponseWriter, r *http.Request) {
	var req struct{ Host, SessionID string }
	if err := decode(r, &req); err != nil {
		fail(w, 400, err)
		return
	}
	s.mu.Lock()
	var sess *claude.Session
	for _, x := range s.snaps[req.Host].Sessions {
		if x.SessionID == req.SessionID || x.ID == req.SessionID {
			x := x
			sess = &x
		}
	}
	s.mu.Unlock()
	if sess == nil || sess.Harness != "" {
		fail(w, 404, errors.New("not a Claude Code session"))
		return
	}
	_, held := s.agentTerms()
	_, aid, ok := splitAgentID(held[req.Host][sess.PID])
	c := s.connectedAgent(req.Host)
	if !ok || c == nil || !sess.Running {
		fail(w, 409, errors.New("the session does not run in swarmroom's agent: take it over with Remote Control instead"))
		return
	}
	if sess.UI == "working" {
		fail(w, 409, errors.New("the session is in the middle of a turn: try again when it finishes"))
		return
	}
	st, err := c.Attach(aid, 0, 0)
	if err != nil {
		fail(w, 500, err)
		return
	}
	_, err = st.Write([]byte("/remote-control\r"))
	time.Sleep(300 * time.Millisecond)
	st.Close()
	if err != nil {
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
	if !agentsOff() {
		if _, err := s.agentFor(h); err == nil {
			s.newHeldTerm(w, h, req.Kind, req.Cwd, req.Session, req.Cols, req.Rows)
			return
		} else {
			log.Printf("agent on %s: %v (terminal runs in swarmroom)", h.ID, err)
		}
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
	t, err := s.terms.Start(term.Info{Host: h.ID, Kind: req.Kind, Session: req.Session, Title: title, Cwd: req.Cwd}, name, args, dir, h.Env(), req.Cols, req.Rows)
	if err != nil {
		fail(w, 500, err)
		return
	}
	writeJSON(w, t.Info)
}

func (s *Server) killTerm(w http.ResponseWriter, r *http.Request) {
	if host, aid, ok := splitAgentID(r.URL.Query().Get("id")); ok {
		if c := s.connectedAgent(host); c != nil {
			_ = c.Kill(aid, r.URL.Query().Get("force") == "1")
		}
		writeJSON(w, map[string]bool{"ok": true})
		return
	}
	s.terms.Kill(r.URL.Query().Get("id"))
	writeJSON(w, map[string]bool{"ok": true})
}

// ws streams a terminal: binary frames carry bytes both ways, text frames carry
// {"type":"resize","cols":N,"rows":N} from the browser.
func (s *Server) ws(w http.ResponseWriter, r *http.Request) {
	if host, aid, ok := splitAgentID(r.URL.Query().Get("id")); ok {
		s.wsHeld(w, r, host, aid)
		return
	}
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

type hostReq struct {
	ID       string `json:"id"`  // existing host (login), else empty
	SSH      string `json:"ssh"` // new host
	Name     string `json:"name"`
	Password string `json:"password"`
	// How to use the password: "key" installs swarmroom's key on the host and forgets the
	// password, "remember" saves it in the config, "session" keeps it in memory only.
	Mode string `json:"mode"`
}

func hostID(dest string) string {
	return strings.ToLower(strings.NewReplacer("@", "-", ":", "-", ".", "-").Replace(dest))
}

func validDest(d string) bool {
	return d != "" && !strings.HasPrefix(d, "-") && !strings.ContainsAny(d, " \t'\"")
}

// testHost tries to log in to a host (new or existing) and says whether a password is needed.
func (s *Server) testHost(w http.ResponseWriter, r *http.Request) {
	var req hostReq
	if err := decode(r, &req); err != nil {
		fail(w, 400, err)
		return
	}
	h, ok := s.host(req.ID)
	if !ok {
		req.SSH = strings.TrimSpace(req.SSH)
		if !validDest(req.SSH) {
			fail(w, 400, errors.New("enter an ssh destination like devbox or user@host"))
			return
		}
		h = hosts.Host{ID: hostID(req.SSH), Name: req.SSH, SSH: req.SSH}
	}
	if req.Password != "" {
		h.Password = req.Password
		h.Key = false
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if !ok {
		hosts.Disconnect(h) // a leftover shared connection would hide that the login fails
	}
	okk, needs, msg := hosts.Check(ctx, h)
	writeJSON(w, map[string]any{"ok": okk, "needsLogin": needs, "error": msg})
}

// addHost adds a new host, or logs in to an existing one, after checking the connection works.
func (s *Server) addHost(w http.ResponseWriter, r *http.Request) {
	var req hostReq
	if err := decode(r, &req); err != nil {
		fail(w, 400, err)
		return
	}
	h, exists := s.host(req.ID)
	if !exists {
		req.SSH = strings.TrimSpace(req.SSH)
		if !validDest(req.SSH) {
			fail(w, 400, errors.New("enter an ssh destination like devbox or user@host"))
			return
		}
		name := req.Name
		if name == "" {
			name = req.SSH
			if i := strings.Index(name, "@"); i >= 0 {
				name = name[i+1:]
			}
		}
		h = hosts.Host{ID: hostID(req.SSH), Name: name, SSH: req.SSH}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	saved := h
	saved.Password = ""
	if req.Password != "" {
		h.Password, h.Key = req.Password, false
		switch req.Mode {
		case "key":
			if err := hosts.InstallKey(ctx, h); err != nil {
				fail(w, 400, err)
				return
			}
			saved.Key = true
			h = saved
		case "remember":
			saved.Key, saved.Password = false, req.Password
		default: // "session"
			saved.Key = false
			s.pwMu.Lock()
			s.passwords[h.ID] = req.Password
			s.pwMu.Unlock()
		}
	}
	hosts.Disconnect(h) // a shared connection may still use the old login
	s.forgetAgent(h.ID)
	if okk, _, msg := hosts.Check(ctx, h); !okk {
		fail(w, 400, errors.New(msg))
		return
	}
	err := s.cfg.Update(func(c *config.Config) {
		for i := range c.Hosts {
			if c.Hosts[i].ID == saved.ID {
				c.Hosts[i] = saved
				return
			}
		}
		c.Hosts = append(c.Hosts, saved)
	})
	if err != nil {
		fail(w, 500, err)
		return
	}
	s.poke()
	writeJSON(w, map[string]string{"id": saved.ID})
}

func (s *Server) delHost(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if h, ok := s.host(id); ok {
		hosts.Disconnect(h)
		s.forgetAgent(h.ID)
	}
	s.pwMu.Lock()
	delete(s.passwords, id)
	s.pwMu.Unlock()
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
		PadSendSubmits       *bool `json:"padSendSubmits"`
	}
	if err := decode(r, &req); err != nil {
		fail(w, 400, err)
		return
	}
	_ = s.cfg.Update(func(c *config.Config) {
		if req.RemoteControlDefault != nil {
			c.RemoteControlDefault = *req.RemoteControlDefault
		}
		if req.PadSendSubmits != nil {
			c.PadSendSubmits = *req.PadSendSubmits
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

func (s *Server) updateStatus() update.Status {
	if s.upd == nil {
		return update.Status{Current: Version}
	}
	return s.upd.Status()
}

// updateAction: {"action":"check"} looks for a new release now; {"action":"install"} puts the
// downloaded one in place and restarts swarmroom (the page reconnects; sessions keep running in
// the agent).
func (s *Server) updateAction(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action string `json:"action"`
	}
	if err := decode(r, &req); err != nil {
		fail(w, 400, err)
		return
	}
	if s.upd == nil || !s.upd.Status().Enabled {
		fail(w, 409, errors.New("this build does not update itself"))
		return
	}
	switch req.Action {
	case "check":
		s.upd.Check()
	case "install":
		if err := s.upd.Apply(); err != nil {
			fail(w, 409, err)
			return
		}
		log.Printf("update: installed; restarting")
		if s.restart != nil {
			go func() { time.Sleep(300 * time.Millisecond); s.restart() }()
		}
	default:
		fail(w, 400, errors.New("unknown action"))
		return
	}
	writeJSON(w, s.upd.Status())
}
