package sections

import (
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/fewmysteriessolved/springcode/internal/tokens"
	"github.com/fewmysteriessolved/springcode/internal/ui/panel"
)

type agentsSection struct{}

func (agentsSection) ID() string    { return "agents" }
func (agentsSection) Title() string { return "Agents" }

// View lists the session's sub-agents: an icon for the state, the name and
// the state, then the model and the tokens on a dim line.
func (agentsSection) View(s panel.State, width int) string {
	if len(s.Agents) == 0 {
		return dim.Render("None")
	}
	var out []string
	for _, ag := range s.Agents {
		icon, style := AgentIcon(ag.State)
		right := truncRight(ag.State, max(width/2, 4))
		nameW := max(width-lipgloss.Width(right)-3, 1)
		out = append(out, spread(style.Render(icon+" ")+truncRight(ag.Name, nameW), dim.Render(right), width))
		out = append(out, dim.Render("  "+truncRight(ag.Model+" · "+tokens.Fmt(ag.Tokens)+" tok", width-2)))
	}
	return strings.Join(out, "\n")
}

// AgentIcon is the icon and its style for a sub-agent state.
func AgentIcon(state string) (string, lipgloss.Style) {
	switch {
	case state == "running":
		return "●", teal
	case state == "queued", state == "waiting for model", strings.HasPrefix(state, "retrying"):
		return "◐", highlight
	case state == "done":
		return "✓", teal
	case strings.HasPrefix(state, "failed"):
		return "✗", red
	}
	return "○", dim
}

func init() { panel.RegisterSection(agentsSection{}) }
