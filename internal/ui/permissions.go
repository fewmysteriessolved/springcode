package ui

import (
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/fewmysteriessolved/springcode/internal/permission"
)

// permissionsView is the open /permissions box.
type permissionsView struct {
	sel int
	msg string
}

const permissionsEmpty = "no saved answers in this project"

func (a *app) openPermissions() {
	a.mcpv, a.cfgv, a.dlg, a.menu, a.skv = nil, nil, nil, nil, nil
	a.pmv = &permissionsView{}
}

// savedAnswers are the project's saved answers, newest first.
func (a *app) savedAnswers() []permission.Rule {
	if a.deps.Saved == nil {
		return nil
	}
	rules := a.deps.Saved.Rules()
	slices.Reverse(rules)
	return rules
}

func (a *app) onPermissionsKey(m tea.KeyMsg) (tea.Model, tea.Cmd) {
	v := a.pmv
	rules := a.savedAnswers()
	n := len(rules)
	v.sel = max(min(v.sel, n-1), 0)
	switch m.String() {
	case "esc", "q", "ctrl+c":
		a.pmv = nil
	case "up":
		if n > 0 {
			v.sel = (v.sel + n - 1) % n
		}
	case "down":
		if n > 0 {
			v.sel = (v.sel + 1) % n
		}
	case "d":
		if n == 0 {
			break
		}
		v.msg = ""
		if err := a.deps.Saved.Remove(rules[v.sel]); err != nil {
			v.msg = "✗ not removed: " + oneLine(err.Error())
		}
	}
	return a, nil
}

func (a *app) permissionsViewBox() string {
	v := a.pmv
	w, h := a.dialogSize()
	rows := []string{lipgloss.NewStyle().Foreground(colHighlight).Bold(true).Render("Saved always answers"), ""}
	rules := a.savedAnswers()
	if len(rules) == 0 {
		rows = append(rows, styleDim.Render(permissionsEmpty))
	}
	sel := max(min(v.sel, len(rules)-1), 0)
	shown := max(h-len(rows)-3, 1)
	start := max(min(sel-shown+1, len(rules)-shown), 0)
	for i := start; i < min(start+shown, len(rules)); i++ {
		text := truncate(printable(rules[i].Resource), w-2)
		cursor := "  "
		if i == sel {
			cursor = lipgloss.NewStyle().Foreground(colAccent).Render("> ")
			text = lipgloss.NewStyle().Foreground(colAccent).Bold(true).Render(text)
		}
		rows = append(rows, cursor+text)
	}
	rows = append(rows, "")
	if v.msg != "" {
		rows = append(rows, truncate(v.msg, w))
	}
	rows = append(rows, styleDim.Render("d remove · esc close"))
	return styleDialog.Width(w + 6).Render(strings.Join(rows, "\n"))
}
