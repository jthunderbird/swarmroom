//go:build windows

package harness

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"
)

// SR_WINLIVE=<fake harness exe> go test (Windows, or wine): starts it in a temp folder, in
// the background, with --resume abc-123, and lists what Gather finds there.
func TestWindowsLive(t *testing.T) {
	fake := os.Getenv("SR_WINLIVE")
	if fake == "" {
		t.Skip("set SR_WINLIVE")
	}
	dir, _ := os.MkdirTemp("", "srwinlive") // left behind: the fake still runs in it
	// started through cmd so it is not this process's own child (those are left out)
	c := exec.Command("cmd", "/c", "start", "/b", fake, "--resume", "abc-123")
	c.Dir = dir
	if err := c.Run(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * time.Second)
	out := Gather(context.Background(), false)
	t.Logf("dir %s\n%s", dir, out)
	r := parse("h", out, false, Result{}, time.Now().Unix())
	for _, s := range r.Sessions {
		t.Logf("%+v", s)
	}
	if len(r.Sessions) == 0 {
		t.Fatal("no session found")
	}
}
