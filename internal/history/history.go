// Package history lists the conversations each coding tool keeps on disk, newest first, so
// swarmroom can offer the ones that no longer run (and that `claude agents` has forgotten) to
// be resumed. It runs inside swarmroom's agent, so it reads the files of the computer the
// tools run on, whatever its OS:
//
//   - Claude Code: ~/.claude/projects/<folder>/<session id>.jsonl (each line has the cwd; the
//     title is the last custom-title or ai-title line, else the first prompt);
//   - Codex: ~/.codex/sessions/YYYY/MM/DD/rollout-*.jsonl (session_meta has the id and cwd),
//     titles in ~/.codex/session_index.jsonl;
//   - omp: ~/.omp/agent/sessions/<folder>/*.jsonl (a title line, then the session line);
//   - OpenCode: its own `opencode api GET /api/session` (OpenCode 2) or `session list`;
//   - Antigravity (agy): its conversation database (internal/agy), subagents left out.
package history

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jthunderbird/swarmroom/internal/agy"
	"github.com/jthunderbird/swarmroom/internal/claude"
)

// Entry is one stored conversation.
type Entry struct {
	Tool       string `json:"tool"` // claude | codex | opencode | omp | agy
	ID         string `json:"id"`   // the tool's own session id, as its resume option takes it
	Name       string `json:"name"`
	Cwd        string `json:"cwd"`
	At         int64  `json:"at"` // last written, unix ms
	FolderGone bool   `json:"folderGone,omitempty"`
}

// Max is how many conversations List returns at most.
const Max = 100

// candidate is a stored file before its details are read (reading them is the costly part,
// so only the newest Max are).
type candidate struct {
	tool, path string
	at         int64
}

var safeID = regexp.MustCompile(`^[A-Za-z0-9._:-]+$`)

// List returns the newest stored conversations of every tool, at most limit (≤ Max).
func List(ctx context.Context, limit int) []Entry {
	if limit <= 0 || limit > Max {
		limit = Max
	}
	home, _ := os.UserHomeDir()
	var cands []candidate
	add := func(tool, pattern string) {
		paths, _ := filepath.Glob(filepath.Join(home, pattern))
		for _, p := range paths {
			if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Size() > 0 {
				cands = append(cands, candidate{tool, p, st.ModTime().UnixMilli()})
			}
		}
	}
	add("claude", filepath.Join(".claude", "projects", "*", "*.jsonl"))
	add("codex", filepath.Join(".codex", "sessions", "*", "*", "*", "rollout-*.jsonl"))
	add("omp", filepath.Join(".omp", "agent", "sessions", "*", "*.jsonl"))
	sort.Slice(cands, func(i, j int) bool { return cands[i].at > cands[j].at })

	var out []Entry
	codexNames := map[string]string{}
	if len(cands) > 0 {
		codexNames = readCodexIndex(filepath.Join(home, ".codex", "session_index.jsonl"))
	}
	// read a few more than needed: some files are not conversations (empty, scripted runs)
	for _, c := range cands {
		if len(out) >= limit*2 || ctx.Err() != nil {
			break
		}
		var e Entry
		var ok bool
		switch c.tool {
		case "claude":
			e, ok = readClaude(c.path)
		case "codex":
			e, ok = readCodex(c.path, codexNames)
		case "omp":
			e, ok = readOmp(c.path)
		}
		if ok && safeID.MatchString(e.ID) {
			e.Tool, e.At = c.tool, c.at
			out = append(out, e)
		}
	}
	out = append(out, openCode(ctx, home)...)
	for _, c := range agy.List(ctx, limit, true) {
		if safeID.MatchString(c.ID) {
			out = append(out, Entry{Tool: "agy", ID: c.ID, Name: c.Name(), Cwd: c.Cwd(), At: c.Modified.UnixMilli()})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At > out[j].At })
	if len(out) > limit {
		out = out[:limit]
	}
	for i := range out {
		if out[i].Name == "" {
			out[i].Name = filepath.Base(out[i].Cwd)
		}
		out[i].Name = clip(out[i].Name, 80)
		if out[i].Cwd != "" {
			if st, err := os.Stat(out[i].Cwd); err != nil || !st.IsDir() {
				out[i].FolderGone = true
			}
		}
	}
	return out
}

// clip shortens s to n characters on one line.
func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:n-1])) + "…"
}

// lines calls fn for each line of the first max bytes of path until fn returns false.
func lines(path string, max int64, fn func([]byte) bool) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(&limited{f, max})
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		if !fn(sc.Bytes()) {
			return
		}
	}
}

type limited struct {
	f *os.File
	n int64
}

func (l *limited) Read(p []byte) (int, error) {
	if l.n <= 0 {
		return 0, os.ErrClosed
	}
	if int64(len(p)) > l.n {
		p = p[:l.n]
	}
	n, err := l.f.Read(p)
	l.n -= int64(n)
	return n, err
}

// promptText is the text of a user message whose content is a string or text parts; "" for
// tool results and the wrappers tools add (<command-name>, <environment_context>, AGENTS.md).
func promptText(content json.RawMessage) string {
	var s string
	if json.Unmarshal(content, &s) != nil {
		var parts []struct {
			Type, Text string
		}
		if json.Unmarshal(content, &parts) != nil {
			return ""
		}
		for _, p := range parts {
			if p.Type == "text" || p.Type == "input_text" {
				s = p.Text
				break
			}
		}
	}
	s = strings.TrimSpace(s)
	if s == "" || strings.HasPrefix(s, "<") || strings.HasPrefix(s, "# AGENTS.md") || strings.HasPrefix(s, "Caveat:") {
		return ""
	}
	return s
}

