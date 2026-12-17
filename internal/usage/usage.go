// Package usage reports which coding tools (Claude Code, Codex, OpenCode, omp, agy) are installed on
// this computer and how much of their plan limits (the 5 hour and 7 day windows) is used.
//
// It runs wherever swarmroom's agent runs, reads only that computer's own files, and sends only
// percentages and times back: a login token never leaves the computer it belongs to.
//
// Codex writes its limits into its session logs, so those are read from disk. Claude Code does not
// keep them on disk (it only hands them to a status line), so the usage the signed-in account
// reports is asked from Anthropic with the computer's own Claude login.
package usage

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jthunderbird/swarmroom/internal/hosts"
)

// Window is one usage window (5 hours, 7 days).
type Window struct {
	Group    string  `json:"group,omitempty"` // a tool with limits per model group (agy): which group
	Label    string  `json:"label"`           // "5h", "7d"
	Pct      float64 `json:"pct"`             // used, 0 to 100
	ResetsAt int64   `json:"resetsAt"`        // unix seconds; 0 if unknown
}

// Tool is one coding tool on a computer.
type Tool struct {
	ID        string   `json:"id"` // claude | codex | opencode | omp | agy
	Name      string   `json:"name"`
	Version   string   `json:"version,omitempty"`
	SignedIn  bool     `json:"signedIn"`
	Plan      string   `json:"plan,omitempty"`
	Windows   []Window `json:"windows,omitempty"`   // only when something is used
	Estimated bool     `json:"estimated,omitempty"` // the numbers could not be refreshed just now
	// Spend is for tools with no plan windows: what was used (tokens and cost) today and in 7 days.
	Spend []Spend `json:"spend,omitempty"`
	// Ctx is how full the context window is in the newest sessions (Claude Code and Codex).
	Ctx []Ctx `json:"ctx,omitempty"`
}

var tools = []struct{ id, name, bin string }{
	{"claude", "Claude Code", "claude"},
	{"codex", "Codex", "codex"},
	{"opencode", "OpenCode", "opencode"},
	{"omp", "omp", "omp"},
	{"agy", "Antigravity", "agy"},
}

var (
	mu       sync.Mutex
	versions = map[string]verEntry{}
	claudeAt time.Time
	claudeW  []Window
	claudeP  string
	claudeOK bool
)

type verEntry struct {
	bin, ver string
	at       time.Time
}

// Collect lists the installed tools. Cheap enough to call every half minute: versions are cached
// for ten minutes and Claude's usage for 90 seconds.
func Collect(ctx context.Context) []Tool {
	var out []Tool
	for _, t := range tools {
		bin := find(t.bin)
		if bin == "" {
			continue
		}
		x := Tool{ID: t.id, Name: t.name, Version: version(ctx, t.id, bin)}
		switch t.id {
		case "claude":
			x.SignedIn = claudeSignedIn()
			x.Ctx = claudeContexts()
			if x.SignedIn {
				w, plan, ok := claudeUsage(ctx)
				x.Windows, x.Plan, x.Estimated = pruned(w), plan, !ok && len(w) > 0
			}
		case "codex":
			x.SignedIn = exists(filepath.Join(codexHome(), "auth.json"))
			x.Windows, x.Plan = codexUsage(filepath.Join(codexHome(), "sessions"), time.Now())
			x.Windows = pruned(x.Windows)
			x.Ctx = codexContexts(filepath.Join(codexHome(), "sessions"))
		case "opencode":
			x.SignedIn = exists(filepath.Join(opencodeDir(), "auth.json"))
			x.Spend = opencodeSpend(ctx, bin)
		case "omp":
			x.SignedIn = true // no login of its own to check
			x.Spend = ompSpend(time.Now())
		case "agy":
			var w []Window
			w, x.Plan, x.SignedIn = agyUsage(ctx, bin)
			x.Windows = pruned(w)
		}
		out = append(out, x)
	}
	return out
}

// pruned drops windows that already reset, and returns nothing when everything is at zero (an
// idle account has nothing to show).
func pruned(ws []Window) []Window {
	now := time.Now().Unix()
	var out []Window
	any := false
	for _, w := range ws {
		if w.ResetsAt > 0 && w.ResetsAt <= now {
			w.Pct = 0 // the window ended: usage starts again from zero
		}
		if w.Pct > 0 {
			any = true
		}
		out = append(out, w)
	}
	if !any {
		return nil
	}
	return out
}

