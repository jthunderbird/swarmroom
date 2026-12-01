package hosts

import (
	"strings"
	"testing"
)

func TestQuote(t *testing.T) {
	if got := Quote(`it's`); got != `'it'\''s'` {
		t.Fatalf("%s", got)
	}
	if got := quoteHome("~/git/my dir"); got != `"$HOME"/'git/my dir'` {
		t.Fatalf("%s", got)
	}
	if got := CdThen("~", "claude --bg"); got != `cd "$HOME" && claude --bg` {
		t.Fatalf("%s", got)
	}
}

func TestRemoteTermCommand(t *testing.T) {
	h := Host{ID: "dev", Name: "dev", SSH: "jt@devbox:2222"}
	name, args, _ := h.TermCommand("attach", "", "e6ee6b6e")
	joined := strings.Join(args, " ")
	if name != "ssh" || !strings.Contains(joined, "-t") || !strings.Contains(joined, "-p 2222 jt@devbox") || !strings.Contains(joined, "exec claude attach") {
		t.Fatalf("%s %s", name, joined)
	}
}

func TestLoginArgs(t *testing.T) {
	key := Host{ID: "k", SSH: "jt@box", Key: true}
	if a := strings.Join(key.sshArgs(false, true), " "); !strings.Contains(a, "-i "+KeyPath()) || !strings.Contains(a, "BatchMode=yes") {
		t.Fatalf("key args: %s", a)
	}
	pw := Host{ID: "p", SSH: "jt@box", Password: "s3cret"}
	a := strings.Join(pw.sshArgs(false, true), " ")
	if strings.Contains(a, "BatchMode=yes") || strings.Contains(a, "s3cret") {
		t.Fatalf("password args must not batch or carry the password: %s", a)
	}
	env := strings.Join(pw.Env(), "\n")
	if !strings.Contains(env, "SSH_ASKPASS_REQUIRE=force") || !strings.Contains(env, PasswordEnv+"=s3cret") {
		t.Fatalf("env: %s", env)
	}
	if (Host{SSH: "jt@box"}).Env() != nil || pw.Auth() != "password" || key.Auth() != "key" {
		t.Fatal("auth")
	}
}
