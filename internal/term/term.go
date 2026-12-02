// Package term runs programs in pseudo-terminals (ConPTY on Windows) and lets any number of
// browser panes watch and type into them. A terminal outlives the pane that opened it, so a
// reload or a second device picks up where the first left off (recent output is replayed).
package term

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"sync"
	"time"

	pty "github.com/aymanbagabas/go-pty"
)

const scrollback = 512 << 10

// Info is what the UI lists.
type Info struct {
	ID      string    `json:"id"`
	Host    string    `json:"host"`
	Kind    string    `json:"kind"` // shell | attach
	Session string    `json:"session,omitempty"`
	Title   string    `json:"title"`
	Cwd     string    `json:"cwd,omitempty"`
	Alive   bool      `json:"alive"`
	Started time.Time `json:"started"`
	Viewers int       `json:"viewers"`
	Orphan  bool      `json:"orphan,omitempty"` // agent: still running, but its terminal is gone
	PID     int       `json:"pid,omitempty"`    // agent: the program's process id
	// Mine: this swarmroom opened it. An agent can be shared by several swarmrooms (this
	// computer's, and others reaching the host over ssh), each with its own layouts.
	Mine bool `json:"mine,omitempty"`
}

// Term is one running program.
type Term struct {
	Info
	p       pty.Pty
	cmd     *pty.Cmd
	mu      sync.Mutex
	buf     []byte
	subs    map[chan []byte]struct{}
	idleAt  time.Time
	exitMsg string
}

// Manager owns all terminals.
type Manager struct {
	mu    sync.Mutex
	terms map[string]*Term
}

// NewManager returns an empty manager and starts the idle collector.
func NewManager() *Manager {
	m := &Manager{terms: map[string]*Term{}}
	go m.collect()
	return m
}

func newID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Start launches name/args in a new pseudo-terminal.
func (m *Manager) Start(info Info, name string, args []string, dir string, env []string, cols, rows int) (*Term, error) {
	p, err := pty.New()
	if err != nil {
		return nil, err
	}
	if cols <= 0 || rows <= 0 {
		cols, rows = 120, 32
	}
	_ = p.Resize(cols, rows)
	c := p.Command(name, args...)
	c.Dir = dir
	c.Env = append(append(os.Environ(), "TERM=xterm-256color", "COLORTERM=truecolor"), env...)
	if err := c.Start(); err != nil {
		p.Close()
		return nil, err
	}
	info.ID = newID()
	info.Alive = true
	info.Started = time.Now()
	t := &Term{Info: info, p: p, cmd: c, subs: map[chan []byte]struct{}{}, idleAt: time.Now()}
	m.mu.Lock()
	m.terms[t.ID] = t
	m.mu.Unlock()
	go t.pump()
	return t, nil
}

func (t *Term) pump() {
	b := make([]byte, 32<<10)
	for {
		n, err := t.p.Read(b)
		if n > 0 {
			chunk := append([]byte(nil), b[:n]...)
			t.mu.Lock()
			t.buf = append(t.buf, chunk...)
			if len(t.buf) > scrollback {
				t.buf = append([]byte(nil), t.buf[len(t.buf)-scrollback:]...)
			}
			for ch := range t.subs {
				select {
				case ch <- chunk:
				default: // slow viewer: drop; it can reload to resync
				}
			}
			t.mu.Unlock()
		}
		if err != nil {
			break
		}
	}
	_ = t.cmd.Wait()
	t.mu.Lock()
	t.Alive = false
	t.exitMsg = "\r\n\x1b[2m[process exited]\x1b[0m\r\n"
	t.buf = append(t.buf, t.exitMsg...)
	for ch := range t.subs {
		select {
		case ch <- []byte(t.exitMsg):
		default:
		}
		close(ch)
	}
	t.subs = map[chan []byte]struct{}{}
	t.mu.Unlock()
	t.p.Close()
}

// Subscribe returns the scrollback so far and a channel of new output (closed when the program exits).
func (t *Term) Subscribe() ([]byte, chan []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	snap := append([]byte(nil), t.buf...)
	ch := make(chan []byte, 256)
	if !t.Alive {
		close(ch)
		return snap, ch
	}
	t.subs[ch] = struct{}{}
	t.Viewers = len(t.subs)
	return snap, ch
}

// Unsubscribe stops sending output to ch.
func (t *Term) Unsubscribe(ch chan []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.subs[ch]; ok {
		delete(t.subs, ch)
		close(ch)
	}
	t.Viewers = len(t.subs)
	if t.Viewers == 0 {
		t.idleAt = time.Now()
	}
}

// Write sends keyboard input.
func (t *Term) Write(b []byte) {
	if t.Alive {
		_, _ = t.p.Write(b)
	}
}

// Resize changes the terminal size.
func (t *Term) Resize(cols, rows int) {
	if t.Alive && cols > 0 && rows > 0 {
		_ = t.p.Resize(cols, rows)
	}
}

// Get returns a terminal by id.
func (m *Manager) Get(id string) *Term {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.terms[id]
}

// FindAttach returns a live attach terminal for a session, if one exists.
func (m *Manager) FindAttach(host, session string) *Term {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.terms {
		if t.Kind == "attach" && t.Host == host && t.Session == session && t.Alive {
			return t
		}
	}
	return nil
}

// Kill ends a terminal and forgets it.
func (m *Manager) Kill(id string) {
	m.mu.Lock()
	t := m.terms[id]
	delete(m.terms, id)
	m.mu.Unlock()
	if t != nil && t.Alive && t.cmd.Process != nil {
		_ = t.cmd.Process.Kill()
	}
}

// List returns all terminals.
func (m *Manager) List() []Info {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Info, 0, len(m.terms))
	for _, t := range m.terms {
		t.mu.Lock()
		out = append(out, t.Info)
		t.mu.Unlock()
	}
	return out
}

// collect closes attach terminals nobody has watched for a while (the session keeps running)
// and forgets exited ones.
func (m *Manager) collect() {
	for range time.Tick(30 * time.Second) {
		var kill []string
		m.mu.Lock()
		for id, t := range m.terms {
			t.mu.Lock()
			idle := t.Viewers == 0 && time.Since(t.idleAt) > 3*time.Minute
			if (t.Kind == "attach" && idle) || (!t.Alive && idle) {
				kill = append(kill, id)
			}
			t.mu.Unlock()
		}
		m.mu.Unlock()
		for _, id := range kill {
			m.Kill(id)
		}
	}
}

// CloseAll kills every terminal (on shutdown).
func (m *Manager) CloseAll() {
	for _, i := range m.List() {
		m.Kill(i.ID)
	}
}
