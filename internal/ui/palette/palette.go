// Package palette holds the switchable colour themes (Spring, Meta, Crush)
// shared by internal/ui, internal/ui/panel and internal/ui/sections. It is a
// leaf package. Apply swaps the active theme and runs the registered hooks so
// dependants can rebuild their styles.
package palette

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// Theme is one named set of hex colours.
type Theme struct {
	Name, Accent, Border, Highlight, Secondary, Sienna, Dim, Cream, Ink, Teal, Red, Panel string
}

// Themes lists the built-in themes; the first is the default.
var Themes = []Theme{
	{
		Name: "spring", Accent: "#FF9233", Border: "#6F4E37", Highlight: "#FFC46B",
		Secondary: "#E0651F", Sienna: "#A0522D", Dim: "#A8998A", Cream: "#FFFDF5",
		Ink: "#181736", Teal: "#45F7F5", Red: "#FF5F87", Panel: "#2A2520",
	},
	{
		Name: "meta", Accent: "#0082FB", Border: "#1C3A63", Highlight: "#66B8FF",
		Secondary: "#0064E0", Sienna: "#0047A8", Dim: "#8A99AD", Cream: "#F5FAFF",
		Ink: "#181736", Teal: "#45F7F5", Red: "#FF5F87", Panel: "#1A2230",
	},
	{
		Name: "crush", Accent: "#6B50FF", Border: "#3A3943", Highlight: "#FF60FF",
		Secondary: "#8B75FF", Sienna: "#4A30D9", Dim: "#858392", Cream: "#FFFAF1",
		Ink: "#201F26", Teal: "#00FFB2", Red: "#FF577D", Panel: "#201F26",
	},
}

// Hex values of the applied theme.
var (
	AccentHex    string // mode pill, input border, assistant bar
	BorderHex    string // sidebar and dialog borders
	HighlightHex string // context %, tool names, logo tag
	SecondaryHex string
	SiennaHex    string // user message bar
	DimHex       string
	CreamHex     string // user text
	InkHex       string
	TealHex      string // diff additions
	RedHex       string // diff removals, errors
	PanelHex     string // tool output background
)

// Colours of the applied theme.
var (
	Accent    lipgloss.Color
	Border    lipgloss.Color
	Highlight lipgloss.Color
	Secondary lipgloss.Color
	Sienna    lipgloss.Color
	Dim       lipgloss.Color
	Cream     lipgloss.Color
	Ink       lipgloss.Color
	Teal      lipgloss.Color
	Red       lipgloss.Color
	Panel     lipgloss.Color
)

var (
	current string
	hooks   []func()
)

func init() { set(Themes[0]) }

// Lookup finds a theme by name, ignoring case.
func Lookup(name string) (Theme, bool) {
	for _, t := range Themes {
		if strings.EqualFold(t.Name, name) {
			return t, true
		}
	}
	return Theme{}, false
}

// Current returns the name of the applied theme.
func Current() string { return current }

// OnChange registers a hook that runs after every Apply, in registration order.
func OnChange(f func()) { hooks = append(hooks, f) }

// Apply makes t the active theme and runs every OnChange hook.
func Apply(t Theme) {
	set(t)
	for _, f := range hooks {
		f()
	}
}

func set(t Theme) {
	current = t.Name
	AccentHex, BorderHex, HighlightHex, SecondaryHex = t.Accent, t.Border, t.Highlight, t.Secondary
	SiennaHex, DimHex, CreamHex, InkHex = t.Sienna, t.Dim, t.Cream, t.Ink
	TealHex, RedHex, PanelHex = t.Teal, t.Red, t.Panel
	Accent, Border, Highlight, Secondary = lipgloss.Color(AccentHex), lipgloss.Color(BorderHex), lipgloss.Color(HighlightHex), lipgloss.Color(SecondaryHex)
	Sienna, Dim, Cream, Ink = lipgloss.Color(SiennaHex), lipgloss.Color(DimHex), lipgloss.Color(CreamHex), lipgloss.Color(InkHex)
	Teal, Red, Panel = lipgloss.Color(TealHex), lipgloss.Color(RedHex), lipgloss.Color(PanelHex)
}
