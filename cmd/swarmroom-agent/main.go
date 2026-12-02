// swarmroom-agent is the agent alone, for remote hosts: swarmroom copies it to
// ~/.swarmroom/bin/<version>/ over ssh and runs `swarmroom-agent agent stdio`. It holds the
// host's terminals and serves hivewire there. Releases embed it (gzipped) for linux/amd64 and
// linux/arm64; see internal/agent.
package main

import (
	"os"

	"github.com/jthunderbird/swarmroom/internal/agent"
)

var version = "dev" // the release; the agent's own version is its hash (agent.SelfVersion)

func main() {
	agent.Release = version
	args := os.Args[1:]
	if len(args) > 0 && args[0] == "--version" {
		println("swarmroom-agent", version, agent.SelfVersion())
		return
	}
	if len(args) > 0 && args[0] == "agent" {
		args = args[1:]
	}
	os.Exit(agent.Main(args))
}
