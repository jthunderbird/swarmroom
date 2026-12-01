//go:build windows

package agent

import (
	"fmt"
	"os"
)

// Main: the agent does not run on Windows yet (planned, phase 6).
func Main([]string) int {
	fmt.Fprintln(os.Stderr, "swarmroom agent: not available on Windows yet")
	return 1
}

// Stop has nothing to stop on Windows yet.
func Stop() error { return nil }
