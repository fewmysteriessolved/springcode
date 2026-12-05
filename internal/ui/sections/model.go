// Package sections holds the built-in sidebar sections. Each registers
// itself in init(); internal/ui blank-imports this package.
package sections

import (
	"fmt"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/fewmysteriessolved/springcode/internal/ui/palette"
	"github.com/fewmysteriessolved/springcode/internal/ui/panel"
)

// Text styles of the applied theme; rebuildStyles (re)assigns them.
var dim, highlight, teal, red, cream lipgloss.Style

func init() {
	rebuildStyles()
	palette.OnChange(rebuildStyles)
}

// rebuildStyles recomputes the styles and gradients from the applied theme.
func rebuildStyles() {
	dim = lipgloss.NewStyle().Foreground(palette.Dim)
	highlight = lipgloss.NewStyle().Foreground(palette.Highlight)
	teal = lipgloss.NewStyle().Foreground(palette.Teal)
	red = lipgloss.NewStyle().Foreground(palette.Red)
	cream = lipgloss.NewStyle().Foreground(palette.Cream)
	logoStops = []string{palette.HighlightHex, palette.AccentHex, palette.SecondaryHex, palette.SiennaHex, palette.BorderHex}
	barStops = []string{palette.HighlightHex, palette.AccentHex, palette.SiennaHex}
}

// spread puts left and right on one line, right-aligned in width.
func spread(left, right string, width int) string {
	gap := width - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 1 {
		gap = 1
	}
	return left + spaces(gap) + right
}

func spaces(n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = ' '
	}
	return string(b)
}

type modelSection struct{}

func (modelSection) ID() string    { return "model" }
func (modelSection) Title() string { return "Model" }

func (modelSection) View(s panel.State, width int) string {
	out := cream.Render(s.ModelName) + "\n" + dim.Render(s.ProviderName)
	if s.Speed.Has {
		out += "\n" + dim.Render("last: "+fmtDur(s.Speed.Think)+tpsSuffix(s.Speed))
	}
	return out
}

// fmtDur is one decimal in seconds, or milliseconds under one second.
func fmtDur(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	return fmt.Sprintf("%.1fs", d.Seconds())
}

func tpsSuffix(sp panel.Speed) string {
	if sp.TokPerSec <= 0 {
		return ""
	}
	mark := ""
	if sp.Estimated {
		mark = "~"
	}
	return fmt.Sprintf(" · %s%.1f tok/s", mark, sp.TokPerSec)
}

func init() { panel.RegisterSection(modelSection{}) }
