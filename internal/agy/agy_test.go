package agy_test

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/jthunderbird/swarmroom/internal/agy"
	"github.com/jthunderbird/swarmroom/internal/agy/agytest"
)

func TestList(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	agytest.Fixture(t,
		agy.Conv{ID: "a", Title: "Fix login", Workspaces: []string{"/w/a"}, Modified: now.Add(-time.Hour), Status: "CASCADE_RUN_STATUS_IDLE"},
		agy.Conv{ID: "b", Preview: "add a test\nmore", Workspaces: []string{"/w/b", "/w/c"}, Modified: now, Status: "CASCADE_RUN_STATUS_RUNNING"},
		agy.Conv{ID: "sub", Title: "sub", Workspaces: []string{"/w/b"}, Modified: now, Parent: "b", Depth: 1},
		agy.Conv{ID: "bg", Title: "bg", Workspaces: []string{"/w/a"}, Modified: now.Add(-2 * time.Hour), NotFullyIdle: true},
	)
	all := agy.List(context.Background(), 0, false)
	if len(all) != 4 {
		t.Fatalf("got %d conversations", len(all))
	}
	top := agy.List(context.Background(), 10, true)
	var ids []string
	for _, c := range top {
		ids = append(ids, c.ID)
	}
	if !reflect.DeepEqual(ids, []string{"b", "a", "bg"}) {
		t.Fatalf("top-level, newest first: %v", ids)
	}
	b := top[0]
	if b.Name() != "add a test" || !reflect.DeepEqual(b.Workspaces, []string{"/w/b", "/w/c"}) || b.Cwd() != "/w/b" || !b.Running() || !b.Modified.Equal(now) {
		t.Fatalf("b: %+v name %q", b, b.Name())
	}
	if top[1].Name() != "Fix login" || top[1].Running() {
		t.Fatalf("a: %+v", top[1])
	}
	if !top[2].Running() {
		t.Fatal("background work still going counts as running")
	}
}

func TestNoDatabase(t *testing.T) {
	t.Setenv("SR_AGY_DIR", t.TempDir())
	if l := agy.List(context.Background(), 0, false); l != nil {
		t.Fatalf("%v", l)
	}
}

func TestWorkspaces(t *testing.T) {
	for in, want := range map[string][]string{
		`file:///home/u/p`:                        {"/home/u/p"},
		`["file:///home/u/a%20b","file:///x/y/"]`: {"/home/u/a b", "/x/y"},
		`/plain/path`:                             {"/plain/path"},
		``:                                        nil,
	} {
		if got := agy.Workspaces(in); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: %v want %v", in, got, want)
		}
	}
	if got := agy.Workspaces(`file:///C:/Users/u/p`); len(got) != 1 || filepath.ToSlash(got[0]) != "C:/Users/u/p" {
		t.Errorf("windows uri: %v", got)
	}
}

func TestParseTime(t *testing.T) {
	want := time.Date(2026, 12, 17, 18, 1, 46, 123000000, time.UTC)
	for _, s := range []string{"2026-12-17 18:01:46.123+00:00", "2026-12-17T18:01:46.123Z", "2026-12-17 18:01:46.123 +0000 UTC"} {
		if got := agy.ParseTime(s); !got.Equal(want) {
			t.Errorf("%q: %v", s, got)
		}
	}
}