func home() string {
	if h, err := os.UserHomeDir(); err == nil {
		return h
	}
	if u, err := user.Current(); err == nil {
		return u.HomeDir
	}
	return ""
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// find locates a tool's program: on PATH, or in the folders such tools usually install to.
func find(bin string) string {
	if p, err := exec.LookPath(bin); err == nil {
		return p
	}
	for _, d := range binDirs() {
		for _, ext := range []string{"", ".exe", ".cmd"} {
			p := filepath.Join(d, bin+ext)
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				return p
			}
		}
	}
	return ""
}

func version(ctx context.Context, id, bin string) string {
	mu.Lock()
	e := versions[id]
	mu.Unlock()
	if e.bin == bin && time.Since(e.at) < 10*time.Minute {
		return e.ver
	}
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(c, bin, "--version")
	hosts.Background(cmd)
	out, _ := cmd.Output()
	v := firstVersion(string(out))
	mu.Lock()
	versions[id] = verEntry{bin, v, time.Now()}
	mu.Unlock()
	return v
}

// firstVersion picks the version number out of "codex-cli 0.171.0" or "2.1.0 (Claude Code)".
func firstVersion(s string) string {
	for _, f := range strings.Fields(s) {
		f = strings.TrimPrefix(f, "v")
		if len(f) > 0 && f[0] >= '0' && f[0] <= '9' && strings.Contains(f, ".") {
			return f
		}
	}
	return ""
}

// ---- Codex ----

func codexHome() string {
	if d := os.Getenv("CODEX_HOME"); d != "" {
		return d
	}
	return filepath.Join(home(), ".codex")
}

// codexUsage reads the newest rate_limits Codex wrote to its session logs. The logs sit in
// sessions/YYYY/MM/DD/rollout-*.jsonl; only the newest few files are looked at, and only their ends.
func codexUsage(dir string, now time.Time) ([]Window, string) {
	var files []string
	years, _ := os.ReadDir(dir)
	sortDesc(years)
	for _, y := range years {
		months, _ := os.ReadDir(filepath.Join(dir, y.Name()))
		sortDesc(months)
		for _, m := range months {
			days, _ := os.ReadDir(filepath.Join(dir, y.Name(), m.Name()))
			sortDesc(days)
			for _, d := range days {
				fs, _ := os.ReadDir(filepath.Join(dir, y.Name(), m.Name(), d.Name()))
				sortDesc(fs)
				for _, f := range fs {
					if strings.HasPrefix(f.Name(), "rollout-") && strings.HasSuffix(f.Name(), ".jsonl") {
						files = append(files, filepath.Join(dir, y.Name(), m.Name(), d.Name(), f.Name()))
					}
				}
				if len(files) >= 6 {
					break
				}
			}
			if len(files) >= 6 {
				break
			}
		}
		if len(files) >= 6 {
			break
		}
	}
	for _, f := range files {
		if ws, plan := lastRateLimits(f); ws != nil {
			return ws, plan
		}
	}
	return nil, ""
}

func sortDesc(es []os.DirEntry) {
	sort.Slice(es, func(i, j int) bool { return es[i].Name() > es[j].Name() })
}

type rl struct {
	UsedPercent   float64 `json:"used_percent"`
	WindowMinutes int     `json:"window_minutes"`
	ResetsAt      int64   `json:"resets_at"`
}

// lastRateLimits finds the last rate_limits record in the last 256 KB of a session log.
func lastRateLimits(path string) ([]Window, string) {
	f, err := os.Open(path)
	if err != nil {
		return nil, ""
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() > 256<<10 {
		_, _ = f.Seek(-256<<10, io.SeekEnd)
	}
	var last struct {
		Primary, Secondary *rl
		Plan               string
	}
	found := false
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 8<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if !strings.Contains(string(line), `"rate_limits"`) {
			continue
		}
		var rec struct {
			Payload struct {
				RateLimits *struct {
					Primary   *rl    `json:"primary"`
					Secondary *rl    `json:"secondary"`
					PlanType  string `json:"plan_type"`
				} `json:"rate_limits"`
			} `json:"payload"`
		}
		if json.Unmarshal(line, &rec) != nil || rec.Payload.RateLimits == nil {
			continue
		}
		r := rec.Payload.RateLimits
		if r.Primary == nil && r.Secondary == nil {
			continue
		}
		last.Primary, last.Secondary, last.Plan = r.Primary, r.Secondary, r.PlanType
		found = true
	}
	if !found {
		return nil, ""
	}
	var ws []Window
	for _, r := range []*rl{last.Primary, last.Secondary} {
		if r != nil {
			ws = append(ws, Window{Label: windowLabel(r.WindowMinutes), Pct: r.UsedPercent, ResetsAt: r.ResetsAt})
		}
	}
	return ws, last.Plan
}

