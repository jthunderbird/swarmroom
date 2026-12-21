// Package harness finds and drives the coding agents other than Claude Code: Codex, OpenCode,
// omp and Antigravity (agy). Claude Code lists its own sessions (`claude agents`); these don't, so swarmroom
// finds them itself:
//
//   - running processes named codex, opencode or omp that have a terminal (Linux /proc);
//   - each one's session: the id from its own resume arguments, or else the newest session in
//     that folder's store written since the process started:
//   - Codex: ~/.codex/sessions/YYYY/MM/DD/rollout-*.jsonl (session_meta has the cwd);
//   - OpenCode: `opencode session list --format json` (sessions live in a sqlite database);
//   - omp: ~/.omp/agent/sessions/<folder>/*.jsonl (the session line has the cwd);
//   - agy: its conversation database (internal/agy), which only Go can read: Gather adds it.
//
// One shell script collects all of it, locally or through a host's agent; Gather (in the agent,
// or in swarmroom for this computer) runs it and adds what needs Go.
package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jthunderbird/swarmroom/internal/claude"
	"github.com/jthunderbird/swarmroom/internal/hosts"
)

// Harness describes one coding agent.
type Harness struct {
	ID    string // codex | opencode | omp | agy
	Label string
	Bin   string
	// Grace is how long it gets to exit after SIGTERM before SIGKILL.
	Grace time.Duration
}

// All lists the supported harnesses other than Claude Code.
var All = []Harness{
	{ID: "codex", Label: "Codex", Bin: "codex", Grace: 10 * time.Second},
	// OpenCode ignores SIGTERM, SIGINT and SIGHUP for 5 to 20 s (PoC), so it is killed after 10 s.
	{ID: "opencode", Label: "OpenCode", Bin: "opencode", Grace: 10 * time.Second},
	{ID: "omp", Label: "omp", Bin: "omp", Grace: 10 * time.Second},
	{ID: "agy", Label: "Antigravity", Bin: "agy", Grace: 10 * time.Second},
}

// Get returns the harness with that id.
func Get(id string) (Harness, bool) {
	for _, h := range All {
		if h.ID == id {
			return h, true
		}
	}
	return Harness{}, false
}

var safeArg = regexp.MustCompile(`^[A-Za-z0-9._:/@+-]*$`)

// AgyModes are agy's --mode values, its counterpart of Claude Code's permission modes.
var AgyModes = []string{"accept-edits", "auto", "plan"}

// StartArgs are the arguments for a new interactive session (without the binary). Of n's
// fields, model and prompt apply to every harness; agy also takes the permission mode (one of
// AgyModes) and Remote Control.
func (h Harness) StartArgs(n claude.NewSession) ([]string, error) {
	model, prompt := n.Model, n.Prompt
	if !safeArg.MatchString(model) {
		return nil, fmt.Errorf("bad model")
	}
	var a []string
	if model != "" {
		switch h.ID {
		case "omp":
			a = append(a, "--model="+model)
		default:
			a = append(a, "--model", model)
		}
	}
	if h.ID == "agy" {
		if m := n.PermissionMode; m != "" {
			if !slices.Contains(AgyModes, m) {
				return nil, fmt.Errorf("bad mode %q", m)
			}
			a = append(a, "--mode", m)
		}
		if n.RemoteControl {
			a = append(a, "--remote-control")
		}
	}
	if prompt != "" {
		switch h.ID {
		case "opencode":
			a = append(a, "--prompt", prompt)
		case "agy":
			a = append(a, "-i", prompt) // runs it, then stays interactive
		default: // codex [PROMPT], omp [MESSAGES]
			a = append(a, "--", prompt)
		}
	}
	return a, nil
}

// ResumeArgs are the arguments that reopen session id (without the binary).
func (h Harness) ResumeArgs(id string) []string {
	if id == "" || !safeArg.MatchString(id) {
		return nil
	}
	switch h.ID {
	case "codex":
		return []string{"resume", id}
	case "opencode":
		return []string{"-s", id}
	case "omp":
		return []string{"-r", id}
	case "agy":
		return []string{"--resume", id}
	}
	return nil
}

