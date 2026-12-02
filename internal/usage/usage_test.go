package usage

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
