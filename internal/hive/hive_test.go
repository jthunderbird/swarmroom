package hive

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestRewrite(t *testing.T) {
	res := &http.Response{
		Request: &http.Request{URL: &url.URL{Path: "/app.js"}},
		Header:  http.Header{},
		Body:    io.NopCloser(strings.NewReader("fetch('/api/config'); new EventSource(\"/api/stream\"); x=`/api/replay?id=`")),
	}
	if err := rewrite(res); err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	if strings.Contains(string(b), "/api/") {
		t.Fatalf("absolute paths left: %s", b)
	}
}
