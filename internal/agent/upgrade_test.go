//go:build unix

package agent

import (
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// An upgrade must never wait on itself: v0.0.13 closed the browser while holding the agent's
// lock, which closeBrowser takes too, and every terminal froze. The new binary here cannot be
// executed, so upgrade returns its error, and it must do so at once.
func TestUpgradeDoesNotDeadlock(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SWARMROOM_AGENT_DIR", dir)
	ln, err := net.Listen("unix", filepath.Join(dir, "s.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	a := &agent{terms: map[string]*term{}, ln: ln}
	a.browser() // the browser pane was used: its manager exists
	bad := filepath.Join(dir, "not-a-program")
	if err := os.WriteFile(bad, []byte("not a program\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- a.upgrade(bad) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("upgrade to a non-program succeeded")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("upgrade hung (lock taken twice)")
	}
	if !a.mu.TryLock() {
		t.Fatal("agent lock still held after a failed upgrade")
	}
	a.mu.Unlock()
}
