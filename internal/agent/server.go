// Package agent holds terminals for swarmroom, dtach/tmux style, so harness sessions outlive
// swarmroom restarts, browser reloads and network drops.
//
// The agent is one daemon per user per host (`swarmroom agent daemon`). It owns the
// pseudo-terminals, keeps a terminal emulator per terminal so a new viewer gets the exact
// current screen (not a byte replay), and outlives every client. Clients talk to it over a
// unix socket; swarmroom reaches a remote host's agent through `ssh host … agent stdio`. Each
// connection is a yamux session and each request a stream, so one ssh connection carries any
// number of terminals plus HTTP (hivewire).
package agent

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jthunderbird/swarmroom/internal/browse"
	"github.com/jthunderbird/swarmroom/internal/fsx"
	"github.com/jthunderbird/swarmroom/internal/gitbranch"
	"github.com/jthunderbird/swarmroom/internal/harness"
	"github.com/jthunderbird/swarmroom/internal/history"
	"github.com/jthunderbird/swarmroom/internal/hosts"
	replypkg "github.com/jthunderbird/swarmroom/internal/reply"
	"github.com/jthunderbird/swarmroom/internal/usage"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	pty "github.com/aymanbagabas/go-pty"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
	"github.com/hashicorp/yamux"
	"github.com/jthunderbird/hivewire/service"
)

const scrollbackLines = 2000

// StateDir holds the socket, log and terminal list: ~/.swarmroom (%LOCALAPPDATA%\swarmroom on
// Windows), or $SWARMROOM_AGENT_DIR.
func StateDir() string {
	if d := os.Getenv("SWARMROOM_AGENT_DIR"); d != "" {
		return d
	}
	return defaultStateDir()
}

// SockPath is the agent's unix socket.
func SockPath() string { return filepath.Join(StateDir(), "agent.sock") }

func termsFile() string { return filepath.Join(StateDir(), "terms.json") }

// ptyIO is a terminal the agent holds: a new pty, or one adopted across an upgrade.
type ptyIO interface {
	Read([]byte) (int, error)
	Write([]byte) (int, error)
	Close() error
	Resize(cols, rows int) error
	Fd() uintptr
}

type viewer struct {
	ch     chan []byte
	resync atomic.Bool // fell behind: send a fresh snapshot instead of the dropped output
}

type term struct {
	Info
	p    ptyIO
	wait func() error // waits for the program to exit
	mu   sync.Mutex
	emu  *vt.Emulator
	// answerer is the viewer allowed to send automatic reports (answers to queries, focus, mouse
	// movement): the one that last typed. Guarded by mu.
	answerer *viewer
	subs     map[*viewer]struct{}
	dec      map[int]bool // DEC private modes the program turned on (mouse, bracketed paste, ...)
	// watched mirrors len(subs) without the lock: the emulator's reply reader runs while
	// runEmu holds emuMu inside emu.Write, so it must never wait for mu.
	watched atomic.Int32
	// outAt is when the program last wrote output (UnixNano)
	outAt atomic.Int64
	// The emulator runs behind the output path: pump hands it chunks through q so viewers
	// get output at full speed even when the emulator (about 12 MB/s) falls behind.
	// emuMu guards emu, dec and osc; pending counts queued ops (Add only under mu).
	emuMu   sync.Mutex
	q       chan emuOp
	pending sync.WaitGroup
	osc     oscFilter
	ended   time.Time
}

type emuOp struct {
	data       []byte
	cols, rows int
}

func newTerm(info Info, p ptyIO, wait func() error) *term {
	t := &term{Info: info, p: p, wait: wait, emu: vt.NewEmulator(info.Cols, info.Rows),
		subs: map[*viewer]struct{}{}, dec: map[int]bool{}, q: make(chan emuOp, 4096)}
	t.emu.SetScrollbackSize(scrollbackLines)
	t.emu.SetCallbacks(vt.Callbacks{
		EnableMode:  func(m ansi.Mode) { t.setMode(m, true) },
		DisableMode: func(m ansi.Mode) { t.setMode(m, false) },
	})
	go t.runEmu()
	t.startReplies()
	return t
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
	mu      sync.Mutex
	terms   map[string]*term
	orphans []Info // programs from a previous agent that crashed (see terms.json)
	ln      net.Listener
	hive    http.Handler
	hiveE   error
	hOnce   sync.Once
	bOnce   sync.Once
	browse  *browse.Manager // the browser pane's browser on this host, started on first use
}

