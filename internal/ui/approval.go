package ui

import (
	tea "github.com/charmbracelet/bubbletea"

	"github.com/fewmysteriessolved/springcode/internal/permission"
)

// approval is the mode shared by the main agent and every sub-agent; nil when
// there is none.
func (a *app) approval() *permission.Mode {
	if a.deps.Agent == nil {
		return nil
	}
	return a.deps.Agent.Rules.Mode()
}

func (a *app) manual() bool {
	m := a.approval()
	return m != nil && m.Manual()
}

// setManual switches to manual or auto mode, for this run only. It counts
// from the next call of each agent, also while they run; a prompt already
// showing stays until answered.
func (a *app) setManual(manual bool) tea.Cmd {
	m := a.approval()
	if m == nil {
		return nil
	}
	m.SetManual(manual)
	if manual {
		a.note("manual: asks before edits, commands and MCP tools")
	} else {
		a.note("auto: only your ask rules and .env files ask")
	}
	return nil
}
