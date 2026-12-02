package browse

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{
		"localhost:5173":     "http://localhost:5173",
		"192.168.1.5:8080/x": "http://192.168.1.5:8080/x",
		"example.com":        "https://example.com",
		"devbox:3000":        "http://devbox:3000",
		"how to go":          "https://duckduckgo.com/?q=how+to+go",
		"https://a.b/c":      "https://a.b/c",
		"about:blank":        "about:blank",
	} {
		if got := normalize(in); got != want {
			t.Errorf("normalize(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestLive opens a tab in a real browser (skipped when none is found), loads a page, types into
// it and reads the selection back.
func TestLive(t *testing.T) {
	// CI runners may not allow Chrome's sandbox; this runs where swarmroom does.
	if testing.Short() || os.Getenv("CI") != "" || Find(t.TempDir()) == "" {
		t.Skip("no browser")
	}
	m := New(t.TempDir(), t.TempDir())
	defer m.Close()
	srv := httptest.NewServer(httpHandler(m))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	page := "data:text/html,<title>hi there</title><input id=a autofocus>"
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/ws?id=p1&url="+url.QueryEscape(page), nil)
	if err != nil {
		t.Fatal(err)
	}
	c.SetReadLimit(64 << 20)
	send := func(v any) { b, _ := json.Marshal(v); _ = c.Write(ctx, websocket.MessageText, b) }
	send(map[string]any{"t": "size", "w": 640, "h": 400, "dpr": 1})
	var gotFrame, gotTitle, typed bool
	for !(gotFrame && gotTitle && typed) {
		typ, b, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("frame=%v title=%v typed=%v: %v", gotFrame, gotTitle, typed, err)
		}
		if typ == websocket.MessageBinary {
			if len(b) > 2 && b[0] == 0xff && b[1] == 0xd8 && !gotFrame {
				gotFrame = true
				send(map[string]any{"t": "mouse", "type": "mousePressed", "x": 20, "y": 10, "button": "left", "buttons": 1, "clickCount": 1})
				send(map[string]any{"t": "mouse", "type": "mouseReleased", "x": 20, "y": 10, "button": "left", "clickCount": 1})
				send(map[string]any{"t": "text", "text": "swarm"})
				send(map[string]any{"t": "key", "type": "keyDown", "key": "a", "code": "KeyA", "keyCode": 65, "mods": 2, "commands": []string{"selectAll"}})
				send(map[string]any{"t": "copy"})
			}
			continue
		}
		var msg struct{ T, Title, Text string }
		_ = json.Unmarshal(b, &msg)
		if msg.T == "state" && msg.Title == "hi there" {
			gotTitle = true
		}
		if msg.T == "copy" {
			if msg.Text != "swarm" {
				t.Fatalf("copied %q", msg.Text)
			}
			typed = true
		}
	}
}

func httpHandler(m *Manager) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ws", m.Serve)
	return mux
}
