// Package ui is the Bubble Tea front end: chat, input and (later) sidebar.
package ui

import (
	"github.com/charmbracelet/lipgloss"

	"github.com/fewmysteriessolved/springcode/internal/ui/palette"
)

// Palette (see internal/ui/palette).
var (
	colAccent    = palette.Accent
	colBorder    = palette.Border
	colHighlight = palette.Highlight
	colSienna    = palette.Sienna
	colTeal      = palette.Teal
	colCream     = palette.Cream
	colInk       = palette.Ink
	colDim       = palette.Dim
	colRed       = palette.Red
)

var (
	styleDim      = lipgloss.NewStyle().Foreground(colDim)
	styleSpin     = lipgloss.NewStyle().Foreground(colAccent)
	styleToolName = lipgloss.NewStyle().Foreground(colHighlight)
	styleErr      = lipgloss.NewStyle().Foreground(colRed)
	styleAdd      = lipgloss.NewStyle().Foreground(colTeal)
	styleDel      = lipgloss.NewStyle().Foreground(colRed)
	styleHunk     = lipgloss.NewStyle().Foreground(colDim)
	styleUserText = lipgloss.NewStyle().Foreground(colCream)
	styleOK       = lipgloss.NewStyle().Foreground(colTeal)
	styleOutput   = lipgloss.NewStyle().Background(palette.Panel).Foreground(colDim)
	styleInputBox = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colAccent).
			Padding(0, 1)
)

// codeSpanColor colours an inline `code` span (a pointer, as glamour wants).
var codeSpanColor = palette.HighlightHex

// bar prefixes every line of s with a coloured left bar.
func bar(s string, c lipgloss.Color) string {
	b := lipgloss.NewStyle().Foreground(c).Render("▌ ")
	lines := splitLines(s)
	for i, l := range lines {
		lines[i] = b + l
	}
	return joinLines(lines)
}
