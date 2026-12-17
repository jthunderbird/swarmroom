package harness

// The parts of Script written again in Go, for computers without sh (Windows). Each prints its
// section exactly as Script does, so parse reads both the same; TestSectionsMatchScript checks
// that on Linux.

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/jthunderbird/swarmroom/internal/hosts"
)

// procLine prints one PROCS line.
func procLine(p proc) string {
	return fmt.Sprintf("%d %d %d %s\t%s\t%s\t%s\n", p.pid, p.ppid, p.start, p.harness, p.cwd, p.exe, strings.Join(p.args, "\x1f"))
}

type file struct {
	path  string
	mtime int64
}

// newest lists the files matching pattern, newest first, at most n.
func newest(pattern string, n int) []file {
	paths, _ := filepath.Glob(pattern)
	var fs []file
	for _, p := range paths {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			fs = append(fs, file{p, st.ModTime().Unix()})
		}
	}
	sort.SliceStable(fs, func(i, j int) bool { return fs[i].mtime > fs[j].mtime })
	if len(fs) > n {
		fs = fs[:n]
	}
	return fs
}

// head returns the first n lines within the first max bytes of path.
func head(path string, max int64, n int) []byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	b, _ := io.ReadAll(io.LimitReader(f, max))
	var out []byte
	for i := 0; i < n && len(b) > 0; i++ {
		line, rest, found := bytes.Cut(b, []byte("\n"))
		if len(out) > 0 {
			out = append(out, '\n')
		}
		out = append(out, line...)
		if !found {
			break
		}
		b = rest
	}
	return out
}

// tail returns the last max bytes of path.
func tail(path string, max int64) []byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() > max {
		f.Seek(st.Size()-max, io.SeekStart)
	}
	b, _ := io.ReadAll(f)
	return b
}

var (
	cwdRe   = regexp.MustCompile(`"cwd":"[^"]*"`)
	titleRe = regexp.MustCompile(`"title":"[^"]*"`)
	callID  = regexp.MustCompile(`"call_id":"[^"]*"`)
	stampRe = regexp.MustCompile(`"timestamp":"[^"]*"`)
	roleRe  = regexp.MustCompile(`"role":"[A-Za-z]*"`)
	stopRe  = regexp.MustCompile(`"stopReason":"[A-Za-z]*"`)
	taskOn  = regexp.MustCompile(`"type":"task_started"`)
	taskOff = regexp.MustCompile(`"type":"(task_complete|turn_aborted)"`)
	callOut = regexp.MustCompile(`"type":"(function|custom_tool)_call_output"`)
	callIn  = regexp.MustCompile(`"type":"(function|custom_tool)_call"`)
)

// codexTurnOf is Script's rollout reader: "<turn running 0|1> <oldest waiting call's timestamp>".
func codexTurnOf(b []byte) string {
	o := 0
	p := map[string]string{}
	for _, l := range bytes.Split(b, []byte("\n")) {
		switch {
		case taskOn.Match(l):
			o, p = 1, map[string]string{}
		case taskOff.Match(l):
			o, p = 0, map[string]string{}
		case callOut.Match(l):
			if m := callID.Find(l); m != nil {
				delete(p, string(m))
			}
		case callIn.Match(l) && bytes.Contains(l, []byte("require_escalated")):
			if m := callID.Find(l); m != nil {
				w := ""
				if t := stampRe.Find(l); t != nil {
					w = string(t[13 : len(t)-1])
				}
				p[string(m)] = w
			}
		}
	}
	w := ""
	for _, v := range p {
		if w == "" || v < w {
			w = v
		}
	}
	return fmt.Sprintf("%d %s", o, w)
}

// ompTurnOf is Script's omp reader: "1" while a turn runs, "0" after it, "" with no message.
func ompTurnOf(b []byte) string {
	out := ""
	for _, l := range bytes.Split(b, []byte("\n")) {
		if !bytes.HasPrefix(l, []byte(`{"type":"message"`)) {
			continue
		}
		r, s := "", ""
		if m := roleRe.Find(l); m != nil {
			r = string(m[8 : len(m)-1])
		}
		if m := stopRe.Find(l); m != nil {
			s = string(m[14 : len(m)-1])
		}
		if r == "user" || r == "toolResult" || r == "developer" || (r == "assistant" && s == "toolUse") {
			out = "1"
		} else {
			out = "0"
		}
	}
	return out
}

func codexSection(home string) []byte {
	var b bytes.Buffer
	b.WriteString("@@CODEX@@\n")
	for i, f := range newest(filepath.Join(home, ".codex", "sessions", "*", "*", "*", "rollout-*.jsonl"), 40) {
		t := ""
		if i < 12 {
			t = codexTurnOf(tail(f.path, 262144))
		}
		fmt.Fprintf(&b, "%d\t%s\t%s\t%s\n", f.mtime, f.path, cwdRe.Find(head(f.path, 8000, 1)), t)
	}
	return b.Bytes()
}

func ompSection(home string) []byte {
	var b bytes.Buffer
	b.WriteString("@@OMP@@\n")
	for i, f := range newest(filepath.Join(home, ".omp", "agent", "sessions", "*", "*.jsonl"), 40) {
		t := ""
		if i < 12 {
			t = ompTurnOf(tail(f.path, 131072))
		}
		h := head(f.path, 8000, 2)
		fmt.Fprintf(&b, "%d\t%s\t%s\t%s\t%s\n", f.mtime, f.path, cwdRe.Find(h), titleRe.Find(h), t)
	}
	return b.Bytes()
}

// openCodeSection asks OpenCode 2's service for its sessions (OpenCode 1: its session list,
// with listOC), in the user's home folder.
func openCodeSection(ctx context.Context, home, bin string, listOC bool) []byte {
	run := func(args ...string) []byte {
		c := exec.CommandContext(ctx, bin, args...)
		c.Dir = home
		hosts.Background(c)
		out, _ := c.Output()
		return out
	}
	v2 := run("api", "GET", "/api/session")
	if bytes.HasPrefix(bytes.TrimSpace(v2), []byte(`{"data"`)) {
		var b bytes.Buffer
		b.WriteString("@@OCV2@@\n")
		b.Write(bytes.TrimSpace(v2))
		b.WriteString("\n@@OCACTIVE@@\n")
		b.Write(bytes.TrimSpace(run("api", "GET", "/api/session/active")))
		b.WriteString("\n")
		return b.Bytes()
	}
	if !listOC {
		return nil
	}
	return append([]byte("@@OPENCODE@@\n"), run("session", "list", "--format", "json", "-n", "30")...)
}
