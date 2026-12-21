package reply

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func write(t *testing.T, path, s string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLatest(t *testing.T) {
	home := t.TempDir()
	ctx := context.Background()
	write(t, filepath.Join(home, ".claude/projects/-w-p/11111111-2222.jsonl"),
		`{"type":"user","message":{"role":"user","content":"hi"}}
{"type":"assistant","message":{"content":[{"type":"text","text":"First answer."}]}}
{"type":"user","message":{"role":"user","content":"more"}}
{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"hmm"},{"type":"text","text":"Second answer."}]}}
{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash"}]}}
{"type":"assistant","isSidechain":true,"message":{"content":[{"type":"text","text":"a subagent"}]}}
`)
	r := Latest(ctx, home, "", "11111111-2222", "")
	if r.Text != "Second answer." || r.Key == "" {
		t.Fatalf("claude: %+v", r)
	}
	write(t, filepath.Join(home, ".codex/sessions/2026/12/21/rollout-2026-12-21T10-00-00-abcd-ef.jsonl"),
		`{"type":"session_meta","payload":{"id":"abcd-ef"}}
{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Codex says hi."}]}}
{"type":"event_msg","payload":{"type":"agent_message","message":"Codex is done."}}
`)
	if r := Latest(ctx, home, "codex", "abcd-ef", ""); r.Text != "Codex is done." {
		t.Fatalf("codex: %+v", r)
	}
	write(t, filepath.Join(home, ".omp/agent/sessions/-w-p/2026-12-21T10-00-00-000Z_01omp.jsonl"),
		`{"type":"title","v":1,"title":"x"}
{"type":"message","message":{"role":"assistant","content":[{"type":"thinking","thinking":"t"},{"type":"text","text":"omp answer"},{"type":"toolCall"}],"stopReason":"stop"}}
{"type":"message","message":{"role":"toolResult","content":[{"type":"text","text":"tool output"}]}}
`)
	if r := Latest(ctx, home, "omp", "01omp", ""); r.Text != "omp answer" {
		t.Fatalf("omp: %+v", r)
	}
	write(t, filepath.Join(home, ".gemini/antigravity-cli/brain/agy-1/.system_generated/logs/transcript.jsonl"),
		`{"source":"USER_EXPLICIT","type":"USER_INPUT","content":"hi"}
{"source":"MODEL","type":"PLANNER_RESPONSE","content":"agy answer"}
`)
	if r := Latest(ctx, home, "agy", "agy-1", ""); r.Text != "agy answer" {
		t.Fatalf("agy: %+v", r)
	}
	if r := Latest(ctx, home, "", "../etc/passwd", ""); r.Text != "" {
		t.Fatalf("unsafe id: %+v", r)
	}
	// a newer answer changes the key
	before := Latest(ctx, home, "omp", "01omp", "")
	f, _ := os.OpenFile(filepath.Join(home, ".omp/agent/sessions/-w-p/2026-12-21T10-00-00-000Z_01omp.jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"type":"message","message":{"role":"assistant","content":[{"type":"text","text":"omp answer"}]}}` + "\n")
	f.Close()
	if after := Latest(ctx, home, "omp", "01omp", ""); after.Key == before.Key {
		t.Fatal("same text again must still be a new answer")
	}
}

func TestOpenCodeParse(t *testing.T) {
	r := openCodeParse([]byte(`{"data":[{"info":{"id":"m1","role":"user"},"parts":[{"type":"text","text":"hi"}]},{"info":{"id":"m2","role":"assistant"},"parts":[{"type":"reasoning","text":"r"},{"type":"text","text":"Hello there."}]}]}`))
	if r.Text != "Hello there." {
		t.Fatalf("%+v", r)
	}
	if r := openCodeParse([]byte(`[{"id":"m3","role":"assistant","parts":[{"type":"text","text":"plain list"}]}]`)); r.Text != "plain list" {
		t.Fatalf("%+v", r)
	}
	// OpenCode 2.4 (seen live): newest first, "type":"assistant", text in "content"
	r = openCodeParse([]byte(`{"data":[{"id":"msg_3","time":{"created":300},"type":"idle","outcome":"succeeded"},{"id":"msg_2","time":{"created":200},"type":"assistant","content":[{"type":"reasoning","text":"thinking"},{"type":"text","text":"hi there"}]},{"id":"msg_1","time":{"created":100},"type":"assistant","content":[{"type":"text","text":"older answer"}]}]}`))
	if r.Text != "hi there" {
		t.Fatalf("opencode 2: %+v", r)
	}
}
