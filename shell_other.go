//go:build !windows

package main

import (
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func setupLogging() {}

// runShell waits for Ctrl+C, or for the app window to be closed: swarmroom runs in a terminal (or
// from a launcher) on Linux and macOS and ends with its window, like the Windows app.
func runShell(a *app) {
	closed := make(chan struct{})
	if w := a.window; w != nil {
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
