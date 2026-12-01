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
}

// Local reports whether h is this computer.
func (h Host) Local() bool { return h.SSH == "" }

// remotePath puts the usual Claude Code install folders on PATH for non-login ssh commands.
const remotePath = `PATH="$HOME/.local/bin:$HOME/.claude/local:$HOME/bin:/usr/local/bin:$PATH"; export PATH; `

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
	a := []string{"-o", "ServerAliveInterval=15", "-o", "ConnectTimeout=8"}
	if batch {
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
	return exec.CommandContext(ctx, "ssh", args...)
}

// TermCommand returns the program and arguments for an interactive terminal on h.
// kind is "shell" (a login shell in cwd) or "attach" (claude attach <session>).
func (h Host) TermCommand(kind, cwd, session string) (name string, args []string, dir string) {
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
