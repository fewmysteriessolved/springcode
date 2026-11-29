package sections

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/fewmysteriessolved/springcode/internal/ui/panel"
)

type mcpSection struct{}

func (mcpSection) ID() string    { return "mcp" }
func (mcpSection) Title() string { return "MCPs" }

// View lists the configured servers: a teal dot for connected, a dim ring for
// switched off, and a red cross with the reason for a failed connection.
func (mcpSection) View(s panel.State, width int) string {
	if len(s.MCPs) == 0 {
		return dim.Render("None")
	}
	var out []string
	for _, m := range s.MCPs {
		var dotStyle lipgloss.Style
		var dot, right string
		switch {
		case !m.Enabled:
			dot, right = "○", "off"
			dotStyle = dim
		case !m.Connected:
			dot = "✗"
			dotStyle = red
		default:
			dot, right = "●", fmt.Sprintf("%s · %d tools", m.Kind, m.Tools)
			dotStyle = teal
		}
		nameW := width - lipgloss.Width(right) - 3 // dot + space + the spread's gap
		if nameW < 1 {
			nameW = 1
		}
		out = append(out, spread(dotStyle.Render(dot+" ")+truncLeft(m.Name, nameW), right, width))
		if !m.Enabled || m.Connected {
			continue
		}
		if m.Err != "" {
			out = append(out, dim.Width(width).Render("  "+m.Err))
		}
	}
	return strings.Join(out, "\n")
}

func init() { panel.RegisterSection(mcpSection{}) }
