package agent

import "testing"

func TestSplitInput(t *testing.T) {
	for _, c := range []struct {
		in, out    string
		auto, used bool
	}{
		{"hello", "hello", false, true},
		{"\x1b[A", "\x1b[A", false, true},       // arrow key
		{"\x1b[1;2R", "\x1b[1;2R", false, true}, // Shift+F3
		{"\x1b[24;80R", "", true, false},        // cursor position reply
		{"\x1b[?1;2c", "", true, false},         // device attributes
		{"\x1b[>0;276;0c", "", true, false},
		{"\x1b[I", "", true, false},                         // focus
		{"\x1b]11;rgb:0000/0000/0000\x07", "", true, false}, // color reply
		{"\x1bP>|xterm.js(5)\x1b\\", "", true, false},       // version reply
		{"\x1b[?2004;2$y", "", true, false},                 // mode report
		{"\x1b[0n", "", true, false},
		{"\x1b[<35;10;5M", "", true, false},               // mouse movement
		{"\x1b[<0;10;5M", "\x1b[<0;10;5M", false, true},   // click
		{"\x1b[<64;10;5M", "\x1b[<64;10;5M", false, true}, // wheel
		{"ab\x1b[24;80Rcd", "abcd", true, true},           // typed with a reply in the middle
		{"\x1b", "\x1b", false, true},                     // a lone Escape
		{"\x1b[200~paste\x1b[201~", "\x1b[200~paste\x1b[201~", false, true},
	} {
		out, auto, used := splitInput([]byte(c.in))
		if string(out) != c.out || auto != c.auto || used != c.used {
			t.Errorf("%q: got %q auto=%v used=%v, want %q auto=%v used=%v", c.in, out, auto, used, c.out, c.auto, c.used)
		}
	}
}
