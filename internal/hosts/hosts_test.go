package hosts

import (
	"strings"
	"testing"
)

func TestQuote(t *testing.T) {
	if got := Quote(`it's`); got != `'it'\''s'` {
		t.Fatalf("%s", got)
	}
	if got := quoteHome("~/git/my dir"); got != `"$HOME"/'git/my dir'` {
		t.Fatalf("%s", got)
	}
	if got := CdThen("~", "claude --bg"); got != `cd "$HOME" && claude --bg` {
		t.Fatalf("%s", got)
	}
}

func TestRemoteTermCommand(t *testing.T) {
	h := Host{ID: "dev", Name: "dev", SSH: "jt@devbox:2222"}
	name, args, _ := h.TermCommand("attach", "", "e6ee6b6e")
	joined := strings.Join(args, " ")
	if name != "ssh" || !strings.Contains(joined, "-t") || !strings.Contains(joined, "-p 2222 jt@devbox") || !strings.Contains(joined, "exec claude attach") {
		t.Fatalf("%s %s", name, joined)
	}
}
