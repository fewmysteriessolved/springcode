package sections

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/fewmysteriessolved/springcode/internal/ui/panel"
)

// todoLines is the most lines the todo section takes, "+N more" included.
const todoLines = 10

type todoSection struct{}

func (todoSection) ID() string    { return "todo" }
func (todoSection) Title() string { return "Todo" }

// TodoMarker is the marker and style of a todo status.
func TodoMarker(status string) (string, lipgloss.Style) {
	switch status {
	case "completed":
		return "[x]", dim
	case "in_progress":
		return "[•]", highlight
	case "cancelled":
		return "[-]", dim
	}
	return "[ ]", lipgloss.NewStyle()
}

// View lists the session's todos, one per line, cut to the width. Nothing
// shows (the section is left out) while the list is empty.
func (todoSection) View(s panel.State, width int) string {
	if len(s.Todos) == 0 {
		return ""
	}
	shown := s.Todos
	if len(shown) > todoLines {
		shown = shown[:todoLines-1]
	}
	var rows []string
	for _, t := range shown {
		mark, style := TodoMarker(t.Status)
		text := truncRight(strings.Join(strings.Fields(t.Content), " "), max(width-lipgloss.Width(mark)-1, 1))
		rows = append(rows, style.Render(mark+" "+text))
	}
	if more := len(s.Todos) - len(shown); more > 0 {
		rows = append(rows, dim.Render(fmt.Sprintf("+%d more", more)))
	}
	return strings.Join(rows, "\n")
}

func init() { panel.RegisterSection(todoSection{}) }
