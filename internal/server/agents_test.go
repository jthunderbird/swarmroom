package server

import (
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
