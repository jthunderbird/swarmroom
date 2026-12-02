//go:build unix

package agent

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

func defaultStateDir() string {
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".swarmroom")
}

func daemonDir() string { return "/" }

// daemonBinary is the program the daemon runs: swarmroom itself (it upgrades in place).
func daemonBinary(self string) (string, error) { return self, nil }

// startDetached starts the daemon in its own session, without a terminal.
func startDetached(c *exec.Cmd) error {
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return c.Start()
}

// onSignals runs stop on SIGTERM or SIGINT. A hangup (the ssh connection that started the
// agent closing) is ignored: outliving it is the point.
func onSignals(stop func()) {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
	signal.Ignore(syscall.SIGHUP)
	go func() {
		<-sig
		stop()
	}()
}

// killTree signals pid's process group (each program leads its own session), or pid alone.
func killTree(pid int, force bool) {
	sig := syscall.SIGTERM
	if force {
		sig = syscall.SIGKILL
	}
	if syscall.Kill(-pid, sig) != nil {
		_ = syscall.Kill(pid, sig)
	}
}

func processAlive(pid int) bool { return syscall.Kill(pid, 0) == nil }

// sameProgram checks that pid still runs cmd (pids are reused).
func sameProgram(pid int, cmd []string) bool {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		return runtime.GOOS != "linux" // no /proc (macOS): trust the pid
	}
	args := strings.Split(strings.TrimRight(string(b), "\x00"), "\x00")
	return len(args) > 0 && len(cmd) > 0 && filepath.Base(args[0]) == filepath.Base(cmd[0])
}

// canUpgrade: on unix the agent replaces itself in place, terminals and all.
func (a *agent) canUpgrade() bool { return true }

// onDumpSignal: `kill -USR1 <agent pid>` writes every goroutine's stack to the agent's log
// (the agent keeps running).
func onDumpSignal() {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGUSR1)
	go func() {
		for range ch {
			log.Printf("SIGUSR1: every goroutine:\n%s", stacks())
		}
	}()
}
