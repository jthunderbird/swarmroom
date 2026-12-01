//go:build !windows

package hosts

import "os/exec"

// NoWindow is only needed on Windows.
func NoWindow(*exec.Cmd) {}
