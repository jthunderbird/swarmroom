package main

import "testing"

func TestColorRef(t *testing.T) {
	for in, want := range map[string]uint32{"#0d1015": 0x0015100d, "#fafbfc": 0x00fcfbfa, " #ff0000 ": 0x000000ff} {
		if got, ok := colorRef(in); !ok || got != want {
			t.Errorf("colorRef(%q) = %#x %v, want %#x", in, got, ok, want)
		}
	}
	for _, bad := range []string{"", "#fff", "red", "#gggggg"} {
		if _, ok := colorRef(bad); ok {
			t.Errorf("colorRef(%q) accepted", bad)
		}
	}
}
