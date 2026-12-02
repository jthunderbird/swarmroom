package agent

// Input from a viewer is either what the person typed or what its terminal sent by itself:
// answers to the program's queries (cursor position, device attributes, colors, version), focus
// changes, and mouse movement. With several viewers on one terminal every one of them answers
// every query, so the program would get its answers two or three times (they show up as stray
// characters in its input), and every viewer under the pointer would feed it mouse reports.
// Only one viewer, the one that last typed, may send those.

type reportKind int

const (
	typed       reportKind = iota
	autoReply              // answer to a query, focus in/out, mouse movement
	mouseButton            // a click or wheel: sent on behalf of the person, so it counts as using the viewer
)

// splitInput separates input into the part to forward as typed or clicked, and whether it held
// automatic reports (which were removed from it) and whether the person used the viewer.
func splitInput(in []byte) (out []byte, hadAuto, used bool) {
	out = make([]byte, 0, len(in))
	for i := 0; i < len(in); {
		if in[i] != 0x1b || i+1 >= len(in) {
			out = append(out, in[i])
			used = true
			i++
			continue
		}
		n, k := reportAt(in[i:])
		switch {
		case n == 0:
			out = append(out, in[i])
			used = true
			i++
		case k == autoReply:
			hadAuto = true
			i += n
		default: // mouseButton
			out = append(out, in[i:i+n]...)
			used = true
			i += n
		}
	}
	return out, hadAuto, used
}

// reportAt reports the length and kind of the terminal report at the start of b (which begins
// with ESC), or 0 if what is there is not one.
func reportAt(b []byte) (int, reportKind) {
	switch b[1] {
	case '[':
		return csiReport(b)
	case ']', 'P': // OSC and DCS replies end with BEL or ESC \
		for j := 2; j < len(b); j++ {
			if b[j] == 0x07 && b[1] == ']' {
				return j + 1, autoReply
			}
			if b[j] == 0x1b && j+1 < len(b) && b[j+1] == '\\' {
				return j + 2, autoReply
			}
		}
	}
	return 0, typed
}

func csiReport(b []byte) (int, reportKind) {
	if len(b) < 3 {
		return 0, typed
	}
	if b[2] == 'M' && len(b) >= 6 { // X10 mouse: ESC [ M and three bytes
		btn := b[3] - 32
		if btn&32 != 0 {
			return 6, autoReply
		}
		return 6, mouseButton
	}
	j := 2
	for j < len(b) && ((b[j] >= '0' && b[j] <= '9') || b[j] == ';' || b[j] == '?' || b[j] == '>' || b[j] == '<' || b[j] == '=' || b[j] == '$' || b[j] == ' ') {
		j++
	}
	if j >= len(b) {
		return 0, typed
	}
	params, final := string(b[2:j]), b[j]
	n := j + 1
	switch {
	case final == 'I' || final == 'O':
		if params == "" {
			return n, autoReply // focus in / out
		}
	case (final == 'M' || final == 'm') && len(params) > 0 && params[0] == '<': // SGR mouse
		btn := 0
		for _, c := range params[1:] {
			if c < '0' || c > '9' {
				break
			}
			btn = btn*10 + int(c-'0')
		}
		if btn&32 != 0 {
			return n, autoReply // movement
		}
		return n, mouseButton
	case final == 'c' && len(params) > 0 && (params[0] == '?' || params[0] == '>'): // device attributes
		return n, autoReply
	case final == 'R' && len(params) > 0 && params[0] >= '0' && params[0] <= '9' && containsByte(params, ';') && !containsByte(params, '?') && !hasMod(params): // cursor position
		return n, autoReply
	case final == 'n' && (params == "0" || (len(params) > 0 && params[0] == '?')): // status
		return n, autoReply
	case final == 'y' && containsByte(params, '$'): // mode report
		return n, autoReply
	}
	return 0, typed
}

func containsByte(s string, c byte) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == c {
			return true
		}
	}
	return false
}

// hasMod is true for "1;2R"-style keys (Shift+F3): a cursor report's row is never 1 with a
// small modifier, but a key can be; treat row 1 with a single-digit column below 9 as a key.
func hasMod(params string) bool {
	return len(params) == 3 && params[0] == '1' && params[1] == ';' && params[2] >= '2' && params[2] <= '8'
}
