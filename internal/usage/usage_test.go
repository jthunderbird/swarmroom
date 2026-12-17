package usage

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
	"time"
)

func TestCodexUsage(t *testing.T) {
	dir := t.TempDir()
	day := filepath.Join(dir, "2026", "12", "02")
	os.MkdirAll(day, 0o755)
	reset := time.Now().Add(2 * time.Hour).Unix()
	rec := `{"timestamp":"x","payload":{"type":"token_count","rate_limits":{"primary":{"used_percent":42.5,"window_minutes":300,"resets_at":` + itoa64(reset) + `},"secondary":{"used_percent":7,"window_minutes":10080,"resets_at":` + itoa64(reset+86400) + `},"plan_type":"plus"}}}` + "\n"
	os.WriteFile(filepath.Join(day, "rollout-a.jsonl"), []byte(`{"payload":{"type":"other"}}`+"\n"+rec), 0o644)
	ws, plan := codexUsage(dir, time.Now())
	if len(ws) != 2 || ws[0].Label != "5h" || ws[0].Pct != 42.5 || ws[1].Label != "7d" || plan != "plus" {
		t.Fatalf("got %+v %q", ws, plan)
	}
	if got := pruned(ws); len(got) != 2 {
		t.Fatalf("pruned %+v", got)
	}
	// everything reset or zero: nothing to show
	if got := pruned([]Window{{Label: "5h", Pct: 80, ResetsAt: time.Now().Add(-time.Hour).Unix()}, {Label: "7d", Pct: 0}}); got != nil {
		t.Fatalf("idle account should show nothing, got %+v", got)
	}
}

func itoa64(n int64) string { return strconvI(n) }

func TestClaudeUsage(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	os.MkdirAll(filepath.Join(home, ".claude"), 0o755)
	exp := time.Now().Add(time.Hour).UnixMilli()
	os.WriteFile(filepath.Join(home, ".claude", ".credentials.json"), []byte(`{"claudeAiOauth":{"accessToken":"tok","expiresAt":`+strconvI(exp)+`,"subscriptionType":"max"}}`), 0o600)
	var auth, beta string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth, beta = r.Header.Get("Authorization"), r.Header.Get("anthropic-beta")
		reset := time.Now().Add(3 * time.Hour).UTC().Format(time.RFC3339)
		w.Write([]byte(`{"five_hour":{"utilization":23.0,"resets_at":"` + reset + `"},"seven_day":{"utilization":61,"resets_at":"` + reset + `"}}`))
	}))
	defer srv.Close()
	old := UsageURL
	UsageURL = srv.URL
	defer func() { UsageURL = old }()
	claudeAt = time.Time{}
	ws, plan, ok := claudeUsage(context.Background())
	if !ok || plan != "max" || len(ws) != 2 || ws[0].Pct != 23 || ws[1].Label != "7d" || ws[0].ResetsAt == 0 {
		t.Fatalf("got %+v %q %v", ws, plan, ok)
	}
	if auth != "Bearer tok" || beta == "" {
		t.Fatalf("headers %q %q", auth, beta)
	}
	if !claudeSignedIn() {
		t.Fatal("not signed in")
	}
	// a token that expired is not sent anywhere
	os.WriteFile(filepath.Join(home, ".claude", ".credentials.json"), []byte(`{"claudeAiOauth":{"accessToken":"tok","expiresAt":1}}`), 0o600)
	claudeAt = time.Time{}
	if _, _, ok := claudeUsage(context.Background()); ok {
		t.Fatal("expired token was used")
	}
}

func TestFirstVersion(t *testing.T) {
	for in, want := range map[string]string{"codex-cli 0.171.0\n": "0.171.0", "2.1.0 (Claude Code)": "2.1.0", "v1.4.2": "1.4.2", "": ""} {
		if got := firstVersion(in); got != want {
			t.Errorf("%q: %q want %q", in, got, want)
		}
	}
}

