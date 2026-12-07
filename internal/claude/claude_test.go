package claude

import (
	"reflect"
	"strings"
	"testing"
)

const agentsJSON = `[
 {"pid":10,"id":"e6ee6b6e","cwd":"/w/a","kind":"background","startedAt":3,"sessionId":"e6ee6b6e-1111","name":"bg-a","status":"idle","state":"blocked"},
 {"pid":11,"cwd":"/w/b","kind":"interactive","startedAt":2,"sessionId":"abcdef12-2222","name":"ext-b","status":"busy"},
 {"pid":12,"id":"99887766","cwd":"/w/c","kind":"background","startedAt":1,"sessionId":"99887766-3333","name":"bg-c","status":"","state":"done"},
 {"pid":13,"id":"55443322","cwd":"/w/d","kind":"background","startedAt":4,"sessionId":"55443322-4444","name":"bg-d","status":"busy","state":"blocked","waitingFor":"permission prompt"}
]`

// active is what plain `claude agents --json` lists: 99887766 is finished, the rest run.
// 55443322 reports state "done" (turn finished) but is still running.
const active = `[
 {"pid":10,"id":"e6ee6b6e","sessionId":"e6ee6b6e-1111","kind":"background","status":"idle","state":"blocked"},
 {"pid":11,"sessionId":"abcdef12-2222","kind":"interactive","status":"busy"},
 {"pid":13,"id":"55443322","sessionId":"55443322-4444","kind":"background","status":"busy","state":"done","waitingFor":"permission prompt"}
]`

const files = `{"pid":10,"sessionId":"e6ee6b6e-1111","bridgeSessionId":"session_x"}
{"pid":11,"sessionId":"abcdef12-2222","status":"busy"}
{broken
{"pid":13,"sessionId":"55443322-4444","bridgeSessionId":"session_y"}
`

func TestMerge(t *testing.T) {
	got := Merge("local", []byte(active), []byte(agentsJSON), []byte(files), true)
	type row struct {
		ID, UI      string
		RC, Running bool
	}
	var rows []row
	for _, s := range got {
		rows = append(rows, row{s.ID, s.UI, s.RC, s.Running})
	}
	want := []row{
		{"55443322", "waiting", true, true},
		{"e6ee6b6e", "idle", true, true},
		{"abcdef12", "working", false, true},
		{"99887766", "stale", false, false},
	}
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("got %+v\nwant %+v", rows, want)
	}
}

func TestMergeLoggedOut(t *testing.T) {
	for _, s := range Merge("h", []byte(active), []byte(agentsJSON), nil, false) {
		if s.Running && s.UI != "loggedout" {
			t.Errorf("%s: %s, want loggedout", s.ID, s.UI)
		}
		if !s.Running && s.UI != "stale" {
			t.Errorf("%s: %s, want stale", s.ID, s.UI)
		}
	}
}

func TestSection(t *testing.T) {
	out := []byte("@@AGENTS@@\n[1]\n@@FILES@@\n{}\n@@AUTH@@\n{\"loggedIn\":true}\n@@VER@@\n2.1.333 (Claude Code)\n@@END@@\n")
	if s := string(section(out, "AGENTS")); s != "[1]" {
		t.Errorf("AGENTS %q", s)
	}
	if !parseLoggedIn(section(out, "AUTH")) {
		t.Error("auth")
	}
	if s := string(section(out, "VER")); s != "2.1.333 (Claude Code)" {
		t.Errorf("VER %q", s)
	}
}

func TestArgs(t *testing.T) {
	a, err := NewSession{Cwd: "/w/proj", Name: "fix", Model: "opus", RemoteControl: true, Prompt: "--do it"}.Args()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"--bg", "--name", "fix", "--model", "opus", "--remote-control", "fix", "--", "--do it"}
	if !reflect.DeepEqual(a, want) {
		t.Fatalf("got %q", a)
	}
	// Remote Control without a name uses the folder name so it never swallows the prompt.
	a, _ = NewSession{Cwd: "/w/proj", RemoteControl: true}.Args()
	if !reflect.DeepEqual(a, []string{"--bg", "--remote-control", "proj"}) {
		t.Fatalf("got %q", a)
	}
	if _, err := (NewSession{Model: "opus; rm -rf /"}).Args(); err == nil {
		t.Fatal("unsafe model accepted")
	}
}

