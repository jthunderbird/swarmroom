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
	RC         bool   `json:"rc"`      // Remote Control connected
	Running    bool   `json:"running"` // listed as active
	// UI is the single status the sidebar shows:
	// working | waiting | idle | stale | failed | loggedout | offline
	UI string `json:"ui"`
}

// Attachable reports whether swarmroom can open the session in a pane.
func (s Session) Attachable() bool { return s.Kind == "background" }

// Snapshot is the state of one host.
type Snapshot struct {
	Reachable bool      `json:"reachable"`
	Error     string    `json:"error,omitempty"`
	NoClaude  bool      `json:"noClaude,omitempty"`
	LoggedIn  bool      `json:"loggedIn"`
	Version   string    `json:"version,omitempty"`
	Latency   int64     `json:"latencyMs"`
	Sessions  []Session `json:"sessions"`
	At        time.Time `json:"at"`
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
}

const probeScript = `command -v claude >/dev/null 2>&1 || { echo "@@NOCLAUDE@@"; exit 0; }
echo "@@ACTIVE@@"; claude agents --json 2>/dev/null
echo "@@AGENTS@@"; claude agents --json --all 2>/dev/null
echo "@@FILES@@"; for f in "$HOME"/.claude/sessions/*.json; do [ -f "$f" ] && cat "$f" && echo; done
echo "@@AUTH@@"; claude auth status 2>/dev/null
echo "@@VER@@"; claude --version 2>/dev/null
echo "@@END@@"`

// Probe reads the session state of h.
func Probe(ctx context.Context, h hosts.Host) Snapshot {
	start := time.Now()
	snap := Snapshot{At: start}
	var active, agents, files, auth, ver []byte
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
		auth, _ = run(ctx, exec.CommandContext(ctx, bin, "auth", "status"))
		ver, _ = run(ctx, exec.CommandContext(ctx, bin, "--version"))
	} else {
		out, err := run(ctx, h.Script(ctx, probeScript))
		if !bytes.Contains(out, []byte("@@END@@")) && !bytes.Contains(out, []byte("@@NOCLAUDE@@")) {
			snap.Error = strings.TrimSpace(firstLine(string(out)))
			if snap.Error == "" && err != nil {
				snap.Error = err.Error()
			}
			return snap
		}
		if bytes.Contains(out, []byte("@@NOCLAUDE@@")) {
			snap.Reachable, snap.NoClaude = true, true
			return snap
		}
		active, agents, files, auth, ver = section(out, "ACTIVE"), section(out, "AGENTS"), section(out, "FILES"), section(out, "AUTH"), section(out, "VER")
	}
	snap.Reachable = true
	snap.Latency = time.Since(start).Milliseconds()
	snap.LoggedIn = parseLoggedIn(auth)
	snap.Version = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(string(ver)), "(Claude Code)"))
	snap.Sessions = Merge(h.ID, active, agents, files, snap.LoggedIn)
	return snap
}

func isNotFound(err error) bool {
	var pe *os.PathError
	return errors.As(err, &pe)
}

func run(ctx context.Context, c *exec.Cmd) ([]byte, error) {
	var out bytes.Buffer
	c.Stdout = &out
	c.Stderr = &out
	err := c.Run()
	return out.Bytes(), err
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
	bridge := map[string]bool{}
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
		s.UI = uiState(s, loggedIn)
		out = append(out, s)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Running != out[j].Running {
			return out[i].Running
		}
		return out[i].StartedAt > out[j].StartedAt
	})
	return out
}

func uiState(s Session, loggedIn bool) string {
	switch {
	case !s.Running && s.State == "failed":
		return "failed"
	case !s.Running:
		return "stale"
	case !loggedIn:
		return "loggedout"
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
}

var safeWord = regexp.MustCompile(`^[A-Za-z0-9._:/@+-]*$`)

// Args returns the claude arguments for n.
func (n NewSession) Args() ([]string, error) {
	if !safeWord.MatchString(n.Model) || !safeWord.MatchString(n.PermissionMode) {
		return nil, fmt.Errorf("bad model or permission mode")
	}
	a := []string{"--bg"}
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