func strconvI(n int64) string { return strconv.FormatInt(n, 10) }

func TestOpenCodeStats(t *testing.T) {
	out := "│Sessions                                              1 │\n│Total Cost                                        $1.25 │\n│Input                                             1.5M │\n│Output                                            12,300 │\n│Cache Read                                          900 │\n"
	tok, cost := parseOpenCodeStats(out)
	if tok != 1512300 || cost != 1.25 {
		t.Fatalf("%d %v", tok, cost)
	}
}

func TestOmpSpend(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "proj"), 0o755)
	now := time.Now().UTC()
	line := func(ago time.Duration, in, out int64, cost string) string {
		return `{"type":"message","timestamp":"` + now.Add(-ago).Format(time.RFC3339) + `","message":{"role":"assistant","usage":{"input":` + strconvI(in) + `,"output":` + strconvI(out) + `,"cost":{"total":` + cost + `}}}}` + "\n"
	}
	body := `{"type":"session"}` + "\n" + line(time.Hour, 100, 50, "0.5") + line(48*time.Hour, 1000, 500, "2") + line(10*24*time.Hour, 9, 9, "9")
	os.WriteFile(filepath.Join(dir, "proj", "a.jsonl"), []byte(body), 0o644)
	got := ompSpendIn(dir, now)
	if len(got) != 2 || got[0].Tokens != 150 || got[0].Cost != 0.5 || got[1].Tokens != 1650 || got[1].Cost != 2.5 {
		t.Fatalf("%+v", got)
	}
}

func TestContexts(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, "cc"))
	t.Setenv("CODEX_HOME", filepath.Join(home, "cx"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "xdg"))
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(home, "omp"))
	os.MkdirAll(filepath.Join(home, "cc", "projects", "p"), 0o755)
	reply := func(model string, in, cache, write int) string {
		return `{"type":"assistant","message":{"model":"` + model + `","usage":{"input_tokens":` + strconv.Itoa(in) + `,"cache_read_input_tokens":` + strconv.Itoa(cache) + `,"cache_creation_input_tokens":` + strconv.Itoa(write) + `}}}` + "\n"
	}
	os.WriteFile(filepath.Join(home, "cc", "projects", "p", "aaaa.jsonl"), []byte(`{"type":"user"}`+"\n"+reply("claude-x", 2, 50000, 10000)+reply("claude-x", 2, 90000, 10000)), 0o644)
	os.WriteFile(filepath.Join(home, "cc", "projects", "p", "bbbb.jsonl"), []byte(reply("claude-x", 2, 450000, 0)), 0o644)
	got := claudeContexts()
	pct := map[string]float64{}
	for _, c := range got {
		pct[c.ID] = c.Pct
	}
	if len(got) != 2 || pct["aaaa"] != 50.005 && int(pct["aaaa"]) != 50 || int(pct["bbbb"]) != 45 {
		t.Fatalf("claude contexts %+v", got) // 100,002 of 200,000; 450,002 of 1,000,000
	}
	day := filepath.Join(home, "cx", "sessions", "2026", "12", "02")
	os.MkdirAll(day, 0o755)
	id := "01a234e7-4916-7660-8fa3-10c404239adf"
	os.WriteFile(filepath.Join(day, "rollout-2026-12-02T03-58-22-"+id+".jsonl"), []byte(`{"payload":{"type":"token_count","info":{"last_token_usage":{"total_tokens":95000},"model_context_window":475000}}}`+"\n"), 0o644)
	cx := codexContexts(filepath.Join(home, "cx", "sessions"))
	if len(cx) != 1 || cx[0].ID != id || int(cx[0].Pct) != 20 {
		t.Fatalf("codex contexts %+v", cx)
	}
	if codexHome() != filepath.Join(home, "cx") || opencodeDir() != filepath.Join(home, "xdg", "opencode") || ompDir() != filepath.Join(home, "omp", "sessions") || claudeDir() != filepath.Join(home, "cc") {
		t.Fatal("environment overrides ignored")
	}
}

