package usage

// Tools that bill by the token (OpenCode and omp with API keys or any provider) have no 5 hour
// or 7 day plan windows to fill a bar with. What they do keep is what was spent: tokens and cost
// per day. Best effort: read it from their own records and show it as plain numbers.

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jthunderbird/swarmroom/internal/hosts"
)

// Spend is what a tool used over a period.
type Spend struct {
	Label  string  `json:"label"`  // "today", "7d"
	Tokens int64   `json:"tokens"` // input and output
	Cost   float64 `json:"cost"`   // dollars, 0 when the provider reports none
}

var (
	spendMu sync.Mutex
	spendAt = map[string]time.Time{}
	spendV  = map[string][]Spend{}
)

// cachedSpend runs f at most every ttl for a tool.
func cachedSpend(id string, ttl time.Duration, f func() []Spend) []Spend {
	spendMu.Lock()
	if time.Since(spendAt[id]) < ttl {
		v := spendV[id]
		spendMu.Unlock()
		return v
	}
	spendAt[id] = time.Now()
	spendMu.Unlock()
	v := f()
	spendMu.Lock()
	spendV[id] = v
	spendMu.Unlock()
	return v
}

func nonEmpty(ss []Spend) []Spend {
	var out []Spend
	for _, s := range ss {
		if s.Tokens > 0 || s.Cost > 0 {
			out = append(out, s)
		}
	}
	return out
}

// ---- OpenCode: `opencode stats` prints a table of totals ----

var statLine = regexp.MustCompile(`│\s*([A-Za-z/ ]+?)\s{2,}(\$?[0-9.,]+[KMB]?)\s*│`)

func parseNum(s string) float64 {
	s = strings.ReplaceAll(strings.TrimPrefix(s, "$"), ",", "")
	mult := 1.0
	switch {
	case strings.HasSuffix(s, "K"):
		mult, s = 1e3, strings.TrimSuffix(s, "K")
	case strings.HasSuffix(s, "M"):
		mult, s = 1e6, strings.TrimSuffix(s, "M")
	case strings.HasSuffix(s, "B"):
		mult, s = 1e9, strings.TrimSuffix(s, "B")
	}
	f, _ := strconv.ParseFloat(s, 64)
	return f * mult
}

// parseOpenCodeStats reads Input, Output and Total Cost out of `opencode stats`.
func parseOpenCodeStats(out string) (tokens int64, cost float64) {
	for _, m := range statLine.FindAllStringSubmatch(out, -1) {
		switch strings.TrimSpace(m[1]) {
		case "Input", "Output":
			tokens += int64(parseNum(m[2]))
		case "Total Cost":
			cost = parseNum(m[2])
		}
	}
	return
}

func opencodeSpend(ctx context.Context, bin string) []Spend {
	return cachedSpend("opencode", 5*time.Minute, func() []Spend {
		var out []Spend
		for _, d := range []struct {
			label string
			days  string
		}{{"today", "1"}, {"7d", "7"}} {
			c, cancel := context.WithTimeout(ctx, 20*time.Second)
			cmd := exec.CommandContext(c, bin, "stats", "--days", d.days)
			hosts.NoWindow(cmd)
			b, err := cmd.Output()
			cancel()
			if err != nil {
				continue
			}
			t, cost := parseOpenCodeStats(string(b))
			out = append(out, Spend{Label: d.label, Tokens: t, Cost: cost})
		}
		return nonEmpty(out)
	})
}

// ---- omp: every assistant message in its session logs carries usage ----

func ompDir() string {
	if d := os.Getenv("PI_CODING_AGENT_DIR"); d != "" {
		return filepath.Join(d, "sessions")
	}
	return filepath.Join(home(), ".omp", "agent", "sessions")
}

func ompSpend(now time.Time) []Spend {
	return cachedSpend("omp", 2*time.Minute, func() []Spend { return ompSpendIn(ompDir(), now) })
}

func ompSpendIn(dir string, now time.Time) []Spend {
	day := now.Add(-24 * time.Hour)
	week := now.Add(-7 * 24 * time.Hour)
	today, wk := Spend{Label: "today"}, Spend{Label: "7d"}
	files, _ := filepath.Glob(filepath.Join(dir, "*", "*.jsonl"))
	for _, f := range files {
		if st, err := os.Stat(f); err != nil || st.ModTime().Before(week) {
			continue
		}
		fh, err := os.Open(f)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(fh)
		sc.Buffer(make([]byte, 1<<20), 16<<20)
		for sc.Scan() {
			line := sc.Bytes()
			if !strings.Contains(string(line), `"usage"`) {
				continue
			}
			var m struct {
				Timestamp string `json:"timestamp"`
				Message   struct {
					Usage struct {
						Input, Output int64
						Cost          struct{ Total float64 }
					} `json:"usage"`
				} `json:"message"`
			}
			if json.Unmarshal(line, &m) != nil {
				continue
			}
			t, err := time.Parse(time.RFC3339, m.Timestamp)
			if err != nil || t.Before(week) {
				continue
			}
			tok, cost := m.Message.Usage.Input+m.Message.Usage.Output, m.Message.Usage.Cost.Total
			wk.Tokens, wk.Cost = wk.Tokens+tok, wk.Cost+cost
			if t.After(day) {
				today.Tokens, today.Cost = today.Tokens+tok, today.Cost+cost
			}
		}
		fh.Close()
	}
	return nonEmpty([]Spend{today, wk})
}
