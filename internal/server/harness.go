package server

// Codex, OpenCode, omp and Antigravity (agy) sessions (internal/harness). They run in a host's agent: new ones are
// started there, and one running in another terminal is ended and resumed there (a takeover).
// Without an agent swarmroom only lists them.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/jthunderbird/swarmroom/internal/claude"
	"github.com/jthunderbird/swarmroom/internal/harness"
	"github.com/jthunderbird/swarmroom/internal/hosts"
)

// probeHarnesses lists the harness sessions running on h.
func (s *Server) probeHarnesses(h hosts.Host) []claude.Session {
	run := s.agentScript(h)
	if run == nil && !h.Local() {
		run = func(ctx context.Context, script string) ([]byte, error) {
			c := h.Script(ctx, script)
			hosts.NoWindow(c)
			return c.CombinedOutput()
		}
	}
	s.mu.Lock()
	prev := s.harn[h.ID]
	// OpenCode's session list takes about 2 s: list it again only when a running OpenCode has
	// no session yet, or every 30 s
	listOC := prev.Unmatched || time.Since(s.ocAt[h.ID]) > 30*time.Second
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var gather harness.Gatherer
	if c := s.connectedAgent(h.ID); c != nil && !h.Local() {
		gather = func(ctx context.Context, listOC bool) ([]byte, error) { return c.Harness(listOC) }
	}
	res := harness.Probe(ctx, h.ID, h.Local(), run, gather, listOC, prev)
	s.mu.Lock()
	s.harn[h.ID] = res
	if listOC {
		s.ocAt[h.ID] = time.Now()
	}
	s.mu.Unlock()
	return res.Sessions
}

// harnessBin finds a harness's program: on remote hosts the shell finds it on PATH; locally
// it may be in a folder that swarmroom's own PATH lacks.
func harnessBin(h hosts.Host, hn harness.Harness) string {
	if !h.Local() {
		return hn.Bin
	}
	if p, err := exec.LookPath(hn.Bin); err == nil {
		return p
	}
	home, _ := os.UserHomeDir()
	for _, d := range []string{".opencode/bin", ".local/bin", ".bun/bin", "bin", ".npm-global/bin", os.Getenv("LOCALAPPDATA") + "/agy/bin"} {
		for _, ext := range []string{"", ".exe"} {
			p := filepath.Join(home, d, hn.Bin+ext)
			if filepath.IsAbs(filepath.FromSlash(d)) {
				p = filepath.Join(d, hn.Bin+ext)
			}
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				return p
			}
		}
	}
	return hn.Bin
}

func (s *Server) harnessAgent(h hosts.Host, hn harness.Harness) error {
	if agentsOff() {
		return fmt.Errorf("%s sessions need swarmroom's agent (it is turned off with --no-agent)", hn.Label)
	}
	if _, err := s.agentFor(h); err != nil {
		return fmt.Errorf("%s sessions need swarmroom's agent on %s: %v", hn.Label, h.Name, err)
	}
	return nil
}

// newHarnessSession starts a Codex, OpenCode or omp session in h's agent.
func (s *Server) newHarnessSession(w http.ResponseWriter, h hosts.Host, id string, n claude.NewSession) {
	hn, ok := harness.Get(id)
	if !ok {
		fail(w, 400, fmt.Errorf("unknown harness %q", id))
		return
	}
	if err := s.harnessAgent(h, hn); err != nil {
		fail(w, 400, err)
		return
	}
	args, err := hn.StartArgs(n)
	if err != nil {
		fail(w, 400, err)
		return
	}
	name := n.Name
	t, err := s.startHeld(h, "harness", "", name, n.Cwd, append([]string{harnessBin(h, hn)}, args...), 120, 32)
	if err != nil {
		fail(w, 500, err)
		return
	}
	s.poke()
	writeJSON(w, map[string]string{"id": harness.ID(hn.ID, t.PID), "term": t.ID})
}

// takeOverHarness ends a harness session running elsewhere and resumes its conversation in
// h's agent. A session with no conversation yet is started fresh in the same folder.
func (s *Server) takeOverHarness(ctx context.Context, w http.ResponseWriter, h hosts.Host, sess claude.Session) {
	hn, ok := harness.Get(sess.Harness)
	if !ok {
		fail(w, 400, errors.New("unknown harness"))
		return
	}
	if err := s.harnessAgent(h, hn); err != nil {
		fail(w, 400, err)
		return
	}
	t0 := time.Now()
	if err := claude.EndProcess(ctx, h, sess.PID, hn.Grace); err != nil {
		fail(w, 500, err)
		return
	}
	ended := time.Since(t0)
	cmd := append([]string{harnessBin(h, hn)}, hn.ResumeArgs(sess.Conversation)...)
	if hn.ID == "agy" && sess.RC && len(cmd) > 1 {
		cmd = append(cmd, "--remote-control") // keeps it reachable as it was
	}
	t, err := s.startHeld(h, "harness", sess.Conversation, sess.Name, sess.Cwd, cmd, 120, 32)
	if err != nil {
		fail(w, 500, err)
		return
	}
	log.Printf("takeover %s %s into agent: ended in %s, done in %s", hn.ID, sess.ID, ended.Round(time.Millisecond), time.Since(t0).Round(time.Millisecond))
	s.poke()
	writeJSON(w, map[string]string{"id": harness.ID(hn.ID, t.PID), "term": t.ID})
}
