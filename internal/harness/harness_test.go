package harness

import (
	"context"
	"os"
	"reflect"
	"testing"
	"time"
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
	if a, _ := c.StartArgs("gpt-5", "hi"); !reflect.DeepEqual(a, []string{"--model", "gpt-5", "--", "hi"}) {
		t.Fatal(a)
	}
	if a, _ := o.StartArgs("", "hi"); !reflect.DeepEqual(a, []string{"--prompt", "hi"}) {
		t.Fatal(a)
	}
	if a, _ := m.StartArgs("opus", ""); !reflect.DeepEqual(a, []string{"--model=opus"}) {
		t.Fatal(a)
	}
	if _, err := m.StartArgs("x; rm", ""); err == nil {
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
}

// SR_LIVE=1 go test -run Live -v ./internal/harness lists what runs on this computer.
func TestLiveProbe(t *testing.T) {
	if os.Getenv("SR_LIVE") == "" {
		t.Skip("set SR_LIVE=1")
	}
	t0 := time.Now()
	r := Probe(context.Background(), "local", true, nil, true, Result{})
	t.Logf("took %s, unmatched=%v", time.Since(t0), r.Unmatched)
	for _, s := range r.Sessions {
		t.Logf("%+v", s)
	}
}
