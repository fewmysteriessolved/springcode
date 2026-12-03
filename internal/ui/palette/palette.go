// Package palette holds the warm orange/brown colours shared by internal/ui,
// internal/ui/panel and internal/ui/sections. It is a leaf package.
package palette

import "github.com/charmbracelet/lipgloss"

// Hex values.
const (
	AccentHex    = "#FF9233" // orange: mode pill, input border, assistant bar
	BorderHex    = "#6F4E37" // coffee: sidebar and dialog borders
	HighlightHex = "#FFC46B" // honey: context %, tool names, logo tag
	SecondaryHex = "#E0651F" // burnt orange
	SiennaHex    = "#A0522D" // user message bar
	DimHex       = "#A8998A" // warm grey
	CreamHex     = "#FFFDF5"
	InkHex       = "#181736"
	TealHex      = "#45F7F5" // diff additions
	RedHex       = "#FF5F87" // diff removals, errors
	PanelHex     = "#2A2520" // tool output background
)

// Colours.
var (
	Accent    = lipgloss.Color(AccentHex)
	Border    = lipgloss.Color(BorderHex)
	Highlight = lipgloss.Color(HighlightHex)
	Secondary = lipgloss.Color(SecondaryHex)
	Sienna    = lipgloss.Color(SiennaHex)
	Dim       = lipgloss.Color(DimHex)
	Cream     = lipgloss.Color(CreamHex)
	Ink       = lipgloss.Color(InkHex)
	Teal      = lipgloss.Color(TealHex)
	Red       = lipgloss.Color(RedHex)
	Panel     = lipgloss.Color(PanelHex)
)
