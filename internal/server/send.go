package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"
)

// Copy to session: promptpad (loaded with ?host=1&send=1) lists the sessions and sends a block
// to one. The text is typed into the session's terminal as a paste followed by a newline, never
// submitted: pressing Enter stays with the person.

type sendTarget struct {
	Host     string `json:"host"`
	HostName string `json:"hostName"`
	ID       string `json:"id"`
	Name     string `json:"name"`
	Cwd      string `json:"cwd"`
	UI       string `json:"ui"`
	Harness  string `json:"harness,omitempty"`
	Term     string `json:"term,omitempty"` // the terminal it runs in; "" when swarmroom cannot type into it
	Pinned   bool   `json:"pinned,omitempty"`
}

// uiPins reads the pinned conversations (host|conversation, in pin order) from the stored UI state.
func (s *Server) uiPins() map[string]int {
	s.uiMu.Lock()
	b, _ := os.ReadFile(s.uiPath())
	s.uiMu.Unlock()
	var ui struct {
		Pins []struct{ Host, ID string } `json:"pins"`
	}
	_ = json.Unmarshal(b, &ui)
	out := map[string]int{}
	for i, p := range ui.Pins {
		if _, dup := out[p.Host+"|"+p.ID]; !dup {
			out[p.Host+"|"+p.ID] = i
		}
	}
	return out
}

// targets lists every session, with the terminal swarmroom can type into for each, in the
// sidebar's order: by host, each host's pinned sessions first (in pin order), then the rest by
// latest activity.
func (s *Server) targets() []sendTarget {
	aterms, held := s.agentTerms()
	pins := s.uiPins()
	local := s.terms.List()
	attach := map[string]string{} // host|session -> terminal of `claude attach`
	for _, t := range append(local, aterms...) {
		if t.Alive && t.Kind == "attach" && t.Session != "" {
			attach[t.Host+"|"+t.Session] = t.ID
		}
	}
	var out []sendTarget
	s.mu.Lock()
	for _, h := range s.allHosts() {
		snap := s.snaps[h.ID]
		ss := snap.Sessions
		if m := held[h.ID]; len(m) > 0 {
			ss = heldNames(withHeld(ss, m), aterms)
		}
		var hostOut []sendTarget
		pinAt := map[int]int{} // index in hostOut -> pin order
		for _, x := range ss {
			t := sendTarget{Host: h.ID, HostName: h.Name, ID: x.ID, Name: x.Name, Cwd: x.Cwd, UI: x.UI, Harness: x.Harness, Term: x.Held}
			conv := x.SessionID
			if x.Harness != "" {
				conv = x.Conversation
			}
			pin, pinned := pins[h.ID+"|"+conv]
			t.Pinned = pinned && conv != ""
			if t.Term == "" {
				t.Term = attach[h.ID+"|"+x.ID]
			}
			if !x.Running && t.Term == "" {
				continue // parked or finished: nothing to type into
			}
			if t.Pinned {
				pinAt[len(hostOut)] = pin
			}
			hostOut = append(hostOut, t)
		}
		// pinned first, in pin order; the rest keep the snapshot's order (latest activity first)
		idx := make([]int, len(hostOut))
		for i := range idx {
			idx[i] = i
		}
		sort.SliceStable(idx, func(a, b int) bool {
			pa, oka := pinAt[idx[a]]
			pb, okb := pinAt[idx[b]]
			if oka != okb {
				return oka
			}
			return oka && pa < pb
		})
		for _, i := range idx {
			out = append(out, hostOut[i])
		}
	}
	s.mu.Unlock()
	return out
}

func (s *Server) sendTargets(w http.ResponseWriter, r *http.Request) {
	out := s.targets()
	if out == nil {
		out = []sendTarget{}
	}
	writeJSON(w, out)
}

// pasteText wraps text as a bracketed paste, so the program takes it as pasted text (multi-line
// stays in the prompt box) and does not submit it. With newline it ends in a newline, which
// leaves the cursor on a fresh line for more typing.
func pasteText(text string, newline bool) []byte {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\x1b[201~", "") // the text cannot end the paste early
	text = strings.TrimRight(text, "\n")
	if newline {
		text += "\n"
	}
	return []byte("\x1b[200~" + text + "\x1b[201~")
}

func (s *Server) sendText(w http.ResponseWriter, r *http.Request) {
	var req struct{ Host, ID, Text string }
	if err := decode(r, &req); err != nil {
		fail(w, 400, err)
		return
	}
	if strings.TrimSpace(req.Text) == "" {
		fail(w, 400, errors.New("nothing to send"))
		return
	}
	var tgt *sendTarget
	for _, t := range s.targets() {
		if t.Host == req.Host && t.ID == req.ID {
			t := t
			tgt = &t
		}
	}
	if tgt == nil {
		fail(w, 404, errors.New("that session is gone"))
		return
	}
	if tgt.Term == "" {
		fail(w, 409, errors.New(tgt.Name+" runs outside swarmroom: open it in swarmroom first"))
		return
	}
	submit := s.cfg.Get().PadSendSubmits
	if err := s.typeInto(tgt.Term, pasteText(req.Text, !submit)); err != nil {
		fail(w, 500, err)
		return
	}
	if submit {
		// Enter on its own, a moment after the paste: a program that is still taking the paste
		// in would treat an Enter inside it as a newline
		time.Sleep(150 * time.Millisecond)
		if err := s.typeInto(tgt.Term, []byte("\r")); err != nil {
			fail(w, 500, err)
			return
		}
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// typeInto writes data to a terminal as if typed there.
func (s *Server) typeInto(id string, data []byte) error {
	if host, aid, ok := splitAgentID(id); ok {
		c := s.connectedAgent(host)
		if c == nil {
			return errors.New("swarmroom's agent on that host is not connected")
		}
		st, err := c.Attach(aid, 0, 0)
		if err != nil {
			return err
		}
		defer st.Close()
		_, err = st.Write(data)
		return err
	}
	t := s.terms.Get(id)
	if t == nil {
		return errors.New("no such terminal")
	}
	t.Write(data)
	return nil
}
