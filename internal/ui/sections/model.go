// Package sections holds the built-in sidebar sections. Each registers
// itself in init(); internal/ui blank-imports this package.
package sections

import (
	"github.com/charmbracelet/lipgloss"

	"github.com/fewmysteriessolved/springcode/internal/ui/panel"
)

// Palette mirrors internal/ui/theme.go (this package cannot import ui).
var (
	dim    = lipgloss.NewStyle().Foreground(lipgloss.Color("#8C86B8"))
	pink   = lipgloss.NewStyle().Foreground(lipgloss.Color("#FF80E3"))
	teal   = lipgloss.NewStyle().Foreground(lipgloss.Color("#45F7F5"))
	red    = lipgloss.NewStyle().Foreground(lipgloss.Color("#FF5F87"))
	cream  = lipgloss.NewStyle().Foreground(lipgloss.Color("#FFFDF5"))
	violet = "#6B50FF"
	pinkHx = "#FF80E3"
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
