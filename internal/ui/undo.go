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
	out, quit := a.events, a.quitCh
	go func() {
		err := run(ctx, out)
		select {
		case out <- compactDoneEvent{err: err}:
		case <-quit: // nobody reads any more
		}
	}()
	a.layout()
	return tea.Batch(a.wait(out), a.startSpin())
}

// endActivity is what ends a turn or a manual compaction alike: the
// agent is idle, so what waited for it is handed over (mode, rule changes,
// skills). It returns the commands that follow.
func (a *app) endActivity() []tea.Cmd {
	a.autoPending = false
	a.subCalls = nil // a call cancelled before its end never gets a row
	a.running, a.cancelled, a.compacting = false, false, false
	if a.cancel != nil {
		a.cancel()
		a.cancel = nil
	}
	a.dropParentPerms()
	modeCmd := a.applyMode()
	a.applyPendingRules()
	if a.skillsDirty {
		a.applySkills()
	}
	a.refresh()
	return []tea.Cmd{a.refreshFiles(), modeCmd}
}

// onCompactDone ends a manual compaction. A model-launched sub-agent that
// finished meanwhile (or during the turn before a queued compaction) is
// answered now, unless the user stopped.
func (a *app) onCompactDone(e compactDoneEvent) (tea.Model, tea.Cmd) {
	auto := (a.autoAfterComp || a.autoPending) && !a.cancelled && !a.stopped
	a.autoAfterComp = false
	cmds := a.endActivity()
	if errors.Is(e.err, agent.ErrNothingToCompact) {
		a.note("nothing to compact yet")
	}
	a.chat.dropRunningCompact()
	if auto {
		cmds = append(cmds, a.startTurn(""))
	}
	a.layout()
	return a, tea.Batch(cmds...)
}
