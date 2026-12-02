package ui

import (
	"context"
	"errors"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fewmysteriessolved/springcode/internal/agent"
)

// compactDoneEvent ends a manual compaction's events, like TurnDoneEvent
// ends a turn's.
type compactDoneEvent struct{ err error }

// compactCmd is /compact. While a turn runs it waits for the turn to end.
func (a *app) compactCmd() tea.Cmd {
	switch {
	case a.compacting:
		a.note("already compacting")
		return nil
	case a.running:
		a.compactLater = true
		a.note("compact after this turn")
		return nil
	}
	return a.startCompact()
}

// startCompact runs the compaction off the loop as the app's activity:
// sends wait for it and esc cancels it.
func (a *app) startCompact() tea.Cmd {
	run := a.deps.Compact
	if run == nil {
		if a.deps.Agent == nil {
			a.note("nothing to compact yet")
			return nil
		}
		run = a.deps.Agent.Compact
	}
	a.running, a.cancelled, a.compacting = true, false, true
	ctx, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	a.events = make(chan agent.Event)
	out := a.events
	go func() {
		err := run(ctx, out)
		out <- compactDoneEvent{err: err}
	}()
	a.layout()
	return tea.Batch(a.wait(out), a.startSpin())
}

// onCompactDone ends a manual compaction.
func (a *app) onCompactDone(e compactDoneEvent) (tea.Model, tea.Cmd) {
	a.running, a.cancelled, a.compacting = false, false, false
	if a.cancel != nil {
		a.cancel()
		a.cancel = nil
	}
	if errors.Is(e.err, agent.ErrNothingToCompact) {
		a.note("nothing to compact yet")
	}
	a.chat.dropRunningCompact()
	var cmds []tea.Cmd
	if a.autoAfterComp {
		a.autoAfterComp = false
		cmds = append(cmds, a.startTurn(""))
	}
	a.layout()
	return a, tea.Batch(cmds...)
}
