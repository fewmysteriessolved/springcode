package ui

import (
	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textarea"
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
