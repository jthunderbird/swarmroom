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

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
	"golang.org/x/sys/unix"
)

type ptyIO interface {
	Read([]byte) (int, error)
	Write([]byte) (int, error)
	Close() error
	Resize(cols, rows int) error
	Fd() uintptr
}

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
}

func clearCloexec(fd uintptr) error {
	_, err := unix.FcntlInt(fd, unix.F_SETFD, 0)
	return err
}

func (a *agent) upgrade(bin string) error {
	ul, ok := a.ln.(*net.UnixListener)
	if !ok {
		return errors.New("not a unix listener")
	}
	lf, err := ul.File() // dup; keep the original open so the socket survives
	if err != nil {
		return err
	}
	st := savedState{Listener: lf.Fd()}
	a.mu.Lock()
	for _, t := range a.terms {
		t.mu.Lock() // held until exec: pumps stop handing out output
		if !t.Alive {
			continue
		}
		snap := t.snapshot()
		t.emuMu.Lock()
		title := t.osc.Title
		t.emuMu.Unlock()
		fd := t.p.Fd()
		st.Terms = append(st.Terms, savedTerm{Info: t.Info, FD: fd, Snap: snap, Title: title})
		if err := clearCloexec(fd); err != nil {
			return err
		}
	}
	if err := clearCloexec(lf.Fd()); err != nil {
		return err
	}
	path := filepath.Join(stateDir(), "upgrade.json")
	b, _ := json.Marshal(st)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return err
	}
	log.Printf("upgrading to %s with %d terminals", bin, len(st.Terms))
	return syscall.Exec(bin, []string{bin, "agent", "adopt", path}, os.Environ())
}

// runAdopt is the new binary's entry after an in-place upgrade.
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
	a := &agent{terms: map[string]*term{}}
	for _, s := range st.Terms {
		_ = unix.SetNonblock(int(s.FD), true)
		f := os.NewFile(s.FD, "pty")
		t := &term{Info: s.Info, p: &filePty{File: f, fd: s.FD}, emu: vt.NewEmulator(s.Cols, s.Rows),
			subs: map[chan []byte]struct{}{}, dec: map[int]bool{}, q: make(chan emuOp, 4096)}
		pid := s.PID
		t.wait = func() error {
			var ws syscall.WaitStatus
			_, err := syscall.Wait4(pid, &ws, 0, nil)
			if err == nil && ws.ExitStatus() != 0 {
				return fmt.Errorf("exit status %d", ws.ExitStatus())
			}
			return err
		}
		t.emu.SetScrollbackSize(5000)
		t.emu.SetCallbacks(vt.Callbacks{
			EnableMode:  func(m ansi.Mode) { t.setMode(m, true) },
			DisableMode: func(m ansi.Mode) { t.setMode(m, false) },
		})
		t.osc.Title = s.Title
		go t.runEmu()
		t.pending.Add(1)
		t.q <- emuOp{data: s.Snap}
		t.startReplies()
		a.terms[t.ID] = t
		go t.pump()
	}
	log.Printf("agent %d adopted %d terminals", os.Getpid(), len(st.Terms))
	return a.serve(ln)
}
