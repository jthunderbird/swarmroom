package server

import (
	"errors"
	"net/http"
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
}

// targets lists every session, with the terminal swarmroom can type into for each.
func (s *Server) targets() []sendTarget {
	aterms, held := s.agentTerms()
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
			ss = withHeld(ss, m)
		}
		for _, x := range ss {
			t := sendTarget{Host: h.ID, HostName: h.Name, ID: x.ID, Name: x.Name, Cwd: x.Cwd, UI: x.UI, Harness: x.Harness, Term: x.Held}
			if t.Term == "" {
				t.Term = attach[h.ID+"|"+x.ID]
			}
			if !x.Running && t.Term == "" {
				continue // parked or finished: nothing to type into
			}
			out = append(out, t)
		}
	}
	s.mu.Unlock()
	sort.SliceStable(out, func(i, j int) bool {
		if (out[i].Term != "") != (out[j].Term != "") {
			return out[i].Term != ""
		}
		return false
	})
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
