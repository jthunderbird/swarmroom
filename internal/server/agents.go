package server

// Terminals held by swarmroom's agent (internal/agent). Each host gets one agent: this
// computer's is this same binary run as a detached daemon; a remote host's is the
// swarmroom-agent build embedded in this release, copied to ~/.swarmroom/bin/<version>/ over
// ssh on first use and reached with `ssh host … agent stdio`. Terminals there survive
// swarmroom restarts and network drops. Their ids are "a.<host>.<agent id>".
//
// An agent of another version is upgraded in place when swarmroom connects. When a host has
// no agent (Windows here, or a remote OS without a bundled agent), swarmroom falls back to
// terminals in its own process and background sessions, as before.

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jthunderbird/swarmroom/internal/update"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/jthunderbird/swarmroom/internal/agent"
	"github.com/jthunderbird/swarmroom/internal/config"
	"github.com/jthunderbird/swarmroom/internal/hosts"
	"github.com/jthunderbird/swarmroom/internal/term"
)

type agentConn struct {
	mu      sync.Mutex // serializes dialing this host
	c       *agent.Client
	err     error
	tried   time.Time
	version string
	// live is c, readable without waiting for a dial in progress (which can take a while
	// on a slow host)
	live atomic.Pointer[agent.Client]
}

type agentConns struct {
	mu sync.Mutex
	m  map[string]*agentConn
}

func (s *Server) agentSlot(id string) *agentConn {
	s.ag.mu.Lock()
	defer s.ag.mu.Unlock()
	if s.ag.m == nil {
		s.ag.m = map[string]*agentConn{}
	}
	if s.ag.m[id] == nil {
		s.ag.m[id] = &agentConn{}
	}
	return s.ag.m[id]
}

func agentsOff() bool { return os.Getenv("SWARMROOM_NO_AGENT") != "" }

// agentFor returns h's agent, connecting (and deploying or upgrading it) if needed. After a
// failure it waits 30 s before trying again, so a host without an agent costs nothing.
func (s *Server) agentFor(h hosts.Host) (*agent.Client, error) {
	if agentsOff() {
		return nil, errors.New("agents are turned off (--no-agent)")
	}
	slot := s.agentSlot(h.ID)
	slot.mu.Lock()
	defer slot.mu.Unlock()
	if slot.c != nil && !slot.c.Closed() {
		return slot.c, nil
	}
	if slot.err != nil && time.Since(slot.tried) < 30*time.Second {
		return nil, slot.err
	}
	slot.tried = time.Now()
	t0 := time.Now()
	c, ver, err := connectAgent(h)
	slot.c, slot.err, slot.version = c, err, ver
	slot.live.Store(c)
	if err != nil {
		log.Printf("agent on %s: %v", h.ID, err)
		return nil, err
	}
	log.Printf("agent %s on %s connected in %s", ver, h.ID, time.Since(t0).Round(time.Millisecond))
	return c, nil
}

// connectedAgent returns a host's agent only if it is already connected.
func (s *Server) connectedAgent(id string) *agent.Client {
	if c := s.agentSlot(id).live.Load(); c != nil && !c.Closed() {
		return c
	}
	return nil
}

// forgetAgent drops a host's connection (its login changed, or it was removed).
func (s *Server) forgetAgent(id string) {
	slot := s.agentSlot(id)
	slot.mu.Lock()
	defer slot.mu.Unlock()
	if slot.c != nil {
		slot.c.Close()
	}
	slot.c, slot.err = nil, nil
	slot.live.Store(nil)
}

