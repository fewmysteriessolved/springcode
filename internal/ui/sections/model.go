// Package sections holds the built-in sidebar sections. Each registers
// itself in init(); internal/ui blank-imports this package.
package sections

import (
	"github.com/charmbracelet/lipgloss"

	"github.com/fewmysteriessolved/springcode/internal/ui/palette"
	"github.com/fewmysteriessolved/springcode/internal/ui/panel"
)

var (
	dim       = lipgloss.NewStyle().Foreground(palette.Dim)
	highlight = lipgloss.NewStyle().Foreground(palette.Highlight)
	teal      = lipgloss.NewStyle().Foreground(palette.Teal)
	red       = lipgloss.NewStyle().Foreground(palette.Red)
	cream     = lipgloss.NewStyle().Foreground(palette.Cream)
)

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
	return cream.Render(s.ModelName) + "\n" + dim.Render(s.ProviderName)
}

func init() { panel.RegisterSection(modelSection{}) }
