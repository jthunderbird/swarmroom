// Package claude reads Claude Code session state on a host and runs session actions.
//
// Sources, all produced by the claude CLI itself:
//   - `claude agents --json --all`: every running session (interactive and background) plus
//     completed background ones, with status, state and waitingFor.
//   - ~/.claude/sessions/<pid>.json: one small file per running session. Undocumented; we read only
//     `bridgeSessionId`, which is present while Remote Control is connected.
//   - `claude auth status`: logged in or not.
package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jthunderbird/swarmroom/internal/hosts"
)

// Session is one Claude Code session as the UI sees it.
type Session struct {
	Host       string `json:"host"`
	ID         string `json:"id"`        // what `claude attach/stop/rm` take (job id for background sessions)
	SessionID  string `json:"sessionId"` // full conversation id
	Name       string `json:"name"`
	Cwd        string `json:"cwd"`
	Kind       string `json:"kind"` // background | interactive
	Status     string `json:"status"`
	State      string `json:"state"`
	WaitingFor string `json:"waitingFor,omitempty"`
	PID        int    `json:"pid"`
	StartedAt  int64  `json:"startedAt"`
	// Activity is when the session last did something (ms): its transcript was written or its
	// status changed. The sidebar sorts by it.
	Activity int64 `json:"activity"`
	RC       bool  `json:"rc"`      // Remote Control connected
	Running  bool  `json:"running"` // listed as active
	// UI is the single status the sidebar shows:
	// working | waiting | idle | stale | failed | loggedout | offline
	UI string `json:"ui"`
	// Background is the work that keeps an otherwise idle session working: "shell" (a command
	// it started, a monitor) or "subagent" (see background.go).
	Background string `json:"background,omitempty"`
	// Held is the swarmroom terminal holding this session (it runs in swarmroom's agent).
	Held string `json:"held,omitempty"`
	// Harness is the coding agent: "" for Claude Code, else codex, opencode or omp
	// (internal/harness).
	Harness string `json:"harness,omitempty"`
	// Conversation is a harness session's own id (what its resume command takes), when it has
	// one yet. ID and SessionID of a harness session are "<harness>.<pid>", which stay the same
	// while it runs (its conversation id only appears after the first message).
	Conversation string `json:"conversation,omitempty"`
	// Branch is the git branch checked out in Cwd (the short commit when detached).
	Branch string `json:"branch,omitempty"`
	PPID   int    `json:"-"`
}

// Attachable reports whether swarmroom can open the session in a pane.
func (s Session) Attachable() bool { return s.Kind == "background" }

// Snapshot is the state of one host.
type Snapshot struct {
	Reachable bool   `json:"reachable"`
	Error     string `json:"error,omitempty"`
	// ErrorDetail is everything the failed probe printed (ssh's own messages included), for
	// the UI to show on hover when Error alone ("exit status 1") says too little.
	ErrorDetail string            `json:"errorDetail,omitempty"`
	NoClaude    bool              `json:"noClaude,omitempty"`
	LoggedIn    bool              `json:"loggedIn"`
	Version     string            `json:"version,omitempty"`
	Latency     int64             `json:"latencyMs"`
	Sessions    []Session         `json:"sessions"`
	Titles      map[string]string `json:"-"`
	At          time.Time         `json:"at"`
}

