package claude

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTitles(t *testing.T) {
	chunk := []byte(`{"type":"ai-title","aiTitle":"Old \"draft\" title"}
{"type":"user","message":"x"}
{"type":"ai-title","aiTitle":"OBD2 support feasibility"}
`)
	if got := titleIn(chunk); got != "OBD2 support feasibility" {
		t.Fatalf("ai title %q", got)
	}
	// a /rename (custom-title) wins over any later generated title
	chunk = append([]byte(`{"type":"custom-title","customTitle":"My \"own\" name"}`+"\n"), chunk...)
	if got := titleIn(chunk); got != `My "own" name` {
		t.Fatalf("custom title %q", got)
	}
	p := filepath.Join(t.TempDir(), "s.jsonl")
	_ = os.WriteFile(p, chunk, 0o600)
	if got := readTitle(p, int64(len(chunk))); got != `My "own" name` {
		t.Fatalf("readTitle %q", got)
	}
	m := parseTitleLines([]byte("abc-1 {\"type\":\"ai-title\",\"aiTitle\":\"Oshawa-aligned LMS\"}\nbroken\n"))
	if m["abc-1"] != "Oshawa-aligned LMS" || len(m) != 1 {
		t.Fatalf("lines %v", m)
	}
}
