package ui

import (
	"strings"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

const inputHeight = 3

// newInput builds the prompt box. Enter is handled by the app (send);
// shift+enter and alt+enter insert a newline.
func newInput() textarea.Model {
	ti := textarea.New()
	ti.Placeholder = "Ask springcode…  (enter sends, alt+enter newline)"
	ti.Prompt = ""
	ti.ShowLineNumbers = false
	ti.CharLimit = 0
	ti.SetHeight(inputHeight)
	ti.FocusedStyle.CursorLine = lipgloss.NewStyle()
	ti.FocusedStyle.Placeholder = styleDim
	ti.BlurredStyle.Placeholder = styleDim
	ti.KeyMap.InsertNewline = key.NewBinding(key.WithKeys("shift+enter", "alt+enter", "ctrl+j"))
	ti.Focus()
	return ti
}

// updateTextarea forwards msg to the prompt box, guarding against a
// bubbles v1.0.0 bug: textarea's wordLeft loops until it lands on a
// non-space rune, so word-backward (alt+left, alt+b) spins forever when
// only whitespace precedes the cursor. In that case the key just moves
// the cursor to the very start, which is where wordLeft would stop.
func updateTextarea(ta textarea.Model, msg tea.Msg) (textarea.Model, tea.Cmd) {
	if k, ok := msg.(tea.KeyMsg); ok && key.Matches(k, ta.KeyMap.WordBackward) && onlySpaceBeforeCursor(ta) {
		for ta.Line() > 0 {
			ta.CursorUp()
		}
		ta.CursorStart()
		return ta, nil
	}
	return ta.Update(msg)
}

// onlySpaceBeforeCursor reports whether every rune before the cursor is
// whitespace (true for an empty box).
func onlySpaceBeforeCursor(ta textarea.Model) bool {
	rows := strings.Split(ta.Value(), "\n")
	row := ta.Line()
	if row >= len(rows) {
		return false
	}
	li := ta.LineInfo()
	cur := []rune(rows[row])
	col := min(li.StartColumn+li.ColumnOffset, len(cur))
	before := strings.Join(rows[:row], "\n") + string(cur[:col])
	return strings.TrimSpace(before) == ""
}