// browser returns this host's browser manager (the browser itself starts with the first tab).
func (a *agent) browser() *browse.Manager {
	a.bOnce.Do(func() {
		m := browse.New(StateDir(), filepath.Join(StateDir(), "browser-profile"))
		a.mu.Lock()
		a.browse = m
		a.mu.Unlock()
	})
	return a.browse
}

// closeBrowser ends the browser, if one was started (before an upgrade or shutdown).
func (a *agent) closeBrowser() {
	a.mu.Lock()
	m := a.browse
	a.mu.Unlock()
	if m != nil {
		m.Close()
	}
}

// RunDaemon runs the agent until it is told to shut down.
func RunDaemon() error {
	_ = os.MkdirAll(StateDir(), 0o700)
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
	a.loadOrphans()
	return a.serve(ln)
}

func (a *agent) serve(ln net.Listener) error {
	a.ln = ln
	log.Printf("agent %s pid %d listening on %s", SelfVersion(), os.Getpid(), SockPath())
	onSignals(a.shutdown)
	go a.collect()
	go a.watchdog()
	onDumpSignal()
	for {
		c, err := ln.Accept()
		if err != nil {
			return err
		}
		go a.serveConn(c)
	}
}

// shutdown ends every held program (its whole process group), then exits. Programs ignore
// the hangup of a closed pty, so they must be ended explicitly.
func (a *agent) shutdown() {
	a.mu.Lock()
	var ts []*term
	for _, t := range a.terms {
		ts = append(ts, t)
	}
	a.mu.Unlock()
	for _, t := range ts {
		t.terminate(false)
	}
	deadline := time.Now().Add(8 * time.Second)
	for _, t := range ts {
		for time.Now().Before(deadline) && t.alive() {
			time.Sleep(50 * time.Millisecond)
		}
		if t.alive() {
			t.terminate(true)
		}
	}
	a.closeBrowser()
	_ = os.Remove(SockPath())
	_ = os.Remove(termsFile())
	log.Printf("agent shut down")
	os.Exit(0)
}

func (t *term) alive() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.Alive
}

// terminate ends the program and everything it started (SIGTERM to its process group, or
// SIGKILL with force; on Windows the process tree is always ended).
func (t *term) terminate(force bool) {
	if t.PID > 0 {
		killTree(t.PID, force)
	}
}

