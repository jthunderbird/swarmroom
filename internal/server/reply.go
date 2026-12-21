package server

import (
	"context"
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/jthunderbird/swarmroom/internal/harness"
	"github.com/jthunderbird/swarmroom/internal/reply"
)

// sessionReply answers voice mode: the latest answer in a session's conversation, read on its host.
// GET /api/sessions/reply?host=&id=
func (s *Server) sessionReply(w http.ResponseWriter, r *http.Request) {
	hostID, id := r.URL.Query().Get("host"), r.URL.Query().Get("id")
	h, ok := s.host(hostID)
	if !ok {
		fail(w, 404, errors.New("unknown host"))
		return
	}
	s.mu.Lock()
	var hn, conv string
	found := false
	for _, x := range s.snaps[h.ID].Sessions {
		if x.ID == id || x.SessionID == id {
			found, hn, conv = true, x.Harness, x.SessionID
			if x.Harness != "" {
				conv = x.Conversation
			}
		}
	}
	ocBin := s.harn[h.ID].OpenCodeBin()
	s.mu.Unlock()
	if !found {
		fail(w, 404, errors.New("no such session"))
		return
	}
	if conv == "" {
		writeJSON(w, reply.Reply{})
		return
	}
	var out reply.Reply
	if h.Local() {
		if ocBin == "" {
			for _, x := range harness.All {
				if x.ID == "opencode" {
					ocBin = harnessBin(h, x)
				}
			}
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		home, _ := os.UserHomeDir()
		out = reply.Latest(ctx, home, hn, conv, ocBin)
	} else {
		c := s.connectedAgent(h.ID)
		if c == nil {
			fail(w, 409, errors.New("the host's agent is not connected"))
			return
		}
		var err error
		if out, err = c.Reply(hn, conv, ocBin); err != nil {
			fail(w, 502, err)
			return
		}
	}
	writeJSON(w, out)
}
