// Package gitbranch reads the current git branch of a folder straight from the repository's
// HEAD file, without running git: it is read for every session on every poll.
package gitbranch

import (
	"os"
	"path/filepath"
	"strings"
)

// Of returns the branch checked out in dir's repository, the short commit for a detached HEAD,
// or "" when dir is not inside a git repository.
func Of(dir string) string {
	if dir == "" {
		return ""
	}
	d := filepath.Clean(dir)
	for {
		if b, ok := at(filepath.Join(d, ".git")); ok {
			return b
		}
		up := filepath.Dir(d)
		if up == d {
			return ""
		}
		d = up
	}
}

// at reads the HEAD of the repository whose .git entry is dotgit: a directory, or (in a
// worktree or submodule) a file holding "gitdir: <path>".
func at(dotgit string) (string, bool) {
	st, err := os.Stat(dotgit)
	if err != nil {
		return "", false
	}
	gitdir := dotgit
	if !st.IsDir() {
		b, err := os.ReadFile(dotgit)
		if err != nil {
			return "", false
		}
		p, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir:")
		if !ok {
			return "", false
		}
		p = strings.TrimSpace(p)
		if !filepath.IsAbs(p) {
			p = filepath.Join(filepath.Dir(dotgit), p)
		}
		gitdir = p
	}
	head, err := os.ReadFile(filepath.Join(gitdir, "HEAD"))
	if err != nil {
		return "", false
	}
	return parse(string(head)), true
}

func parse(head string) string {
	h := strings.TrimSpace(head)
	if ref, ok := strings.CutPrefix(h, "ref:"); ok {
		ref = strings.TrimSpace(ref)
		if b, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
			return b
		}
		return ref
	}
	if len(h) >= 7 {
		return h[:7]
	}
	return h
}

// Many returns the branch of each folder in dirs (folders outside a repository are left out).
func Many(dirs []string) map[string]string {
	out := map[string]string{}
	for _, d := range dirs {
		if _, done := out[d]; done {
			continue
		}
		if b := Of(d); b != "" {
			out[d] = b
		}
	}
	return out
}
