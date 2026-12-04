package claude

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestMarkBackground(t *testing.T) {
	ss := []Session{
		{SessionID: "a", PID: 10, Running: true, UI: "idle"},
		{SessionID: "b", PID: 11, Running: true, UI: "idle"},
		{SessionID: "c", PID: 12, Running: true, UI: "waiting"},
		{SessionID: "d", PID: 13, Running: false, UI: "stale"},
		{SessionID: "e", PID: 14, Running: true, UI: "idle"},
	}
	MarkBackground(ss, map[int]bool{10: true, 12: true, 13: true}, map[string]bool{"b": true, "d": true})
	want := []struct{ ui, bg string }{{"working", "shell"}, {"working", "subagent"}, {"waiting", ""}, {"stale", ""}, {"idle", ""}}
	for i, w := range want {
		if ss[i].UI != w.ui || ss[i].Background != w.bg {
			t.Errorf("%s: got %s/%s, want %s/%s", ss[i].SessionID, ss[i].UI, ss[i].Background, w.ui, w.bg)
		}
	}
}

func TestShellParents(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no ps")
	}
	c := exec.Command("sh", "-c", "sleep 5")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Process.Kill(); _ = c.Wait() }()
	time.Sleep(100 * time.Millisecond)
	if !LocalShellParents(context.Background())[os.Getpid()] {
		t.Fatal("a running `sh -c` child was not found")
	}
}

func TestLocalSubagents(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".claude", "projects", "-p", "s1", "subagents")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, s string) { _ = os.WriteFile(filepath.Join(dir, name), []byte(s), 0o644) }
	write("agent-1.meta.json", `{"agentType":"x","finished":true}`)
	write("agent-1.jsonl", "{}")
	now := time.Now()
	if localSubagents([]string{"s1"}, now)["s1"] {
		t.Fatal("finished subagent counted")
	}
	write("agent-2.meta.json", `{"agentType":"x"}`)
	write("agent-2.jsonl", "{}")
	if !localSubagents([]string{"s1"}, now)["s1"] {
		t.Fatal("running subagent not counted")
	}
	if localSubagents([]string{"s1"}, now.Add(11*time.Minute))["s1"] {
		t.Fatal("a subagent silent for ten minutes counted")
	}
	if runtime.GOOS != "windows" { // the same check through a remote host's probe script
		c := exec.Command("sh", "-c", subagentScript)
		c.Stdin = strings.NewReader("s0\ns1\n")
		out, err := c.Output()
		if err != nil || strings.TrimSpace(string(out)) != "s1" {
			t.Fatalf("script: %q %v", out, err)
		}
	}
}
