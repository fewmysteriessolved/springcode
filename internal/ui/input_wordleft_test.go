package ui

import (
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

var altLeft = tea.KeyMsg{Type: tea.KeyLeft, Alt: true}

// sendWithin runs updateTextarea on msg and fails if it does not return
// promptly: bubbles v1.0.0's wordLeft spins forever when only whitespace
// precedes the cursor.
func sendWithin(t *testing.T, value string, msg tea.Msg) (row, col int) {
	t.Helper()
	ta := newInput()
	ta.SetWidth(40)
	ta.SetValue(value)
	done := make(chan struct{})
	go func() {
		ta, _ = updateTextarea(ta, msg)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("word-backward on %q hung", value)
	}
	li := ta.LineInfo()
	return ta.Line(), li.StartColumn + li.ColumnOffset
}

func TestWordBackwardDoesNotHang(t *testing.T) {
	for _, v := range []string{"", "   ", "\n", "  \n  ", "\t\n\n "} {
		for _, msg := range []tea.Msg{altLeft, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'b'}, Alt: true}} {
			row, col := sendWithin(t, v, msg)
			if row != 0 || col != 0 {
				t.Errorf("%q: cursor at %d:%d, want 0:0", v, row, col)
			}
		}
	}
}

func TestWordBackwardStillMovesByWord(t *testing.T) {
	if row, col := sendWithin(t, "foo bar", altLeft); row != 0 || col != 4 {
		t.Errorf("cursor at %d:%d, want 0:4", row, col)
	}
	// Whitespace before the cursor but a word earlier: no guard, normal move.
	if row, col := sendWithin(t, "foo\n  ", altLeft); row != 0 || col != 0 {
		t.Errorf("cursor at %d:%d, want 0:0", row, col)
	}
	if row, col := sendWithin(t, "  foo", altLeft); row != 0 || col != 2 {
		t.Errorf("cursor at %d:%d, want 0:2", row, col)
	}
}