func windowLabel(minutes int) string {
	switch {
	case minutes <= 0:
		return "limit"
	case minutes%1440 == 0:
		return itoa(minutes/1440) + "d"
	case minutes%60 == 0:
		return itoa(minutes/60) + "h"
	}
	return itoa(minutes) + "m"
}

func itoa(n int) string { return strconv.Itoa(n) }

// ---- Claude Code ----

func claudeDir() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return d
	}
	return filepath.Join(home(), ".claude")
}

type claudeCreds struct {
	ClaudeAiOauth struct {
		AccessToken      string `json:"accessToken"`
		ExpiresAt        int64  `json:"expiresAt"` // milliseconds
		SubscriptionType string `json:"subscriptionType"`
	} `json:"claudeAiOauth"`
}

// readCreds reads Claude Code's login from its credentials file, or from the macOS keychain.
func readCreds() (c claudeCreds, ok bool) {
	if b, err := os.ReadFile(filepath.Join(claudeDir(), ".credentials.json")); err == nil {
		ok = json.Unmarshal(b, &c) == nil && c.ClaudeAiOauth.AccessToken != ""
		return
	}
	if runtime.GOOS == "darwin" {
		cmd := exec.Command("security", "find-generic-password", "-s", "Claude Code-credentials", "-w")
		if b, err := cmd.Output(); err == nil {
			ok = json.Unmarshal(b, &c) == nil && c.ClaudeAiOauth.AccessToken != ""
		}
	}
	return
}

func claudeSignedIn() bool {
	if _, ok := readCreds(); ok {
		return true
	}
	// an API key or a cloud provider login has no usage windows, but is still signed in
	for _, k := range []string{"ANTHROPIC_API_KEY", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX"} {
		if os.Getenv(k) != "" {
			return true
		}
	}
	return false
}

// UsageURL is where Claude's account usage is asked from (changed in tests).
var UsageURL = func() string {
	if u := os.Getenv("SWARMROOM_CLAUDE_USAGE_URL"); u != "" {
		return u // for tests
	}
	return "https://api.anthropic.com/api/oauth/usage"
}()

type claudeWin struct {
	Utilization float64 `json:"utilization"`
	ResetsAt    string  `json:"resets_at"`
}

// claudeUsage returns the 5 hour and 7 day windows. ok is false when they could not be refreshed
// (the last known ones are returned, if any).
func claudeUsage(ctx context.Context) (ws []Window, plan string, ok bool) {
	mu.Lock()
	if time.Since(claudeAt) < 90*time.Second {
		ws, plan, ok = claudeW, claudeP, claudeOK
		mu.Unlock()
		return
	}
	claudeAt = time.Now() // also spaces out retries after a failure
	oldW, oldP := claudeW, claudeP
	mu.Unlock()
	c, have := readCreds()
	plan = c.ClaudeAiOauth.SubscriptionType
	fail := func() ([]Window, string, bool) {
		mu.Lock()
		claudeOK = false
		mu.Unlock()
		return oldW, firstNonEmpty(plan, oldP), false
	}
	// A token that expired is renewed by Claude Code itself the next time it runs; until then
	// there is nothing to ask with.
	if !have || (c.ClaudeAiOauth.ExpiresAt > 0 && c.ClaudeAiOauth.ExpiresAt < time.Now().UnixMilli()) {
		return fail()
	}
	rc, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(rc, "GET", UsageURL, nil)
	if err != nil {
		return fail()
	}
	req.Header.Set("Authorization", "Bearer "+c.ClaudeAiOauth.AccessToken)
	req.Header.Set("anthropic-beta", "oauth-2025-04-20")
	req.Header.Set("User-Agent", "swarmroom")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fail()
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fail()
	}
	var body struct {
		FiveHour *claudeWin `json:"five_hour"`
		SevenDay *claudeWin `json:"seven_day"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body) != nil {
		return fail()
	}
	for _, x := range []struct {
		label string
		w     *claudeWin
	}{{"5h", body.FiveHour}, {"7d", body.SevenDay}} {
		if x.w == nil {
			continue
		}
		var at int64
		if t, err := time.Parse(time.RFC3339, x.w.ResetsAt); err == nil {
			at = t.Unix()
		}
		ws = append(ws, Window{Label: x.label, Pct: x.w.Utilization, ResetsAt: at})
	}
	mu.Lock()
	claudeW, claudeP, claudeOK = ws, plan, true
	mu.Unlock()
	return ws, plan, true
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
