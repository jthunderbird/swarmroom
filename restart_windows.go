package main

import (
	"os"
	"os/exec"
	"strconv"
	"time"
)

const afterEnv = "SWARMROOM_AFTER"

// relaunch starts the program at exe with the same arguments and ends this process. Windows has no
// way to replace a running process in place, so the new one waits for this one to end (see
// afterPrevious) before it takes the port and opens its window.
func relaunch(a *app, exe string) error {
	cmd := exec.Command(exe, os.Args[1:]...)
	cmd.Env = append(os.Environ(), afterEnv+"="+strconv.Itoa(os.Getpid()))
	if err := cmd.Start(); err != nil {
		return err
	}
	os.Exit(0)
	return nil
}

// afterPrevious waits (up to 15 s) for the swarmroom this one replaces to end.
func afterPrevious() {
	v := os.Getenv(afterEnv)
	if v == "" {
		return
	}
	_ = os.Unsetenv(afterEnv)
	go refreshIcons() // a new version may carry a new icon
	pid, err := strconv.Atoi(v)
	if err != nil {
		return
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return
	}
	done := make(chan struct{})
	go func() { _, _ = p.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
	}
}

// waitWindow is not used on Windows: the window is swarmroom's own.
func waitWindow(int) {}
