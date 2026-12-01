//go:build unix

package main

import (
	"fmt"
	"os"

	"github.com/jthunderbird/swarmroom/internal/agent"
)

// runAgent is `swarmroom agent daemon|stdio|adopt <state>`: the terminal holder.
func runAgent(args []string) {
	var err error
	switch {
	case len(args) > 0 && args[0] == "daemon":
		err = agent.RunDaemon()
	case len(args) > 0 && args[0] == "stdio":
		err = agent.RunStdio()
	case len(args) > 1 && args[0] == "adopt":
		err = agent.RunAdopt(args[1])
	default:
		err = fmt.Errorf("usage: swarmroom agent daemon|stdio")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "swarmroom agent:", err)
		os.Exit(1)
	}
}
