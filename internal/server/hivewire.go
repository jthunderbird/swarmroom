package server

// Hivewire on remote hosts. Each host's agent serves hivewire over its own connection (the
// agent's "http" op); swarmroom proxies /hivewire-at/<host>/ to it. Hivewire's UI uses relative
// URLs, so the same page works under that prefix. This computer's hivewire stays at /hivewire/.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"strings"
	"sync"
)

type hiveProxies struct {
	mu sync.Mutex
	m  map[string]*httputil.ReverseProxy
}

// remoteHive serves /hivewire-at/<host>/... from that host's agent.
func (s *Server) remoteHive(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/hivewire-at/")
	id, path, ok := strings.Cut(rest, "/")
	if !ok {
		http.Redirect(w, r, "/hivewire-at/"+id+"/", http.StatusFound)
		return
	}
	h, found := s.host(id)
	if !found {
		hivePage(w, http.StatusNotFound, "No such host.")
		return
	}
	if h.Local() {
		http.Redirect(w, r, "/hivewire/"+path, http.StatusFound)
		return
	}
	if _, err := s.agentFor(h); err != nil {
		hivePage(w, http.StatusBadGateway, fmt.Sprintf("Hivewire on %s needs swarmroom's agent there: %v", h.Name, err))
		return
	}
	r2 := r.Clone(r.Context())
	r2.URL.Path = "/" + path
	r2.URL.RawPath = ""
	s.agentProxy(id).ServeHTTP(w, r2)
}

// agentProxy forwards HTTP (and websockets) to the agent on host id: hivewire and the browser pane.
func (s *Server) agentProxy(id string) *httputil.ReverseProxy {
	s.hp.mu.Lock()
	defer s.hp.mu.Unlock()
	if s.hp.m == nil {
		s.hp.m = map[string]*httputil.ReverseProxy{}
	}
	if p := s.hp.m[id]; p != nil {
		return p
	}
	tr := &http.Transport{
		// every HTTP connection is one stream over the host's agent connection
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			c := s.connectedAgent(id)
			if c == nil {
				return nil, errors.New("the agent is not connected")
			}
			return c.HTTPConn()
		},
		MaxIdleConnsPerHost: 4,
	}
	p := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme = "http"
			pr.Out.URL.Host = "agent"
			pr.Out.Host = "agent"
		},
		// swarmroom sets these itself (open); don't send them twice
		ModifyResponse: func(r *http.Response) error {
			for _, k := range []string{"Access-Control-Allow-Origin", "Access-Control-Allow-Headers", "Access-Control-Allow-Methods"} {
				r.Header.Del(k)
			}
			return nil
		},
		Transport:     tr,
		FlushInterval: -1, // the live view is a server-sent event stream
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			tr.CloseIdleConnections()
			hivePage(w, http.StatusBadGateway, "Hivewire on this host is unreachable: "+err.Error())
		},
	}
	s.hp.m[id] = p
	return p
}

func hivePage(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	fmt.Fprintf(w, `<body style="font:14px system-ui;background:#0b0e13;color:#aab;padding:40px">%s</body>`, strings.NewReplacer("<", "&lt;", "&", "&amp;").Replace(msg))
}
