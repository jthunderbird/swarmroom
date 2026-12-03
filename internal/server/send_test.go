package server

import "testing"

func TestPasteText(t *testing.T) {
	if got := string(pasteText("hi\r\nthere\n\n", true)); got != "\x1b[200~hi\nthere\n\x1b[201~" {
		t.Errorf("with newline: %q", got)
	}
	if got := string(pasteText("hi\x1b[201~\n", false)); got != "\x1b[200~hi\x1b[201~" {
		t.Errorf("without newline: %q", got)
	}
}
