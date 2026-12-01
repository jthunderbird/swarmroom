//go:build unix

// Package agent holds harness terminals for swarmroom, dtach/tmux style (proof of concept).
//
// The agent is one daemon per user per host. It owns pseudo-terminals, keeps a virtual
// terminal emulator per terminal (so a new viewer gets the exact current screen, not a byte
// replay), and outlives every client. Clients talk to it over a unix socket; remote clients
// reach the same socket through `ssh host srpoc stdio`. Each connection is a yamux session,
// so one ssh connection carries any number of terminals plus HTTP (hivewire).
package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	pty "github.com/aymanbagabas/go-pty"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
	"github.com/hashicorp/yamux"
	"github.com/jthunderbird/hivewire/service"
)

func stateDir() string {
	if d := os.Getenv("SWARMROOM_AGENT_DIR"); d != "" {
		return d
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".swarmroom")
}

func SockPath() string { return filepath.Join(stateDir(), "agent.sock") }

type term struct {
	Info
	p    ptyIO
	wait func() error // waits for the program to exit
	mu   sync.Mutex
	emu  *vt.Emulator
	raw  []byte // raw output tail, for comparison with the emulator snapshot
	subs map[chan []byte]struct{}
	dec  map[int]bool // DEC private modes the program turned on (mouse, bracketed paste, ...)
	// watched mirrors len(subs) without the lock: the emulator's reply reader runs while
	// pump holds mu inside emu.Write, so it must never take mu.
	watched atomic.Int32
	// The emulator runs behind the output path: pump hands it chunks through q so viewers
	// get output at full speed even when the emulator (about 12 MB/s) falls behind.
	// emuMu guards emu and dec; pending counts queued chunks (Add only under mu).
	emuMu   sync.Mutex
	q       chan emuOp
	pending sync.WaitGroup
	osc     oscFilter // guarded by emuMu
}

type emuOp struct {
	data       []byte
	cols, rows int
}

func (t *term) runEmu() {
	for op := range t.q {
		t.emuMu.Lock()
		if op.data != nil {
			_, _ = t.emu.Write(t.osc.Filter(op.data))
		} else {
			t.emu.Resize(op.cols, op.rows)
		}
		t.emuMu.Unlock()
		t.pending.Done()
	}
	_ = t.emu.Close()
}

// settled waits until the emulator has seen every byte sent so far. Call with mu held.
func (t *term) settled() { t.pending.Wait() }

type agent struct {
	mu    sync.Mutex
	terms map[string]*term
	hive  http.Handler
	ln    net.Listener
	hiveE error
	hOnce sync.Once
}

func RunDaemon() error {
	_ = os.MkdirAll(stateDir(), 0o700)
	if c, err := net.Dial("unix", SockPath()); err == nil {
		c.Close()
		return errors.New("agent already running")
	}
	_ = os.Remove(SockPath())
	ln, err := net.Listen("unix", SockPath())
	if err != nil {
		return err
	}
	_ = os.Chmod(SockPath(), 0o600)
	a := &agent{terms: map[string]*term{}}
	return a.serve(ln)
}

func (a *agent) serve(ln net.Listener) error {
	a.ln = ln
	log.Printf("agent %d listening on %s", os.Getpid(), SockPath())
	for {
		c, err := ln.Accept()
		if err != nil {
			return err
		}
		go a.serveConn(c)
	}
}

