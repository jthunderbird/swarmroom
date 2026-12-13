package server

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"time"

	"github.com/jthunderbird/swarmroom/internal/claude"
	"github.com/jthunderbird/swarmroom/internal/harness"
	"github.com/jthunderbird/swarmroom/internal/history"
	"github.com/jthunderbird/swarmroom/internal/hosts"
)

// Older sessions: the conversations each coding tool keeps on a host that swarmroom does not
// list (they no longer run, and `claude agents` forgets them after a while), for the sidebar's
// "Older sessions" section. Resuming one runs the tool's resume command in a terminal of
// swarmroom's agent, which then is that session's view, as a takeover is.

// history lists a host's stored conversations that are not among its sessions.
func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	h, ok := s.host(r.URL.Query().Get("host"))
	if !ok {
		fail(w, 404, errors.New("unknown host"))
		return
	}
	if agentsOff() {
		fail(w, 400, errors.New("older sessions need swarmroom's agent (it is turned off with --no-agent)"))
		return
	}
	c, err := s.agentFor(h)
	if err != nil {
		fail(w, 502, fmt.Errorf("swarmroom's agent on %s: %v", h.Name, err))
		return
	}
	all, err := c.History()
	if err != nil {
		fail(w, 502, err)
		return
	}
	s.mu.Lock()
	listed := map[string]bool{}
	for _, x := range s.snaps[h.ID].Sessions {
		listed[x.SessionID] = true
	}
	for _, x := range s.harn[h.ID].Sessions {
		if x.Conversation != "" {
			listed[x.Conversation] = true
		}
	}
	s.mu.Unlock()
	out := []history.Entry{}
	for _, e := range all {
		if !listed[e.ID] {
			out = append(out, e)
		}
	}
	writeJSON(w, map[string]any{"entries": out})
}

var historyID = regexp.MustCompile(`^[A-Za-z0-9._:-]+$`)

// resumeHistory starts a stored conversation again in h's agent.
func (s *Server) resumeHistory(w http.ResponseWriter, r *http.Request) {
	var req struct{ Host, Tool, ID, Cwd, Name string }
	if err := decode(r, &req); err != nil {
		fail(w, 400, err)
		return
	}
	h, ok := s.host(req.Host)
	if !ok {
		fail(w, 404, errors.New("unknown host"))
		return
	}
	if !historyID.MatchString(req.ID) || req.Cwd == "" {
		fail(w, 400, errors.New("bad session"))
		return
	}
	if agentsOff() {
		fail(w, 400, errors.New("resuming needs swarmroom's agent (it is turned off with --no-agent)"))
		return
	}
	if _, err := s.agentFor(h); err != nil {
		fail(w, 502, fmt.Errorf("swarmroom's agent on %s: %v", h.Name, err))
		return
	}
	key := req.Host + "|" + req.ID
	s.mu.Lock()
	busy := s.takeovers[key]
	running := false
	for _, x := range s.snaps[h.ID].Sessions {
		running = running || (x.SessionID == req.ID && x.Running)
	}
	for _, x := range s.harn[h.ID].Sessions {
		running = running || x.Conversation == req.ID
	}
	if !busy && !running {
		s.takeovers[key] = true
	}
	s.mu.Unlock()
	if busy {
		fail(w, 409, errors.New("already resuming this session"))
		return
	}
	if running {
		fail(w, 409, errors.New("this session is running already"))
		return
	}
	defer func() { s.mu.Lock(); delete(s.takeovers, key); s.mu.Unlock() }()
	t0 := time.Now()
	if req.Tool == "claude" {
		bin := "claude"
		if h.Local() {
			bin = hosts.ClaudeBin()
		}
		t, err := s.startHeld(h, "claude", req.ID, req.Name, req.Cwd, append([]string{bin}, claude.InteractiveArgs(claude.Session{Name: req.Name}, req.ID)...), 120, 32)
		if err != nil {
			fail(w, 500, err)
			return
		}
		log.Printf("resume %s on %s from history: %s", req.ID[:min(8, len(req.ID))], h.ID, time.Since(t0).Round(time.Millisecond))
		s.poke()
		writeJSON(w, map[string]string{"id": req.ID, "term": t.ID})
		return
	}
	hn, ok := harness.Get(req.Tool)
	if !ok {
		fail(w, 400, fmt.Errorf("unknown tool %q", req.Tool))
		return
	}
	if err := s.harnessAgent(h, hn); err != nil {
		fail(w, 400, err)
		return
	}
	args := hn.ResumeArgs(req.ID)
	if args == nil {
		fail(w, 400, errors.New("bad session"))
		return
	}
	t, err := s.startHeld(h, "harness", req.ID, req.Name, req.Cwd, append([]string{harnessBin(h, hn)}, args...), 120, 32)
	if err != nil {
		fail(w, 500, err)
		return
	}
	log.Printf("resume %s %s on %s from history: %s", hn.ID, req.ID, h.ID, time.Since(t0).Round(time.Millisecond))
	s.poke()
	writeJSON(w, map[string]string{"id": harness.ID(hn.ID, t.PID), "term": t.ID})
}

