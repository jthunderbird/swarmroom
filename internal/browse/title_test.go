package browse

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestTitleChange(t *testing.T) {
	// CI runners may not allow Chrome's sandbox; this runs where swarmroom does.
	if testing.Short() || os.Getenv("CI") != "" || Find(t.TempDir()) == "" {
		t.Skip("no browser")
	}
	m := New(t.TempDir(), t.TempDir())
	defer m.Close()
	srv := httptest.NewServer(httpHandler(m))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	page := "data:text/html,<title>one</title><script>setTimeout(()=>document.title='two',1500)</script>"
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/ws?id=p1&url="+url.QueryEscape(page), nil)
	if err != nil {
		t.Fatal(err)
	}
	c.SetReadLimit(64 << 20)
	for {
		typ, b, err := c.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if typ == websocket.MessageText {
			var m struct{ T, Title string }
			_ = json.Unmarshal(b, &m)
			t.Log(string(b))
			if m.Title == "two" {
				return
			}
		}
	}
}
