package server

import (
	"slices"
	"time"

	"github.com/jthunderbird/swarmroom/internal/claude"
	"github.com/jthunderbird/swarmroom/internal/gitbranch"
	"github.com/jthunderbird/swarmroom/internal/hosts"
)

// branchCache is a remote host's last answer, read again every 10 s or when a session is in a
// folder it has not read.
type branchCache struct {
	at   time.Time
	dirs []string
	m    map[string]string
}

// setBranches fills in the git branch of each session's folder: read directly on this computer,
// through the agent on a remote host (a host without a connected agent shows none).
func (s *Server) setBranches(h hosts.Host, ss []claude.Session) {
	var dirs []string
	for _, x := range ss {
		if x.Cwd != "" && !slices.Contains(dirs, x.Cwd) {
			dirs = append(dirs, x.Cwd)
		}
	}
	if len(dirs) == 0 {
		return
	}
	var m map[string]string
	if h.Local() {
		m = gitbranch.Many(dirs)
	} else {
		s.mu.Lock()
		c := s.branches[h.ID]
		s.mu.Unlock()
		fresh := time.Since(c.at) < 10*time.Second
		for _, d := range dirs {
			if !slices.Contains(c.dirs, d) {
				fresh = false
			}
		}
		if fresh {
			m = c.m
		} else if a := s.connectedAgent(h.ID); a != nil {
			got, err := a.Branches(dirs)
			if err == nil {
				m = got
				s.mu.Lock()
				s.branches[h.ID] = branchCache{at: time.Now(), dirs: dirs, m: got}
				s.mu.Unlock()
			} else {
				m = c.m // an agent too old for this, or a slow answer: keep the last one
			}
		}
	}
	for i := range ss {
		ss[i].Branch = m[ss[i].Cwd]
	}
}
