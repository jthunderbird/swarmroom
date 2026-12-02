//go:build unix

package agent

import (
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/charmbracelet/x/vt"
)

// startAgent runs an agent in this process on a temporary socket and returns a client.
func startAgent(t *testing.T) *Client {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("SWARMROOM_AGENT_DIR", dir)
	ln, err := net.Listen("unix", SockPath())
	if err != nil {
		t.Fatal(err)
	}
	a := &agent{terms: map[string]*term{}}
	a.loadOrphans()
	a.ln = ln
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go a.serveConn(c)
		}
	}()
	t.Cleanup(func() {
		ln.Close()
		for _, tm := range a.terms {
			tm.terminate(true)
		}
	})
	c, err := net.Dial("unix", SockPath())
	if err != nil {
		t.Fatal(err)
	}
	cl, err := Dial(c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cl.Close() })
	return cl
}

func waitFor(t *testing.T, what string, f func() bool) {
	t.Helper()
	for i := 0; i < 100; i++ {
		if f() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func screenOf(t *testing.T, cl *Client, id string) string {
	t.Helper()
	var v struct{ Text string }
	if err := cl.call(Req{Op: "snap", ID: id}, &v); err != nil {
		t.Fatal(err)
	}
	return v.Text
}

func TestHelloAndRun(t *testing.T) {
	cl := startAgent(t)
	h, err := cl.Hello()
	if err != nil || h.PID != os.Getpid() || h.Version != SelfVersion() {
		t.Fatalf("hello = %+v, %v", h, err)
	}
	r, err := cl.Run([]string{"sh", "-c", "read x; echo got $x; exit 3"}, "hi\n", 5*time.Second)
	if err != nil || r.Stdout != "got hi\n" || r.Code != 3 {
		t.Fatalf("run = %+v, %v", r, err)
	}
}

func TestAttachGetsCurrentScreen(t *testing.T) {
	cl := startAgent(t)
	i, err := cl.Start(Req{Cmd: []string{"cat"}, Cols: 80, Rows: 24, Meta: map[string]string{"kind": "shell"}})
	if err != nil {
		t.Fatal(err)
	}
	st, err := cl.Attach(i.ID, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = st.Write([]byte("first line\r"))
	waitFor(t, "echo", func() bool { return strings.Contains(screenOf(t, cl, i.ID), "first line") })
	st.Close()

	// a second viewer gets the screen as it is, rendered from the emulator
	st2, err := cl.Attach(i.ID, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	emu := vt.NewEmulator(80, 24)
	go func() { _, _ = io.Copy(io.Discard, emu) }()
	buf := make([]byte, 64<<10)
	n, _ := st2.Read(buf)
	_, _ = emu.Write(buf[:n])
	if !strings.Contains(emu.String(), "first line") {
		t.Fatalf("snapshot does not show the screen: %q", emu.String())
	}
	l, _ := cl.List()
	if len(l) != 1 || !l[0].Alive || l[0].Meta["kind"] != "shell" {
		t.Fatalf("list = %+v", l)
	}
}

func TestExitEndsTerminal(t *testing.T) {
	cl := startAgent(t)
	i, err := cl.Start(Req{Cmd: []string{"sh", "-c", "echo bye; exit 3"}})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "exit", func() bool {
		l, _ := cl.List()
		return len(l) == 1 && !l[0].Alive
	})
	if s := screenOf(t, cl, i.ID); !strings.Contains(s, "bye") {
		t.Fatalf("screen after exit = %q", s)
	}
	_ = cl.Kill(i.ID, false) // forgets an ended terminal
	l, _ := cl.List()
	if len(l) != 0 {
		t.Fatalf("ended terminal not forgotten: %+v", l)
	}
}

func TestKillEndsProcessGroup(t *testing.T) {
	cl := startAgent(t)
	pidFile := filepath.Join(t.TempDir(), "child")
	i, err := cl.Start(Req{Cmd: []string{"sh", "-c", "sleep 300 & echo $! > " + pidFile + "; wait"}})
	if err != nil {
		t.Fatal(err)
	}
	var child int
	waitFor(t, "child pid", func() bool {
		b, _ := os.ReadFile(pidFile)
		_, err := fmtSscan(strings.TrimSpace(string(b)), &child)
		return err == nil && child > 0
	})
	_ = cl.Kill(i.ID, false)
	waitFor(t, "child gone", func() bool { return syscall.Kill(child, 0) != nil || isZombie(child) })
}

func TestSlowViewerResyncs(t *testing.T) {
	cl := startAgent(t)
	i, err := cl.Start(Req{Cmd: []string{"sh", "-c", "sleep 0.5; seq 1 300000; sleep 30"}, Cols: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	st, err := cl.Attach(i.ID, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	time.Sleep(3 * time.Second) // don't read while the flood fills this viewer's queue
	emu := vt.NewEmulator(80, 24)
	go func() { _, _ = io.Copy(io.Discard, emu) }()
	var mu sync.Mutex
	go func() {
		buf := make([]byte, 64<<10)
		for {
			n, err := st.Read(buf)
			mu.Lock()
			_, _ = emu.Write(buf[:n])
			mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	waitFor(t, "last line on the viewer's screen", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return strings.Contains(emu.String(), "300000")
	})
}

func TestOrphansFromCrashedAgent(t *testing.T) {
	dir := t.TempDir()
	sl := exec.Command("sleep", "300")
	if err := sl.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sl.Process.Kill(); _ = sl.Wait() }()
	b, _ := json.Marshal([]savedEntry{{ID: "told", PID: sl.Process.Pid, Cmd: []string{"sleep", "300"}}, {ID: "gone", PID: 999999, Cmd: []string{"x"}}})
	_ = os.WriteFile(filepath.Join(dir, "terms.json"), b, 0o600)
	t.Setenv("SWARMROOM_AGENT_DIR", dir)
	a := &agent{terms: map[string]*term{}}
	a.loadOrphans()
	if len(a.orphans) != 1 || a.orphans[0].ID != "told" || !a.orphans[0].Orphan {
		t.Fatalf("orphans = %+v", a.orphans)
	}
}

func TestOSCFilter(t *testing.T) {
	var f oscFilter
	out := string(f.Filter([]byte("a\x1b]0;\xe2\x9c\xb3 na"))) + string(f.Filter([]byte("me\x07b\x1b[1mc\x1b]8;;x\x1b\\d")))
	if out != "ab\x1b[1mcd" || f.Title != "✳ name" {
		t.Fatalf("filter = %q title %q", out, f.Title)
	}
}

func TestFiles(t *testing.T) {
	c := startAgent(t)
	d := t.TempDir()
	if err := c.FsPut(filepath.Join(d, "sub", "a.txt"), strings.NewReader("hello world"), 11, false, 1700000000); err != nil {
		t.Fatal(err)
	}
	if err := c.FsPut(filepath.Join(d, "sub", "a.txt"), strings.NewReader("hello world"), 11, false, 0); err == nil {
		t.Fatal("replaced without overwrite")
	}
	l, err := c.FsList(filepath.Join(d, "sub"))
	if err != nil || len(l.Entries) != 1 || l.Entries[0].Name != "a.txt" || l.Entries[0].Size != 11 {
		t.Fatalf("%+v %v", l, err)
	}
	rc, dir, size, err := c.FsGet(filepath.Join(d, "sub", "a.txt"))
	if err != nil || dir || size != 11 {
		t.Fatal(dir, size, err)
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	if string(b) != "hello world" {
		t.Fatalf("got %q", b)
	}
	rc, dir, _, err = c.FsGet(filepath.Join(d, "sub"))
	if err != nil || !dir {
		t.Fatal(dir, err)
	}
	z, _ := io.ReadAll(rc)
	rc.Close()
	if len(z) < 50 || string(z[:2]) != "PK" {
		t.Fatalf("not a zip: %d bytes", len(z))
	}
	if err := c.FsOp("rename", filepath.Join(d, "sub", "a.txt"), filepath.Join(d, "sub", "b.txt")); err != nil {
		t.Fatal(err)
	}
	if err := c.FsOp("rm", filepath.Join(d, "sub"), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := c.FsList(filepath.Join(d, "sub")); err == nil {
		t.Fatal("folder still there")
	}
	if _, _, _, err := c.FsGet(filepath.Join(d, "nope")); err == nil {
		t.Fatal("missing file did not fail")
	}
}

// With two viewers on one terminal, a query's answer must reach the program once, from the
// viewer that last typed, and mouse movement over the other must not reach it at all.
func TestOnlyOneViewerAnswers(t *testing.T) {
	cl := startAgent(t)
	i, err := cl.Start(Req{Cmd: []string{"cat", "-v"}, Cols: 80, Rows: 24, Meta: map[string]string{"kind": "shell"}})
	if err != nil {
		t.Fatal(err)
	}
	a, err := cl.Attach(i.ID, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := cl.Attach(i.ID, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	_, _ = a.Write([]byte("typed-by-a\r")) // a is the viewer in use
	waitFor(t, "a typed", func() bool { return strings.Contains(screenOf(t, cl, i.ID), "typed-by-a") })
	_, _ = b.Write([]byte("\x1b[24;80R\x1b[?1;2c\x1b[<35;5;5M")) // b's terminal answers a query and sees the pointer
	_, _ = a.Write([]byte("\r"))
	time.Sleep(300 * time.Millisecond)
	if s := screenOf(t, cl, i.ID); strings.Contains(s, "24;80R") || strings.Contains(s, "1;2c") || strings.Contains(s, "35;5;5") {
		t.Fatalf("a viewer in the background reached the program:\n%s", s)
	}
	_, _ = a.Write([]byte("\x1b[24;80R")) // the viewer in use does answer
	waitFor(t, "a's answer", func() bool { return strings.Contains(screenOf(t, cl, i.ID), "24;80R") })
	_, _ = b.Write([]byte("now-b\r")) // b types: it answers from now on
	waitFor(t, "b typed", func() bool { return strings.Contains(screenOf(t, cl, i.ID), "now-b") })
	_, _ = b.Write([]byte("\x1b[?1;2c"))
	waitFor(t, "b's answer", func() bool { return strings.Contains(screenOf(t, cl, i.ID), "1;2c") })
}
