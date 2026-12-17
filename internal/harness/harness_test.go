package harness

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jthunderbird/swarmroom/internal/agy"
	"github.com/jthunderbird/swarmroom/internal/agy/agytest"
	"github.com/jthunderbird/swarmroom/internal/claude"
)

func TestParseMatchesSessions(t *testing.T) {
	out := "@@NOW@@\n2000\n@@PROCS@@\n" +
		// a new codex in /w (started at 1000) and an older one there resuming a known session
		"11 10 1000 codex\t/w\t/usr/bin/codex\tcodex\n" +
		"12 10 900 codex\t/w\t/usr/bin/codex\tcodex\x1fresume\x1fold-uuid\n" +
		// omp resumed by id prefix, and opencode with nothing yet
		"13 10 1500 omp\t/x\t/usr/local/bin/omp\tomp\x1f-r\x1f01a2\n" +
		"14 10 1990 opencode\t/y\t/home/u/.opencode/bin/opencode\topencode\n" +
		"@@CODEX@@\n" +
		"1998\t/h/.codex/sessions/2026/12/01/rollout-2026-12-01T22-32-17-11111111-1111-1111-1111-111111111111.jsonl\t\"cwd\":\"/w\"\n" +
		"950\t/h/.codex/sessions/2026/12/01/rollout-2026-12-01T20-00-00-22222222-2222-2222-2222-222222222222.jsonl\t\"cwd\":\"/w\"\n" +
		"@@OMP@@\n" +
		"1600\t/h/.omp/agent/sessions/-x/2026-12-01T22-31-58-343Z_01a233bc-7487-7000-a63e-e67dee990fe1.jsonl\t\"cwd\":\"/x\"\t\"title\":\"Fix it\"\n" +
		"@@OPENCODE@@\n[]\n@@END@@\n"
	r := parse("h", []byte(out), true, Result{}, 0)
	got := map[string]string{}
	for _, s := range r.Sessions {
		got[s.ID] = s.Conversation + "|" + s.Name + "|" + s.UI
	}
	want := map[string]string{
		"codex.11":    "11111111-1111-1111-1111-111111111111|w|working", // written 2 s ago
		"codex.12":    "old-uuid|w|idle",
		"omp.13":      "01a233bc-7487-7000-a63e-e67dee990fe1|Fix it|idle",
		"opencode.14": "|y|idle",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v\nwant %v", got, want)
	}
	if !r.Unmatched {
		t.Fatal("an OpenCode process without a session should ask for another listing")
	}
}

func TestOldSessionNotMatchedToNewProcess(t *testing.T) {
	out := "@@NOW@@\n5000\n@@PROCS@@\n21 1 4000 codex\t/w\t/c\tcodex\n@@CODEX@@\n" +
		"3000\t/s/rollout-2026-12-01T20-00-00-33333333-3333-3333-3333-333333333333.jsonl\t\"cwd\":\"/w\"\n@@END@@\n"
	r := parse("h", []byte(out), false, Result{}, 0)
	if len(r.Sessions) != 1 || r.Sessions[0].Conversation != "" {
		t.Fatalf("a session last written before the process started is not its session: %+v", r.Sessions)
	}
}

