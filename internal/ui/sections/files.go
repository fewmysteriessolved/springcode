package sections

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/fewmysteriessolved/springcode/internal/ui/panel"
)

type filesSection struct{}

func (filesSection) ID() string    { return "files" }
func (filesSection) Title() string { return "Modified files" }

func (filesSection) View(s panel.State, width int) string {
	if s.FilesPending {
		return dim.Render("preparing snapshot…")
	}
	if s.FilesErr != nil {
		return dim.Width(width).Render(s.FilesErr.Error())
	}
	if len(s.Files) == 0 {
		return dim.Render("no changes yet")
	}
	rows := make([]string, len(s.Files))
	for i, f := range s.Files {
		stat := teal.Render(fmt.Sprintf("+%d", f.Added)) + " " + red.Render(fmt.Sprintf("-%d", f.Removed))
		rows[i] = spread(truncLeft(f.Path, width-lipgloss.Width(stat)-1), stat, width)
	}
	return strings.Join(rows, "\n")
}

// truncLeft keeps the tail of p within n cells, marking the cut with "…".
func truncLeft(p string, n int) string {
	r := []rune(p)
	if len(r) <= n {
		return p
	}
	if n < 2 {
		return "…"
	}
	return "…" + string(r[len(r)-(n-1):])
}

func init() { panel.RegisterSection(filesSection{}) }
