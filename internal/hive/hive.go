// Package hive runs hivewire (https://github.com/jthunderbird/hivewire) inside swarmroom.
// Nothing to install: the hivewire watcher and web UI are compiled in and served under /hivewire/.
package hive

import (
	"context"
	"fmt"
	"net/http"
	"sync"

	"github.com/jthunderbird/hivewire/service"
)

// Status is shown in the UI.
type Status struct {
	Running bool   `json:"running"`
	Error   string `json:"error,omitempty"`
}

// Hive is the embedded hivewire.
type Hive struct {
	mu  sync.Mutex
	svc *service.Service
	h   http.Handler
	err string
}

// Start starts hivewire in-process with its normal defaults (and ~/.config/hivewire/config.toml).
func Start(ctx context.Context) *Hive {
	h := &Hive{}
	svc, err := service.Start(ctx, nil)
	if err != nil {
		h.err = err.Error()
		return h
	}
	h.svc, h.h = svc, svc.Handler()
	return h
}

// Disabled returns a Hive that reports it was turned off.
func Disabled() *Hive { return &Hive{err: "hivewire is turned off (--no-hivewire)"} }

// Status returns the current status.
func (h *Hive) Status() Status {
	h.mu.Lock()
	defer h.mu.Unlock()
	return Status{Running: h.svc != nil, Error: h.err}
}

// Stop flushes hivewire's history index.
func (h *Hive) Stop() {
	if h.svc != nil {
		h.svc.Close()
	}
}

// ServeHTTP serves hivewire's UI; mount it with the /hivewire prefix stripped.
func (h *Hive) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h.h == nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<body style="font:14px system-ui;background:#0b0e13;color:#aab;padding:40px">%s</body>`, h.err)
		return
	}
	h.h.ServeHTTP(w, r)
}