func TestArgs(t *testing.T) {
	c, _ := Get("codex")
	o, _ := Get("opencode")
	m, _ := Get("omp")
	if a, _ := c.StartArgs(claude.NewSession{Model: "gpt-5", Prompt: "hi"}); !reflect.DeepEqual(a, []string{"--model", "gpt-5", "--", "hi"}) {
		t.Fatal(a)
	}
	if a, _ := o.StartArgs(claude.NewSession{Model: "", Prompt: "hi"}); !reflect.DeepEqual(a, []string{"--prompt", "hi"}) {
		t.Fatal(a)
	}
	if a, _ := m.StartArgs(claude.NewSession{Model: "opus", Prompt: ""}); !reflect.DeepEqual(a, []string{"--model=opus"}) {
		t.Fatal(a)
	}
	if _, err := m.StartArgs(claude.NewSession{Model: "x; rm", Prompt: ""}); err == nil {
		t.Fatal("unsafe model accepted")
	}
	if a := c.ResumeArgs("u-1"); !reflect.DeepEqual(a, []string{"resume", "u-1"}) {
		t.Fatal(a)
	}
	if a := o.ResumeArgs("ses_x"); !reflect.DeepEqual(a, []string{"-s", "ses_x"}) {
		t.Fatal(a)
	}
	if a := m.ResumeArgs(""); a != nil {
		t.Fatal(a)
	}
	g, _ := Get("agy")
	if a, _ := g.StartArgs(claude.NewSession{Model: "gemini-3.5-pro", PermissionMode: "plan", RemoteControl: true, Prompt: "hi there"}); !reflect.DeepEqual(a, []string{"--model", "gemini-3.5-pro", "--mode", "plan", "--remote-control", "-i", "hi there"}) {
		t.Fatal(a)
	}
	if _, err := g.StartArgs(claude.NewSession{PermissionMode: "bypassPermissions"}); err == nil {
		t.Fatal("a Claude Code mode is not an agy mode")
	}
	if a, _ := c.StartArgs(claude.NewSession{PermissionMode: "plan", RemoteControl: true}); len(a) != 0 {
		t.Fatalf("only agy takes a mode and Remote Control: %v", a)
	}
	if a := g.ResumeArgs("2f6c0e7e-1111-4222-8333-444455556666"); !reflect.DeepEqual(a, []string{"--resume", "2f6c0e7e-1111-4222-8333-444455556666"}) {
		t.Fatal(a)
	}
}

// agy: its conversations come from Gather's AGY section.
func TestParseAgy(t *testing.T) {
	out := "@@NOW@@\n5000\n@@PROCS@@\n" +
		"41 1 4000 agy\t/p\t/h/.local/bin/agy\tagy\n" + // new in /p: the conversation written since it started
		"42 1 4000 agy\t/q\t/h/.local/bin/agy\tagy\x1f--resume\x1fold\n" + // resumed by id
		"43 1 4000 agy\t/r\t/h/.local/bin/agy\tagy\x1f-c\x1f--remote-control\n" + // continues the newest in /r, from before it started
		"@@AGY@@\n" +
		"4990\tnew\t/p\tAdd tests\t1\n" +
		"3000\tpast\t/p\tOlder in p\t0\n" +
		"3500\told\t/q\tFix login\t0\n" +
		"3600\tlast\t/r\tLast in r\t0\n" +
		"@@END@@\n"
	r := parse("h", []byte(out), false, Result{}, 0)
	got := map[string]string{}
	for _, s := range r.Sessions {
		got[s.ID] = s.Conversation + "|" + s.Name + "|" + s.UI + "|" + s.Harness
	}
	want := map[string]string{
		"agy.41": "new|Add tests|working|agy", // running turn, however old the row
		"agy.42": "old|Fix login|idle|agy",
		"agy.43": "last|Last in r|idle|agy",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v\nwant %v", got, want)
	}
	for _, s := range r.Sessions {
		if s.RC != (s.ID == "agy.43") {
			t.Errorf("%s: rc %v", s.ID, s.RC)
		}
	}
}