// ID is the id swarmroom gives a running harness session.
func ID(harness string, pid int) string { return fmt.Sprintf("%s.%d", harness, pid) }

// ---- discovery ----

// Script collects running harness processes and the session stores they write to. With
// SR_OC=1 it also lists OpenCode sessions (slow: about 2 s).
const Script = `bt=$(awk '/^btime/{print $2}' /proc/stat 2>/dev/null); hz=$(getconf CLK_TCK 2>/dev/null || echo 100)
[ -n "$bt" ] || { echo "@@NOPROC@@"; echo "@@END@@"; exit 0; }
echo "@@NOW@@"; date +%s
echo "@@PROCS@@"
seen=" "
for p in /proc/[0-9]*; do
  read -r c < "$p/comm" 2>/dev/null || continue
  case "$c" in codex|opencode|omp|agy) ;; *) continue ;; esac
  st=$(sed 's/^.*) //' "$p/stat" 2>/dev/null) || continue
  set -- $st
  [ "${5:-0}" = 0 ] && continue
  cwd=$(readlink "$p/cwd" 2>/dev/null) || continue
  exe=$(readlink "$p/exe" 2>/dev/null)
  args=$(tr '\0' '\037' < "$p/cmdline" 2>/dev/null)
  printf '%s %s %s %s\t%s\t%s\t%s\n' "${p#/proc/}" "$2" "$((bt + ${20} / hz))" "$c" "$cwd" "$exe" "$args"
  case "$seen" in *" $c "*) ;; *) seen="$seen$c " ;; esac
  [ "$c" = opencode ] && oc="$exe"
done
case "$seen" in *" codex "*)
  echo "@@CODEX@@"
  n=0
  for f in $(ls -t "$HOME"/.codex/sessions/*/*/*/rollout-*.jsonl 2>/dev/null | head -n 40); do
    n=$((n + 1)); t=""
    # the newest ones: is a turn running, and the oldest command still waiting for approval
    [ $n -le 12 ] && t=$(tail -c 262144 "$f" 2>/dev/null | awk '
/"type":"task_started"/ { o = 1; split("", p); next }
/"type":"(task_complete|turn_aborted)"/ { o = 0; split("", p); next }
/"type":"(function|custom_tool)_call_output"/ { if (match($0, /"call_id":"[^"]*"/)) delete p[substr($0, RSTART, RLENGTH)]; next }
/"type":"(function|custom_tool)_call"/ && /require_escalated/ {
  if (match($0, /"call_id":"[^"]*"/)) { id = substr($0, RSTART, RLENGTH); w = ""; if (match($0, /"timestamp":"[^"]*"/)) w = substr($0, RSTART + 13, RLENGTH - 14); p[id] = w }
}
END { w = ""; for (k in p) if (w == "" || p[k] < w) w = p[k]; printf "%d %s", o, w }')
    printf '%s\t%s\t%s\t%s\n' "$(stat -c %Y "$f" 2>/dev/null)" "$f" "$(head -c 8000 "$f" | head -n 1 | grep -o '"cwd":"[^"]*"' | head -n 1)" "$t"
  done ;;
esac
case "$seen" in *" omp "*)
  echo "@@OMP@@"
  n=0
  for f in $(ls -t "$HOME"/.omp/agent/sessions/*/*.jsonl 2>/dev/null | head -n 40); do
    n=$((n + 1)); t=""
    h=$(head -c 8000 "$f" | head -n 2)
    # the newest ones: is a turn running. omp writes a message only once it is complete, so the
    # last one tells: a prompt, a tool result or a tool call means more is coming
    [ $n -le 12 ] && t=$(tail -c 131072 "$f" 2>/dev/null | awk '
/^\{"type":"message"/ { r = ""; s = ""
  if (match($0, /"role":"[A-Za-z]*"/)) r = substr($0, RSTART + 8, RLENGTH - 9)
  if (match($0, /"stopReason":"[A-Za-z]*"/)) s = substr($0, RSTART + 14, RLENGTH - 15)
  o = (r == "user" || r == "toolResult" || r == "developer" || (r == "assistant" && s == "toolUse")) ? 1 : 0; k = 1 }
END { if (k) printf "%d", o }')
    printf '%s\t%s\t%s\t%s\t%s\n' "$(stat -c %Y "$f" 2>/dev/null)" "$f" "$(printf '%s' "$h" | grep -o '"cwd":"[^"]*"' | head -n 1)" "$(printf '%s' "$h" | grep -o '"title":"[^"]*"' | head -n 1)" "$t"
  done ;;
esac
case "$seen" in *" opencode "*)
  [ -x "$oc" ] || oc=opencode
  # OpenCode 2: its background service answers for every project in a fraction of a second
  v2=$(cd "$HOME" && "$oc" api GET /api/session 2>/dev/null)
  case "$v2" in
    '{"data"'*)
      echo "@@OCV2@@"; printf '%s\n' "$v2"
      echo "@@OCACTIVE@@"; (cd "$HOME" && "$oc" api GET /api/session/active 2>/dev/null); echo ;;
    *)
      # OpenCode 1: the session list takes about 2 s
      if [ -n "${SR_OC:-}" ]; then
        echo "@@OPENCODE@@"
        (cd "$HOME" && "$oc" session list --format json -n 30 2>/dev/null)
      fi ;;
  esac ;;
esac
[ "$seen" = " " ] || { echo "@@SHELLS@@"; ` + claude.ShellParentsScript + `; }
echo "@@END@@"`

