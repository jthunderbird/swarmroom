package server

import (
	"github.com/jthunderbird/swarmroom/internal/agent"
	"regexp"
	"testing"
)

func TestPlatformOf(t *testing.T) {
	for in, want := range map[string]string{"Linux x86_64": "linux/amd64", "Linux aarch64": "linux/arm64", "Darwin arm64": "darwin/arm64", "": "/"} {
		os, arch := platformOf(in)
		if os+"/"+arch != want {
			t.Errorf("platformOf(%q) = %s/%s, want %s", in, os, arch, want)
		}
	}
}

func TestAgentTermID(t *testing.T) {
	id := agentTermID("tester-127-0-0-1-2223", "t0a1b2c3d4")
	h, a, ok := splitAgentID(id)
	if !ok || h != "tester-127-0-0-1-2223" || a != "t0a1b2c3d4" {
		t.Fatalf("split(%q) = %q %q %v", id, h, a, ok)
	}
	if _, _, ok := splitAgentID("3fa9c1"); ok {
		t.Fatal("plain terminal id taken for an agent id")
	}
}

func TestNewUUID(t *testing.T) {
	if !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(newUUID()) {
		t.Fatal("not a v4 uuid")
	}
}

func TestShouldUpgrade(t *testing.T) {
	hi := func(ver, rel string) agent.Hello { return agent.Hello{Version: ver, Release: rel, Upgrade: true} }
	cases := []struct {
		name    string
		hi      agent.Hello
		want    string
		release string
		up      bool
	}{
		{"same binary", hi("aaa", "v0.0.6"), "aaa", "v0.0.6", false},
		{"same release, other binary (full vs bundled agent)", hi("aaa", "v0.0.6"), "bbb", "v0.0.6", false},
		{"agent newer", hi("aaa", "v0.0.7"), "bbb", "v0.0.6", false},
		{"agent older", hi("aaa", "v0.0.6"), "bbb", "v0.0.7", true},
		{"agent from before releases were reported", hi("aaa", ""), "bbb", "v0.0.7", true},
		{"development build", hi("aaa", "v0.0.6"), "bbb", "v0.0.6-2-gabc-dirty", true},
		{"cannot upgrade (Windows, holding programs)", agent.Hello{Version: "aaa", Release: "v0.0.5"}, "bbb", "v0.0.7", false},
		{"two-digit patch", hi("aaa", "v0.0.9"), "bbb", "v0.0.10", true},
		{"later commit on the same tag", hi("aaa", "v0.0.6-1-gaaa"), "bbb", "v0.0.6-4-gbbb", true},
	}
	for _, c := range cases {
		if got := shouldUpgrade(c.hi, c.want, c.release); got != c.up {
			t.Errorf("%s: shouldUpgrade = %v, want %v", c.name, got, c.up)
		}
	}
}

func TestStuckUpgrade(t *testing.T) {
	for _, c := range []struct {
		hi   agent.Hello
		want bool
	}{
		{agent.Hello{OS: "linux", Release: "v0.0.13"}, true},
		{agent.Hello{OS: "darwin", Release: "v0.0.14"}, true},
		{agent.Hello{OS: "linux", Release: "v0.0.14-2-gabc"}, true},
		{agent.Hello{OS: "windows", Release: "v0.0.14"}, false},
		{agent.Hello{OS: "linux", Release: "v0.0.12"}, false},
		{agent.Hello{OS: "linux", Release: "v0.0.15"}, false},
	} {
		if got := stuckUpgrade(c.hi); got != c.want {
			t.Errorf("stuckUpgrade(%+v) = %v, want %v", c.hi, got, c.want)
		}
	}
}

func TestReportOnly(t *testing.T) {
	for in, want := range map[string]bool{"a": false, "\r": false, "\x1b[A": false, "\x1b[<0;10;5M": true, "\x1b[<35;10;5m": true, "\x1b[I": true, "\x1b[O": true, "\x1b[M abc": true, "\x1b[200~x": false} {
		if got := reportOnly([]byte(in)); got != want {
			t.Errorf("reportOnly(%q) = %v, want %v", in, got, want)
		}
	}
}
