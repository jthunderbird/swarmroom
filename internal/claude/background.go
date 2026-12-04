package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/jthunderbird/swarmroom/internal/hosts"
)

// A session whose turn has ended can still be busy: a shell command it started in the
// background, a monitor, or a subagent still running. Claude Code reports such a session as
// idle, so swarmroom looks for that work itself:
//
//   - tool shells: a child process of the session that is a shell running a command
//     (`bash -c ...`). Claude Code's own tool shells source a snapshot from
//     ~/.claude/shell-snapshots; other coding agents run `sh -c` or `bash -lc`. MCP servers
//     (node, python, uvx, a wrapper script without -c) are not counted.
//   - subagents (Claude Code): ~/.claude/projects/<folder>/<session>/subagents/agent-*.meta.json
//     without "finished":true, whose transcript was written in the last ten minutes (an
//     agent of a session that was killed never gets the mark).

// ShellParentsScript prints the process ids that have a tool shell as a direct child.
const ShellParentsScript = `ps -A -o ppid=,args= 2>/dev/null | awk '{c=$2; n=split(c,a,"/"); c=a[n]; sub(/^-/,"",c)} $0 ~ /shell-snapshots\/snapshot-/ || (c ~ /^(ba|da|z|k|fi|c|tc)?sh$/ && ($3=="-c" || $3=="-lc" || $3=="-ic" || $3=="-lic")) {print $1}' | sort -u`

// subagentScript prints the ids of the sessions (one per line on stdin) with a live subagent.
const subagentScript = `while read -r sid; do
  [ -n "$sid" ] || continue
  for m in "$HOME"/.claude/projects/*/"$sid"/subagents/agent-*.meta.json; do
    [ -f "$m" ] || continue
    grep -q '"finished": *true' "$m" && continue
    j="${m%.meta.json}.jsonl"
    [ -n "$(find "$j" -mmin -10 2>/dev/null)" ] && { echo "$sid"; break; }
  done
done`

// ParsePids reads one process id per line.
func ParsePids(b []byte) map[int]bool {
	out := map[int]bool{}
	for _, l := range strings.Split(string(b), "\n") {
		if n, err := strconv.Atoi(strings.TrimSpace(l)); err == nil && n > 0 {
			out[n] = true
		}
	}
	return out
}

// LocalShellParents runs ShellParentsScript on this computer (nothing on Windows, which has no ps).
func LocalShellParents(ctx context.Context) map[int]bool {
	if runtime.GOOS == "windows" {
		return nil
	}
	c := exec.CommandContext(ctx, "sh", "-c", ShellParentsScript)
	hosts.Background(c)
	out, _ := c.Output()
	return ParsePids(out)
}

// localSubagents finds the sessions with a live subagent on this computer.
func localSubagents(sids []string, now time.Time) map[string]bool {
	home, _ := os.UserHomeDir()
	out := map[string]bool{}
	for _, sid := range sids {
		ms, _ := filepath.Glob(filepath.Join(home, ".claude", "projects", "*", sid, "subagents", "agent-*.meta.json"))
		for _, m := range ms {
			b, err := os.ReadFile(m)
			if err != nil || finished(b) {
				continue
			}
			if st, err := os.Stat(strings.TrimSuffix(m, ".meta.json") + ".jsonl"); err == nil && now.Sub(st.ModTime()) < 10*time.Minute {
				out[sid] = true
				break
			}
		}
	}
	return out
}

func finished(meta []byte) bool {
	return bytes.Contains(bytes.ReplaceAll(meta, []byte(" "), nil), []byte(`"finished":true`))
}

// MarkBackground shows a running session that is idle but still has work going as working,
// and says what the work is.
func MarkBackground(ss []Session, shells map[int]bool, subs map[string]bool) {
	for i := range ss {
		s := &ss[i]
		if !s.Running || s.UI != "idle" {
			continue
		}
		switch {
		case s.PID > 0 && shells[s.PID]:
			s.UI, s.Background = "working", "shell"
		case subs[s.SessionID]:
			s.UI, s.Background = "working", "subagent"
		}
	}
}

// sessionIDs lists the conversation ids in `claude agents --json` output.
func sessionIDs(agents []byte) []string {
	var rows []agentRow
	_ = json.Unmarshal(bytes.TrimSpace(agents), &rows)
	var out []string
	for _, r := range rows {
		out = append(out, r.SessionID)
	}
	return out
}