func TestClaudeWindow(t *testing.T) {
	none := map[string]bool{}
	for _, c := range []struct {
		model string
		used  int64
		oneM  map[string]bool
		want  int64
	}{
		{"claude-opus-5-5", 1000, none, 400000},
		{"claude-sonnet-5-5", 1000, none, 400000},
		{"claude-fable-5-2", 1000, none, 400000},
		{"claude-haiku-5-5", 1000, none, 200000},
		{"claude-opus-4-6", 1000, none, 200000},
		{"claude-3-5-sonnet-20241022", 1000, none, 200000},
		{"claude-opus-5-5", 450000, none, 1000000},
		{"claude-opus-5-5[1m]", 1000, none, 1000000},
		{"claude-opus-5-5", 1000, map[string]bool{"opus": true}, 1000000},
		{"claude-sonnet-5-5", 1000, map[string]bool{"opus": true}, 400000},
		{"claude-sonnet-5-5", 1000, map[string]bool{"*": true}, 1000000},
		{"claude-haiku-5-5", 1000, map[string]bool{"*": true}, 200000},
	} {
		if got := claudeWindow(c.model, c.used, c.oneM); got != c.want {
			t.Errorf("claudeWindow(%q, %d, %v) = %d, want %d", c.model, c.used, c.oneM, got, c.want)
		}
	}
}

func TestAgyWindows(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	reset5 := now.Add(3 * time.Hour).UTC().Format(time.RFC3339)
	reset7 := now.Add(4 * 24 * time.Hour).UTC().Format(time.RFC3339)
	for name, c := range map[string]struct {
		in   string
		want []Window
		plan string
	}{
		// the status line's shape: a map of bucket ids
		"buckets": {`{"quota":{"gemini-weekly":{"remaining_fraction":0.9378,"reset_time":"` + reset7 + `"},"gemini-5h":{"remaining_fraction":0.5,"reset_in_seconds":10800},"claude-weekly":{"remaining_fraction":1}}}`,
			[]Window{{Group: "Gemini", Label: "5h", Pct: 50, ResetsAt: now.Unix() + 10800}, {Group: "Gemini", Label: "7d", Pct: 6.2, ResetsAt: now.Add(4 * 24 * time.Hour).Unix()}, {Group: "Claude/GPT", Label: "7d", Pct: 0}}, ""},
		// rows of model groups with their limits, percentages, a plan, text before the JSON
		"rows": {`note: refreshed` + "\n" + `{"plan":"Google AI Pro","groups":[{"name":"Gemini models","limits":[{"window":"5-hour","remaining_percent":20,"reset_time":"` + reset5 + `"},{"window":"weekly","remaining_percent":"75%"}]},{"name":"Claude and GPT models","limits":[{"window":"5-hour","used_fraction":0.25}]}]}`,
			[]Window{{Group: "Gemini", Label: "5h", Pct: 80, ResetsAt: now.Add(3 * time.Hour).Unix()}, {Group: "Gemini", Label: "7d", Pct: 25}, {Group: "Claude/GPT", Label: "5h", Pct: 25}}, "Google AI Pro"},
		// no labels at all: the reset tells the window
		"bare":   {`[{"remaining_fraction":0.1,"reset_in_seconds":600}]`, []Window{{Label: "5h", Pct: 90, ResetsAt: now.Unix() + 600}}, ""},
		"error":  {`Error: Please sign in to view account usage.`, nil, ""},
		"counts": {`{"buckets":[{"id":"gemini-weekly","remaining":45}]}`, nil, ""},
	} {
		got, plan := agyWindows([]byte(c.in), now)
		if !reflect.DeepEqual(got, c.want) || plan != c.plan {
			t.Errorf("%s: got %+v %q\nwant %+v %q", name, got, plan, c.want, c.plan)
		}
	}
}
