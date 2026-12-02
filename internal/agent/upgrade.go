//go:build unix

package agent

// In-place upgrade: the running agent execs a new binary in the same process (same pid), so
// the programs it holds stay its children and their terminals stay open. The pty master fds
// and the listening socket are inherited; each terminal's screen is carried over as a
// snapshot and fed to a fresh emulator.

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

// filePty is an adopted pty master.
type filePty struct {
	*os.File
	fd uintptr
}

func (f *filePty) Fd() uintptr { return f.fd }
func (f *filePty) Resize(cols, rows int) error {
	return unix.IoctlSetWinsize(int(f.fd), unix.TIOCSWINSZ, &unix.Winsize{Col: uint16(cols), Row: uint16(rows)})
}

type savedTerm struct {
	Info
	FD    uintptr `json:"fd"`
	Snap  []byte  `json:"snap"`
	Title string  `json:"title"`
}

type savedState struct {
	Listener uintptr     `json:"listener"`
	Terms    []savedTerm `json:"terms"`
	Orphans  []Info      `json:"orphans,omitempty"`
}

func setCloexec(fd uintptr, on bool) error {
	flag := 0
	if on {
		flag = unix.FD_CLOEXEC
	}
	_, err := unix.FcntlInt(fd, unix.F_SETFD, flag)
	return err
}

// upgrade replaces this agent with bin in the same process. It only returns on failure, and
// then everything is as it was.
func (a *agent) upgrade(bin string) error {
	if st, err := os.Stat(bin); err != nil || st.IsDir() || st.Mode()&0o111 == 0 {
		return fmt.Errorf("not an executable: %s", bin)
	}
	ul, ok := a.ln.(*net.UnixListener)
	if !ok {
		return errors.New("not a unix listener")
	}
	lf, err := ul.File() // a dup; the original stays open so the socket survives either way
	if err != nil {
		return err
	}
	defer lf.Close()
	st := savedState{Listener: lf.Fd()}
	// End the browser first: closeBrowser takes a.mu, so called below (with a.mu held) it
	// waited on itself forever, holding every terminal's lock (v0.0.13: every session froze).
	// Its tabs reopen at their pages once the viewers reconnect.
	a.closeBrowser()
	a.mu.Lock()
	defer a.mu.Unlock()
	var locked []*term
	var fds []uintptr
	undo := func() {
		for _, fd := range fds {
			_ = setCloexec(fd, true)
		}
		for _, t := range locked {
			t.mu.Unlock()
		}
	}
	for _, t := range a.terms {
		t.mu.Lock() // held until exec: pumps stop handing out output
		locked = append(locked, t)
		if !t.Alive {
			continue
		}
		snap := t.snapshot()
		t.emuMu.Lock()
		title := t.osc.Title
		t.emuMu.Unlock()
		fd := t.p.Fd()
		if err := setCloexec(fd, false); err != nil {
			undo()
			return err
		}
		fds = append(fds, fd)
		st.Terms = append(st.Terms, savedTerm{Info: t.Info, FD: fd, Snap: snap, Title: title})
	}
	st.Orphans = a.orphans
	if err := setCloexec(lf.Fd(), false); err != nil {
		undo()
		return err
	}
	fds = append(fds, lf.Fd())
	path := filepath.Join(StateDir(), "upgrade.json")
	b, _ := json.Marshal(st)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		undo()
		return err
	}
	log.Printf("upgrading %s to %s with %d terminals", SelfVersion(), bin, len(st.Terms))
	err = syscall.Exec(bin, []string{bin, "agent", "adopt", path}, os.Environ())
	undo()
	return err
}

// RunAdopt is the new binary's entry after an in-place upgrade.
func RunAdopt(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	_ = os.Remove(path)
	var st savedState
	if err := json.Unmarshal(b, &st); err != nil {
		return err
	}
	ln, err := net.FileListener(os.NewFile(st.Listener, "listener"))
	if err != nil {
		return err
	}
	_ = setCloexec(st.Listener, true)
	a := &agent{terms: map[string]*term{}, orphans: st.Orphans}
	for _, s := range st.Terms {
		_ = setCloexec(s.FD, true)
		_ = unix.SetNonblock(int(s.FD), true)
		pid := s.PID
		wait := func() error {
			var ws syscall.WaitStatus
			for {
				_, err := syscall.Wait4(pid, &ws, 0, nil)
				if err == syscall.EINTR {
					continue
				}
				if err == nil && ws.ExitStatus() != 0 {
					return fmt.Errorf("exit status %d", ws.ExitStatus())
				}
				return err
			}
		}
		t := newTerm(s.Info, &filePty{File: os.NewFile(s.FD, "pty"), fd: s.FD}, wait)
		t.osc.Title = s.Title
		t.pending.Add(1)
		t.q <- emuOp{data: s.Snap}
		a.terms[t.ID] = t
		go a.pump(t)
	}
	a.saveLocked()
	log.Printf("agent %s pid %d adopted %d terminals", SelfVersion(), os.Getpid(), len(st.Terms))
	return a.serve(ln)
}
