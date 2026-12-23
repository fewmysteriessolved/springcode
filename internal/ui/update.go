package ui

import (
	"context"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/tailscale/hujson"

	"github.com/fewmysteriessolved/springcode/internal/config"
)

const updateHint = "update available. /update to install"

// updateMsg is the result of a release check; tag is "" when none is newer.
type updateMsg struct {
	tag  string
	err  error
	auto bool // the check at start, which never interrupts
}

// updatedMsg is the result of installing tag.
type updatedMsg struct {
	tag string
	err error
}

// updateView is the open /update box.
type updateView struct {
	tag    string
	cancel bool // Cancel is selected
}

func (a *app) checkUpdate(auto bool) tea.Cmd {
	check := a.deps.CheckUpdate
	return func() tea.Msg {
		tag, err := check(context.Background())
		return updateMsg{tag, err, auto}
	}
}

// startUpdateCheck is the check at start, nil when it is turned off.
func (a *app) startUpdateCheck() tea.Cmd {
	if !a.deps.Spring.UpdateCheck || a.deps.CheckUpdate == nil {
		return nil
	}
	return a.checkUpdate(true)
}

// updateCmd is /update.
func (a *app) updateCmd() tea.Cmd {
	switch {
	case a.deps.CheckUpdate == nil:
		a.note("updates are not available")
	case a.updated != "":
		a.note(a.updated + " is installed: restart spring to use it")
	case a.updating:
		a.note("already checking or updating")
	default:
		a.updating = true
		return tea.Batch(a.setCopyNote("checking for updates…"), a.checkUpdate(false))
	}
	return nil
}

func (a *app) onUpdateMsg(m updateMsg) {
	if m.tag != "" && a.updated == "" {
		a.newVersion = m.tag
	}
	if !m.auto {
		a.updating = false
		switch {
		case m.err != nil:
			a.note("update check failed: " + oneLine(m.err.Error()))
		case m.tag == "":
			a.note("springcode " + a.deps.Version + " is the newest version")
		case a.perm == nil && a.dialogView() == "" && a.input.Value() == "":
			a.updv = &updateView{tag: m.tag}
		} // else the user went on with something: the hint is enough
	}
	a.layout()
}

func (a *app) onUpdateKey(m tea.KeyMsg) (tea.Model, tea.Cmd) {
	v := a.updv
	switch m.String() {
	case "up", "down", "left", "right", "tab":
		v.cancel = !v.cancel
	case "esc", "q", "n", "ctrl+c":
		a.updv = nil
	case "enter", "y":
		a.updv = nil
		if v.cancel && m.String() == "enter" {
			break
		}
		a.updating = true
		a.note("updating to " + v.tag + "…")
		install := a.deps.InstallUpdate
		return a, func() tea.Msg { return updatedMsg{v.tag, install(context.Background(), v.tag)} }
	}
	return a, nil
}

func (a *app) onUpdatedMsg(m updatedMsg) {
	a.updating = false
	if m.err != nil {
		a.note("update failed: " + oneLine(m.err.Error()))
	} else {
		a.updated, a.newVersion = m.tag, ""
		a.note("updated to " + m.tag + ": restart spring to use it")
	}
	a.layout()
}

func (a *app) updateViewBox() string {
	accent := lipgloss.NewStyle().Foreground(colAccent).Bold(true)
	update, cancel := accent.Render("> Update"), "  Cancel"
	if a.updv.cancel {
		update, cancel = "  Update", accent.Render("> Cancel")
	}
	return styleDialog.Render(strings.Join([]string{
		lipgloss.NewStyle().Foreground(colHighlight).Bold(true).Render("Update springcode?"),
		a.deps.Version + " → " + a.updv.tag, "",
		update, cancel, "",
		styleDim.Render("enter choose · esc cancel"),
	}, "\n"))
}

func (a *app) toggleUpdateCheck() tea.Cmd {
	on := !a.deps.Spring.UpdateCheck
	a.deps.Spring.UpdateCheck = on
	a.cfgv.msg = saveErr(a.saveSpring(func(v *hujson.Value) error { return config.SetPath(v, on, "updateCheck") }))
	return nil
}
