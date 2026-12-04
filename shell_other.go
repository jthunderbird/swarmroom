//go:build !windows

package main

import (
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/jthunderbird/swarmroom/internal/config"
)

// setupLogging writes the log to the terminal and to swarmroom.log in the config folder (the
// previous run's is kept as swarmroom.log.1 once it passes 5 MB).
func setupLogging() {
	dir := config.Dir()
	_ = os.MkdirAll(dir, 0o700)
	p := filepath.Join(dir, "swarmroom.log")
	if st, err := os.Stat(p); err == nil && st.Size() > 5<<20 {
		_ = os.Rename(p, p+".1")
	}
	if f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
		log.SetOutput(io.MultiWriter(os.Stderr, f))
	}
}

// runShell waits for Ctrl+C, or for the app window to be closed: swarmroom runs in a terminal (or
// from a launcher) on Linux and macOS and ends with its window, like the Windows app.
func runShell(a *app) {
	closed := make(chan struct{})
	if pid := a.windowPid; pid > 0 {
		go func() { waitWindow(pid); close(closed) }()
	} else if w := a.window; w != nil {
		go func() {
			start := time.Now()
			_ = w.Wait()
			if time.Since(start) > 5*time.Second { // a launch that only handed over to a running browser does not count
				close(closed)
			}
		}()
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	select {
	case <-sig:
	case <-closed:
	}
}

func fatal(err error) {
	log.SetFlags(0)
	fmt.Fprintln(os.Stderr, "swarmroom:", err)
	os.Exit(1)
}

// showElsewhere: swarmroom already runs; show its window.
func showElsewhere(url string) { openUI(url) }
