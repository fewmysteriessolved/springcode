package sections

import (
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/fewmysteriessolved/springcode/internal/tokens"
	"github.com/fewmysteriessolved/springcode/internal/ui/panel"
)

type mcpSection struct{}

func (mcpSection) ID() string    { return "mcp" }
func (mcpSection) Title() string { return "MCPs" }

// View lists the configured servers with their state: a teal dot and the
// tool definitions' token cost when running, a honey half-dot while
// starting, a dim ring when off, and a red cross with the reason when failed.
func (mcpSection) View(s panel.State, width int) string {
	if len(s.MCPs) == 0 {
		return dim.Render("None")
	}
	var out []string
	for _, m := range s.MCPs {
		dot, style := MCPIcon(m.State)
		right := m.State
		if m.State == "running" {
			right += " · " + tokens.Fmt(s.Breakdown.ToolsBy[m.Name])
		}
		nameW := max(width-lipgloss.Width(right)-3, 1) // dot + space + the spread's gap
		out = append(out, spread(style.Render(dot+" ")+truncRight(m.Name, nameW), dim.Render(right), width))
		if m.State == "failed" && m.Reason != "" {
			out = append(out, dim.Render("  "+truncRight(m.Reason, width-2)))
		}
	}
	return strings.Join(out, "\n")
}

// MCPIcon is the icon and its style for a server state.
func MCPIcon(state string) (string, lipgloss.Style) {
	switch state {
	case "running":
		return "●", teal
	case "starting":
		return "◐", highlight
	case "failed":
		return "✗", red
	}
	return "○", dim
}

func init() { panel.RegisterSection(mcpSection{}) }