// A session dropped to a shell is reported busy by `claude agents` but is not in a turn.
func TestShellIsNotBusy(t *testing.T) {
	act := `[{"pid":11,"sessionId":"abcdef12-2222","kind":"interactive","status":"busy"}]`
	files := `{"pid":11,"sessionId":"abcdef12-2222","status":"shell"}`
	got := Merge("h", []byte(act), []byte(act), []byte(files), true)
	if len(got) != 1 || got[0].Status != "idle" || got[0].UI != "idle" || got[0].WaitingFor != "shell" {
		t.Fatalf("%+v", got)
	}
}

// Running sessions first, then the most recently active, not the most recently started.
func TestSortByActivity(t *testing.T) {
	s := []Session{
		{ID: "old-but-busy", Running: true, StartedAt: 1, Activity: 900},
		{ID: "new-but-quiet", Running: true, StartedAt: 800, Activity: 800},
		{ID: "stopped", Running: false, Activity: 999},
	}
	SortSessions(s)
	if s[0].ID != "old-but-busy" || s[1].ID != "new-but-quiet" || s[2].ID != "stopped" {
		t.Fatalf("%v", s)
	}
}

func TestInteractiveArgs(t *testing.T) {
	a, err := NewSession{Cwd: "/x/proj", Name: "n", RemoteControl: true, Prompt: "do it"}.InteractiveArgs("sid-1")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"--session-id", "sid-1", "--name", "n", "--remote-control", "n", "--", "do it"}
	if strings.Join(a, "|") != strings.Join(want, "|") {
		t.Fatalf("args = %q", a)
	}
}

// Claude Code 2.1.33x: `claude agents --json` has no waitingFor; the session file has it.
func TestMergeWaitingFromFile(t *testing.T) {
	act := `[{"pid":20,"sessionId":"a-1","kind":"interactive","status":"idle"},{"pid":21,"sessionId":"b-2","kind":"interactive","status":"idle"},{"pid":22,"sessionId":"c-3","kind":"interactive","status":"busy"}]`
	fs := `{"pid":20,"sessionId":"a-1","status":"waiting","waitingFor":"sandbox request"}
{"pid":21,"sessionId":"b-2","status":"waiting","waitingFor":"dialog open"}
{"pid":22,"sessionId":"c-3","status":"waiting","waitingFor":"permission prompt"}
`
	got := map[string]string{}
	for _, s := range Merge("h", []byte(act), []byte(act), []byte(fs), true) {
		got[s.SessionID] = s.UI + "|" + s.WaitingFor
	}
	want := map[string]string{"a-1": "waiting|sandbox request", "b-2": "idle|dialog open", "c-3": "waiting|permission prompt"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

// A finished background job resumed in a terminal is listed twice by --all (seen 2026-12-07):
// swarmroom shows it once, as the running process.
func TestMergeResumedBackgroundOnce(t *testing.T) {
	all := `[{"id":"597074bb","cwd":"/w","kind":"background","startedAt":1,"sessionId":"597074bb-24f7","state":"done"},
	{"pid":795800,"cwd":"/w","kind":"interactive","startedAt":2,"sessionId":"597074bb-24f7","status":"idle"},
	{"pid":5,"cwd":"/x","kind":"interactive","startedAt":3,"sessionId":"aaaaaaaa-1","status":"busy"}]`
	act := `[{"pid":795800,"cwd":"/w","kind":"interactive","startedAt":2,"sessionId":"597074bb-24f7","status":"idle"},
	{"pid":5,"cwd":"/x","kind":"interactive","startedAt":3,"sessionId":"aaaaaaaa-1","status":"busy"}]`
	ss := Merge("local", []byte(act), []byte(all), nil, true)
	if len(ss) != 2 {
		t.Fatalf("want 2 sessions, got %d: %+v", len(ss), ss)
	}
	for _, s := range ss {
		if s.SessionID == "597074bb-24f7" && (s.PID != 795800 || s.Kind != "interactive" || !s.Running) {
			t.Fatalf("kept the wrong row: %+v", s)
		}
	}
}
