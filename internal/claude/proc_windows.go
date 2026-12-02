package claude

import (
	"context"
	"os"
	"time"
)

// endProcess ends a local process. Windows has no SIGTERM for console programs, so it is
// terminated; Claude Code writes the conversation as it goes, so nothing is lost.
func endProcess(ctx context.Context, pid int, _ time.Duration) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return nil // already gone
	}
	if err := p.Kill(); err != nil {
		return nil
	}
	done := make(chan struct{})
	go func() { _, _ = p.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
	case <-ctx.Done():
		return ctx.Err()
	}
	return nil
}
