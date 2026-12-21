package agent

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jthunderbird/swarmroom/internal/fsx"
	"github.com/jthunderbird/swarmroom/internal/history"
	replypkg "github.com/jthunderbird/swarmroom/internal/reply"
	"github.com/jthunderbird/swarmroom/internal/usage"
	"io"
	"net"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/yamux"
)

// Client is one connection to an agent (local socket or `ssh host … agent stdio`). Every
// request is its own yamux stream, so one connection carries any number of terminals.
type Client struct {
	sess *yamux.Session
	mu   sync.Mutex
}

// Dial wraps an established byte stream to an agent.
func Dial(c io.ReadWriteCloser) (*Client, error) {
	cfg := yamux.DefaultConfig()
	cfg.LogOutput = io.Discard
	s, err := yamux.Client(c, cfg)
	if err != nil {
		return nil, err
	}
	return &Client{sess: s}, nil
}

// DialCmd runs cmd (for example ssh host agent stdio) and talks to the agent over its stdio.
func DialCmd(cmd *exec.Cmd) (*Client, error) {
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	go func() { _ = cmd.Wait() }()
	return Dial(&cmdConn{Reader: out, WriteCloser: in, cmd: cmd})
}

type cmdConn struct {
	io.Reader
	io.WriteCloser
	cmd *exec.Cmd
}

func (c *cmdConn) Close() error {
	c.WriteCloser.Close()
	if c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
	}
	return nil
}

// Closed reports whether the connection is gone.
func (c *Client) Closed() bool { return c.sess.IsClosed() }

// Close ends the connection (terminals keep running in the agent).
func (c *Client) Close() error { return c.sess.Close() }

func (c *Client) open(r Req) (net.Conn, *bufio.Reader, []byte, error) {
	st, err := c.sess.Open()
	if err != nil {
		return nil, nil, nil, err
	}
	b, _ := json.Marshal(r)
	if _, err := st.Write(append(b, '\n')); err != nil {
		st.Close()
		return nil, nil, nil, err
	}
	if r.Op == "http" {
		return st, nil, nil, nil
	}
	// the agent answers the first line at once; a stuck agent must not hang the caller
	_ = st.SetReadDeadline(time.Now().Add(15 * time.Second))
	br := bufio.NewReader(st)
	line, err := br.ReadBytes('\n')
	if err != nil {
		st.Close()
		return nil, nil, nil, fmt.Errorf("agent did not answer %s: %w", r.Op, err)
	}
	_ = st.SetReadDeadline(time.Time{})
	return st, br, line, nil
}

func (c *Client) call(r Req, out any) error {
	d := 30 * time.Second
	switch r.Op {
	case "run":
		d = time.Duration(r.Timeout+10) * time.Second
	case "hello", "ls", "resize", "kill", "snap":
		d = 8 * time.Second // answered at once by a healthy agent
	}
	st, err := c.sess.Open()
	if err != nil {
		return err
	}
	_ = st.SetDeadline(time.Now().Add(d))
	b, _ := json.Marshal(r)
	if _, err := st.Write(append(b, '\n')); err != nil {
		st.Close()
		return err
	}
	line, err := bufio.NewReader(st).ReadBytes('\n')
	st.Close()
	if err != nil {
		return fmt.Errorf("agent did not answer %s: %w", r.Op, err)
	}
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(line, &e) == nil && e.Error != "" && e.Error != "<nil>" {
		return errors.New(e.Error)
	}
	if out != nil {
		return json.Unmarshal(line, out)
	}
	return nil
}

// List returns the agent's terminals.
func (c *Client) List() ([]Info, error) {
	var l []Info
	err := c.call(Req{Op: "ls"}, &l)
	return l, err
}

// Start runs a program in a new held terminal.
func (c *Client) Start(r Req) (Info, error) {
	r.Op = "start"
	var i Info
	err := c.call(r, &i)
	return i, err
}

// Resize changes a terminal's size.
func (c *Client) Resize(id string, cols, rows int) error {
	return c.call(Req{Op: "resize", ID: id, Cols: cols, Rows: rows}, nil)
}

// Kill ends a terminal's program (its process group): SIGTERM, or SIGKILL with force.
// Killing an ended terminal forgets it.
func (c *Client) Kill(id string, force bool) error {
	return c.call(Req{Op: "kill", ID: id, Force: force}, nil)
}

// Hello returns the agent's version and platform.
func (c *Client) Hello() (Hello, error) {
	var h Hello
	err := c.call(Req{Op: "hello"}, &h)
	return h, err
}

// Run runs a short command on the agent's host and returns its output.
func (c *Client) Run(cmd []string, stdin string, timeout time.Duration) (RunResult, error) {
	var r RunResult
	err := c.call(Req{Op: "run", Cmd: cmd, Stdin: stdin, Timeout: int(timeout / time.Second)}, &r)
	return r, err
}

// Tools lists the coding tools installed on the agent's computer and their plan usage.
func (c *Client) Tools() ([]usage.Tool, error) {
	var r struct {
		Tools []usage.Tool `json:"tools"`
	}
	err := c.call(Req{Op: "tools"}, &r)
	return r.Tools, err
}

