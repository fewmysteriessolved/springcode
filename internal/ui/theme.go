// Package ui is the Bubble Tea front end: chat, input and (later) sidebar.
package ui

import (
	"github.com/charmbracelet/lipgloss"

	"github.com/fewmysteriessolved/springcode/internal/ui/palette"
)

// Colours and styles built from the applied palette theme; rebuildStyles
// (re)assigns them, once at init and again on every palette.Apply.
var (
	colAccent    lipgloss.Color
	colBorder    lipgloss.Color
	colHighlight lipgloss.Color
	colSienna    lipgloss.Color
	colTeal      lipgloss.Color
	colCream     lipgloss.Color
	colInk       lipgloss.Color
	colDim       lipgloss.Color
	colRed       lipgloss.Color

	styleDim      lipgloss.Style
	styleSpin     lipgloss.Style
	styleToolName lipgloss.Style
	styleErr      lipgloss.Style
	styleAdd      lipgloss.Style
	styleDel      lipgloss.Style
	styleHunk     lipgloss.Style
	styleUserText lipgloss.Style
	styleOK       lipgloss.Style
	styleOutput   lipgloss.Style
	styleInputBox lipgloss.Style
)

// codeSpanColor colours an inline `code` span (a pointer, as glamour wants).
// rebuildStyles reassigns it; glamour reads it when a render starts.
var codeSpanColor string

func init() {
	rebuildStyles()
	palette.OnChange(rebuildStyles)
}

// rebuildStyles recomputes every package-level colour and style from the
// applied palette theme.
func rebuildStyles() {
	colAccent, colBorder, colHighlight = palette.Accent, palette.Border, palette.Highlight
	colSienna, colTeal, colCream = palette.Sienna, palette.Teal, palette.Cream
	colInk, colDim, colRed = palette.Ink, palette.Dim, palette.Red

	styleDim = lipgloss.NewStyle().Foreground(colDim)
	styleSpin = lipgloss.NewStyle().Foreground(colAccent)
	styleToolName = lipgloss.NewStyle().Foreground(colHighlight)
	styleErr = lipgloss.NewStyle().Foreground(colRed)
	styleAdd = lipgloss.NewStyle().Foreground(colTeal)
	styleDel = lipgloss.NewStyle().Foreground(colRed)
	styleHunk = lipgloss.NewStyle().Foreground(colDim)
	styleUserText = lipgloss.NewStyle().Foreground(colCream)
	styleOK = lipgloss.NewStyle().Foreground(colTeal)
	styleOutput = lipgloss.NewStyle().Background(palette.Panel).Foreground(colDim)
	styleInputBox = lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(colAccent).
		Padding(0, 1)
	styleDialog = lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(colBorder).
		Padding(1, 2)
	stylePermBox = lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(colBorder).
		Padding(0, 1)

	codeSpanColor = palette.HighlightHex
	calendarShades = []lipgloss.Color{palette.Dim, palette.Sienna, palette.Secondary, palette.Accent, palette.Highlight}
}

// bar prefixes every line of s with a coloured left bar.
func bar(s string, c lipgloss.Color) string {
	b := lipgloss.NewStyle().Foreground(c).Render("▌ ")
	lines := splitLines(s)
	for i, l := range lines {
		lines[i] = b + l
	}
	return joinLines(lines)
}
