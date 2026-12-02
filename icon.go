package main

import (
	_ "embed"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

//go:embed assets/swarmroom-icon.png
var iconPNG []byte

// runningElsewhere returns the address of the swarmroom already running with this settings
// folder, or "" if there is none.
func runningElsewhere(cfgPath string) string {
	b, err := os.ReadFile(filepath.Join(filepath.Dir(cfgPath), "swarmroom.url"))
	if err != nil {
		return ""
	}
	u := strings.TrimSpace(string(b))
	c := http.Client{Timeout: 2 * time.Second}
	r, err := c.Get(u + "api/state")
	if err != nil {
		return ""
	}
	r.Body.Close()
	return u
}
