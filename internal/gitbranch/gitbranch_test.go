package gitbranch

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOf(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	sub := filepath.Join(repo, "a", "b")
	os.MkdirAll(sub, 0o755)
	os.MkdirAll(filepath.Join(repo, ".git"), 0o755)
	os.WriteFile(filepath.Join(repo, ".git", "HEAD"), []byte("ref: refs/heads/feature/voice-mode\n"), 0o644)
	if b := Of(sub); b != "feature/voice-mode" {
		t.Fatalf("subfolder: %q", b)
	}
	// a worktree: .git is a file pointing at its own gitdir (relative here)
	wt := filepath.Join(root, "wt")
	os.MkdirAll(filepath.Join(repo, ".git", "worktrees", "wt"), 0o755)
	os.WriteFile(filepath.Join(repo, ".git", "worktrees", "wt", "HEAD"), []byte("0123456789abcdef0123456789abcdef01234567\n"), 0o644)
	os.MkdirAll(wt, 0o755)
	os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: ../repo/.git/worktrees/wt\n"), 0o644)
	if b := Of(wt); b != "0123456" {
		t.Fatalf("detached worktree: %q", b)
	}
	if b := Of(filepath.Join(root, "nope")); b != "" {
		t.Fatalf("outside a repository: %q", b)
	}
	if m := Many([]string{sub, wt, root}); len(m) != 2 || m[sub] != "feature/voice-mode" {
		t.Fatalf("Many: %v", m)
	}
}