type agentRow struct {
	ID         string `json:"id"`
	PID        int    `json:"pid"`
	Cwd        string `json:"cwd"`
	Kind       string `json:"kind"`
	StartedAt  int64  `json:"startedAt"`
	SessionID  string `json:"sessionId"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	State      string `json:"state"`
	WaitingFor string `json:"waitingFor"`
}

type sessionFile struct {
	PID             int    `json:"pid"`
	SessionID       string `json:"sessionId"`
	BridgeSessionID string `json:"bridgeSessionId"`
	Status          string `json:"status"`
	WaitingFor      string `json:"waitingFor"`
	UpdatedAt       int64  `json:"updatedAt"`
	StatusUpdatedAt int64  `json:"statusUpdatedAt"`
}

const probeScript = `command -v claude >/dev/null 2>&1 || { echo "@@NOCLAUDE@@"; exit 0; }
act=$(claude agents --json 2>/dev/null)
echo "@@ACTIVE@@"; printf '%s\n' "$act"
all=$(claude agents --json --all 2>/dev/null)
echo "@@AGENTS@@"; printf '%s\n' "$all"
echo "@@FILES@@"; for f in "$HOME"/.claude/sessions/*.json; do [ -f "$f" ] && cat "$f" && echo; done
echo "@@MTIMES@@"
for sid in $(printf '%s' "$all" | grep -o '"sessionId": *"[^"]*"' | sed 's/.*"\([^"]*\)"$/\1/' | sort -u); do
  for f in "$HOME"/.claude/projects/*/"$sid".jsonl; do
    [ -f "$f" ] && printf '%s %s\n' "$sid" "$(stat -c %Y "$f" 2>/dev/null || stat -f %m "$f")"
  done
done
echo "@@SHELLS@@"; ` + ShellParentsScript + `
echo "@@SUBAGENTS@@"; printf '%s' "$act" | grep -o '"sessionId": *"[^"]*"' | sed 's/.*"\([^"]*\)"$/\1/' | sort -u | ` + subagentScript + `
echo "@@AUTH@@"; claude auth status 2>/dev/null
echo "@@VER@@"; claude --version 2>/dev/null
if [ -n "${SR_TITLES:-}" ]; then
  echo "@@TITLES@@"
  for sid in $(printf '%s' "$all" | grep -o '"sessionId": *"[^"]*"' | sed 's/.*"\([^"]*\)"$/\1/' | sort -u); do
    f=$(ls "$HOME"/.claude/projects/*/"$sid".jsonl 2>/dev/null | head -n 1)
    [ -n "$f" ] || continue
    t=$(tail -c 2000000 "$f" | grep -o '"type":"custom-title","customTitle":"\([^"\\]\|\\.\)*"' | tail -n 1)
    [ -n "$t" ] || t=$(tail -c 2000000 "$f" | grep -o '"type":"ai-title","aiTitle":"\([^"\\]\|\\.\)*"' | tail -n 1)
    [ -n "$t" ] && printf '%s {%s}\n' "$sid" "$t"
  done
fi
echo "@@END@@"`

// Probe reads the session state of h. With titles it also reads each session's title from
// its transcript (the name you see in /resume); otherwise known holds the last titles read.
// ScriptRunner runs a shell script on a remote host and returns its combined output.
// swarmroom passes one that goes through the host's agent, so a poll needs no new ssh login.
type ScriptRunner func(ctx context.Context, script string) ([]byte, error)

func Probe(ctx context.Context, h hosts.Host, titles bool, known map[string]string, runScript ScriptRunner) Snapshot {
	if runScript == nil {
		runScript = func(ctx context.Context, script string) ([]byte, error) { return run(ctx, h.Script(ctx, script)) }
	}
	start := time.Now()
	snap := Snapshot{At: start, Titles: known}
	var active, agents, files, auth, ver []byte
	mtimes := map[string]int64{}
	var shells map[int]bool
	var subs map[string]bool
	if h.Local() {
		bin := hosts.ClaudeBin()
		out, err := run(ctx, exec.CommandContext(ctx, bin, "agents", "--json", "--all"))
		if err != nil {
			if errors.Is(err, exec.ErrNotFound) || isNotFound(err) {
				snap.Reachable, snap.NoClaude = true, true
				return snap
			}
		}
		agents = out
		active, _ = run(ctx, exec.CommandContext(ctx, bin, "agents", "--json"))
		files = readSessionFiles()
		shells = LocalShellParents(ctx)
		subs = localSubagents(sessionIDs(active), time.Now())
		mtimes = localMtimes(agents)
		auth, _ = run(ctx, exec.CommandContext(ctx, bin, "auth", "status"))
		ver, _ = run(ctx, exec.CommandContext(ctx, bin, "--version"))
		if titles {
			known = localTitles(agents)
		}
	} else {
		script := probeScript
		if titles {
			script = "SR_TITLES=1\n" + script
		}
		out, err := runScript(ctx, script)
		if !bytes.Contains(out, []byte("@@END@@")) && !bytes.Contains(out, []byte("@@NOCLAUDE@@")) {
			snap.Error = strings.TrimSpace(firstLine(string(out)))
			if snap.Error == "" && err != nil {
				snap.Error = err.Error()
			}
			snap.ErrorDetail = Detail(out, err)
			return snap
		}
		if bytes.Contains(out, []byte("@@NOCLAUDE@@")) {
			snap.Reachable, snap.NoClaude = true, true
			return snap
		}
		active, agents, files, auth, ver = section(out, "ACTIVE"), section(out, "AGENTS"), section(out, "FILES"), section(out, "AUTH"), section(out, "VER")
		for _, line := range strings.Split(string(section(out, "MTIMES")), "\n") {
			var sid string
			var sec int64
			if _, err := fmt.Sscanf(line, "%s %d", &sid, &sec); err == nil {
				mtimes[sid] = sec * 1000
			}
		}
		shells = ParsePids(section(out, "SHELLS"))
		subs = map[string]bool{}
		for _, l := range strings.Split(string(section(out, "SUBAGENTS")), "\n") {
			if l = strings.TrimSpace(l); l != "" {
				subs[l] = true
			}
		}
		if titles {
			known = parseTitleLines(section(out, "TITLES"))
		}
	}
	snap.Titles = known
	snap.Reachable = true
	snap.Latency = time.Since(start).Milliseconds()
	snap.LoggedIn = parseLoggedIn(auth)
	snap.Version = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(string(ver)), "(Claude Code)"))
	snap.Sessions = Merge(h.ID, active, agents, files, snap.LoggedIn)
	MarkBackground(snap.Sessions, shells, subs)
	for i := range snap.Sessions {
		if t := mtimes[snap.Sessions[i].SessionID]; t > snap.Sessions[i].Activity {
			snap.Sessions[i].Activity = t
		}
	}
	SortSessions(snap.Sessions)
	for i := range snap.Sessions {
		if t := known[snap.Sessions[i].SessionID]; t != "" {
			snap.Sessions[i].Name = t
		}
	}
	return snap
}

func isNotFound(err error) bool {
	var pe *os.PathError
	return errors.As(err, &pe)
}

func run(ctx context.Context, c *exec.Cmd) ([]byte, error) {
	hosts.NoWindow(c)
	var out bytes.Buffer
	c.Stdout = &out
	c.Stderr = &out
	err := c.Run()
	return out.Bytes(), err
}

// Detail is a failed command's output and error, cut to its last 4 KB.
func Detail(out []byte, err error) string {
	d := strings.TrimSpace(string(out))
	if err != nil && !strings.Contains(d, err.Error()) {
		if d != "" {
			d += "\n"
		}
		d += "(" + err.Error() + ")"
	}
	if len(d) > 4096 {
		d = "…" + d[len(d)-4096:]
	}
	return d
}

func firstLine(s string) string {
	for _, l := range strings.Split(s, "\n") {
		if strings.TrimSpace(l) != "" {
			return l
		}
	}
	return ""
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

func readSessionFiles() []byte {
	home, _ := os.UserHomeDir()
	paths, _ := filepath.Glob(filepath.Join(home, ".claude", "sessions", "*.json"))
	var b bytes.Buffer
	for _, p := range paths {
		if data, err := os.ReadFile(p); err == nil {
			b.Write(data)
			b.WriteByte('\n')
		}
	}
	return b.Bytes()
}

func parseLoggedIn(b []byte) bool {
	var a struct {
		LoggedIn bool `json:"loggedIn"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(b), &a); err != nil {
		return false
	}
	return a.LoggedIn
}

// Merge combines `claude agents --json` (running sessions), `claude agents --json --all`
// (plus finished background ones) and the per-session files.
// A background session that finished its turn reports state "done" but is still running,
// so "running" means listed by the plain command.
func Merge(host string, active, agents []byte, files []byte, loggedIn bool) []Session {
	var rows, act []agentRow
	_ = json.Unmarshal(bytes.TrimSpace(agents), &rows)
	_ = json.Unmarshal(bytes.TrimSpace(active), &act)
	running := map[string]bool{}
	for _, r := range act {
		running[r.SessionID] = true
	}
	seen := map[string]bool{}
	for _, r := range rows {
		seen[r.SessionID] = true
	}
	for _, r := range act { // --all may omit nothing today, but never lose a running session
		if !seen[r.SessionID] {
			rows = append(rows, r)
		}
	}
	rows = oneRowPerSession(rows, running)
	bridge := map[string]bool{}
	fileStatus := map[string]string{}
	fileWaiting := map[string]string{}
	fileActivity := map[string]int64{}
	dec := json.NewDecoder(bytes.NewReader(files))
	for {
		var f sessionFile
		if err := dec.Decode(&f); err != nil {
			if err == io.EOF {
				break
			}
			// skip a broken object: resync at the next line
			rest, _ := io.ReadAll(dec.Buffered())
			if i := bytes.IndexByte(rest, '\n'); i >= 0 {
				dec = json.NewDecoder(bytes.NewReader(rest[i+1:]))
				continue
			}
			break
		}
		if f.BridgeSessionID != "" {
			bridge[f.SessionID] = true
		}
		if f.Status != "" {
			fileStatus[f.SessionID] = f.Status
			fileWaiting[f.SessionID] = f.WaitingFor
		}
		fileActivity[f.SessionID] = max(f.StatusUpdatedAt, f.UpdatedAt)
	}
	out := make([]Session, 0, len(rows))
	for _, r := range rows {
		s := Session{
			Host: host, ID: r.ID, SessionID: r.SessionID, Name: r.Name, Cwd: r.Cwd, Kind: r.Kind,
			Status: r.Status, State: r.State, WaitingFor: r.WaitingFor, PID: r.PID, StartedAt: r.StartedAt,
		}
		if s.Kind == "bg" {
			s.Kind = "background"
		}
		if s.ID == "" && len(s.SessionID) >= 8 {
			s.ID = s.SessionID[:8]
		}
		if s.Name == "" {
			s.Name = filepath.Base(s.Cwd)
		}
		s.Running = running[s.SessionID]
		s.RC = s.Running && bridge[s.SessionID]
		// The session file is more precise than `claude agents`, which reports a session
		// dropped to a shell (Ctrl+Z, or a `!` command) as busy although no turn is running.
		if fileStatus[s.SessionID] == "shell" && s.Status == "busy" {
			s.Status, s.WaitingFor = "idle", "shell"
		}
		// It also says what a waiting session waits for (a permission prompt, a sandbox request,
		// a question), which `claude agents` leaves out.
		if fileStatus[s.SessionID] == "waiting" && s.Running {
			s.Status, s.WaitingFor = "waiting", fileWaiting[s.SessionID]
		}
		s.UI = uiState(s, loggedIn)
		s.Activity = max(fileActivity[s.SessionID], s.StartedAt)
		out = append(out, s)
	}
	SortSessions(out)
	return out
}

// oneRowPerSession keeps one row for each conversation. A finished background session resumed
// in a terminal (or from the Claude app) is listed twice by --all: the done background job and
// the running process, with the same session id. Both got the same id in swarmroom, so a click
// on one could open the other, and the old one offered Respawn for a conversation that was
// already running. The row of the running process wins; otherwise the newest.
func oneRowPerSession(rows []agentRow, running map[string]bool) []agentRow {
	best := map[string]int{}
	out := rows[:0:0]
	for _, r := range rows {
		i, ok := best[r.SessionID]
		if !ok || r.SessionID == "" {
			best[r.SessionID] = len(out)
			out = append(out, r)
			continue
		}
		o := out[i]
		live := func(x agentRow) bool { return running[x.SessionID] && x.PID > 0 }
		if (live(r) && !live(o)) || (live(r) == live(o) && r.StartedAt > o.StartedAt) {
			out[i] = r
		}
	}
	return out
}

// SortSessions puts running sessions first, then the most recently active.
func SortSessions(out []Session) {
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Running != out[j].Running {
			return out[i].Running
		}
		return out[i].Activity > out[j].Activity
	})
}

func uiState(s Session, loggedIn bool) string {
	switch {
	case !s.Running && s.State == "failed":
		return "failed"
	case !s.Running:
		return "stale"
	case !loggedIn:
		return "loggedout"
	// a dialog the user opened (/config, /model) is not Claude Code asking for anything
	case s.WaitingFor == "dialog open":
		return "idle"
	case s.WaitingFor == "permission prompt" || s.Status == "waiting":
		return "waiting"
	case s.Status == "busy":
		return "working"
	}
	return "idle"
}

// ---- actions ----

// NewSession describes a session to start in the background.
type NewSession struct {
	Cwd            string `json:"cwd"`
	Name           string `json:"name"`
	Model          string `json:"model"`
	PermissionMode string `json:"permissionMode"`
	RemoteControl  bool   `json:"remoteControl"`
	Prompt         string `json:"prompt"`
	// Resume continues an existing conversation (by session id) instead of starting a new one.
	Resume string `json:"resume,omitempty"`
}

// InteractiveArgs are the claude arguments for n as an interactive session with the given
// session id, for a terminal held by swarmroom's agent.
func (n NewSession) InteractiveArgs(sessionID string) ([]string, error) {
	a, err := n.Args()
	if err != nil {
		return nil, err
	}
	a = a[1:] // drop --bg
	if n.Resume == "" && sessionID != "" {
		a = append([]string{"--session-id", sessionID}, a...)
	}
	return a, nil
}

var safeWord = regexp.MustCompile(`^[A-Za-z0-9._:/@+-]*$`)

// Args returns the claude arguments for n.
func (n NewSession) Args() ([]string, error) {
	if !safeWord.MatchString(n.Model) || !safeWord.MatchString(n.PermissionMode) || !safeWord.MatchString(n.Resume) {
		return nil, fmt.Errorf("bad model or permission mode")
	}
	a := []string{"--bg"}
	if n.Resume != "" {
		a = append(a, "--resume", n.Resume)
	}
	if n.Name != "" {
		a = append(a, "--name", n.Name)
	}
	if n.Model != "" {
		a = append(a, "--model", n.Model)
	}
	if n.PermissionMode != "" {
		a = append(a, "--permission-mode", n.PermissionMode)
	}
	if n.RemoteControl {
		// --remote-control takes an optional name: always pass one so it never swallows the prompt.
		rc := n.Name
		if rc == "" {
			rc = filepath.Base(n.Cwd)
		}
		a = append(a, "--remote-control", rc)
	}
	if n.Prompt != "" {
		a = append(a, "--", n.Prompt)
	}
	return a, nil
}

var bgID = regexp.MustCompile(`backgrounded · ([0-9a-f]{6,})`)

// Start runs `claude --bg ...` on h and returns the new session id.
func Start(ctx context.Context, h hosts.Host, n NewSession) (string, error) {
	args, err := n.Args()
	if err != nil {
		return "", err
	}
	var c *exec.Cmd
	if h.Local() {
		c = exec.CommandContext(ctx, hosts.ClaudeBin(), args...)
		c.Dir = expandHome(n.Cwd)
	} else {
		q := make([]string, len(args))
		for i, a := range args {
			q[i] = hosts.Quote(a)
		}
		c = h.Script(ctx, hosts.CdThen(n.Cwd, "claude "+strings.Join(q, " ")))
	}
	out, err := run(ctx, c)
	if m := bgID.FindSubmatch(out); m != nil {
		return string(m[1]), nil
	}
	msg := strings.TrimSpace(firstLine(string(out)))
	if msg == "" && err != nil {
		msg = err.Error()
	}
	return "", errors.New(msg)
}

// TakeOver moves a session that runs interactively in some other terminal into the background,
// so swarmroom can attach it: end that process (SIGTERM; the conversation is on disk), wait for
// it to exit, then `claude --bg --resume <session id>` with the same name and Remote Control.
// The other terminal returns to its shell prompt. Returns the new background id.
func TakeOver(ctx context.Context, h hosts.Host, s Session) (string, error) {
	if s.Kind == "background" {
		return s.ID, nil
	}
	if s.PID <= 0 || s.SessionID == "" {
		return "", fmt.Errorf("session has no process to take over")
	}
	// A session with no messages has no transcript yet, so there is nothing to resume:
	// start a fresh background session in its place.
	resume := s.SessionID
	if !hasTranscript(ctx, h, s.SessionID) {
		resume = ""
	}
	t0 := time.Now()
	defer func() { log.Printf("takeover %s: done in %s", s.SessionID[:8], time.Since(t0).Round(time.Millisecond)) }()
	if err := EndOutside(ctx, h, s); err != nil {
		return "", err
	}
	log.Printf("takeover %s: old process ended after %s", s.SessionID[:8], time.Since(t0).Round(time.Millisecond))
	return Start(ctx, h, NewSession{Cwd: s.Cwd, Name: s.Name, RemoteControl: s.RC, Resume: resume})
}

// HasTranscript reports whether a session has a conversation on disk to resume.
func HasTranscript(ctx context.Context, h hosts.Host, sid string) bool {
	return hasTranscript(ctx, h, sid)
}

// InteractiveArgs are the claude arguments that resume (or, with resume "", start) a session
// interactively, for a terminal held by swarmroom's agent.
func InteractiveArgs(s Session, resume string) []string {
	var a []string
	if resume != "" {
		a = append(a, "--resume", resume)
	} else if s.Name != "" {
		a = append(a, "--name", s.Name)
	}
	if s.RC {
		name := s.Name
		if name == "" {
			name = "swarmroom"
		}
		a = append(a, "--remote-control", name)
	}
	return a
}

// EndOutside ends a session's process (SIGTERM, then SIGKILL after 15 s).
func EndOutside(ctx context.Context, h hosts.Host, s Session) error {
	return EndProcess(ctx, h, s.PID, 15*time.Second)
}

// EndProcess ends a process on h: SIGTERM, then SIGKILL after grace.
func EndProcess(ctx context.Context, h hosts.Host, pid int, grace time.Duration) error {
	if pid <= 0 {
		return fmt.Errorf("session has no process")
	}
	if h.Local() {
		if err := endProcess(ctx, pid, grace); err != nil {
			return err
		}
	} else {
		p := fmt.Sprint(pid)
		n := fmt.Sprint(int(grace / (500 * time.Millisecond)))
		script := "kill " + p + " 2>/dev/null; i=0; while kill -0 " + p + " 2>/dev/null && [ $i -lt " + n + " ]; do sleep 0.5; i=$((i+1)); done; kill -0 " + p + " 2>/dev/null && kill -9 " + p + "; true"
		if out, err := run(ctx, h.Script(ctx, script)); err != nil {
			return fmt.Errorf("end session: %s", strings.TrimSpace(firstLine(string(out))))
		}
	}
	return nil
}

func hasTranscript(ctx context.Context, h hosts.Host, sid string) bool {
	if !safeWord.MatchString(sid) {
		return false
	}
	if h.Local() {
		home, _ := os.UserHomeDir()
		m, _ := filepath.Glob(filepath.Join(home, ".claude", "projects", "*", sid+".jsonl"))
		return len(m) > 0
	}
	out, _ := run(ctx, h.Script(ctx, `ls "$HOME"/.claude/projects/*/`+hosts.Quote(sid+".jsonl")+` >/dev/null 2>&1 && echo yes`))
	return strings.Contains(string(out), "yes")
}

// Action runs `claude <verb> <id>` on h (stop, respawn, rm).
func Action(ctx context.Context, h hosts.Host, verb, id string) error {
	switch verb {
	case "stop", "respawn", "rm":
	default:
		return fmt.Errorf("unknown action %q", verb)
	}
	if !safeWord.MatchString(id) || id == "" {
		return fmt.Errorf("bad session id")
	}
	var c *exec.Cmd
	if h.Local() {
		c = exec.CommandContext(ctx, hosts.ClaudeBin(), verb, id)
	} else {
		c = h.Script(ctx, "claude "+verb+" "+hosts.Quote(id))
	}
	out, err := run(ctx, c)
	if err != nil {
		return fmt.Errorf("%s: %s", verb, strings.TrimSpace(firstLine(string(out))))
	}
	return nil
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, p[1:])
	}
	return p
}
