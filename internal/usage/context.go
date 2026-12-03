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
	"regexp"
	"sort"
	"strconv"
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
// is the last reply's input, cache read and cache write tokens; the window comes from the reply's
// model (claudeWindow), since Claude Code writes the window size nowhere on disk.
func claudeContexts() []Ctx {
	var out []Ctx
	oneM := claude1M()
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
		window := claudeWindow(model, used, oneM)
		st, _ := os.Stat(f)
		out = append(out, Ctx{ID: strings.TrimSuffix(filepath.Base(f), ".jsonl"), Pct: clampPct(float64(used) / float64(window) * 100), At: st.ModTime().Unix()})
	}
	return out
}

var familyRe = regexp.MustCompile(`(opus|sonnet|fable|haiku)-(\d{1,2})(?:[^0-9]|$)`)

// claudeWindow is the context window of a Claude model, as Claude Code uses it: 400,000 tokens
// for Opus, Sonnet and Fable 5 and later, 200,000 for Haiku and older models. 1,000,000 when the
// model is named with 1m, when Claude Code is set to the 1M version of its family (oneM: "opus",
// "sonnet", "fable", or "*" for any), or when the session already uses more than the base window.
func claudeWindow(model string, used int64, oneM map[string]bool) int64 {
	m := strings.ToLower(model)
	family, major := "", 0
	if g := familyRe.FindStringSubmatch(m); g != nil {
		family = g[1]
		major, _ = strconv.Atoi(g[2])
	}
	window := int64(200000)
	if family != "haiku" && family != "" && major >= 5 {
		window = 400000
	}
	can1M := family == "opus" || family == "sonnet" || family == "fable"
	if strings.Contains(m, "1m") || used > window || (can1M && (oneM[family] || oneM["*"])) {
		window = 1000000
	}
	return window
}

// claude1M reads which model families Claude Code is set to run with the 1M context window: a
// model setting or model variable ending in [1m], in the user's settings or this environment.
func claude1M() map[string]bool {
	var vals []string
	keys := []string{"ANTHROPIC_MODEL", "ANTHROPIC_DEFAULT_OPUS_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL", "ANTHROPIC_DEFAULT_FABLE_MODEL"}
	for _, k := range keys {
		vals = append(vals, os.Getenv(k))
	}
	for _, f := range []string{"settings.json", "settings.local.json"} {
		b, err := os.ReadFile(filepath.Join(claudeDir(), f))
		if err != nil {
			continue
		}
		var st struct {
			Model string            `json:"model"`
			Env   map[string]string `json:"env"`
		}
		if json.Unmarshal(b, &st) != nil {
			continue
		}
		vals = append(vals, st.Model)
		for _, k := range keys {
			vals = append(vals, st.Env[k])
		}
	}
	out := map[string]bool{}
	for _, v := range vals {
		v = strings.ToLower(v)
		if !strings.Contains(v, "[1m]") {
			continue
		}
		hit := false
		for _, f := range []string{"opus", "sonnet", "fable"} {
			if strings.Contains(v, f) {
				out[f], hit = true, true
			}
		}
		if !hit {
			out["*"] = true // "default[1m]" and the like
		}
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