// Gather adds the AGY section from agy's database.
func TestAgySection(t *testing.T) {
	now := time.Now()
	agytest.Fixture(t,
		agy.Conv{ID: "c1", Title: "Tab\there", Workspaces: []string{"/p", "/q"}, Modified: now, Status: "CASCADE_RUN_STATUS_RUNNING"},
		agy.Conv{ID: "s1", Title: "sub", Workspaces: []string{"/p"}, Modified: now, Parent: "c1", Depth: 1},
	)
	got := string(agySection(context.Background()))
	want := fmt.Sprintf("@@AGY@@\n%d\tc1\t/p\tTab here\t1\n%d\tc1\t/q\tTab here\t1\n", now.Unix(), now.Unix())
	if got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

// SR_LIVE=1 go test -run Live -v ./internal/harness lists what runs on this computer.
func TestLiveProbe(t *testing.T) {
	if os.Getenv("SR_LIVE") == "" {
		t.Skip("set SR_LIVE=1")
	}
	t0 := time.Now()
	r := Probe(context.Background(), "local", true, nil, nil, true, Result{})
	t.Logf("took %s, unmatched=%v", time.Since(t0), r.Unmatched)
	for _, s := range r.Sessions {
		t.Logf("%+v", s)
	}
}

func TestCodexApproval(t *testing.T) {
	// now is 5000 = 1970-01-01T01:23:20Z; the process started at 4000
	out := "@@NOW@@\n5000\n@@PROCS@@\n" +
		"21 1 4000 codex\t/a\t/c\tcodex\n22 1 4000 codex\t/b\t/c\tcodex\n23 1 4000 codex\t/d\t/c\tcodex\n24 1 4000 codex\t/e\t/c\tcodex\n" +
		"@@CODEX@@\n" +
		"4100\t/s/rollout-2026-12-01T20-00-00-11111111-1111-1111-1111-111111111111.jsonl\t\"cwd\":\"/a\"\t1 1970-01-01T01:20:00.000Z\n" + // waiting 200 s
		"4100\t/s/rollout-2026-12-01T20-00-00-22222222-2222-2222-2222-222222222222.jsonl\t\"cwd\":\"/b\"\t1 \n" + // turn running, quiet
		"4999\t/s/rollout-2026-12-01T20-00-00-33333333-3333-3333-3333-333333333333.jsonl\t\"cwd\":\"/d\"\t0 1970-01-01T01:23:19.500Z\n" + // just asked: an allow rule may answer it
		"4100\t/s/rollout-2026-12-01T20-00-00-44444444-4444-4444-4444-444444444444.jsonl\t\"cwd\":\"/e\"\t0 \n" +
		"@@END@@\n"
	r := parse("h", []byte(out), false, Result{}, 0)
	got := map[string]string{}
	for _, s := range r.Sessions {
		got[s.ID] = s.UI
	}
	want := map[string]string{"codex.21": "waiting", "codex.22": "working", "codex.23": "working", "codex.24": "idle"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

// The script's rollout reader, run on rollout lines shaped like Codex 0.17x writes them.
func TestCodexTurnScript(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh")
	}
	a := strings.Index(Script, "tail -c 262144")
	a = strings.Index(Script[a:], "awk '") + a + 5
	b := strings.Index(Script[a:], "')") + a
	prog := Script[a:b]
	run := func(lines ...string) string {
		c := exec.Command("awk", prog)
		c.Stdin = strings.NewReader(strings.Join(lines, "\n") + "\n")
		out, err := c.Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	start := `{"timestamp":"2026-12-04T05:00:00.000Z","type":"event_msg","payload":{"type":"task_started","turn_id":"t"}}`
	call := func(id string, esc bool) string {
		x := ""
		if esc {
			x = `,sandbox_permissions:\"require_escalated\"`
		}
		return `{"timestamp":"2026-12-04T05:00:0` + id + `.000Z","type":"response_item","payload":{"type":"custom_tool_call","call_id":"c` + id + `","name":"exec","input":"tools.exec_command({cmd:\"ls\"` + x + `})"}}`
	}
	output := func(id string) string {
		return `{"timestamp":"2026-12-04T05:00:09.000Z","type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c` + id + `","output":"ok"}}`
	}
	done := `{"timestamp":"2026-12-04T05:00:10.000Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t"}}`
	for _, c := range []struct {
		name  string
		lines []string
		want  string
	}{
		{"idle", []string{start, call("1", false), output("1"), done}, "0 "},
		{"running a command", []string{start, call("1", false)}, "1 "},
		{"asking", []string{start, call("1", false), output("1"), call("2", true)}, "1 2026-12-04T05:00:02.000Z"},
		{"approved", []string{start, call("2", true), output("2")}, "1 "},
		{"turn ended", []string{start, call("2", true), done}, "0 "},
	} {
		if got := run(c.lines...); got != c.want {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
		if got := codexTurnOf([]byte(strings.Join(c.lines, "\n") + "\n")); got != c.want {
			t.Errorf("%s (Go): got %q want %q", c.name, got, c.want)
		}
	}
}

// OpenCode 2 (2.4.x): sessions and running turns from its service (`opencode api`).
func TestOpenCodeV2(t *testing.T) {
	out := "@@NOW@@\n5000\n@@PROCS@@\n" +
		"31 1 4000 opencode\t/q\t/o/opencode\topencode\n32 1 4000 opencode\t/r\t/o/opencode\topencode\n" +
		"@@OCV2@@\n" + `{"data":[` +
		`{"id":"ses_a","title":"Queens rules","location":{"directory":"/q"},"time":{"created":4100000,"updated":4200000}},` +
		`{"id":"ses_b","title":"New session - 2026","location":{"directory":"/r"},"time":{"created":4100000,"updated":4200000}},` +
		`{"id":"ses_old","title":"old","location":{"directory":"/q"},"time":{"created":1000000,"updated":1000000}}]}` + "\n" +
		"@@OCACTIVE@@\n" + `{"data":{"ses_a":{"type":"running"}}}` + "\n@@END@@\n"
	r := parse("h", []byte(out), false, Result{}, 0)
	got := map[string]string{}
	for _, s := range r.Sessions {
		got[s.ID] = s.Conversation + "|" + s.Name + "|" + s.UI
	}
	want := map[string]string{"opencode.31": "ses_a|Queens rules|working", "opencode.32": "ses_b|r|idle"}
	if !reflect.DeepEqual(got, want) || r.Unmatched || r.ocBin != "/o/opencode" {
		t.Fatalf("got %v (unmatched %v, bin %q) want %v", got, r.Unmatched, r.ocBin, want)
	}
	// a permission request or a question makes it wait
	run := func(_ context.Context, script string) ([]byte, error) {
		if !strings.Contains(script, "/api/session/ses_b/permission") {
			t.Errorf("script: %s", script)
		}
		return []byte("@@permission ses_a@@\n{\"data\":[]}\n@@form ses_a@@\n{\"data\":[]}\n@@permission ses_b@@\n{\"data\":[{\"id\":\"per_1\",\"sessionID\":\"ses_b\",\"action\":\"bash\",\"resources\":[\"rm\"]}]}\n@@form ses_b@@\n{\"data\":[]}\n@@END@@\n"), nil
	}
	ocWaiting(context.Background(), run, &r)
	for _, s := range r.Sessions {
		if w := map[string]string{"opencode.31": "working", "opencode.32": "waiting"}[s.ID]; s.UI != w {
			t.Errorf("%s: %s, want %s", s.ID, s.UI, w)
		}
	}
}

// omp writes each message once it is complete: the last one says whether a turn is running.
func TestOmpTurn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh")
	}
	a := strings.Index(Script, "tail -c 131072")
	a = strings.Index(Script[a:], "awk '") + a + 5
	b := strings.Index(Script[a:], "')") + a
	prog := Script[a:b]
	run := func(lines ...string) string {
		c := exec.Command("awk", prog)
		c.Stdin = strings.NewReader(strings.Join(lines, "\n") + "\n")
		out, err := c.Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	msg := func(role, stop string) string {
		x := ""
		if stop != "" {
			x = `,"stopReason":"` + stop + `"`
		}
		return `{"type":"message","id":"a","parentId":"b","timestamp":"2026-08-13T03:40:07.689Z","message":{"role":"` + role + `","content":[{"type":"text","text":"a \"role\":\"user\" quoted"}]` + x + `}}`
	}
	exec_ := `{"type":"custom","customType":"tool_execution_start","data":{}}`
	head := `{"type":"session","version":3,"id":"x","cwd":"/x"}`
	for _, c := range []struct {
		name  string
		lines []string
		want  string
	}{
		{"no messages yet", []string{head}, ""},
		{"prompt sent", []string{head, msg("user", "")}, "1"},
		{"running a tool", []string{head, msg("user", ""), msg("assistant", "toolUse"), exec_}, "1"},
		{"tool done, model thinking", []string{msg("assistant", "toolUse"), msg("toolResult", "")}, "1"},
		{"answered", []string{msg("toolResult", ""), msg("assistant", "stop"), `{"type":"custom","customType":"session_exit"}`}, "0"},
		{"interrupted", []string{msg("user", ""), msg("assistant", "aborted")}, "0"},
		{"failed", []string{msg("user", ""), msg("assistant", "error")}, "0"},
	} {
		if got := run(c.lines...); got != c.want {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
		if got := ompTurnOf([]byte(strings.Join(c.lines, "\n") + "\n")); got != c.want {
			t.Errorf("%s (Go): got %q want %q", c.name, got, c.want)
		}
	}
	// a running turn is working however long ago the file changed
	out := "@@NOW@@\n9000\n@@PROCS@@\n13 10 1500 omp\t/x\t/usr/local/bin/omp\tomp\n@@OMP@@\n" +
		"1600\t/h/.omp/agent/sessions/-x/2026-12-01T22-31-58-343Z_01a233bc-7487-7000-a63e-e67dee990fe1.jsonl\t\"cwd\":\"/x\"\t\"title\":\"Fix it\"\t1\n@@END@@\n"
	if r := parse("h", []byte(out), false, Result{}, 0); len(r.Sessions) != 1 || r.Sessions[0].UI != "working" {
		t.Fatalf("got %+v", r.Sessions)
	}
}

// The Go sections print what Script prints for the same files (Script's loops, run with sh).
func TestSectionsMatchScript(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh")
	}
	home := t.TempDir()
	w := func(rel, body string, age time.Duration) {
		p := filepath.Join(home, rel)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(body), 0o644)
		at := time.Now().Add(-age)
		os.Chtimes(p, at, at)
	}
	w(".codex/sessions/2026/12/01/rollout-2026-12-01T20-00-00-11111111-1111-1111-1111-111111111111.jsonl",
		`{"type":"session_meta","payload":{"id":"x","cwd":"C:\\Users\\u\\p"}}`+"\n"+`{"timestamp":"2026-12-04T05:00:00.000Z","type":"event_msg","payload":{"type":"task_started"}}`+"\n", time.Minute)
	w(".codex/sessions/2026/12/02/rollout-2026-12-02T20-00-00-22222222-1111-1111-1111-111111111111.jsonl",
		`{"type":"session_meta","payload":{"id":"y","cwd":"/w"}}`+"\n", time.Hour)
	w(".omp/agent/sessions/-x/2026-12-01T22-31-58-343Z_01a233bc-7487-7000-a63e-e67dee990fe1.jsonl",
		`{"type":"title","v":1,"title":"Fix it"}`+"\n"+`{"type":"session","version":3,"id":"01a2","cwd":"/x"}`+"\n"+`{"type":"message","id":"1","message":{"role":"user","content":"go"}}`+"\n", time.Minute)
	// Script's own loops, cut out of it and run with HOME pointing at the fixture
	cut := func(from, to string) string {
		a := strings.Index(Script, from)
		b := strings.Index(Script[a:], to) + a
		return Script[a:b]
	}
	sh := func(script string) string {
		c := exec.Command("sh", "-c", script)
		c.Env = append(os.Environ(), "HOME="+home)
		out, err := c.Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	codex := sh(cut(`  echo "@@CODEX@@"`, "  done ;;") + "  done")
	omp := sh(cut(`  echo "@@OMP@@"`, "  done ;;") + "  done")
	if got := string(codexSection(home)); got != codex {
		t.Errorf("codex:\n%q\nscript:\n%q", got, codex)
	}
	if got := string(ompSection(home)); got != omp {
		t.Errorf("omp:\n%q\nscript:\n%q", got, omp)
	}
	r := parse("h", []byte("@@NOW@@\n1\n@@PROCS@@\n"+procLine(proc{pid: 5, ppid: 1, start: 0, harness: "codex", cwd: `C:\Users\U\p`, exe: `C:\c\codex.exe`, args: []string{"codex"}})+codex+"@@END@@\n"), false, Result{}, 1)
	if len(r.Sessions) != 1 || r.Sessions[0].Conversation != "11111111-1111-1111-1111-111111111111" || r.Sessions[0].UI != "working" {
		t.Fatalf("a Windows folder matches whatever its case: %+v", r.Sessions)
	}
}