// spawnDaemon starts the daemon detached from this process (new session, no terminal).
func SpawnDaemon() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	_ = os.MkdirAll(stateDir(), 0o700)
	lf, err := os.OpenFile(filepath.Join(stateDir(), "agent.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	c := exec.Command(self, "agent", "daemon")
	c.Stdout, c.Stderr, c.Stdin = lf, lf, nil
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	c.Env = cleanEnv(os.Environ())
	if err := c.Start(); err != nil {
		return err
	}
	go c.Wait()
	for i := 0; i < 50; i++ {
		if cn, err := net.Dial("unix", SockPath()); err == nil {
			cn.Close()
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return errors.New("agent did not start")
}

// cleanEnv drops variables a parent Claude Code session would leak into harnesses (they
// make a claude think it is that session's child, or borrow its name). Settings such as
// CLAUDE_CODE_USE_BEDROCK stay.
func cleanEnv(env []string) []string {
	drop := map[string]bool{"CLAUDECODE": true, "AI_AGENT": true, "CLAUDE_PID": true, "CLAUDE_EFFORT": true,
		"CLAUDE_CODE_ENTRYPOINT": true, "CLAUDE_CODE_EXECPATH": true, "CLAUDE_CODE_SSE_PORT": true,
		"CLAUDE_CODE_SESSION_ID": true, "CLAUDE_CODE_SESSION_ATTENDED": true, "CLAUDE_CODE_BRIDGE_SESSION_ID": true,
		"CLAUDE_CODE_CHILD_SESSION": true, "CLAUDE_CODE_CHILD_NOTES_DIR": true, "CLAUDE_CODE_MESSAGING_SOCKET": true,
		"CLAUDE_CODE_MESSAGING_TOKEN": true, "CLAUDE_JOB_DIR": true, "CLAUDE_CODE_HOST_SHORT_TEMP_DIRS": true,
		"SSH_CONNECTION": true, "SSH_CLIENT": true, "SSH_TTY": true}
	var out []string
	for _, e := range env {
		k, _, _ := strings.Cut(e, "=")
		if !drop[k] {
			out = append(out, e)
		}
	}
	return out
}

// runStdio bridges stdin/stdout to the daemon socket, starting the daemon if needed.
// This is what swarmroom runs on a remote host over ssh.
func RunStdio() error {
	c, err := net.Dial("unix", SockPath())
	if err != nil {
		if err := SpawnDaemon(); err != nil {
			return err
		}
		if c, err = net.Dial("unix", SockPath()); err != nil {
			return err
		}
	}
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(c, os.Stdin); done <- struct{}{} }()
	go func() { _, _ = io.Copy(os.Stdout, c); done <- struct{}{} }()
	<-done
	return nil
}

func (a *agent) serveConn(c net.Conn) {
	cfg := yamux.DefaultConfig()
	cfg.LogOutput = io.Discard
	s, err := yamux.Server(c, cfg)
	if err != nil {
		c.Close()
		return
	}
	for {
		st, err := s.Accept()
		if err != nil {
			return
		}
		go a.serveStream(st)
	}
}

func reply(w io.Writer, v any) { b, _ := json.Marshal(v); _, _ = w.Write(append(b, '\n')) }

func (a *agent) serveStream(st net.Conn) {
	br := bufio.NewReader(st)
	line, err := br.ReadBytes('\n')
	if err != nil {
		st.Close()
		return
	}
	var r Req
	if json.Unmarshal(line, &r) != nil {
		st.Close()
		return
	}
	switch r.Op {
	case "ping":
		reply(st, map[string]any{"ok": true, "pid": os.Getpid()})
	case "ls":
		reply(st, a.list())
	case "start":
		t, err := a.start(r)
		if err != nil {
			reply(st, map[string]any{"error": err.Error()})
		} else {
			reply(st, t.snapshotInfo())
		}
	case "resize":
		if t := a.get(r.ID); t != nil {
			t.resize(r.Cols, r.Rows)
		}
		reply(st, map[string]any{"ok": true})
	case "kill":
		if t := a.get(r.ID); t != nil && t.PID > 0 {
			_ = syscall.Kill(t.PID, syscall.SIGTERM)
		}
		reply(st, map[string]any{"ok": true})
	case "snap":
		if t := a.get(r.ID); t != nil {
			t.mu.Lock()
			t.settled()
			t.emuMu.Lock()
			s := t.emu.String()
			t.emuMu.Unlock()
			t.mu.Unlock()
			reply(st, map[string]any{"text": s})
		} else {
			reply(st, map[string]any{"error": "no such terminal"})
		}
	case "upgrade":
		err := a.upgrade(r.Cmd[0])
		reply(st, map[string]any{"error": fmt.Sprint(err)})
	case "attach":
		a.attach(st, br, r)
		return
	case "http":
		a.serveHTTP(st, br)
		return
	}
	st.Close()
}

func (a *agent) get(id string) *term {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.terms[id]
}

func (a *agent) list() []Info {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []Info{}
	for _, t := range a.terms {
		out = append(out, t.snapshotInfo())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Started.Before(out[j].Started) })
	return out
}

func (t *term) snapshotInfo() Info {
	t.mu.Lock()
	defer t.mu.Unlock()
	i := t.Info
	i.Viewers = len(t.subs)
	t.emuMu.Lock()
	if i.Meta == nil {
		i.Meta = map[string]string{}
	} else {
		m := map[string]string{}
		for k, v := range i.Meta {
			m[k] = v
		}
		i.Meta = m
	}
	i.Meta["title"] = t.osc.Title
	t.emuMu.Unlock()
	return i
}

func (a *agent) start(r Req) (*term, error) {
	if len(r.Cmd) == 0 {
		return nil, errors.New("no command")
	}
	if r.ID == "" {
		r.ID = fmt.Sprintf("t%d", time.Now().UnixNano()%1e9)
	}
	if a.get(r.ID) != nil {
		return nil, errors.New("id in use")
	}
	if r.Cols <= 0 || r.Rows <= 0 {
		r.Cols, r.Rows = 120, 32
	}
	p, err := pty.New()
	if err != nil {
		return nil, err
	}
	_ = p.Resize(r.Cols, r.Rows)
	c := p.Command(r.Cmd[0], r.Cmd[1:]...)
	c.Dir = r.Dir
	c.Env = append(append(cleanEnv(os.Environ()), "TERM=xterm-256color", "COLORTERM=truecolor"), r.Env...)
	if err := c.Start(); err != nil {
		p.Close()
		return nil, err
	}
	t := &term{
		Info: Info{ID: r.ID, Cmd: r.Cmd, PID: c.Process.Pid, Alive: true, Cols: r.Cols, Rows: r.Rows, Started: time.Now(), Meta: r.Meta},
		p:    p, wait: c.Wait, emu: vt.NewEmulator(r.Cols, r.Rows), subs: map[chan []byte]struct{}{}, dec: map[int]bool{}, q: make(chan emuOp, 4096),
	}
	go t.runEmu()
	t.emu.SetScrollbackSize(5000)
	t.emu.SetCallbacks(vt.Callbacks{
		EnableMode:  func(m ansi.Mode) { t.setMode(m, true) },
		DisableMode: func(m ansi.Mode) { t.setMode(m, false) },
	})
	t.startReplies()
	a.mu.Lock()
	a.terms[t.ID] = t
	a.mu.Unlock()
	go t.pump()
	return t, nil
}

// startReplies passes the emulator's answers to terminal queries (cursor position, device
// attributes) to the program, but only while nobody is watching: a viewer's terminal answers.
func (t *term) startReplies() {
	go func() {
		b := make([]byte, 4096)
		for {
			n, err := t.emu.Read(b)
			if n > 0 {
				if t.watched.Load() == 0 {
					_, _ = t.p.Write(b[:n])
				}
			}
			if err != nil {
				return
			}
		}
	}()
}

func (t *term) setMode(m ansi.Mode, on bool) {
	if d, ok := m.(ansi.DECMode); ok {
		t.dec[int(d)] = on // called with emuMu held (from emu.Write in runEmu)
	}
}

const rawTail = 512 << 10

func (t *term) pump() {
	// The program's exit, not the pty's EOF, ends a terminal: the parent's copy of the slave
	// (and any orphaned grandchildren) can keep the pty open forever (seen with opencode).
	exited := make(chan error, 1)
	go func() { exited <- t.wait() }()
	reads := make(chan []byte)
	go func() {
		for {
			b := make([]byte, 32<<10)
			n, err := t.p.Read(b)
			if n > 0 {
				reads <- b[:n]
			}
			if err != nil {
				close(reads)
				return
			}
		}
	}()
	var err error
	var grace <-chan time.Time
loop:
	for {
		select {
		case chunk, ok := <-reads:
			if !ok {
				if exited != nil {
					err = <-exited
				}
				break loop
			}
			t.mu.Lock()
			t.pending.Add(1)
			t.q <- emuOp{data: chunk}
			t.raw = append(t.raw, chunk...)
			if len(t.raw) > 2*rawTail {
				t.raw = append([]byte(nil), t.raw[len(t.raw)-rawTail:]...)
			}
			for ch := range t.subs {
				select {
				case ch <- chunk:
				default:
				}
			}
			t.mu.Unlock()
		case err = <-exited:
			exited = nil
			grace = time.After(300 * time.Millisecond) // let the last output drain
		case <-grace:
			break loop
		}
	}
	t.mu.Lock()
	t.Alive = false
	t.Exit = fmt.Sprint(err)
	for ch := range t.subs {
		close(ch)
	}
	t.subs = map[chan []byte]struct{}{}
	t.watched.Store(0)
	close(t.q)
	t.mu.Unlock()
	t.p.Close()
	go func() { // unblock the reader goroutine
		for range reads {
		}
	}()
}

func (t *term) resize(cols, rows int) {
	if cols <= 0 || rows <= 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.Alive || (cols == t.Cols && rows == t.Rows) {
		return
	}
	t.Cols, t.Rows = cols, rows
	t.pending.Add(1)
	t.q <- emuOp{cols: cols, rows: rows}
	_ = t.p.Resize(cols, rows)
}

// snapshot renders the current state as bytes that rebuild it on a fresh terminal of the
// same size: scrollback, screen, cursor and the modes the program turned on. Called with t.mu held.
func (t *term) snapshot() []byte {
	t.settled()
	t.emuMu.Lock()
	defer t.emuMu.Unlock()
	var b strings.Builder
	b.WriteString("\x1b[!p\x1b[0m\x1b[H\x1b[2J\x1b[3J") // soft reset, clear screen and scrollback
	alt := t.dec[1049] || t.dec[1047] || t.dec[47]
	if sb := t.emu.Scrollback(); sb != nil {
		for _, l := range sb.Lines() {
			b.WriteString(l.Render())
			b.WriteString("\x1b[0m\r\n")
		}
	}
	if alt {
		b.WriteString("\x1b[?1049h\x1b[H\x1b[2J")
	}
	// the screen is exactly Rows lines, so after writing it the receiving terminal's screen
	// (same size) holds the same rows and absolute cursor positions line up
	lines := strings.Split(t.emu.Render(), "\n")
	for len(lines) < t.Rows {
		lines = append(lines, "")
	}
	for i, l := range lines[:t.Rows] {
		if i > 0 {
			b.WriteString("\r\n")
		}
		b.WriteString("\x1b[0m")
		b.WriteString(strings.TrimRight(l, "\r"))
	}
	b.WriteString("\x1b[0m")
	for m, on := range t.dec {
		if on && m != 1049 && m != 1047 && m != 47 {
			fmt.Fprintf(&b, "\x1b[?%dh", m)
		}
	}
	pos := t.emu.CursorPosition()
	fmt.Fprintf(&b, "\x1b[%d;%dH", pos.Y+1, pos.X+1)
	if t.emu.CursorHidden() {
		b.WriteString("\x1b[?25l")
	} else {
		b.WriteString("\x1b[?25h")
	}
	return []byte(b.String())
}

func (a *agent) attach(st net.Conn, br *bufio.Reader, r Req) {
	defer st.Close()
	t := a.get(r.ID)
	if t == nil {
		reply(st, map[string]any{"error": "no such terminal"})
		return
	}
	t.resize(r.Cols, r.Rows)
	ch := make(chan []byte, 512)
	t.mu.Lock()
	var first []byte
	if r.Raw {
		first = append([]byte(nil), t.raw...)
	} else {
		first = t.snapshot()
	}
	alive := t.Alive
	if alive {
		t.subs[ch] = struct{}{}
		t.watched.Store(int32(len(t.subs)))
	}
	t.mu.Unlock()
	reply(st, map[string]any{"ok": true, "cols": t.Cols, "rows": t.Rows, "alive": alive})
	if _, err := st.Write(first); err != nil || !alive {
		return
	}
	go func() {
		b := make([]byte, 32<<10)
		for {
			n, err := br.Read(b)
			if n > 0 {
				t.mu.Lock()
				ok := t.Alive
				t.mu.Unlock()
				if ok {
					_, _ = t.p.Write(b[:n])
				}
			}
			if err != nil {
				t.mu.Lock()
				if _, ok := t.subs[ch]; ok {
					delete(t.subs, ch)
					close(ch)
					t.watched.Store(int32(len(t.subs)))
				}
				t.mu.Unlock()
				return
			}
		}
	}()
	for chunk := range ch {
		if _, err := st.Write(chunk); err != nil {
			break
		}
	}
	t.mu.Lock()
	if _, ok := t.subs[ch]; ok {
		delete(t.subs, ch)
		close(ch)
		t.watched.Store(int32(len(t.subs)))
	}
	t.mu.Unlock()
}

// serveHTTP serves hivewire (started on first use) over this stream.
func (a *agent) serveHTTP(st net.Conn, br *bufio.Reader) {
	a.hOnce.Do(func() {
		svc, err := service.Start(context.Background(), nil)
		if err != nil {
			a.hiveE = err
			return
		}
		a.hive = svc.Handler()
	})
	h := a.hive
	if h == nil {
		h = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, fmt.Sprint(a.hiveE), 503) })
	}
	l := &oneConnListener{c: &bufConn{Conn: st, r: br}, done: make(chan struct{})}
	srv := &http.Server{Handler: h, ConnState: func(_ net.Conn, s http.ConnState) {
		if s == http.StateClosed || s == http.StateHijacked {
			l.close()
		}
	}}
	_ = srv.Serve(l)
}

type bufConn struct {
	net.Conn
	r *bufio.Reader
}

func (b *bufConn) Read(p []byte) (int, error) { return b.r.Read(p) }

type oneConnListener struct {
	c    net.Conn
	once sync.Once
	done chan struct{}
	dc   sync.Once
}

func (l *oneConnListener) Accept() (net.Conn, error) {
	var c net.Conn
	l.once.Do(func() { c = l.c })
	if c != nil {
		return c, nil
	}
	<-l.done
	return nil, net.ErrClosed
}
func (l *oneConnListener) close()         { l.dc.Do(func() { close(l.done) }) }
func (l *oneConnListener) Close() error   { l.close(); return nil }
func (l *oneConnListener) Addr() net.Addr { return &net.UnixAddr{Name: "yamux", Net: "unix"} }
