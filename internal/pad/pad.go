// Package pad serves promptpad (https://github.com/jthunderbird/promptpad) inside swarmroom.
// promptpad's single-file web build is compiled into the binary (`make promptpad` downloads the
// latest release into bundle/ before the build), so nothing needs to be installed or fetched.
package pad

import (
	"embed"
	"net/http"
	"strings"
)

//go:embed all:bundle
var bundle embed.FS

var (
	page, _     = bundle.ReadFile("bundle/promptpad.html")
	versionB, _ = bundle.ReadFile("bundle/VERSION")
	version     = string(versionB)
)

// Status is shown in the UI.
type Status struct {
	Version string `json:"version,omitempty"`
	Error   string `json:"error,omitempty"`
}

// Pad serves the embedded promptpad page.
type Pad struct{}

// New returns the embedded promptpad.
func New() *Pad { return &Pad{} }

// Status reports the bundled promptpad version.
func (p *Pad) Status() Status {
	if len(page) < 1000 {
		return Status{Error: "promptpad is not bundled in this build (run make promptpad)"}
	}
	return Status{Version: strings.TrimSpace(version)}
}

// ServeHTTP serves promptpad; mount it with the /promptpad prefix stripped.
func (p *Pad) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(page)
}