// connectAgent connects to h's agent, starting it and bringing it to this build's version.
func connectAgent(h hosts.Host) (*agent.Client, string, error) {
	if h.Local() {
		want := agent.SelfVersion()
		self, err := os.Executable()
		if err != nil {
			return nil, "", err
		}
		return dialAndUpgrade(agent.DialLocal, want, self)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	out, err := h.Script(ctx, "uname -sm").Output()
	if err != nil {
		// ssh says why on stderr (host key changed, refused, timed out): "exit status 255" alone does not
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(bytes.TrimSpace(ee.Stderr)) > 0 {
			return nil, "", fmt.Errorf("ssh: %s (%v)", strings.TrimSpace(string(ee.Stderr)), err)
		}
		return nil, "", fmt.Errorf("ssh: %v", err)
	}
	goos, goarch := platformOf(strings.TrimSpace(string(out)))
	bin, ver, ok := agent.Bundled(goos, goarch)
	if !ok && goos == runtime.GOOS && goarch == runtime.GOARCH && runtime.GOOS != "windows" {
		// a development build without bundled agents: the same OS can run this binary itself
		self, _ := os.Executable()
		if bin, err = os.ReadFile(self); err == nil {
			ver, ok = agent.SelfVersion(), true
		}
	}
	if !ok {
		return nil, "", fmt.Errorf("no agent for %q in this build", strings.TrimSpace(string(out)))
	}
	dir := ".swarmroom/bin/" + ver
	path := dir + "/swarmroom-agent"
	if h.Script(ctx, `test -x "$HOME"/`+path).Run() != nil {
		t0 := time.Now()
		cp := h.Script(ctx, `mkdir -p "$HOME"/`+dir+` && cat > "$HOME"/`+path+`.tmp && chmod 700 "$HOME"/`+path+`.tmp && mv "$HOME"/`+path+`.tmp "$HOME"/`+path)
		cp.Stdin = bytes.NewReader(bin)
		hosts.NoWindow(cp)
		if o, err := cp.CombinedOutput(); err != nil {
			return nil, "", fmt.Errorf("copy agent: %v %s", err, strings.TrimSpace(string(o)))
		}
		log.Printf("agent %s copied to %s in %s", ver, h.ID, time.Since(t0).Round(time.Millisecond))
		// keep only this version and the previous one around
		_ = h.Script(ctx, `cd "$HOME"/.swarmroom/bin 2>/dev/null && ls -t | tail -n +3 | while read d; do [ "$d" != `+hosts.Quote(ver)+` ] && rm -rf -- "$d"; done; true`).Run()
	}
	dial := func() (*agent.Client, error) {
		cmd := h.Script(context.Background(), `exec "$HOME"/`+path+` agent stdio`)
		hosts.NoWindow(cmd)
		return agent.DialCmd(cmd)
	}
	return dialAndUpgrade(dial, ver, "$HOME/"+path)
}

// dialAndUpgrade connects, and if the agent runs another version, upgrades it in place to bin
// (its terminals stay alive) and connects again.
func dialAndUpgrade(dial func() (*agent.Client, error), want, bin string) (*agent.Client, string, error) {
	c, err := dial()
	if err != nil {
		return nil, "", err
	}
	hi, err := c.Hello()
	if err != nil {
		c.Close()
		return nil, "", fmt.Errorf("agent hello: %v", err)
	}
	if !shouldUpgrade(hi, want, agent.Release) {
		return c, hi.Version, nil
	}
	if stuckUpgrade(hi) {
		// Its upgrade code waits on itself forever and freezes every terminal. Never ask it to
		// upgrade: replace it only when it holds nothing (a fresh agent of this build starts on
		// the next connect); otherwise keep using it until its terminals have ended.
		l, err := c.List()
		busy := err != nil
		for _, i := range l {
			busy = busy || i.Alive
		}
		if busy {
			log.Printf("agent %s (%s) cannot be upgraded in place; it keeps running until its terminals end", hi.Version, hi.Release)
			return c, hi.Version, nil
		}
		log.Printf("agent %s (%s) holds no terminals: restarting it as %s", hi.Version, hi.Release, want)
		_ = c.Shutdown()
		c.Close()
		for i := 0; i < 50; i++ {
			time.Sleep(100 * time.Millisecond)
			if c, err = dial(); err != nil {
				continue
			}
			if hi, err = c.Hello(); err == nil && !stuckUpgrade(hi) {
				return c, hi.Version, nil
			}
			c.Close()
		}
		return nil, "", fmt.Errorf("agent did not come back after restarting: %v", err)
	}
	if strings.HasPrefix(bin, "$HOME/") {
		// the agent resolves paths itself; give it an absolute one
		r, err := c.Run([]string{"sh", "-c", `printf %s "$HOME"`}, "", 10*time.Second)
		if err != nil {
			c.Close()
			return nil, "", err
		}
		bin = r.Stdout + bin[len("$HOME"):]
	}
	log.Printf("agent: upgrading %s to %s", hi.Version, want)
	_ = c.Upgrade(bin)
	c.Close()
	for i := 0; i < 50; i++ {
		time.Sleep(100 * time.Millisecond)
		c, err = dial()
		if err != nil {
			continue
		}
		if hi, err = c.Hello(); err == nil {
			return c, hi.Version, nil
		}
		c.Close()
	}
	return nil, "", fmt.Errorf("agent did not come back after upgrading: %v", err)
}

// shouldUpgrade decides whether to replace a running agent with this build's. Several swarmrooms
// can share one agent (this computer's own, and other computers reaching it over ssh), and the
// full swarmroom binary and the bundled agent of one release hash differently. Upgrading on any
// difference made two of them swap the agent back and forth on every connect, dropping every
// terminal's viewers each time. So: same release, or the agent is newer: keep it (the protocol
// only grows). Only an older agent, one from before releases were reported, or a development
// build is replaced.
func shouldUpgrade(hi agent.Hello, want, release string) bool {
	if hi.Version == want || !hi.Upgrade {
		return false
	}
	dev := func(r string) bool { return r == "" || r == "dev" || strings.Contains(r, "dirty") }
	if hi.Release == "" || dev(release) || dev(hi.Release) {
		return true
	}
	return compareRelease(hi.Release, release) < 0
}

// stuckUpgrade: Linux and macOS agents of v0.0.13 and v0.0.14 deadlock when asked to upgrade
// in place (they close the browser pane's browser while holding their own lock).
func stuckUpgrade(hi agent.Hello) bool {
	if hi.OS == "windows" {
		return false // Windows agents upgrade by exiting when idle, which never had the bug
	}
	r := strings.SplitN(hi.Release, "-", 2)[0]
	return r == "v0.0.13" || r == "v0.0.14"
}

// compareRelease orders release strings like v0.0.12 or v0.0.12-3-gabcdef (git describe).
func compareRelease(a, b string) int { return update.Compare(a, b) }

func platformOf(uname string) (goos, goarch string) {
	f := strings.Fields(uname)
	if len(f) < 2 {
		return "", ""
	}
	goos = strings.ToLower(f[0])
	switch f[1] {
	case "x86_64", "amd64":
		goarch = "amd64"
	case "aarch64", "arm64":
		goarch = "arm64"
	default:
		goarch = f[1]
	}
	return goos, goarch
}

// agentScript runs a probe script through h's agent (no new ssh connection per poll), or
// returns ok=false when the host has no connected agent.
func (s *Server) agentScript(h hosts.Host) func(ctx context.Context, script string) ([]byte, error) {
	if h.Local() {
		return nil
	}
	c := s.connectedAgent(h.ID)
	if c == nil {
		return nil
	}
	return func(ctx context.Context, script string) ([]byte, error) {
		timeout := 30 * time.Second
		if d, ok := ctx.Deadline(); ok {
			timeout = time.Until(d)
		}
		r, err := c.Run([]string{"sh", "-c", hosts.RemotePath + script}, "", timeout)
		if err != nil {
			return nil, err
		}
		out := []byte(r.Stdout + r.Stderr)
		if r.Error != "" {
			return out, errors.New(r.Error)
		}
		return out, nil
	}
}

// newUUID returns a random (version 4) UUID, for claude --session-id.
func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

func agentTermID(host, id string) string { return "a." + host + "." + id }

func splitAgentID(id string) (host, aid string, ok bool) {
	if !strings.HasPrefix(id, "a.") {
		return "", "", false
	}
	rest := id[2:]
	i := strings.LastIndex(rest, ".")
	if i <= 0 {
		return "", "", false
	}
	return rest[:i], rest[i+1:], true
}

// owner names this swarmroom (its computer and settings folder) in the terminals it opens.
var owner = func() string {
	h, _ := os.Hostname()
	sum := sha256.Sum256([]byte(h + "\x00" + config.Dir()))
	return hex.EncodeToString(sum[:8])
}()

func toTermInfo(host string, i agent.Info) term.Info {
	t := term.Info{ID: agentTermID(host, i.ID), Host: host, Kind: i.Meta["kind"], Session: i.Meta["session"], Title: i.Meta["name"], Cwd: i.Meta["cwd"], Alive: i.Alive, Started: i.Started, Viewers: i.Viewers, Orphan: i.Orphan, PID: i.PID, Mine: i.Meta["owner"] == owner}
	if t.Kind == "" {
		t.Kind = "shell"
	}
	if t.Title == "" {
		t.Title = i.Meta["title"]
	}
	return t
}

// agentTerms lists every connected agent's terminals, and the pids of the programs they hold
// (a session whose pid is held opens straight into its terminal). Hosts are asked at the same
// time, and an agent that did not answer is left alone for a while (reported in agentError),
// so one stuck agent does not hold up the whole window.
func (s *Server) agentTerms() ([]term.Info, map[string]map[int]string) {
	type res struct {
		host string
		l    []agent.Info
		ok   bool
	}
	var wg sync.WaitGroup
	ch := make(chan res, 16)
	for _, h := range s.allHosts() {
		c := s.connectedAgent(h.ID)
		if c == nil || s.agentSkip(h.ID) {
			continue
		}
		wg.Add(1)
		go func(id, name string) {
			defer wg.Done()
			l, err := c.List()
			s.agentAnswered(id, name, err)
			ch <- res{id, l, err == nil}
		}(h.ID, h.Name)
	}
	go func() { wg.Wait(); close(ch) }()
	var out []term.Info
	pids := map[string]map[int]string{}
	for r := range ch {
		if !r.ok {
			continue
		}
		pids[r.host] = map[int]string{}
		for _, i := range r.l {
			t := toTermInfo(r.host, i)
			out = append(out, t)
			if i.Alive {
				pids[r.host][i.PID] = t.ID
			}
		}
	}
	return out, pids
}

// agentProblem is an agent that did not answer.
type agentProblem struct {
	at  time.Time
	err string
}

var (
	agentProbMu sync.Mutex
	agentProbs  = map[string]agentProblem{}
)

// agentSkip: the agent on id failed to answer less than 20 s ago; do not wait on it again yet.
func (s *Server) agentSkip(id string) bool {
	agentProbMu.Lock()
	defer agentProbMu.Unlock()
	p, ok := agentProbs[id]
	return ok && time.Since(p.at) < 20*time.Second
}

func (s *Server) agentAnswered(id, name string, err error) {
	agentProbMu.Lock()
	defer agentProbMu.Unlock()
	_, was := agentProbs[id]
	if err == nil {
		if was {
			log.Printf("agent on %s answers again", name)
			delete(agentProbs, id)
		}
		return
	}
	if !was {
		log.Printf("agent on %s is not answering: %v (its log: ~/.swarmroom/agent.log there)", name, err)
	}
	agentProbs[id] = agentProblem{time.Now(), err.Error()}
}

// agentError is what to show for a host whose agent does not answer ("" when it does).
func agentError(id string) string {
	agentProbMu.Lock()
	defer agentProbMu.Unlock()
	if p, ok := agentProbs[id]; ok {
		return "swarmroom's agent there is not answering: " + p.err
	}
	return ""
}

// startHeld runs a program on h inside its agent. On remote hosts the command runs through sh
// so ~ and the usual install folders on PATH resolve there.
func (s *Server) startHeld(h hosts.Host, kind, session, name, cwd string, cmd []string, cols, rows int) (term.Info, error) {
	c, err := s.agentFor(h)
	if err != nil {
		return term.Info{}, err
	}
	r := agent.Req{Cmd: cmd, Dir: cwd, Cols: cols, Rows: rows, Meta: map[string]string{"kind": kind, "session": session, "name": name, "cwd": cwd, "owner": owner}}
	if h.Local() {
		if home, _ := os.UserHomeDir(); cwd == "~" || strings.HasPrefix(cwd, "~/") {
			cwd = filepath.Join(home, strings.TrimPrefix(cwd, "~"))
			r.Dir = cwd
		}
		if st, err := os.Stat(cwd); cwd != "" && (err != nil || !st.IsDir()) {
			return term.Info{}, fmt.Errorf("no such folder: %s", cwd)
		}
	} else {
		r.Dir = ""
		line := hosts.RemotePath + "exec"
		for _, a := range cmd {
			line += " " + hosts.Quote(a)
		}
		dir := cwd
		if dir == "" {
			dir = "~" // the agent itself runs in /
		}
		line = "cd " + hosts.QuoteHome(dir) + " || exit 1; " + line
		r.Cmd = []string{"sh", "-c", line}
	}
	i, err := c.Start(r)
	if err != nil {
		return term.Info{}, err
	}
	return toTermInfo(h.ID, i), nil
}

func (s *Server) newHeldTerm(w http.ResponseWriter, h hosts.Host, kind, cwd, session string, cols, rows int) {
	c, err := s.agentFor(h)
	if err != nil {
		fail(w, 500, err)
		return
	}
	var cmd []string
	name := h.Name
	switch kind {
	case "attach":
		l, err := c.List()
		if err == nil {
			for _, i := range l {
				if i.Alive && i.Meta["kind"] == "attach" && i.Meta["session"] == session {
					writeJSON(w, toTermInfo(h.ID, i))
					return
				}
			}
		}
		bin := "claude"
		if h.Local() {
			bin = hosts.ClaudeBin()
		}
		cmd, name = []string{bin, "attach", session}, session
	default:
		if h.Local() {
			sh, args, dir := hosts.LocalShell()
			cmd = append([]string{sh}, args...)
			if cwd == "" {
				cwd = dir
			}
		} else {
			cmd = []string{"sh", "-c", `exec "${SHELL:-/bin/sh}" -l`}
		}
	}
	t, err := s.startHeld(h, kind, session, name, cwd, cmd, cols, rows)
	if err != nil {
		fail(w, 500, err)
		return
	}
	writeJSON(w, t)
}

// reportOnly reports whether data is only terminal reports a viewer sends on its own (mouse
// movement and clicks, focus in/out) and not something the person typed. Those must not make a
// viewer take over the terminal's size: a program with mouse tracking on gets a report for every
// pointer move, and two viewers would fight over the size and redraw each time.
func reportOnly(data []byte) bool {
	if len(data) < 3 || data[0] != 0x1b || data[1] != '[' {
		return false
	}
	switch data[2] {
	case 'I', 'O', 'M', '<': // focus in/out, X10 mouse, SGR mouse
		return true
	}
	return false
}

// wsHeld bridges a browser websocket to a terminal in an agent. The agent sends the current
// screen first, so a reload or another device sees exactly what is there.
func (s *Server) wsHeld(w http.ResponseWriter, r *http.Request, host, aid string) {
	c := s.connectedAgent(host)
	if c == nil {
		if h, ok := s.host(host); ok {
			c, _ = s.agentFor(h)
		}
	}
	if c == nil {
		log.Printf("ws %s on %s: agent not connected", aid, host)
		http.Error(w, "agent not connected", 503)
		return
	}
	cols, _ := strconv.Atoi(r.URL.Query().Get("cols"))
	rows, _ := strconv.Atoi(r.URL.Query().Get("rows"))
	st, err := c.Attach(aid, cols, rows)
	if err != nil {
		log.Printf("ws %s on %s: attach: %v", aid, host, err)
		http.Error(w, err.Error(), 404)
		return
	}
	defer st.Close()
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	ws.SetReadLimit(1 << 20)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	// Several viewers (panes, devices, other swarmrooms) can show one terminal; it has one size.
	// Like tmux, the viewer typing sets it: input from a viewer whose size another viewer changed
	// resizes it back (the agent ignores a resize to the size it already has).
	var sizedAt time.Time
	// told: the size this viewer last knew the terminal had (reported to it, or set by it), so a
	// change by another viewer is always reported, even one back to a size reported before.
	var toldMu sync.Mutex
	toldC, toldR := 0, 0
	tell := func(c, r int) (changed bool) {
		toldMu.Lock()
		defer toldMu.Unlock()
		changed = c != toldC || r != toldR
		toldC, toldR = c, r
		return
	}
	claim := func() {
		if cols > 0 && rows > 0 && time.Since(sizedAt) > time.Second {
			sizedAt = time.Now()
			tell(cols, rows)
			go func(cols, rows int) { _ = c.Resize(aid, cols, rows) }(cols, rows)
		}
	}
	go func() {
		defer cancel()
		for {
			typ, data, err := ws.Read(ctx)
			if err != nil {
				return
			}
			if typ == websocket.MessageBinary {
				if !reportOnly(data) {
					claim()
				}
				_, _ = st.Write(data)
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
					cols, rows, sizedAt = m.Cols, m.Rows, time.Now()
					tell(m.Cols, m.Rows)
					_ = c.Resize(aid, m.Cols, m.Rows)
				case "input":
					if !reportOnly([]byte(m.Data)) {
						claim()
					}
					_, _ = st.Write([]byte(m.Data))
				}
			}
		}
	}()
	go func() {
		<-ctx.Done()
		st.Close()
	}()
	// Tell the viewer the terminal's real size when another viewer changes it, so it can show
	// the same grid instead of drawing a screen made for other dimensions (that is what garbles).
	go func() {
		t := time.NewTicker(1500 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			list, err := c.List()
			if err != nil {
				continue
			}
			for _, i := range list {
				if i.ID == aid && i.Alive && tell(i.Cols, i.Rows) {
					msg, _ := json.Marshal(map[string]any{"type": "size", "cols": i.Cols, "rows": i.Rows})
					_ = ws.Write(ctx, websocket.MessageText, msg)
				}
			}
		}
	}()
	b := make([]byte, 64<<10)
	for {
		n, err := st.Read(b)
		if n > 0 {
			if werr := ws.Write(ctx, websocket.MessageBinary, b[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			if s.heldAlive(host, aid) {
				// the stream broke but the terminal lives on: its agent was upgraded or restarted
				// (often by another swarmroom sharing it). The viewer reconnects.
				ws.Close(websocket.StatusServiceRestart, "agent restarted")
				return
			}
			log.Printf("ws %s on %s: terminal ended (stream: %v)", aid, host, err)
			ws.Close(websocket.StatusNormalClosure, "exited")
			return
		}
	}
}

// heldAlive tells whether the agent terminal aid on host still runs, asking the host's agent
// (reconnecting to it if needed) for up to 10 s. When that cannot be told it says yes: a viewer
// that reconnects in vain shows "connection lost", which is better than a false "session ended".
func (s *Server) heldAlive(host, aid string) bool {
	h, ok := s.host(host)
	if !ok {
		return false
	}
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(500 * time.Millisecond) {
		c := s.connectedAgent(host)
		if c == nil {
			c, _ = s.agentFor(h)
		}
		if c == nil {
			continue
		}
		list, err := c.List()
		if err != nil {
			continue
		}
		for _, i := range list {
			if i.ID == aid {
				return i.Alive
			}
		}
		return false
	}
	return true
}