// readClaude reads a Claude Code transcript: its cwd and first prompt from the start, its
// title (custom or generated) from anywhere. Scripted runs (claude -p) are left out.
func readClaude(path string) (Entry, bool) {
	id := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	if strings.HasPrefix(id, "agent-") {
		return Entry{}, false // an old-style subagent transcript
	}
	e := Entry{ID: id}
	var first string
	scripted := false
	lines(path, 4<<20, func(b []byte) bool {
		if !bytes.Contains(b, []byte(`"cwd"`)) {
			return true
		}
		var l struct {
			Type, Cwd, Entrypoint string
			IsSidechain           bool
			IsMeta                bool
			Message               struct {
				Role    string
				Content json.RawMessage
			}
		}
		if json.Unmarshal(b, &l) != nil {
			return true
		}
		if e.Cwd == "" && l.Cwd != "" {
			e.Cwd = l.Cwd
		}
		if strings.HasPrefix(l.Entrypoint, "sdk") {
			scripted = true
			return false
		}
		if l.Type == "user" && !l.IsSidechain && !l.IsMeta && first == "" {
			first = promptText(l.Message.Content)
		}
		return e.Cwd == "" || first == ""
	})
	if scripted || e.Cwd == "" || first == "" {
		return Entry{}, false // nothing was ever asked in it
	}
	e.Name = claude.TranscriptTitle(path)
	if e.Name == "" {
		e.Name = first
	}
	return e, true
}

func readCodexIndex(path string) map[string]string {
	out := map[string]string{}
	b, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	for _, l := range bytes.Split(b, []byte("\n")) {
		var x struct {
			ID         string `json:"id"`
			ThreadName string `json:"thread_name"`
		}
		if json.Unmarshal(l, &x) == nil && x.ID != "" && x.ThreadName != "" {
			out[x.ID] = x.ThreadName // later lines are renames
		}
	}
	return out
}

func readCodex(path string, names map[string]string) (Entry, bool) {
	var e Entry
	var first string
	lines(path, 2<<20, func(b []byte) bool {
		var l struct {
			Type    string
			Payload struct {
				ID, Cwd, Type, Role string
				Content             json.RawMessage
			}
		}
		if json.Unmarshal(b, &l) != nil {
			return true
		}
		switch {
		case l.Type == "session_meta" && e.ID == "":
			e.ID, e.Cwd = l.Payload.ID, l.Payload.Cwd
		case l.Type == "response_item" && l.Payload.Type == "message" && l.Payload.Role == "user" && first == "":
			first = promptText(l.Payload.Content)
		}
		return e.ID == "" || first == ""
	})
	if e.ID == "" || (first == "" && names[e.ID] == "") {
		return Entry{}, false
	}
	e.Name = names[e.ID]
	if e.Name == "" {
		e.Name = first
	}
	return e, true
}

func readOmp(path string) (Entry, bool) {
	var e Entry
	var first string
	lines(path, 2<<20, func(b []byte) bool {
		var l struct {
			Type, ID, Cwd, Title string
			Message              struct {
				Role    string
				Content json.RawMessage
			}
		}
		if json.Unmarshal(b, &l) != nil {
			return true
		}
		switch {
		case l.Type == "title" && l.Title != "":
			e.Name = l.Title
		case l.Type == "session":
			e.ID, e.Cwd = l.ID, l.Cwd
		case l.Message.Role == "user" && first == "":
			first = promptText(l.Message.Content)
		}
		return e.ID == "" || (e.Name == "" && first == "")
	})
	if e.ID == "" {
		return Entry{}, false
	}
	if e.Name == "" {
		e.Name = first
	}
	return e, true
}

// openCode asks OpenCode for its sessions, when it is installed (it keeps them in a database).
func openCode(ctx context.Context, home string) []Entry {
	bin := ""
	if p, err := exec.LookPath("opencode"); err == nil {
		bin = p
	} else {
		for _, d := range []string{".opencode/bin", ".local/bin", ".bun/bin", "bin", ".npm-global/bin"} {
			p := filepath.Join(home, d, "opencode")
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				bin = p
				break
			}
		}
	}
	if bin == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	type sess struct {
		ID        string `json:"id"`
		Title     string `json:"title"`
		Directory string `json:"directory"`
		Location  struct {
			Directory string `json:"directory"`
		} `json:"location"`
		Time struct {
			Updated int64 `json:"updated"`
		} `json:"time"`
	}
	runOC := func(args ...string) []byte {
		c := exec.CommandContext(ctx, bin, args...)
		c.Dir = home
		out, _ := c.Output()
		return bytes.TrimSpace(out)
	}
	var list []sess
	if out := runOC("api", "GET", "/api/session"); bytes.HasPrefix(out, []byte(`{"data"`)) {
		var v struct {
			Data []sess `json:"data"`
		}
		_ = json.Unmarshal(out, &v)
		list = v.Data
	} else {
		_ = json.Unmarshal(runOC("session", "list", "--format", "json", "-n", "100"), &list)
	}
	var out []Entry
	for _, s := range list {
		dir := s.Location.Directory
		if dir == "" {
			dir = s.Directory
		}
		if s.ID == "" || !safeID.MatchString(s.ID) {
			continue
		}
		t := s.Title
		if strings.HasPrefix(t, "New session - ") {
			t = ""
		}
		at := s.Time.Updated
		if at > 0 && at < 1e11 {
			at *= 1000 // seconds
		}
		out = append(out, Entry{Tool: "opencode", ID: s.ID, Name: t, Cwd: dir, At: at})
	}
	return out
}
