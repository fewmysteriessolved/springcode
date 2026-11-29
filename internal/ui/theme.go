// Package ui is the Bubble Tea front end: chat, input and (later) sidebar.
package ui

import "github.com/charmbracelet/lipgloss"

// Palette.
var (
	colViolet  = lipgloss.Color("#6B50FF")
	colDeep    = lipgloss.Color("#4A30D9")
	colPink    = lipgloss.Color("#FF80E3")
	colMagenta = lipgloss.Color("#B84FF6")
	colTeal    = lipgloss.Color("#45F7F5")
	colCream   = lipgloss.Color("#FFFDF5")
	colInk     = lipgloss.Color("#181736")
	colYellow  = lipgloss.Color("#FFD866")
	colDim     = lipgloss.Color("#8C86B8")
	colRed     = lipgloss.Color("#FF5F87")
)

var (
	styleDim      = lipgloss.NewStyle().Foreground(colDim)
	styleToolName = lipgloss.NewStyle().Foreground(colYellow)
	styleErr      = lipgloss.NewStyle().Foreground(colRed)
	styleAdd      = lipgloss.NewStyle().Foreground(colTeal)
	styleDel      = lipgloss.NewStyle().Foreground(colRed)
	styleHunk     = lipgloss.NewStyle().Foreground(colDim)
	styleUserText = lipgloss.NewStyle().Foreground(colCream)
	styleInputBox = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colViolet).
			Padding(0, 1)
)

// bar prefixes every line of s with a coloured left bar.
func bar(s string, c lipgloss.Color) string {
	b := lipgloss.NewStyle().Foreground(c).Render("▌ ")
	lines := splitLines(s)
	for i, l := range lines {
		lines[i] = b + l
	}
	return joinLines(lines)
}