// SpawnDaemon starts the daemon detached from this process (new session, no terminal).
func SpawnDaemon() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	_ = os.MkdirAll(StateDir(), 0o700)
	lf, err := os.OpenFile(filepath.Join(StateDir(), "agent.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer lf.Close()
	bin, err := daemonBinary(self)
	if err != nil {
		return err
	}
	c := exec.Command(bin, "agent", "daemon")
	c.Stdout, c.Stderr, c.Stdin = lf, lf, nil
	c.Dir = daemonDir()
	c.Env = cleanEnv(os.Environ())
	if err := startDetached(c); err != nil {
		return err
	}
	go func() { _ = c.Wait() }()
	for i := 0; i < 100; i++ {
		if cn, err := net.Dial("unix", SockPath()); err == nil {
			cn.Close()
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return errors.New("agent did not start (see " + filepath.Join(StateDir(), "agent.log") + ")")
}

// cleanEnv drops variables a parent Claude Code session would leak into harnesses (they
// make a claude think it is that session's child, or borrow its name). Settings such as
// CLAUDE_CODE_USE_BEDROCK stay.
func cleanEnv(env []string) []string {
	var out []string
	for _, e := range env {
		k, _, _ := strings.Cut(e, "=")
		if !LeakedEnv[k] && k != "SSH_CONNECTION" && k != "SSH_CLIENT" && k != "SSH_TTY" {
			out = append(out, e)
		}
	}
	return out
}

// RunStdio bridges stdin/stdout to the daemon socket, starting the daemon if needed.
// swarmroom runs this on a remote host over ssh.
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

// Stop asks a running agent to end its programs and exit.
func Stop() error {
	c, err := net.Dial("unix", SockPath())
	if err != nil {
		return errors.New("no agent is running")
	}
	cl, err := Dial(c)
	if err != nil {
		return err
	}
	defer cl.Close()
	return cl.Shutdown()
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

func replyErr(w io.Writer, err error) { reply(w, map[string]any{"error": err.Error()}) }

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
	if r.Op != "attach" && r.Op != "http" && r.Op != "fsget" && r.Op != "fsput" && r.Op != "run" && r.Op != "upgrade" {
		// a request that should answer at once: note it if it did not
		t0 := time.Now()
		defer func() {
			if d := time.Since(t0); d > 5*time.Second {
				log.Printf("slow request %q: %s", r.Op, d.Round(time.Millisecond))
			}
		}()
	}
	switch r.Op {
	case "hello":
		reply(st, Hello{Version: SelfVersion(), PID: os.Getpid(), OS: runtime.GOOS, Arch: runtime.GOARCH, Upgrade: a.canUpgrade(), Release: Release})
	case "ls":
		reply(st, a.list())
	case "start":
		t, err := a.start(r)
		if err != nil {
			replyErr(st, err)
		} else {
			reply(st, t.info())
		}
	case "resize":
		if t := a.get(r.ID); t != nil {
			t.resize(r.Cols, r.Rows)
		}
		reply(st, map[string]any{"ok": true})
	case "kill":
		a.kill(r.ID, r.Force)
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
			replyErr(st, errors.New("no such terminal"))
		}
	case "run":
		reply(st, run(r))
	case "fsls":
		l, err := fsx.List(r.Dir)
		if err != nil {
			replyErr(st, err)
		} else {
			reply(st, l)
		}
	case "fsop":
		var err error
		switch {
		case len(r.Cmd) == 1 && r.Cmd[0] == "mkdir":
			err = fsx.Mkdir(r.Dir)
		case len(r.Cmd) == 1 && r.Cmd[0] == "rename":
			err = fsx.Rename(r.Dir, r.To)
		case len(r.Cmd) == 1 && r.Cmd[0] == "rm":
			err = fsx.Remove(r.Dir)
		default:
			err = errors.New("unknown file operation")
		}
		if err != nil {
			replyErr(st, err)
		} else {
			reply(st, map[string]any{"ok": true})
		}
	case "fsget":
		dir, size, err := fsx.Stat(r.Dir)
		if err != nil {
			replyErr(st, err)
			break
		}
		reply(st, map[string]any{"ok": true, "dir": dir, "size": size})
		if err := fsx.WriteTo(st, r.Dir); err != nil {
			log.Printf("fsget %s: %v", r.Dir, err)
		}
	case "fsput":
		if err := fsx.Create(r.Dir, br, r.Size, r.Overwrite, r.Mtime); err != nil {
			replyErr(st, err)
		} else {
			reply(st, map[string]any{"ok": true})
		}
	case "history":
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		reply(st, map[string]any{"entries": history.List(ctx, history.Max)})
		cancel()
	case "harness":
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		reply(st, map[string]any{"out": string(harness.Gather(ctx, r.Force))})
		cancel()
	case "reply":
		// Cmd: harness, conversation id, OpenCode's program
		if len(r.Cmd) != 3 {
			replyErr(st, errors.New("reply needs the harness, the conversation and OpenCode's program"))
			break
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		home, _ := os.UserHomeDir()
		reply(st, replypkg.Latest(ctx, home, r.Cmd[0], r.Cmd[1], r.Cmd[2]))
		cancel()
	case "branches":
		reply(st, map[string]any{"branches": gitbranch.Many(r.Dirs)})
	case "tools":
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		reply(st, map[string]any{"tools": usage.Collect(ctx)})
		cancel()
	case "upgrade":
		if len(r.Cmd) != 1 {
			replyErr(st, errors.New("upgrade needs the new binary"))
			break
		}
		replyErr(st, a.upgrade(r.Cmd[0])) // only replies if the upgrade failed
	case "shutdown":
		reply(st, map[string]any{"ok": true})
		st.Close()
		a.shutdown()
	case "attach":
		a.attach(st, br, r)
		return
	case "http":
		a.serveHTTP(st, br)
		return
	default:
		replyErr(st, fmt.Errorf("unknown op %q", r.Op))
	}
	st.Close()
}

// run executes a short command (sh -c) for swarmroom's probes, so a remote poll needs no new
// ssh connection.
func run(r Req) RunResult {
	if len(r.Cmd) == 0 {
		return RunResult{Error: "no command"}
	}
	timeout := time.Duration(r.Timeout) * time.Second
	if timeout <= 0 || timeout > 5*time.Minute {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	c := exec.CommandContext(ctx, r.Cmd[0], r.Cmd[1:]...)
	c.Dir = r.Dir
	hosts.Background(c) // no terminal: a probe's own opencode must not look like a session
	c.Env = append(cleanEnv(os.Environ()), r.Env...)
	var out, errb strings.Builder
	c.Stdout, c.Stderr = &out, &errb
	if r.Stdin != "" {
		c.Stdin = strings.NewReader(r.Stdin)
	}
	err := c.Run()
	res := RunResult{Stdout: out.String(), Stderr: errb.String()}
	if ee, ok := err.(*exec.ExitError); ok {
		res.Code = ee.ExitCode() // not an error for the caller: it reads the code
	} else if err != nil {
		res.Error, res.Code = err.Error(), -1
	}
	return res
}

func (a *agent) get(id string) *term {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.terms[id]
}

func (a *agent) kill(id string, force bool) {
	if t := a.get(id); t != nil {
		if t.alive() {
			t.terminate(force)
		} else {
			a.mu.Lock()
			delete(a.terms, id) // killing an ended terminal forgets it
			a.mu.Unlock()
		}
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for i, o := range a.orphans {
		if o.ID == id {
			if o.PID > 0 {
				killTree(o.PID, force)
			}
			a.orphans = append(a.orphans[:i], a.orphans[i+1:]...)
			break
		}
	}
	a.saveLocked()
}

func (a *agent) list() []Info {
	a.mu.Lock()
	ts := make([]*term, 0, len(a.terms))
	for _, t := range a.terms {
		ts = append(ts, t)
	}
	out := append([]Info{}, a.orphans...)
	a.mu.Unlock()
	for _, t := range ts {
		out = append(out, t.info())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Started.Before(out[j].Started) })
	return out
}

func (t *term) info() Info {
	t.mu.Lock()
	i := t.Info
	i.Viewers = len(t.subs)
	t.mu.Unlock()
	m := map[string]string{}
	for k, v := range i.Meta {
		m[k] = v
	}
	t.emuMu.Lock()
	m["title"] = t.osc.Title
	t.emuMu.Unlock()
	i.Meta = m
	return i
}

func newID() string {
	b := make([]byte, 5)
	_, _ = rand.Read(b)
	return "t" + hex.EncodeToString(b)
}

func (a *agent) start(r Req) (*term, error) {
	if len(r.Cmd) == 0 {
		return nil, errors.New("no command")
	}
	if r.ID == "" {
		r.ID = newID()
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
	t := newTerm(Info{ID: r.ID, Cmd: r.Cmd, PID: c.Process.Pid, Alive: true, Cols: r.Cols, Rows: r.Rows, Started: time.Now(), Meta: r.Meta}, p, c.Wait)
	a.mu.Lock()
	a.terms[t.ID] = t
	a.saveLocked()
	a.mu.Unlock()
	go a.pump(t)
	return t, nil
}

// startReplies passes the emulator's answers to terminal queries (cursor position, device
// attributes) to the program, but only while nobody is watching: a viewer's terminal answers.
func (t *term) startReplies() {
	go func() {
		b := make([]byte, 4096)
		for {
			n, err := t.emu.Read(b)
			if n > 0 && t.watched.Load() == 0 {
				_, _ = t.p.Write(b[:n])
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

func (a *agent) pump(t *term) {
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
			t.outAt.Store(time.Now().UnixNano())
			t.mu.Lock()
			t.pending.Add(1)
			t.q <- emuOp{data: chunk}
			for v := range t.subs {
				select {
				case v.ch <- chunk:
				default:
					v.resync.Store(true)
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
	t.Exit = "exited"
	if err != nil {
		t.Exit = err.Error()
	}
	t.ended = time.Now()
	for v := range t.subs {
		close(v.ch)
	}
	t.subs = map[*viewer]struct{}{}
	t.watched.Store(0)
	close(t.q)
	t.mu.Unlock()
	t.p.Close()
	a.mu.Lock()
	a.saveLocked()
	a.mu.Unlock()
	go func() { // unblock the reader goroutine
		for range reads {
		}
	}()
}

// collect forgets terminals that ended more than 10 minutes ago and nobody is watching.
func (a *agent) collect() {
	for range time.Tick(time.Minute) {
		a.mu.Lock()
		for id, t := range a.terms {
			t.mu.Lock()
			old := !t.Alive && len(t.subs) == 0 && time.Since(t.ended) > 10*time.Minute
			t.mu.Unlock()
			if old {
				delete(a.terms, id)
			}
		}
		a.mu.Unlock()
	}
}

func (t *term) resize(cols, rows int) bool {
	if cols <= 0 || rows <= 0 || cols > 1000 || rows > 500 {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.Alive || (cols == t.Cols && rows == t.Rows) {
		return false
	}
	t.Cols, t.Rows = cols, rows
	t.pending.Add(1)
	t.q <- emuOp{cols: cols, rows: rows}
	_ = t.p.Resize(cols, rows)
	return true
}

// redrawn waits (up to half a second) for the program to redraw after a resize: some output
// after since, then a short quiet spell. A program that does not redraw costs the half second.
func (t *term) redrawn(since time.Time) {
	end := since.Add(500 * time.Millisecond)
	for time.Now().Before(end) {
		at := t.outAt.Load()
		if at > since.UnixNano() && time.Since(time.Unix(0, at)) >= 60*time.Millisecond {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// snapshot renders the current state as bytes that rebuild it on a fresh terminal of the
// same size: scrollback, screen, cursor and the modes the program turned on. Call with mu held.
func (t *term) snapshot() []byte {
	t.settled()
	t.emuMu.Lock()
	defer t.emuMu.Unlock()
	return render(t.emu, t.dec, t.Rows)
}

func render(emu *vt.Emulator, dec map[int]bool, rows int) []byte {
	var b strings.Builder
	b.WriteString("\x1b[!p\x1b[0m\x1b[H\x1b[2J\x1b[3J") // soft reset, clear screen and scrollback
	alt := dec[1049] || dec[1047] || dec[47]
	if sb := emu.Scrollback(); sb != nil {
		for _, l := range sb.Lines() {
			b.WriteString(l.Render())
			b.WriteString("\x1b[0m\r\n")
		}
	}
	if alt {
		b.WriteString("\x1b[?1049h\x1b[H\x1b[2J")
	}
	// the screen is exactly rows lines, so after writing it the receiving terminal's screen
	// (same size) holds the same rows and absolute cursor positions line up
	lines := strings.Split(emu.Render(), "\n")
	for len(lines) < rows {
		lines = append(lines, "")
	}
	for i, l := range lines[:rows] {
		if i > 0 {
			b.WriteString("\r\n")
		}
		b.WriteString("\x1b[0m")
		b.WriteString(strings.TrimRight(l, "\r"))
	}
	b.WriteString("\x1b[0m")
	modes := make([]int, 0, len(dec))
	for m, on := range dec {
		if on && m != 1049 && m != 1047 && m != 47 && m != 25 {
			modes = append(modes, m)
		}
	}
	sort.Ints(modes)
	for _, m := range modes {
		fmt.Fprintf(&b, "\x1b[?%dh", m)
	}
	pos := emu.CursorPosition()
	fmt.Fprintf(&b, "\x1b[%d;%dH", pos.Y+1, pos.X+1)
	if emu.CursorHidden() {
		b.WriteString("\x1b[?25l")
	} else {
		b.WriteString("\x1b[?25h")
	}
	return []byte(b.String())
}

// filterInput passes what a viewer sent on, minus the automatic reports unless it is the one
// viewer that answers for the terminal (the one that last typed, or the first to attach).
func (t *term) filterInput(v *viewer, in []byte) []byte {
	out, hadAuto, used := splitInput(in)
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.subs[t.answerer]; !ok || t.answerer == nil {
		t.answerer = v
	}
	if used {
		t.answerer = v // the person is here: this viewer answers from now on
	}
	if hadAuto && t.answerer == v {
		return in // all of it, replies included
	}
	return out
}

func (a *agent) attach(st net.Conn, br *bufio.Reader, r Req) {
	defer st.Close()
	t := a.get(r.ID)
	if t == nil {
		replyErr(st, errors.New("no such terminal"))
		return
	}
	// a viewer attaching at another size than the terminal has gets the screen as the program
	// redraws it for that size, not the old screen squeezed or stretched into it
	if at := time.Now(); t.resize(r.Cols, r.Rows) {
		t.redrawn(at)
	}
	v := &viewer{ch: make(chan []byte, 1024)}
	t.mu.Lock()
	first := t.snapshot()
	alive := t.Alive
	if alive {
		t.subs[v] = struct{}{}
		t.watched.Store(int32(len(t.subs)))
	}
	cols, rows := t.Cols, t.Rows
	t.mu.Unlock()
	reply(st, map[string]any{"ok": true, "cols": cols, "rows": rows, "alive": alive})
	if _, err := st.Write(first); err != nil || !alive {
		return
	}
	go func() {
		b := make([]byte, 32<<10)
		for {
			n, err := br.Read(b)
			if n > 0 && t.alive() {
				if out := t.filterInput(v, b[:n]); len(out) > 0 {
					_, _ = t.p.Write(out)
				}
			}
			if err != nil {
				t.unsubscribe(v)
				return
			}
		}
	}()
	for chunk := range v.ch {
		if v.resync.Load() {
			// output was dropped for this viewer: replace what it has with the current screen
			t.mu.Lock()
			for len(v.ch) > 0 {
				<-v.ch
			}
			v.resync.Store(false)
			chunk = t.snapshot()
			t.mu.Unlock()
		}
		if _, err := st.Write(chunk); err != nil {
			break
		}
	}
	t.unsubscribe(v)
}

func (t *term) unsubscribe(v *viewer) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.subs[v]; ok {
		delete(t.subs, v)
		close(v.ch)
		t.watched.Store(int32(len(t.subs)))
	}
}

// ---- terms.json: what the agent holds, so programs orphaned by a crash can be found ----

type savedEntry struct {
	ID      string            `json:"id"`
	PID     int               `json:"pid"`
	Cmd     []string          `json:"cmd"`
	Meta    map[string]string `json:"meta,omitempty"`
	Started time.Time         `json:"started"`
}

// saveLocked writes the list of live programs. Call with a.mu held.
func (a *agent) saveLocked() {
	var l []savedEntry
	for _, t := range a.terms {
		t.mu.Lock()
		if t.Alive {
			l = append(l, savedEntry{ID: t.ID, PID: t.PID, Cmd: t.Cmd, Meta: t.Meta, Started: t.Started})
		}
		t.mu.Unlock()
	}
	for _, o := range a.orphans {
		l = append(l, savedEntry{ID: o.ID, PID: o.PID, Cmd: o.Cmd, Meta: o.Meta, Started: o.Started})
	}
	b, _ := json.Marshal(l)
	tmp := termsFile() + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, termsFile())
	}
}

// loadOrphans lists programs a previous agent held that are still running: that agent died
// without ending them, so their terminals are gone. They are shown so they can be ended (a
// Claude session can also be taken over again).
func (a *agent) loadOrphans() {
	b, err := os.ReadFile(termsFile())
	if err != nil {
		return
	}
	var l []savedEntry
	_ = json.Unmarshal(b, &l)
	for _, e := range l {
		if e.PID <= 0 || !processAlive(e.PID) || !sameProgram(e.PID, e.Cmd) {
			continue
		}
		a.orphans = append(a.orphans, Info{ID: e.ID, Cmd: e.Cmd, PID: e.PID, Alive: false, Orphan: true,
			Exit: "orphaned: the agent stopped unexpectedly", Started: e.Started, Meta: e.Meta})
	}
	if len(a.orphans) > 0 {
		log.Printf("found %d programs orphaned by a previous agent", len(a.orphans))
	}
	a.saveLocked()
}

// ---- HTTP (hivewire, browser pane) ----

// serveHTTP serves this host's browser pane (/browse/...) and hivewire (everything else,
// started on first use) over this stream.
func (a *agent) serveHTTP(st net.Conn, br *bufio.Reader) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/browse/ws":
			a.browser().Serve(w, r)
			return
		case r.URL.Path == "/browse/tab" && r.Method == http.MethodDelete:
			a.browser().CloseTab(w, r)
			return
		case r.URL.Path == "/browse/install" && r.Method == http.MethodPost:
			a.browser().InstallHandler(w, r)
			return
		}
		a.hOnce.Do(func() {
			svc, err := service.Start(context.Background(), nil)
			if err != nil {
				a.hiveE = err
				return
			}
			a.hive = svc.Handler()
		})
		if a.hive == nil {
			http.Error(w, fmt.Sprint(a.hiveE), 503)
			return
		}
		a.hive.ServeHTTP(w, r)
	})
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
