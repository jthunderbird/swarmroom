//go:build unix

package agent

import (
	"fmt"
	"os"
)

// Main is `swarmroom agent daemon|stdio|stop|adopt <state>` (also `swarmroom-agent agent …`).
func Main(args []string) int {
	var err error
	switch {
	case len(args) > 0 && args[0] == "daemon":
		err = RunDaemon()
	case len(args) > 0 && args[0] == "stdio":
		err = RunStdio()
	case len(args) > 0 && args[0] == "stop":
		err = Stop()
	case len(args) > 0 && args[0] == "version":
		fmt.Println(SelfVersion())
	case len(args) > 1 && args[0] == "adopt":
		err = RunAdopt(args[1])
	default:
		err = fmt.Errorf("usage: agent daemon|stdio|stop|version")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "swarmroom agent:", err)
		return 1
	}
	return 0
}
