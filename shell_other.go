//go:build !windows

package main

import (
	"fmt"
	"log"
	"os"
)

func setupLogging() {}

// runShell waits for Ctrl+C; swarmroom runs in a terminal on Linux and macOS.
func runShell(*app) { waitForSignal() }

func fatal(err error) {
	log.SetFlags(0)
	fmt.Fprintln(os.Stderr, "swarmroom:", err)
	os.Exit(1)
}

// runningElsewhere is only used on Windows.
func runningElsewhere(string) string { return "" }
