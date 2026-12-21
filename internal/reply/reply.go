// Package reply finds a coding agent's latest answer in its conversation, for voice mode to read
// aloud: the text of the last assistant message that has any (tool calls and thinking left out).
//
// Each tool keeps its conversation differently:
//
//	Claude Code  ~/.claude/projects/<folder>/<session id>.jsonl         {"type":"assistant","message":{"content":[{"type":"text"}]}}
//	Codex        ~/.codex/sessions/Y/M/D/rollout-*-<id>.jsonl           event_msg agent_message, or an assistant response_item
//	omp          ~/.omp/agent/sessions/<folder>/<time>_<id>.jsonl      {"type":"message","message":{"role":"assistant","content":[{"type":"text"}]}}
//	Antigravity  ~/.gemini/antigravity-cli/brain/<id>/.system_generated/logs/transcript.jsonl (format unverified)
//	OpenCode     its server: `opencode api GET /api/session/<id>/message`
package reply

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/jthunderbird/swarmroom/internal/hosts"
)

// Reply is the latest answer: its text, and a key that changes when a newer answer arrives
// (voice mode reads it before and after a turn and speaks it only when the key changed).
type Reply struct {
	Text string `json:"text"`
	Key  string `json:"key"`
}

var safeID = regexp.MustCompile(`^[A-Za-z0-9._-]{4,128}$`)

// maxTail is how much of the end of a transcript is read: a final answer is near the end.
const maxTail = 2 << 20

// Latest returns the latest answer in conversation id of harness ("" or "claude" for Claude
// Code). ocBin is the OpenCode program. An unknown conversation gives an empty Reply.
func Latest(ctx context.Context, home, harness, id, ocBin string) Reply {
	if !safeID.MatchString(id) {
		return Reply{}
	}
	switch harness {
	case "", "claude":
		return fromFile(first(filepath.Join(home, ".claude", "projects", "*", id+".jsonl")), claudeLine)
	case "codex":
		return fromFile(first(filepath.Join(home, ".codex", "sessions", "*", "*", "*", "rollout-*-"+id+".jsonl")), codexLine)
	case "omp":
		return fromFile(first(filepath.Join(home, ".omp", "agent", "sessions", "*", "*_"+id+".jsonl")), ompLine)
	case "agy":
		return fromFile(filepath.Join(home, ".gemini", "antigravity-cli", "brain", id, ".system_generated", "logs", "transcript.jsonl"), agyLine)
	case "opencode":
		return openCode(ctx, home, id, ocBin)
	}
	return Reply{}
}

func first(glob string) string {
	m, _ := filepath.Glob(glob)
	if len(m) == 0 {
		return ""
	}
	return m[len(m)-1]
}

// fromFile reads the end of a transcript and keeps the last line that holds answer text.
func fromFile(path string, line func([]byte) string) Reply {
	if path == "" {
		return Reply{}
	}
	f, err := os.Open(path)
	if err != nil {
		return Reply{}
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return Reply{}
	}
	off := max(st.Size()-maxTail, 0)
	b := make([]byte, st.Size()-off)
	n, _ := f.ReadAt(b, off)
	b = b[:n]
	if off > 0 { // the first line is cut: skip it
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i+1:]
		}
	}
	var out Reply
	at := off
	for _, l := range bytes.Split(b, []byte("\n")) {
		if t := strings.TrimSpace(line(l)); t != "" {
			out = Reply{Text: t, Key: path + "@" + itoa(at)}
		}
		at += int64(len(l)) + 1
	}
	return out
}

type part struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

func texts(parts []part, kinds ...string) string {
	var b []string
	for _, p := range parts {
		for _, k := range kinds {
			if p.Type == k && strings.TrimSpace(p.Text) != "" {
				b = append(b, p.Text)
			}
		}
	}
	return strings.Join(b, "\n\n")
}