// Harness collects what harness.Probe reads on the agent's computer (harness.Gather); listOC
// also lists OpenCode 1's sessions.
func (c *Client) Harness(listOC bool) ([]byte, error) {
	var r struct {
		Out string `json:"out"`
	}
	err := c.call(Req{Op: "harness", Force: listOC}, &r)
	return []byte(r.Out), err
}

// Reply reads the latest answer in a conversation on the agent's computer (internal/reply).
func (c *Client) Reply(harness, conversation, ocBin string) (replypkg.Reply, error) {
	var r replypkg.Reply
	err := c.call(Req{Op: "reply", Cmd: []string{harness, conversation, ocBin}}, &r)
	return r, err
}

// Branches reads the git branch of each folder on the agent's computer (folders outside a
// repository are left out).
func (c *Client) Branches(dirs []string) (map[string]string, error) {
	var r struct {
		Branches map[string]string `json:"branches"`
	}
	err := c.call(Req{Op: "branches", Dirs: dirs}, &r)
	return r.Branches, err
}

// History lists the conversations the coding tools keep on the agent's computer, newest first.
func (c *Client) History() ([]history.Entry, error) {
	var r struct {
		Entries []history.Entry `json:"entries"`
	}
	err := c.call(Req{Op: "history"}, &r)
	return r.Entries, err
}

// FsList lists a folder on the agent's computer.
func (c *Client) FsList(path string) (fsx.Listing, error) {
	var l fsx.Listing
	err := c.call(Req{Op: "fsls", Dir: path}, &l)
	return l, err
}

// FsOp makes (mkdir), renames (rename, to) or deletes (rm) a file or folder there.
func (c *Client) FsOp(verb, path, to string) error {
	return c.call(Req{Op: "fsop", Cmd: []string{verb}, Dir: path, To: to}, nil)
}

// FsGet streams a file there, or a folder as a zip. Close the reader when done.
func (c *Client) FsGet(path string) (rc io.ReadCloser, dir bool, size int64, err error) {
	st, br, line, err := c.open(Req{Op: "fsget", Dir: path})
	if err != nil {
		return nil, false, 0, err
	}
	var h struct {
		Error string `json:"error"`
		Dir   bool   `json:"dir"`
		Size  int64  `json:"size"`
	}
	if json.Unmarshal(line, &h) != nil || h.Error != "" {
		st.Close()
		return nil, false, 0, errors.New(h.Error)
	}
	return &attached{Conn: st, r: br}, h.Dir, h.Size, nil
}

// FsPut writes size bytes from r to a file there.
func (c *Client) FsPut(path string, r io.Reader, size int64, overwrite bool, mtime int64) error {
	st, err := c.sess.Open()
	if err != nil {
		return err
	}
	defer st.Close()
	b, _ := json.Marshal(Req{Op: "fsput", Dir: path, Size: size, Overwrite: overwrite, Mtime: mtime})
	if _, err := st.Write(append(b, '\n')); err != nil {
		return err
	}
	if _, err := io.Copy(st, io.LimitReader(r, size)); err != nil {
		return err
	}
	line, err := bufio.NewReader(st).ReadBytes('\n')
	if err != nil {
		return err
	}
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(line, &e) == nil && e.Error != "" {
		return errors.New(e.Error)
	}
	return nil
}

// Upgrade replaces the agent with bin in place (unix). The connection drops when it works;
// reconnect afterwards.
func (c *Client) Upgrade(bin string) error {
	err := c.call(Req{Op: "upgrade", Cmd: []string{bin}}, nil)
	if err != nil && (errors.Is(err, io.EOF) || strings.Contains(err.Error(), "closed") || strings.Contains(err.Error(), "timeout")) {
		return nil // the agent exec'd: the stream died with the old process
	}
	return err
}

// Shutdown ends every program the agent holds, then the agent.
func (c *Client) Shutdown() error {
	err := c.call(Req{Op: "shutdown"}, nil)
	if err != nil && (errors.Is(err, io.EOF) || strings.Contains(err.Error(), "closed")) {
		return nil
	}
	return err
}

// Attach returns a stream that first carries the terminal's current screen, then live output;
// bytes written to it are keyboard input. Close it to detach.
func (c *Client) Attach(id string, cols, rows int) (io.ReadWriteCloser, error) {
	st, br, line, err := c.open(Req{Op: "attach", ID: id, Cols: cols, Rows: rows})
	if err != nil {
		return nil, err
	}
	var v struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if json.Unmarshal(line, &v) != nil || !v.OK {
		st.Close()
		return nil, fmt.Errorf("attach: %s", v.Error)
	}
	return &attached{Conn: st, r: br}, nil
}

type attached struct {
	net.Conn
	r *bufio.Reader
}

func (a *attached) Read(p []byte) (int, error) { return a.r.Read(p) }

// HTTPConn opens a stream served by the agent's built-in HTTP handler (hivewire).
func (c *Client) HTTPConn() (net.Conn, error) {
	st, _, _, err := c.open(Req{Op: "http"})
	return st, err
}
