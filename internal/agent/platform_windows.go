//go:build windows

package agent

// The agent on Windows: a detached process (no console, out of swarmroom's job object) that
// holds ConPTY terminals and listens on an AF_UNIX socket in %LOCALAPPDATA%\swarmroom.
//
// Windows has no exec-in-place, so an agent there can't be upgraded while it holds programs:
// swarmroom keeps using it (the protocol is versioned through hello) and upgrades it once it
// holds nothing.

import (
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"

	"golang.org/x/sys/windows"
)

func defaultStateDir() string {
	if d := os.Getenv("LOCALAPPDATA"); d != "" {
		return filepath.Join(d, "swarmroom")
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".swarmroom")
}

func daemonDir() string { return StateDir() }

// daemonBinary runs the daemon from a copy of swarmroom in %LOCALAPPDATA%\swarmroom\bin\<version>,
// because Windows can't replace a running exe: swarmroom.exe itself stays free to update.
// Copies of versions no agent runs any more are removed.
func daemonBinary(self string) (string, error) {
	ver := SelfVersion()
	root := filepath.Join(StateDir(), "bin")
	dir := filepath.Join(root, ver)
	dst := filepath.Join(dir, "swarmroom-agent.exe")
	if _, err := os.Stat(dst); err != nil {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", err
		}
		b, err := os.ReadFile(self)
		if err != nil {
			return "", err
		}
		tmp := dst + ".tmp"
		if err := os.WriteFile(tmp, b, 0o700); err != nil {
			return "", err
		}
		if err := os.Rename(tmp, dst); err != nil {
			return "", err
		}
	}
	if old, _ := os.ReadDir(root); len(old) > 1 {
		for _, e := range old {
			if e.Name() != ver {
				_ = os.RemoveAll(filepath.Join(root, e.Name())) // fails while an old agent still runs it
			}
		}
	}
	return dst, nil
}

// startDetached starts the daemon with no console, in its own process group, and out of
// swarmroom's job (so closing swarmroom doesn't end it). Where the job forbids breaking away,
// it starts without that flag.
func startDetached(c *exec.Cmd) error {
	flags := uint32(windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP)
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags | windows.CREATE_BREAKAWAY_FROM_JOB, HideWindow: true}
	if err := c.Start(); err == nil {
		return nil
	}
	c2 := exec.Command(c.Path, c.Args[1:]...)
	c2.Dir, c2.Env, c2.Stdin, c2.Stdout, c2.Stderr = c.Dir, c.Env, c.Stdin, c.Stdout, c.Stderr
	c2.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags, HideWindow: true}
	*c = *c2
	return c.Start()
}

func onSignals(stop func()) {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sig
		stop()
	}()
}

// killTree ends pid and its children. Console programs have no SIGTERM, so both cases end the
// tree; the harnesses write their conversations as they go.
func killTree(pid int, _ bool) {
	c := exec.Command("taskkill", "/PID", strconv.Itoa(pid), "/T", "/F")
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	if c.Run() != nil {
		if p, err := os.FindProcess(pid); err == nil {
			_ = p.Kill()
		}
	}
}

func processAlive(pid int) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if windows.GetExitCodeProcess(h, &code) != nil {
		return false
	}
	return code == 259 // STILL_ACTIVE
}

// sameProgram checks that pid still runs cmd (pids are reused).
func sameProgram(pid int, cmd []string) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_PATH)
	n := uint32(len(buf))
	if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) != nil || len(cmd) == 0 {
		return true
	}
	base := func(s string) string {
		b := filepath.Base(s)
		return b[:len(b)-len(filepath.Ext(b))]
	}
	return equalFold(base(windows.UTF16ToString(buf[:n])), base(cmd[0]))
}

func equalFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		x, y := a[i], b[i]
		if 'A' <= x && x <= 'Z' {
			x += 'a' - 'A'
		}
		if 'A' <= y && y <= 'Z' {
			y += 'a' - 'A'
		}
		if x != y {
			return false
		}
	}
	return true
}

// canUpgrade: only an agent that holds no running program can be replaced.
func (a *agent) canUpgrade() bool {
	for _, i := range a.list() {
		if i.Alive {
			return false
		}
	}
	return true
}

// upgrade on Windows: an idle agent exits, and swarmroom starts the new one. The new binary
// path is not needed (swarmroom starts itself).
func (a *agent) upgrade(string) error {
	if !a.canUpgrade() {
		return errors.New("the agent holds running programs; it is upgraded once they end")
	}
	_ = a.ln.Close()
	_ = os.Remove(SockPath())
	_ = os.Remove(termsFile())
	os.Exit(0)
	return nil
}

// RunAdopt is unix only (in-place upgrade).
func RunAdopt(string) error { return errors.New("not supported on Windows") }

// onDumpSignal: Windows has no SIGUSR1; the lock watchdog still writes stacks when stuck.
func onDumpSignal() {}