func claudeLine(l []byte) string {
	if !bytes.Contains(l, []byte(`"assistant"`)) {
		return ""
	}
	var v struct {
		Type        string `json:"type"`
		IsSidechain bool   `json:"isSidechain"`
		Message     struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(l, &v) != nil || v.Type != "assistant" || v.IsSidechain {
		return ""
	}
	var parts []part
	if json.Unmarshal(v.Message.Content, &parts) != nil {
		return ""
	}
	return texts(parts, "text")
}

func codexLine(l []byte) string {
	var v struct {
		Type    string `json:"type"`
		Payload struct {
			Type    string `json:"type"`
			Role    string `json:"role"`
			Message string `json:"message"`
			Content []part `json:"content"`
		} `json:"payload"`
	}
	if json.Unmarshal(l, &v) != nil {
		return ""
	}
	switch {
	case v.Type == "event_msg" && v.Payload.Type == "agent_message":
		return v.Payload.Message
	case v.Type == "response_item" && v.Payload.Type == "message" && v.Payload.Role == "assistant":
		return texts(v.Payload.Content, "output_text", "text")
	}
	return ""
}

func ompLine(l []byte) string {
	if !bytes.HasPrefix(l, []byte(`{"type":"message"`)) {
		return ""
	}
	var v struct {
		Message struct {
			Role    string `json:"role"`
			Content []part `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(l, &v) != nil || v.Message.Role != "assistant" {
		return ""
	}
	return texts(v.Message.Content, "text")
}

// agyLine reads a model step's text. The transcript format is not documented: a step from the
// model with "content" as a string or a list of text parts.
func agyLine(l []byte) string {
	var v struct {
		Source  string          `json:"source"`
		Type    string          `json:"type"`
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(l, &v) != nil || (!strings.EqualFold(v.Source, "MODEL") && !strings.EqualFold(v.Type, "PLANNER_RESPONSE")) {
		return ""
	}
	var s string
	if json.Unmarshal(v.Content, &s) == nil {
		return s
	}
	var parts []part
	if json.Unmarshal(v.Content, &parts) == nil {
		return texts(parts, "text")
	}
	return ""
}

// openCode asks OpenCode 2's server for the conversation's messages; the last assistant one with
// text is the answer. Its shape is read loosely: a list (or {"data": list}) of messages, each
// with a role (on itself or in "info") and parts of type "text".
func openCode(ctx context.Context, home, id, bin string) Reply {
	if bin == "" {
		bin = "opencode"
	}
	c := exec.CommandContext(ctx, bin, "api", "GET", "/api/session/"+id+"/message")
	c.Dir = home
	hosts.Background(c)
	out, err := c.Output()
	if err != nil {
		return Reply{}
	}
	return openCodeParse(out)
}

func openCodeParse(out []byte) Reply {
	var list []json.RawMessage
	if json.Unmarshal(out, &list) != nil {
		var w struct {
			Data []json.RawMessage `json:"data"`
		}
		if json.Unmarshal(out, &w) != nil {
			return Reply{}
		}
		list = w.Data
	}
	// OpenCode 2 lists messages newest first, each {"id","type":"assistant","time":{"created"},
	// "content":[{"type":"reasoning"|"text"}]}; OpenCode 1 oldest first, with the role in "info"
	// and the text in "parts". The newest by creation time wins, else the last listed.
	var r Reply
	var best int64 = -1
	for _, m := range list {
		var v struct {
			ID   string `json:"id"`
			Type string `json:"type"`
			Role string `json:"role"`
			Time struct {
				Created int64 `json:"created"`
			} `json:"time"`
			Info struct {
				ID   string `json:"id"`
				Role string `json:"role"`
				Time struct {
					Created int64 `json:"created"`
				} `json:"time"`
			} `json:"info"`
			Parts   []part `json:"parts"`
			Content []part `json:"content"`
		}
		if json.Unmarshal(m, &v) != nil {
			continue
		}
		role, mid, at := firstOf(v.Role, v.Info.Role, v.Type), firstOf(v.ID, v.Info.ID), max(v.Time.Created, v.Info.Time.Created)
		if role != "assistant" {
			continue
		}
		t := strings.TrimSpace(texts(append(v.Parts, v.Content...), "text"))
		if t == "" || (at > 0 && at < best) {
			continue
		}
		best = at
		r = Reply{Text: t, Key: "opencode:" + mid + ":" + itoa(int64(len(t)))}
	}
	return r
}

func firstOf(v ...string) string {
	for _, x := range v {
		if x != "" {
			return x
		}
	}
	return ""
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
