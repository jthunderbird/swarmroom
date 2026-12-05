// Package hosts describes the machines swarmroom drives: this computer and any SSH hosts.
// Remote hosts are reached with the system OpenSSH client, so ~/.ssh/config, keys and agents
// work exactly as they do for VS Code Remote-SSH. Nothing is installed on a remote host.
package hosts

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// LocalID is the id of this computer.
const LocalID = "local"

// Host is one machine.
type Host struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// SSH is the ssh destination (a Host alias from ~/.ssh/config or user@host[:port]); empty for local.
	SSH string `json:"ssh,omitempty"`
	// Key: log in with swarmroom's own key (installed on the host with the password once).
	Key bool `json:"key,omitempty"`
	// Password for hosts without key login. Saved only when the user asked to remember it;
	// otherwise swarmroom holds it in memory until it restarts.
	Password string `json:"password,omitempty"`
}

// Auth describes how to log in to a host, for the UI (never the password itself).
func (h Host) Auth() string {
	switch {
	case h.Key:
		return "key"
	case h.Password != "":
		return "password"
	}
	return "default"
}

// Local reports whether h is this computer.
func (h Host) Local() bool { return h.SSH == "" }

// remotePath puts the usual Claude Code install folders on PATH for non-login ssh commands.
// RemotePath is remotePath for other packages.
const RemotePath = remotePath

const remotePath = `PATH="$HOME/.local/bin:$HOME/.claude/local:$HOME/bin:/usr/local/bin:$PATH:$HOME/.opencode/bin:$HOME/.bun/bin"; export PATH; `

// Quote returns s as one single-quoted POSIX shell word.
func Quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// controlDir holds ssh ControlMaster sockets so polling reuses one connection per host.
func controlDir() string {
	d := filepath.Join(os.TempDir(), "swarmroom-ssh-"+strings.ReplaceAll(os.Getenv("USER"), "/", ""))
	_ = os.MkdirAll(d, 0o700)
	return d
}

// sshArgs are the options used for every ssh call.
func (h Host) sshArgs(tty, batch bool) []string {
	// accept-new: trust a host's key the first time (like answering "yes" once), refuse if it changes.
	a := []string{"-o", "ServerAliveInterval=15", "-o", "ConnectTimeout=8", "-o", "StrictHostKeyChecking=accept-new"}
	if h.Key {
		privateKey()
		a = append(a, "-i", KeyPath())
	}
	if h.Password != "" {
		// the password comes from swarmroom itself acting as SSH_ASKPASS (see Env)
		a = append(a, "-o", "NumberOfPasswordPrompts=1")
	} else if batch {
		a = append(a, "-o", "BatchMode=yes")
	}
	if runtime.GOOS != "windows" { // Windows OpenSSH has no ControlMaster support
		a = append(a, "-o", "ControlMaster=auto", "-o", "ControlPath="+filepath.Join(controlDir(), "cm-%C"), "-o", "ControlPersist=600")
	}
	if tty {
		a = append(a, "-t")
	} else {
		a = append(a, "-T")
	}
	dest, port := h.SSH, ""
	if i := strings.LastIndex(dest, ":"); i > 0 && !strings.Contains(dest[i:], "]") {
		dest, port = dest[:i], dest[i+1:]
	}
	if port != "" {
		a = append(a, "-p", port)
	}
	return append(a, dest)
}

// Script runs a POSIX shell script on a remote host (no terminal). Used for probes and actions.
func (h Host) Script(ctx context.Context, script string) *exec.Cmd {
	args := append(h.sshArgs(false, true), "sh -c "+Quote(remotePath+script))
	c := exec.CommandContext(ctx, "ssh", args...)
	NoWindow(c) // swarmroom.exe has no console: without this every ssh flashes a window
	if env := h.Env(); env != nil {
		c.Env = append(os.Environ(), env...)
	}
	return c
}

// Env is the extra environment for an ssh command to h: with a password, ssh asks swarmroom's
// own binary for it (SSH_ASKPASS) instead of a terminal.
func (h Host) Env() []string {
	if h.Local() || h.Password == "" {
		return nil
	}
	self, err := os.Executable()
	if err != nil {
		return nil
	}
	env := []string{"SSH_ASKPASS=" + self, "SSH_ASKPASS_REQUIRE=force", AskpassEnv + "=1", PasswordEnv + "=" + h.Password}
	if os.Getenv("DISPLAY") == "" {
		env = append(env, "DISPLAY=swarmroom") // older OpenSSH only uses SSH_ASKPASS when DISPLAY is set
	}
	return env
}