type proc struct {
	pid, ppid int
	start     int64 // unix seconds
	harness   string
	cwd, exe  string
	args      []string
}

type stored struct {
	id, cwd, title string
	created, mtime int64 // unix seconds
	// Codex and omp: a turn is running. Codex: since when (unix seconds) a command has waited for the
	// user's approval (0: none). Codex writes a command asking for more permission than the
	// sandbox gives (sandbox_permissions "require_escalated") to its rollout before it asks,
	// and the command's output only after the answer.
	turn      bool
	approving int64
}

// Result is what one probe found.
type Result struct {
	Sessions []claude.Session
	// Unmatched is true when a running OpenCode process has no session yet (or SR_OC was not
	// set): the next probe should list OpenCode sessions again.
	Unmatched bool
	// OpenCode is the last OpenCode session list, reused while SR_OC is off.
	OpenCode []stored
	ocBin    string // a running OpenCode's program, to ask its service about permission requests
}

// OpenCodeBin is the program of a running OpenCode, when the last probe saw one.
func (r Result) OpenCodeBin() string { return r.ocBin }

// Gatherer collects Gather's output on a host (through its agent).
type Gatherer func(ctx context.Context, listOC bool) ([]byte, error)

// Probe finds the running harness sessions on host. gather collects what Gather does there (an
// agent's op); without it, or when it fails (an agent from before the op), run executes the shell
// script there. On this computer (local, both nil) Gather runs here. prev is the previous result
// (for OpenCode's list).
func Probe(ctx context.Context, host string, local bool, run claude.ScriptRunner, gather Gatherer, listOC bool, prev Result) Result {
	if local && run == nil && gather == nil {
		gather = func(ctx context.Context, listOC bool) ([]byte, error) { return Gather(ctx, listOC), nil }
		if runtime.GOOS != "windows" {
			run = func(ctx context.Context, script string) ([]byte, error) {
				c := exec.CommandContext(ctx, "sh", "-c", script)
				hosts.Background(c)
				return c.CombinedOutput()
			}
		}
	}
	var out []byte
	var err error = errors.New("no gatherer")
	if gather != nil {
		out, err = gather(ctx, listOC)
	}
	if err != nil {
		if run == nil {
			return prev
		}
		script := Script
		if listOC {
			script = "SR_OC=1\n" + script
		}
		out, err = run(ctx, script)
	}
	if err != nil && !bytes.Contains(out, []byte("@@END@@")) {
		return prev
	}
	res := parse(host, out, listOC, prev, time.Now().Unix())
	if bytes.Contains(out, []byte("@@OCV2@@")) && run != nil {
		ocWaiting(ctx, run, &res)
	}
	return res
}

