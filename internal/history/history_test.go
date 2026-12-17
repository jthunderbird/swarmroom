package history

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jthunderbird/swarmroom/internal/agy"
	"github.com/jthunderbird/swarmroom/internal/agy/agytest"
)

func write(t *testing.T, path, body string, age time.Duration) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-age)
	_ = os.Chtimes(path, at, at)
}

func TestList(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PATH", "") // no opencode
	proj := filepath.Join(home, "proj")
	_ = os.MkdirAll(proj, 0o755)
	cp := filepath.Join(home, ".claude", "projects", "-proj")
	write(t, filepath.Join(cp, "aaaaaaaa-0000-4000-8000-000000000001.jsonl"),
		`{"type":"user","cwd":"`+proj+`","entrypoint":"cli","message":{"role":"user","content":"<command-name>/clear</command-name>"}}
{"type":"user","cwd":"`+proj+`","entrypoint":"cli","message":{"role":"user","content":"fix   the\nlogin bug"}}
`, time.Hour)
	write(t, filepath.Join(cp, "aaaaaaaa-0000-4000-8000-000000000002.jsonl"),
		`{"type":"user","cwd":"`+proj+`","entrypoint":"cli","message":{"role":"user","content":[{"type":"text","text":"hello"}]}}
{"type":"custom-title","customTitle":"Named one","sessionId":"x"}
`, 2*time.Hour)
	write(t, filepath.Join(cp, "aaaaaaaa-0000-4000-8000-000000000003.jsonl"),
		`{"type":"user","cwd":"`+proj+`","entrypoint":"sdk-cli","message":{"role":"user","content":"scripted"}}
`, 3*time.Minute)
	write(t, filepath.Join(cp, "aaaaaaaa-0000-4000-8000-000000000004.jsonl"),
		`{"type":"user","cwd":"/nowhere/gone","entrypoint":"cli","message":{"role":"user","content":"old"}}
`, 48*time.Hour)
	cid := "01a2aaaa-0000-7000-8000-000000000001"
	write(t, filepath.Join(home, ".codex", "sessions", "2026", "11", "20", "rollout-2026-11-20T10-00-00-"+cid+".jsonl"),
		`{"type":"session_meta","payload":{"id":"`+cid+`","cwd":"`+proj+`"}}
{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"# AGENTS.md instructions"}]}}
{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"refactor it"}]}}
`, 30*time.Minute)
	write(t, filepath.Join(home, ".codex", "session_index.jsonl"), `{"id":"`+cid+`","thread_name":"Old name"}
{"id":"`+cid+`","thread_name":"Renamed"}
`, 0)
	write(t, filepath.Join(home, ".omp", "agent", "sessions", "-proj", "s.jsonl"),
		`{"type":"title","v":1,"title":""}
{"type":"session","version":3,"id":"01a2bbbb-0000-7000-8000-000000000002","cwd":"`+proj+`"}
`, 5*time.Hour)

	got := List(context.Background(), 100)
	want := []struct{ tool, name string }{{"codex", "Renamed"}, {"claude", "fix the login bug"}, {"claude", "Named one"}, {"omp", "proj"}, {"claude", "old"}}
	if len(got) != len(want) {
		t.Fatalf("got %d entries: %+v", len(got), got)
	}
	for i, w := range want {
		if got[i].Tool != w.tool || got[i].Name != w.name {
			t.Errorf("%d: got %s %q, want %s %q", i, got[i].Tool, got[i].Name, w.tool, w.name)
		}
	}
	if !got[4].FolderGone || got[0].FolderGone {
		t.Errorf("folderGone: %+v", got)
	}
	if l := List(context.Background(), 2); len(l) != 2 {
		t.Errorf("limit: %d", len(l))
	}
}

func TestAgy(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PATH", "")
	proj := filepath.Join(home, "proj")
	os.MkdirAll(proj, 0o755)
	now := time.Now().Truncate(time.Millisecond)
	agytest.Fixture(t,
		agy.Conv{ID: "11111111-2222-4333-8444-555566667777", Title: "Wire the parser", Workspaces: []string{proj}, Modified: now},
		agy.Conv{ID: "sub-1", Title: "subagent", Workspaces: []string{proj}, Modified: now, Parent: "x", Depth: 1},
		agy.Conv{ID: "22222222-2222-4333-8444-555566667777", Preview: "first prompt", Workspaces: []string{"/gone/folder"}, Modified: now.Add(-time.Hour)},
	)
	l := List(context.Background(), 10)
	if len(l) != 2 {
		t.Fatalf("subagents left out: %+v", l)
	}
	if e := l[0]; e.Tool != "agy" || e.Name != "Wire the parser" || e.Cwd != proj || e.At != now.UnixMilli() || e.FolderGone {
		t.Fatalf("%+v", e)
	}
	if e := l[1]; e.Name != "first prompt" || !e.FolderGone {
		t.Fatalf("%+v", e)
	}
}
