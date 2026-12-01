package agent

// oscFilter removes OSC sequences (ESC ] ... BEL | ESC \) from the emulator's input and keeps
// the last window title. charmbracelet/x/vt treats byte 0x9C inside a UTF-8 character as an
// 8-bit string terminator, so a title like "✳ name" (e2 9c b3) ends early and the rest is
// printed on screen. Titles are also a useful status signal (Claude shows ✳ when idle).
type oscFilter struct {
	state int // 0 normal, 1 saw ESC, 2 in OSC, 3 in OSC saw ESC
	buf   []byte
	Title string
}

func (f *oscFilter) Filter(in []byte) []byte {
	out := make([]byte, 0, len(in))
	for _, c := range in {
		switch f.state {
		case 0:
			if c == 0x1b {
				f.state = 1
				continue
			}
			out = append(out, c)
		case 1:
			if c == ']' {
				f.state, f.buf = 2, f.buf[:0]
				continue
			}
			out = append(out, 0x1b)
			if c == 0x1b {
				continue // stay in state 1
			}
			out = append(out, c)
			f.state = 0
		case 2:
			switch c {
			case 0x07:
				f.done()
			case 0x1b:
				f.state = 3
			default:
				if len(f.buf) < 4096 {
					f.buf = append(f.buf, c)
				}
			}
		case 3:
			if c == '\\' {
				f.done()
			} else {
				f.state = 2 // stray ESC inside OSC: ignore
			}
		}
	}
	return out
}

func (f *oscFilter) done() {
	f.state = 0
	s := string(f.buf)
	if len(s) > 2 && (s[:2] == "0;" || s[:2] == "2;") {
		f.Title = s[2:]
	}
}
