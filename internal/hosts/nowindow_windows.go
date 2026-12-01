package hosts

import (
	"os/exec"
	"syscall"
)

// NoWindow stops a console window flashing up for each background command
// (swarmroom.exe is a windowless tray app, so every child would get its own console).
func NoWindow(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
}
