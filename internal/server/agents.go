package server

// Terminals held by swarmroom's agent (proof of concept, branch poc/agent). Each host gets one
// agent: this computer's runs as a detached daemon; a remote host's is this same binary,
// copied to ~/.swarmroom/bin over ssh on first use and reached with `ssh host … agent stdio`.
// Terminals there survive swarmroom restarts and network drops. Their ids are
// "a.<host>.<agent id>".

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"

	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"github.com/coder/websocket"
	"io"
	"log"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/jthunderbird/swarmroom/internal/agent"
	"github.com/jthunderbird/swarmroom/internal/hosts"
	"github.com/jthunderbird/swarmroom/internal/term"
)

type agentConns struct {
	mu sync.Mutex
	c  map[string]*agent.Client
}

var (
	selfHashOnce sync.Once
	selfHash     string
)

func binHash() string {
	selfHashOnce.Do(func() {
		self, _ := os.Executable()
		f, err := os.Open(self)
		if err != nil {
			selfHash = "unknown"
			return
		}
		defer f.Close()
		h := sha256.New()
		_, _ = io.Copy(h, f)
		selfHash = hex.EncodeToString(h.Sum(nil))[:12]
	})
	return selfHash
}

func (s *Server) agentFor(h hosts.Host) (*agent.Client, error) {
	s.ag.mu.Lock()
	defer s.ag.mu.Unlock()
	if s.ag.c == nil {
		s.ag.c = map[string]*agent.Client{}
	}
	if c := s.ag.c[h.ID]; c != nil && !c.Closed() {
		return c, nil
	}
	var c *agent.Client
	var err error
	t0 := time.Now()
	if h.Local() {
		c, err = agent.DialLocal()
	} else {
		c, err = dialRemoteAgent(h)
	}
	if err != nil {
		return nil, err
	}
	log.Printf("agent on %s connected in %s", h.ID, time.Since(t0).Round(time.Millisecond))
	s.ag.c[h.ID] = c
	return c, nil
}

// connectedAgent returns a host's agent only if already connected (for listing).
func (s *Server) connectedAgent(id string) *agent.Client {
	s.ag.mu.Lock()
	defer s.ag.mu.Unlock()
	if c := s.ag.c[id]; c != nil && !c.Closed() {
		return c
	}
	return nil
}

func dialRemoteAgent(h hosts.Host) (*agent.Client, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	out, err := h.Script(ctx, "uname -sm").Output()
	if err != nil {
		return nil, fmt.Errorf("ssh: %v", err)
	}
	want := map[string]string{"linux amd64": "Linux x86_64", "linux arm64": "Linux aarch64"}[runtime.GOOS+" "+runtime.GOARCH]
	if strings.TrimSpace(string(out)) != want {
		return nil, fmt.Errorf("no agent for %q in this build", strings.TrimSpace(string(out)))
	}
	bin := ".swarmroom/bin/swarmroom-" + binHash()
	if h.Script(ctx, "test -x \"$HOME\"/"+bin).Run() != nil {
		self, _ := os.Executable()
		f, err := os.Open(self)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		t0 := time.Now()
		cp := h.Script(ctx, "mkdir -p \"$HOME\"/.swarmroom/bin && cat > \"$HOME\"/"+bin+".tmp && chmod 700 \"$HOME\"/"+bin+".tmp && mv \"$HOME\"/"+bin+".tmp \"$HOME\"/"+bin)
		cp.Stdin = f
		if o, err := cp.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("copy agent: %v %s", err, o)
		}
		log.Printf("agent copied to %s in %s", h.ID, time.Since(t0).Round(time.Millisecond))
	}
	return agent.DialCmd(h.Script(context.Background(), "exec \"$HOME\"/"+bin+" agent stdio"))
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

func toTermInfo(host string, i agent.Info) term.Info {
	t := term.Info{ID: agentTermID(host, i.ID), Host: host, Kind: i.Meta["kind"], Session: i.Meta["session"], Title: i.Meta["name"], Cwd: i.Meta["cwd"], Alive: i.Alive, Started: i.Started, Viewers: i.Viewers}
	if t.Kind == "" {
		t.Kind = "shell"
	}
	if t.Title == "" {
		t.Title = i.Meta["title"]
	}
	return t
}

// agentTerms lists every connected agent's terminals, and pids of the programs they hold.
func (s *Server) agentTerms() ([]term.Info, map[string]map[int]string) {
	var out []term.Info
	pids := map[string]map[int]string{}
	for _, h := range s.allHosts() {
		c := s.connectedAgent(h.ID)
		if c == nil && h.Local() {
			c, _ = s.agentFor(h) // the local agent may hold terminals from before a restart
		}
		if c == nil {
			continue
		}
		l, err := c.List()
		if err != nil {
			continue
		}
		pids[h.ID] = map[int]string{}
		for _, i := range l {
			t := toTermInfo(h.ID, i)
			if !i.Alive && time.Since(i.Started) > time.Hour {
				continue
			}
			out = append(out, t)
			if i.Alive {
				pids[h.ID][i.PID] = t.ID
			}
		}
	}
	return out, pids
}

// startHeld runs a program on h inside its agent. cmd runs through sh on remote hosts.
func (s *Server) startHeld(h hosts.Host, kind, session, name, cwd string, cmd []string, cols, rows int) (term.Info, error) {
	c, err := s.agentFor(h)
	if err != nil {
		return term.Info{}, err
	}
	r := agent.Req{Cmd: cmd, Dir: cwd, Cols: cols, Rows: rows, Meta: map[string]string{"kind": kind, "session": session, "name": name, "cwd": cwd}}
	if !h.Local() {
		// resolve ~ and PATH on the remote side
		r.Dir = ""
		line := "PATH=\"$HOME/.local/bin:$HOME/.claude/local:$HOME/bin:/usr/local/bin:$PATH\"; export PATH; exec"
		for _, a := range cmd {
			line += " " + hosts.Quote(a)
		}
		r.Cmd = []string{"sh", "-c", hosts.CdThen(cwd, line)}
		if cwd == "" {
			r.Cmd = []string{"sh", "-c", line}
		}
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
		http.Error(w, "agent not connected", 503)
		return
	}
	cols, _ := strconv.Atoi(r.URL.Query().Get("cols"))
	rows, _ := strconv.Atoi(r.URL.Query().Get("rows"))
	st, err := c.Attach(aid, cols, rows)
	if err != nil {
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
	go func() {
		defer cancel()
		for {
			typ, data, err := ws.Read(ctx)
			if err != nil {
				return
			}
			if typ == websocket.MessageBinary {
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
					_ = c.Resize(aid, m.Cols, m.Rows)
				case "input":
					_, _ = st.Write([]byte(m.Data))
				}
			}
		}
	}()
	go func() {
		<-ctx.Done()
		st.Close()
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
			ws.Close(websocket.StatusNormalClosure, "exited")
			return
		}
	}
}
