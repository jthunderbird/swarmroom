//go:build !windows

package hosts

import (
	"os"
	"os/exec"
	"syscall"
)

// NoWindow is only needed on Windows.
func NoWindow(*exec.Cmd) {}

// Background prepares a command swarmroom runs for itself (a version check, usage stats, a
// probe script): no window on Windows; elsewhere its own session, so it has no controlling
// terminal, and the home folder as its working folder. Without this a short `opencode stats`
// inherits swarmroom's terminal and folder and looks like a live OpenCode session there.
func Background(c *exec.Cmd) {
	if c.SysProcAttr == nil {
		c.SysProcAttr = &syscall.SysProcAttr{}
	}
	c.SysProcAttr.Setsid = true
	if c.Dir == "" {
		c.Dir, _ = os.UserHomeDir()
	}
}
