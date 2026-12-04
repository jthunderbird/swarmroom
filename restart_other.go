//go:build !windows

package main

import (
	"os"
	"strconv"
	"syscall"
)

// relaunch replaces this process with the program at exe and the same arguments. The process id
// stays (a service manager keeps tracking it), and so does the app window, which is a child of this
// process: its id is passed on so the new program watches it instead of opening another.
func relaunch(a *app, exe string) error {
	env := os.Environ()
	if a.window != nil && a.window.Process != nil {
		env = append(env, windowPidEnv+"="+strconv.Itoa(a.window.Process.Pid))
	} else if a.windowPid > 0 {
		env = append(env, windowPidEnv+"="+strconv.Itoa(a.windowPid))
	}
	return syscall.Exec(exe, os.Args, env)
}

// waitWindow waits for the app window process pid (a child of this process) to end.
func waitWindow(pid int) {
	var ws syscall.WaitStatus
	for {
		if _, err := syscall.Wait4(pid, &ws, 0, nil); err != syscall.EINTR {
			return
		}
	}
}

// afterPrevious: nothing to wait for (the new program replaced the old one in place).
func afterPrevious() {}
