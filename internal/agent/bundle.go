package agent

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io"
	"os"
	"sync"
)

// Linux agents for remote hosts, built by `make agents` (cmd/swarmroom-agent, gzipped) and
// embedded in every release, so a remote host needs nothing installed and swarmroom on any OS
// can drive it.
//
//go:embed all:bundle
var bundle embed.FS

// Bundled returns the agent binary for goos/goarch and its version (hash), if this build
// carries one.
func Bundled(goos, goarch string) (bin []byte, version string, ok bool) {
	gz, err := bundle.ReadFile("bundle/agent-" + goos + "-" + goarch + ".gz")
	if err != nil {
		return nil, "", false
	}
	r, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return nil, "", false
	}
	b, err := io.ReadAll(r)
	if err != nil {
		return nil, "", false
	}
	return b, hashOf(b), true
}

func hashOf(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])[:12]
}

var (
	selfOnce sync.Once
	selfVer  string
)

// SelfVersion is this executable's version: the first 12 hex digits of its SHA-256. A local
// agent started from this swarmroom, or a remote agent copied from a bundle, reports the same
// value, so a mismatch means an upgrade is due.
// Release is the swarmroom release this binary was built from (set by main).
var Release = "dev"

func SelfVersion() string {
	selfOnce.Do(func() {
		selfVer = "unknown"
		p, err := os.Executable()
		if err != nil {
			return
		}
		f, err := os.Open(p)
		if err != nil {
			return
		}
		defer f.Close()
		h := sha256.New()
		if _, err := io.Copy(h, f); err == nil {
			selfVer = hex.EncodeToString(h.Sum(nil))[:12]
		}
	})
	return selfVer
}
