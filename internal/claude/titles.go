package claude

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

// A session's title is the name Claude Code shows in /resume: the last `custom-title` line
// (set with /rename or --name) in its transcript, else the last `ai-title` line it generated.
// `claude agents` reports only a name derived from the folder, so the title is read here.

var (
	customRe = regexp.MustCompile(`"type":"custom-title","customTitle":"((?:[^"\\]|\\.)*)"`)
	aiRe     = regexp.MustCompile(`"type":"ai-title","aiTitle":"((?:[^"\\]|\\.)*)"`)
)

// titleIn returns the title in a chunk of transcript, if any.
func titleIn(b []byte) string {
	for _, re := range []*regexp.Regexp{customRe, aiRe} {
		if m := re.FindAllSubmatch(b, -1); len(m) > 0 {
			var s string
			if json.Unmarshal(append(append([]byte{'"'}, m[len(m)-1][1]...), '"'), &s) == nil {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

type titleEntry struct {
	size  int64
	title string
}

var (
	titleMu    sync.Mutex
	titleCache = map[string]titleEntry{} // transcript path -> title at size
	pathCache  = map[string]string{}     // session id -> transcript path
)

// localTitles reads titles for the sessions in `claude agents --json --all` output.
func localTitles(agents []byte) map[string]string {
	var rows []agentRow
	_ = json.Unmarshal(bytes.TrimSpace(agents), &rows)
	home, _ := os.UserHomeDir()
	out := map[string]string{}
	titleMu.Lock()
	defer titleMu.Unlock()
	for _, r := range rows {
		if r.SessionID == "" {
			continue
		}
		p := pathCache[r.SessionID]
		if p == "" {
			m, _ := filepath.Glob(filepath.Join(home, ".claude", "projects", "*", r.SessionID+".jsonl"))
			if len(m) == 0 {
				continue
			}
			p = m[0]
			pathCache[r.SessionID] = p
		}
		st, err := os.Stat(p)
		if err != nil {
			delete(pathCache, r.SessionID)
			continue
		}
		if e, ok := titleCache[p]; ok && e.size == st.Size() {
			out[r.SessionID] = e.title
			continue
		}
		t := readTitle(p, st.Size())
		titleCache[p] = titleEntry{st.Size(), t}
		out[r.SessionID] = t
	}
	return out
}

// readTitle looks at the last 2 MB of a transcript first, then the whole file.
func readTitle(path string, size int64) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	const tail = 2 << 20
	if size > tail {
		if _, err := f.Seek(size-tail, io.SeekStart); err == nil {
			b, _ := io.ReadAll(f)
			if t := titleIn(b); t != "" {
				return t
			}
		}
		_, _ = f.Seek(0, io.SeekStart)
	}
	var custom, ai string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if !bytes.Contains(line, []byte(`-title"`)) {
			continue
		}
		if m := customRe.FindSubmatch(line); m != nil {
			custom = titleIn(line)
		} else if m := aiRe.FindSubmatch(line); m != nil {
			ai = titleIn(line)
		}
	}
	if custom != "" {
		return custom
	}
	return ai
}

// parseTitleLines reads the probe script's "<session id> {<title json>}" lines.
func parseTitleLines(b []byte) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(string(b), "\n") {
		sid, obj, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok {
			continue
		}
		if t := titleIn([]byte(obj)); t != "" {
			out[sid] = t
		}
	}
	return out
}

// localMtimes returns when each session's transcript was last written (ms).
func localMtimes(agents []byte) map[string]int64 {
	var rows []agentRow
	_ = json.Unmarshal(bytes.TrimSpace(agents), &rows)
	home, _ := os.UserHomeDir()
	out := map[string]int64{}
	titleMu.Lock()
	defer titleMu.Unlock()
	for _, r := range rows {
		p := pathCache[r.SessionID]
		if p == "" {
			m, _ := filepath.Glob(filepath.Join(home, ".claude", "projects", "*", r.SessionID+".jsonl"))
			if len(m) == 0 {
				continue
			}
			p = m[0]
			pathCache[r.SessionID] = p
		}
		if st, err := os.Stat(p); err == nil {
			out[r.SessionID] = st.ModTime().UnixMilli()
		}
	}
	return out
}

// TranscriptTitle is the title of the transcript at path ("" if it has none), looking only at
// its last 2 MB and first 4 MB, so listing many old transcripts stays quick.
func TranscriptTitle(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return ""
	}
	titleMu.Lock()
	e, ok := titleCache[path]
	titleMu.Unlock()
	if ok && e.size == st.Size() {
		return e.title
	}
	const tail, head = 2 << 20, 4 << 20
	var t string
	if st.Size() > tail {
		_, _ = f.Seek(st.Size()-tail, io.SeekStart)
	}
	if b, _ := io.ReadAll(io.LimitReader(f, tail)); len(b) > 0 {
		t = titleIn(b)
	}
	if t == "" && st.Size() > tail {
		_, _ = f.Seek(0, io.SeekStart)
		b, _ := io.ReadAll(io.LimitReader(f, head))
		t = titleIn(b)
	}
	titleMu.Lock()
	titleCache[path] = titleEntry{st.Size(), t}
	titleMu.Unlock()
	return t
}
