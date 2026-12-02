package usage

// How full each recent session's context window is. Claude Code writes every reply's token
// counts into the session's transcript, and Codex writes them (with the model's window) into its
// session log, so both can be read from disk.

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Ctx is one session's context use.
type Ctx struct {
	ID  string  `json:"id"`  // the session's id (Claude's sessionId, Codex's conversation id)
	Pct float64 `json:"pct"` // 0 to 100
	At  int64   `json:"at"`  // unix seconds the session last wrote
}

const recentCtx = 8

// recentFiles returns the newest files matching a glob (by modification time), at most n.
func recentFiles(pattern string, n int, within time.Duration) []string {
	all, _ := filepath.Glob(pattern)
	type f struct {
		p string
		t time.Time
	}
	var fs []f
	for _, p := range all {
		if st, err := os.Stat(p); err == nil && time.Since(st.ModTime()) < within {
			fs = append(fs, f{p, st.ModTime()})
		}
	}
	sort.Slice(fs, func(i, j int) bool { return fs[i].t.After(fs[j].t) })
	var out []string
	for i := 0; i < len(fs) && i < n; i++ {
		out = append(out, fs[i].p)
	}
	return out
}

// tailLines calls f with each line in the last 512 KB of a file.
func tailLines(path string, f func(line []byte)) {
	fh, err := os.Open(path)
	if err != nil {
		return
	}
	defer fh.Close()
	if st, err := fh.Stat(); err == nil && st.Size() > 512<<10 {
		_, _ = fh.Seek(-512<<10, io.SeekEnd)
	}
	sc := bufio.NewScanner(fh)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		f(sc.Bytes())
	}
}

func clampPct(p float64) float64 {
	if p < 0 {
		return 0
	}
	if p > 100 {
		return 100
	}
	return p
}

// claudeContexts reads the newest transcripts in <config>/projects/*/*.jsonl. The context in use
// is the last reply's input, cache read and cache write tokens. The window is 200,000 tokens, or
// 1,000,000 for a model named with 1m or a session already past 200,000.
func claudeContexts() []Ctx {
	var out []Ctx
	for _, f := range recentFiles(filepath.Join(claudeDir(), "projects", "*", "*.jsonl"), recentCtx, 14*24*time.Hour) {
		var used int64
		var model string
		tailLines(f, func(line []byte) {
			if !strings.Contains(string(line), `"usage"`) {
				return
			}
			var m struct {
				Type    string `json:"type"`
				Message struct {
					Model string          `json:"model"`
					Raw   json.RawMessage `json:"usage"`
				} `json:"message"`
			}
			if json.Unmarshal(line, &m) != nil || m.Type != "assistant" || m.Message.Raw == nil {
				return
			}
			var u struct {
				In    int64 `json:"input_tokens"`
				Cache int64 `json:"cache_read_input_tokens"`
				Write int64 `json:"cache_creation_input_tokens"`
			}
			if json.Unmarshal(m.Message.Raw, &u) != nil || u.In+u.Cache+u.Write == 0 {
				return
			}
			used, model = u.In+u.Cache+u.Write, m.Message.Model
		})
		if used == 0 {
			continue
		}
		window := int64(200000)
		if used > 200000 || strings.Contains(strings.ToLower(model), "1m") {
			window = 1000000
		}
		st, _ := os.Stat(f)
		out = append(out, Ctx{ID: strings.TrimSuffix(filepath.Base(f), ".jsonl"), Pct: clampPct(float64(used) / float64(window) * 100), At: st.ModTime().Unix()})
	}
	return out
}

// codexContexts reads the newest session logs: the last token_count has the tokens in the
// window (last_token_usage) and the model's window size.
func codexContexts(sessions string) []Ctx {
	var out []Ctx
	for _, f := range recentFiles(filepath.Join(sessions, "*", "*", "*", "rollout-*.jsonl"), recentCtx, 14*24*time.Hour) {
		var used, window int64
		tailLines(f, func(line []byte) {
			if !strings.Contains(string(line), `"model_context_window"`) {
				return
			}
			var m struct {
				Payload struct {
					Info struct {
						Last struct {
							Total int64 `json:"total_tokens"`
						} `json:"last_token_usage"`
						Window int64 `json:"model_context_window"`
					} `json:"info"`
				} `json:"payload"`
			}
			if json.Unmarshal(line, &m) == nil && m.Payload.Info.Window > 0 {
				used, window = m.Payload.Info.Last.Total, m.Payload.Info.Window
			}
		})
		if window == 0 {
			continue
		}
		base := strings.TrimSuffix(filepath.Base(f), ".jsonl")
		id := base
		if len(base) > 36 {
			id = base[len(base)-36:]
		}
		st, _ := os.Stat(f)
		out = append(out, Ctx{ID: id, Pct: clampPct(float64(used) / float64(window) * 100), At: st.ModTime().Unix()})
	}
	return out
}