// parseOCV2 reads OpenCode 2's `api GET /api/session` (every project) and
// `api GET /api/session/active` (the sessions running a turn).
func parseOCV2(list, active []byte) []stored {
	var l struct {
		Data []struct {
			ID       string `json:"id"`
			Title    string `json:"title"`
			Location struct {
				Directory string `json:"directory"`
			} `json:"location"`
			Time struct {
				Created int64 `json:"created"`
				Updated int64 `json:"updated"`
			} `json:"time"`
		} `json:"data"`
	}
	_ = json.Unmarshal(list, &l)
	var a struct {
		Data map[string]struct {
			Type string `json:"type"`
		} `json:"data"`
	}
	_ = json.Unmarshal(bytes.TrimSpace(active), &a)
	var out []stored
	for _, x := range l.Data {
		t := x.Title
		if strings.HasPrefix(t, "New session - ") {
			t = ""
		}
		_, running := a.Data[x.ID]
		out = append(out, stored{id: x.ID, cwd: x.Location.Directory, title: t, created: x.Time.Created / 1000, mtime: x.Time.Updated / 1000, turn: running})
	}
	return out
}

var ocID = regexp.MustCompile(`^ses_[A-Za-z0-9]+$`)

// ocWaiting asks OpenCode's service whether its running sessions wait for the user: a
// permission request or a question (a form) still open.
func ocWaiting(ctx context.Context, run claude.ScriptRunner, res *Result) {
	var b strings.Builder
	bin := res.ocBin
	if bin == "" {
		bin = "opencode"
	}
	b.WriteString("cd \"$HOME\" || exit 0\n")
	n := 0
	for _, s := range res.Sessions {
		if s.Harness != "opencode" || !ocID.MatchString(s.Conversation) {
			continue
		}
		n++
		for _, k := range []string{"permission", "form"} {
			fmt.Fprintf(&b, "echo '@@%s %s@@'; %s api GET /api/session/%s/%s 2>/dev/null; echo\n", k, s.Conversation, hosts.Quote(bin), s.Conversation, k)
		}
	}
	if n == 0 {
		return
	}
	b.WriteString("echo '@@END@@'\n")
	out, _ := run(ctx, b.String())
	for i := range res.Sessions {
		s := &res.Sessions[i]
		if s.Harness != "opencode" || s.Conversation == "" {
			continue
		}
		for _, k := range []string{"permission", "form"} {
			var r struct {
				Data []json.RawMessage `json:"data"`
			}
			if json.Unmarshal(bytes.TrimSpace(section(out, k+" "+s.Conversation)), &r) == nil && len(r.Data) > 0 {
				s.Status, s.UI, s.WaitingFor = "waiting", "waiting", map[string]string{"permission": "permission prompt", "form": "input needed"}[k]
			}
		}
	}
}

