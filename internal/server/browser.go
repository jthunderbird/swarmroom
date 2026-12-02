package server

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// browserAPI is the browser pane: /api/browser/{ws,tab,install}?host=<id>&... goes to the
// browser on that host, which runs in the host's agent (this computer's too), so a pane on a
// host sees that host's network: its localhost is that host.
func (s *Server) browserAPI(w http.ResponseWriter, r *http.Request) {
	op := strings.TrimPrefix(r.URL.Path, "/api/browser/")
	if op != "ws" && op != "tab" && op != "install" {
		fail(w, 404, errors.New("no such browser call"))
		return
	}
	id := r.URL.Query().Get("host")
	if id == "" {
		id = "local"
	}
	h, ok := s.host(id)
	if !ok {
		fail(w, 404, errors.New("unknown host"))
		return
	}
	if _, err := s.agentFor(h); err != nil {
		fail(w, 502, fmt.Errorf("the browser on %s runs in swarmroom's agent there: %v", h.Name, err))
		return
	}
	r2 := r.Clone(r.Context())
	r2.URL.Path = "/browse/" + op
	r2.URL.RawPath = ""
	s.agentProxy(h.ID).ServeHTTP(w, r2)
}
