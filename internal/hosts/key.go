package hosts

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/ssh"
)

// EnsureKey creates swarmroom's own ed25519 key pair the first time and returns the public key
// line (as it goes into authorized_keys).
func EnsureKey() (string, error) {
	priv := KeyPath()
	if b, err := os.ReadFile(priv + ".pub"); err == nil {
		if _, err := os.Stat(priv); err == nil {
			privateKey()
			return strings.TrimSpace(string(b)), nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(priv), 0o700); err != nil {
		return "", err
	}
	pub, sk, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	host, _ := os.Hostname()
	block, err := ssh.MarshalPrivateKey(sk, "swarmroom@"+host)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(priv, pem.EncodeToMemory(block), 0o600); err != nil {
		return "", err
	}
	sp, err := ssh.NewPublicKey(pub)
	if err != nil {
		return "", err
	}
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sp))) + " swarmroom@" + host
	if err := os.WriteFile(priv+".pub", []byte(line+"\n"), 0o644); err != nil {
		return "", err
	}
	return line, nil
}

// InstallKey logs in to h (with its password) and adds swarmroom's public key to the remote
// ~/.ssh/authorized_keys, so later connections need no password.
func InstallKey(ctx context.Context, h Host) error {
	pub, err := EnsureKey()
	if err != nil {
		return fmt.Errorf("create key: %w", err)
	}
	script := `umask 077; mkdir -p "$HOME/.ssh" && touch "$HOME/.ssh/authorized_keys" && ` +
		`(grep -qxF ` + Quote(pub) + ` "$HOME/.ssh/authorized_keys" || printf '%s\n' ` + Quote(pub) + ` >> "$HOME/.ssh/authorized_keys") && echo swarmroom-key-ok`
	c := h.Script(ctx, script)
	NoWindow(c)
	out, err := c.CombinedOutput()
	if !strings.Contains(string(out), "swarmroom-key-ok") {
		msg := strings.TrimSpace(string(out))
		if msg == "" && err != nil {
			msg = err.Error()
		}
		return fmt.Errorf("install key: %s", msg)
	}
	return nil
}

// Check runs a trivial command on h and reports whether login works. needsLogin is true when
// the host refused the credentials (so a password or key is needed).
func Check(ctx context.Context, h Host) (ok, needsLogin bool, msg string) {
	if h.Local() {
		return true, false, ""
	}
	c := h.Script(ctx, "echo swarmroom-ok")
	NoWindow(c)
	out, err := c.CombinedOutput()
	s := string(out)
	if strings.Contains(s, "swarmroom-ok") {
		return true, false, ""
	}
	msg = strings.TrimSpace(s)
	if msg == "" && err != nil {
		msg = err.Error()
	}
	l := strings.ToLower(msg)
	return false, strings.Contains(l, "permission denied") || strings.Contains(l, "authentication"), msg
}

// Disconnect closes the shared ssh connection to h (ControlMaster), so the next connection
// logs in again. Used when a host is removed or its login changes.
func Disconnect(h Host) {
	if h.Local() {
		return
	}
	args := h.sshArgs(false, true)
	args = append(args[:len(args)-1], "-O", "exit", args[len(args)-1])
	c := exec.Command("ssh", args...)
	NoWindow(c)
	_ = c.Run()
}