func parse(host string, out []byte, listedOC bool, prev Result, now int64) Result {
	if n, err := strconv.ParseInt(strings.TrimSpace(string(section(out, "NOW"))), 10, 64); err == nil {
		now = n
	}
	var procs []proc
	for _, line := range lines(section(out, "PROCS")) {
		f := strings.SplitN(line, "\t", 4)
		if len(f) < 4 {
			continue
		}
		var p proc
		if _, err := fmt.Sscanf(f[0], "%d %d %d %s", &p.pid, &p.ppid, &p.start, &p.harness); err != nil {
			continue
		}
		p.cwd, p.exe = f[1], f[2]
		p.args = strings.Split(strings.TrimRight(f[3], "\x1f"), "\x1f")
		procs = append(procs, p)
	}
	stores := map[string][]stored{}
	for _, line := range lines(section(out, "CODEX")) {
		f := strings.Split(line, "\t")
		if len(f) < 3 {
			continue
		}
		s := stored{cwd: jsonField(f[2]), mtime: atoi(f[0])}
		if len(f) > 3 {
			s.turn, s.approving = codexTurn(f[3])
		}
		s.id, s.created = codexFile(f[1])
		if s.id != "" {
			stores["codex"] = append(stores["codex"], s)
		}
	}
	for _, line := range lines(section(out, "OMP")) {
		f := strings.Split(line, "\t")
		if len(f) < 4 {
			continue
		}
		s := stored{cwd: jsonField(f[2]), title: jsonField(f[3]), mtime: atoi(f[0])}
		s.turn = len(f) > 4 && f[4] == "1"
		s.id, s.created = ompFile(f[1])
		if s.id != "" {
			stores["omp"] = append(stores["omp"], s)
		}
	}
	for _, line := range lines(section(out, "AGY")) {
		f := strings.Split(line, "\t")
		if len(f) < 5 {
			continue
		}
		stores["agy"] = append(stores["agy"], stored{mtime: atoi(f[0]), id: f[1], cwd: f[2], title: f[3], turn: f[4] == "1"})
	}
	oc := prev.OpenCode
	if v2 := bytes.TrimSpace(section(out, "OCV2")); len(v2) > 0 {
		oc = parseOCV2(v2, section(out, "OCACTIVE"))
		listedOC = true
	} else if listedOC {
		oc = nil
		var l []struct {
			ID        string `json:"id"`
			Title     string `json:"title"`
			Updated   int64  `json:"updated"`
			Created   int64  `json:"created"`
			Directory string `json:"directory"`
		}
		_ = json.Unmarshal(bytes.TrimSpace(section(out, "OPENCODE")), &l)
		for _, x := range l {
			t := x.Title
			if strings.HasPrefix(t, "New session - ") {
				t = ""
			}
			oc = append(oc, stored{id: x.ID, cwd: x.Directory, title: t, created: x.Created / 1000, mtime: x.Updated / 1000})
		}
	}
	stores["opencode"] = oc
	res := Result{OpenCode: oc}
	for _, p := range procs {
		if p.harness == "opencode" && p.exe != "" {
			res.ocBin = p.exe
		}
	}
	taken := map[string]bool{}
	sort.Slice(procs, func(i, j int) bool { return procs[i].start > procs[j].start }) // newest first
	for _, p := range procs {
		st := match(p, stores[p.harness], taken)
		if st.id != "" {
			taken[p.harness+st.id] = true
		} else if p.harness == "opencode" {
			res.Unmatched = true
		}
		res.Sessions = append(res.Sessions, session(host, p, st, now))
	}
	claude.MarkBackground(res.Sessions, claude.ParsePids(section(out, "SHELLS")), nil)
	return res
}

// match finds p's session: from its resume arguments, else the newest session in its folder
// written since it started.
func match(p proc, store []stored, taken map[string]bool) stored {
	if id := resumeID(p); id != "" {
		for _, s := range store {
			if s.id == id || (p.harness == "omp" && strings.HasPrefix(s.id, id)) {
				return s
			}
		}
		return stored{id: id, cwd: p.cwd}
	}
	var best stored
	cont := p.harness == "agy" && (slices.Contains(p.args, "-c") || slices.Contains(p.args, "--continue"))
	for _, s := range store {
		if !samePath(s.cwd, p.cwd) || taken[p.harness+s.id] {
			continue
		}
		if s.mtime < p.start-2 && !cont {
			continue // not written since the process started: an older session in that folder
		}
		if best.id == "" || s.mtime > best.mtime {
			best = s
		}
	}
	return best
}

// resumeID reads the session id from a process's own arguments (codex resume <id>,
// opencode -s <id>, omp -r <id>).
func resumeID(p proc) string {
	a := p.args
	for i := 1; i < len(a); i++ {
		next := func() string {
			if i+1 < len(a) {
				return a[i+1]
			}
			return ""
		}
		switch p.harness {
		case "codex":
			if a[i] == "resume" {
				return next()
			}
		case "opencode":
			if a[i] == "-s" || a[i] == "--session" {
				return next()
			}
			if v, ok := strings.CutPrefix(a[i], "--session="); ok {
				return v
			}
		case "omp":
			if a[i] == "-r" || a[i] == "--resume" {
				return next()
			}
			if v, ok := strings.CutPrefix(a[i], "--resume="); ok {
				return v
			}
		case "agy":
			if a[i] == "-r" || a[i] == "--resume" || a[i] == "--conversation" {
				return next()
			}
			for _, f := range []string{"-r=", "--resume=", "--conversation="} {
				if v, ok := strings.CutPrefix(a[i], f); ok {
					return v
				}
			}
		}
	}
	return ""
}