// AskpassEnv and PasswordEnv mark swarmroom being run by ssh as its password helper.
const (
	AskpassEnv  = "SWARMROOM_ASKPASS"
	PasswordEnv = "SWARMROOM_SSH_PASSWORD"
)

// privateKey makes swarmroom's key readable by its user only again. ssh refuses a key that others
// can read ("UNPROTECTED PRIVATE KEY FILE"), and a volume mounted with a group (Kubernetes
// fsGroup) gets group read and write added to every file each time the pod starts.
func privateKey() {
	if fi, err := os.Stat(KeyPath()); err == nil && fi.Mode().Perm()&0o077 != 0 {
		_ = os.Chmod(KeyPath(), 0o600)
	}
}

// KeyPath is swarmroom's own SSH private key (created by EnsureKey).
func KeyPath() string {
	d, err := os.UserConfigDir()
	if err != nil {
		d = "."
	}
	return filepath.Join(d, "swarmroom", "ssh", "id_ed25519")
}

// TermCommand returns the program and arguments for an interactive terminal on h.
// kind is "shell" (a login shell in cwd) or "attach" (claude attach <session>).
func (h Host) TermCommand(kind, cwd, session string) (name string, args []string, dir string) {
	// (use h.Env() for the environment of remote terminals)
	if h.Local() {
		if kind == "attach" {
			return ClaudeBin(), []string{"attach", session}, cwd
		}
		return localShell()
	}
	var remote string
	if kind == "attach" {
		remote = remotePath + "exec claude attach " + Quote(session)
	} else {
		remote = "exec \"${SHELL:-/bin/sh}\" -l"
		if cwd != "" {
			remote = "cd " + quoteHome(cwd) + " 2>/dev/null; " + remote
		}
	}
	return "ssh", append(h.sshArgs(true, false), "sh -c "+Quote(remote)), ""
}

// quoteHome quotes a path but keeps a leading ~/ expandable.
// QuoteHome quotes a remote path, keeping a leading ~/ expandable.
func QuoteHome(p string) string { return quoteHome(p) }

func quoteHome(p string) string {
	if p == "~" {
		return `"$HOME"`
	}
	if strings.HasPrefix(p, "~/") {
		return `"$HOME"/` + Quote(p[2:])
	}
	return Quote(p)
}

// CdThen runs cmd in dir on a remote host.
func CdThen(dir, cmd string) string {
	if dir == "" {
		return cmd
	}
	return "cd " + quoteHome(dir) + " && " + cmd
}

// LocalShell is the login shell for terminals on this computer.
func LocalShell() (string, []string, string) { return localShell() }

func localShell() (string, []string, string) {
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "windows" {
		for _, p := range []string{"pwsh.exe", "powershell.exe"} {
			if lp, err := exec.LookPath(p); err == nil {
				return lp, []string{"-NoLogo"}, home
			}
		}
		return "cmd.exe", nil, home
	}
	sh := os.Getenv("SHELL")
	if sh == "" {
		sh = "/bin/bash"
	}
	return sh, []string{"-l"}, home
}

// ClaudeBin finds the claude executable on this computer.
func ClaudeBin() string {
	if p, err := exec.LookPath("claude"); err == nil {
		return p
	}
	home, _ := os.UserHomeDir()
	for _, p := range []string{
		filepath.Join(home, ".local", "bin", "claude"),
		filepath.Join(home, ".claude", "local", "claude"),
		filepath.Join(home, ".local", "bin", "claude.exe"),
	} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return "claude"
}

// SSHConfigHosts lists the concrete Host aliases in ~/.ssh/config (no wildcards).
func SSHConfigHosts() []string {
	home, _ := os.UserHomeDir()
	f, err := os.Open(filepath.Join(home, ".ssh", "config"))
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []string
	seen := map[string]bool{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 || !strings.EqualFold(fields[0], "host") {
			continue
		}
		for _, n := range fields[1:] {
			if strings.ContainsAny(n, "*?!") || seen[n] {
				continue
			}
			seen[n] = true
			out = append(out, n)
		}
	}
	return out
}