func session(host string, p proc, st stored, now int64) claude.Session {
	s := claude.Session{
		Host: host, ID: ID(p.harness, p.pid), Conversation: st.id, Name: st.title, Cwd: p.cwd, Kind: "interactive",
		PID: p.pid, StartedAt: p.start * 1000, Activity: max(st.mtime, p.start) * 1000,
		Running: true, Harness: p.harness, PPID: p.ppid,
	}
	s.SessionID = s.ID
	// agy has Remote Control of its own: started with it, the session is reachable
	s.RC = p.harness == "agy" && slices.Contains(p.args, "--remote-control")
	if s.Name == "" {
		s.Name = filepath.Base(p.cwd)
	}
	// these harnesses report no status: a command waiting for approval (Codex) needs you, a
	// running turn or a transcript written in the last few seconds means busy
	switch {
	case st.approving > 0 && now-st.approving >= 2: // approved by a rule within a second or so: not worth a flash
		s.Status, s.UI, s.WaitingFor = "waiting", "waiting", "permission prompt"
	case st.turn || st.approving > 0 || (st.mtime > 0 && now-st.mtime < 8):
		s.Status, s.UI = "busy", "working"
	default:
		s.Status, s.UI = "idle", "idle"
	}
	return s
}

// codexTurn reads the script's "<turn running 0|1> <oldest waiting call's timestamp>".
func codexTurn(v string) (turn bool, approving int64) {
	f := strings.Fields(v)
	if len(f) > 0 {
		turn = f[0] == "1"
	}
	if len(f) > 1 {
		if t, err := time.Parse(time.RFC3339Nano, f[1]); err == nil {
			approving = t.Unix()
		}
	}
	return
}

var (
	codexName = regexp.MustCompile(`rollout-(\d{4}-\d\d-\d\dT\d\d-\d\d-\d\d)-([0-9a-f-]{36})\.jsonl$`)
	ompName   = regexp.MustCompile(`(\d{4}-\d\d-\d\dT\d\d-\d\d-\d\d)-\d+Z_([0-9a-zA-Z-]+)\.jsonl$`)
)

func codexFile(path string) (id string, created int64) {
	m := codexName.FindStringSubmatch(path)
	if m == nil {
		return "", 0
	}
	// Codex names the file in local time; within a day is close enough to tell old from new
	// together with the file's mtime.
	if t, err := time.ParseInLocation("2006-01-02T15-04-05", m[1], time.Local); err == nil {
		created = t.Unix()
	}
	return m[2], created
}

func ompFile(path string) (id string, created int64) {
	m := ompName.FindStringSubmatch(path)
	if m == nil {
		return "", 0
	}
	if t, err := time.Parse("2006-01-02T15-04-05", m[1]); err == nil {
		created = t.Unix()
	}
	return m[2], created
}

func jsonField(s string) string {
	_, v, ok := strings.Cut(s, `":"`)
	if !ok {
		return ""
	}
	v = strings.TrimSuffix(v, `"`)
	if u, err := strconv.Unquote(`"` + v + `"`); err == nil { // C:\\Users in JSON is C:\Users
		return u
	}
	return v
}

// samePath compares folders; Windows ones without regard to case or a trailing separator.
func samePath(a, b string) bool {
	if a == b {
		return true
	}
	if len(a) > 2 && a[1] == ':' && len(b) > 2 && b[1] == ':' {
		return strings.EqualFold(strings.TrimRight(a, `\/`), strings.TrimRight(b, `\/`))
	}
	return false
}

func atoi(s string) int64 { n, _ := strconv.ParseInt(strings.TrimSpace(s), 10, 64); return n }

func lines(b []byte) []string {
	var out []string
	for _, l := range strings.Split(string(b), "\n") {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out
}

func section(out []byte, name string) []byte {
	start := bytes.Index(out, []byte("@@"+name+"@@\n"))
	if start < 0 {
		return nil
	}
	rest := out[start+len(name)+5:]
	if end := bytes.Index(rest, []byte("\n@@")); end >= 0 {
		return rest[:end]
	}
	return rest
}
