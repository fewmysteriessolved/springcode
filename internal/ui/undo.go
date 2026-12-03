package ui

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/session"
	"github.com/fewmysteriessolved/springcode/internal/snapshot"
)

// compactDoneEvent ends a manual compaction's events, like TurnDoneEvent
// ends a turn's.
type compactDoneEvent struct{ err error }

// compactCmd is /compact. While a turn runs it waits for the turn to end.
func (a *app) compactCmd() tea.Cmd {
	switch {
	case a.restoring:
		a.note("busy: restoring files")
		return nil
	case a.opPending():
		a.note(pendingText)
		return nil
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
	cmds := []tea.Cmd{a.refreshFiles(), modeCmd}
	if kind := a.afterIdle; kind != "" {
		// /undo or /redo typed while this ran: the activity has ended (its
		// closing snapshot is written), so the files can go back now.
		a.afterIdle = ""
		cmds = append(cmds, a.startOp(kind))
	}
	return cmds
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

// ---- /undo and /redo ----

const (
	opUndo = "undo"
	opRedo = "redo"

	// pendingText is said, on opening a session and whenever work is
	// refused, while an undo or redo has not finished its files.
	pendingText = "the last undo or redo may be incomplete: /redo brings the files back"
)

// opPending reports an undo or redo whose files are not all restored.
func (a *app) opPending() bool {
	ag := a.deps.Agent
	if ag == nil || ag.Session == nil {
		return false
	}
	_, _, ok := ag.Session.PendingOp()
	return ok
}

// opDoneMsg is what an undo or redo did, sent back from its command.
type opDoneMsg struct {
	session *session.Session
	kind    string
	refused string // a note: nothing was done
	err     error  // the session could not be written
	from    int    // the step undone or redone
	text    string // undo: the step's text, for the input
	files   []string
	failed  []string // "not restored: <path> (<reason>)" lines
	extra   []string
}

// undoInput remembers what an undo put in the input, so redo can take it
// out again, but only while it is still exactly that.
type undoInput struct {
	from          int
	before, after string
}

func (a *app) undoCmd() tea.Cmd { return a.opCmd(opUndo) }
func (a *app) redoCmd() tea.Cmd { return a.opCmd(opRedo) }

// opCmd is /undo or /redo. While a turn or a compaction runs it stops that
// first and goes on when it has ended.
func (a *app) opCmd(kind string) tea.Cmd {
	ag := a.deps.Agent
	switch {
	case a.restoring:
		a.note("busy: restoring files")
		return nil
	case ag == nil || ag.Session == nil:
		a.note("nothing to " + kind)
		return nil
	case a.subsWorking():
		a.note("sub-agents are still working: wait or press esc first")
		return nil
	case a.jobsRunning():
		a.note("background shell jobs are still running: stop them with /shells first")
		return nil
	case a.afterIdle != "":
		a.note("busy: " + a.afterIdle + " waits for the turn to end")
		return nil
	case kind == opUndo && a.opPending():
		a.note(pendingText)
		return nil
	}
	if !a.opPossible(kind) {
		return nil
	}
	if a.running {
		a.afterIdle = kind
		a.compactLater, a.autoAfterComp = false, false
		if a.cancelled {
			return nil
		}
		return a.cancelTurn()
	}
	return a.startOp(kind)
}

// opPossible notes why there is nothing to undo or redo.
func (a *app) opPossible(kind string) bool {
	sess := a.deps.Agent.Session
	if kind == opUndo {
		if len(sess.Steps()) == 0 {
			a.note("nothing to undo")
			return false
		}
		return true
	}
	u, ok := sess.PeekRedo()
	if k, pu, pending := sess.PendingOp(); pending && k == opRedo {
		// An unfinished redo is retried: its files go back to its Saved.
		u, ok = pu, true
	}
	switch {
	case !ok:
		a.note("nothing to redo")
		return false
	case a.tracker == nil && len(u.Files) > 0:
		a.note("snapshots are off: can't bring the files back")
		return false
	}
	return true
}

// startOp runs the undo or redo off the loop: the snapshots, the marker, the
// files. Until it is done sends, /undo, /redo and /compact wait.
func (a *app) startOp(kind string) tea.Cmd {
	ag := a.deps.Agent
	if ag == nil || ag.Session == nil || a.restoring {
		return nil
	}
	if a.subsWorking() { // one started while the turn was stopping
		a.note("sub-agents are still working: wait or press esc first")
		return nil
	}
	if kind == opUndo && a.opPending() {
		a.note(pendingText)
		return nil
	}
	if !a.opPossible(kind) {
		return nil
	}
	sess, tr := ag.Session, a.tracker
	a.restoring = true
	if kind == opRedo {
		return func() tea.Msg { m := runRedo(sess, tr); m.session = sess; return m }
	}
	steps := sess.Steps()
	last := steps[len(steps)-1]
	return func() tea.Msg { m := runUndo(sess, tr, last); m.session = sess; return m }
}

// byBefore orders a step's snapshots by when their Before was taken, the
// oldest first, so that per file the oldest Before wins even when
// overlapping snapshots (a sub-agent's and the main agent's) were recorded
// in another order. Records without the time (old files) keep file order,
// and so do all of them when any lacks it.
func byBefore(snaps []session.Snap) []session.Snap {
	out := append([]session.Snap(nil), snaps...)
	for _, s := range out {
		if s.Seq <= 0 || s.At <= 0 {
			return out
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].At != out[j].At {
			return out[i].At < out[j].At
		}
		return out[i].Seq < out[j].Seq
	})
	return out
}

func stepInputText(s session.Step) string {
	if s.Agent != "" {
		return s.Agent + " " + s.Text
	}
	return s.Text
}

// reasonOf is an error as one line.
func reasonOf(err error) string { return oneLine(err.Error()) }

// runUndo takes the step back: the files of every snapshot of the step go to
// the earliest Before that has them, after the current tree is saved. It runs
// off the UI loop and touches no UI state.
func runUndo(sess *session.Session, tr *snapshot.Tracker, last session.Step) opDoneMsg {
	lease, err := sess.LockRecovery()
	if err != nil {
		return opDoneMsg{kind: opUndo, err: err}
	}
	defer lease.Close()
	res := opDoneMsg{kind: opUndo, from: last.N, text: stepInputText(last)}
	var snaps []session.Snap
	plan := sess.Snaps()
	if sess.Step() != last.N || sess.UndoPending() {
		return opDoneMsg{kind: opUndo, refused: "step changed; retry undo"}
	}
	for _, s := range plan {
		if s.Step == last.N {
			snaps = append(snaps, s)
		}
	}
	want := map[string]string{} // root-relative path -> tree to restore it from
	switch {
	case tr == nil:
		res.extra = append(res.extra, "snapshots are off: messages only")
	case len(snaps) == 0:
		res.extra = append(res.extra, "messages only: no snapshots for this step")
	default:
		gone := false
		for _, s := range byBefore(snaps) {
			if s.Before == "" || s.After == "" {
				continue
			}
			files, err := tr.Changed(s.Before, s.After)
			if err != nil {
				gone = true
				continue
			}
			for _, p := range files {
				if _, ok := want[p]; !ok {
					want[p] = s.Before
				}
			}
		}
		if gone {
			res.extra = append(res.extra, "files not restored: snapshot no longer available")
		}
	}
	u := session.Undone{From: last.N}
	if len(want) > 0 {
		saved, err := tr.Take(context.Background(), "undo")
		if err != nil {
			return opDoneMsg{kind: opUndo, refused: "can't save the current files: " + reasonOf(err) + "; nothing was undone"}
		}
		u.Saved = saved
		for p := range want {
			u.Files = append(u.Files, p)
		}
		sort.Strings(u.Files)
	}
	if err := sess.UndoLatest(u, plan); err != nil {
		return opDoneMsg{kind: opUndo, err: err}
	}
	restoreAndFinish(sess, tr, want, &res)
	return res
}

// runRedo brings back the latest undo: the files it touched go back to the
// tree saved before it restored them.
func runRedo(sess *session.Session, tr *snapshot.Tracker) opDoneMsg {
	lease, err := sess.LockRecovery()
	if err != nil {
		return opDoneMsg{kind: opRedo, err: err}
	}
	defer lease.Close()
	res := opDoneMsg{kind: opRedo}
	var u session.Undone
	if k, pu, pending := sess.PendingOp(); pending && k == opRedo {
		// The last redo did not finish (killed, or a file failed): it is
		// not redone again, its files are restored once more.
		u = pu
	} else {
		var ok bool
		var err error
		u, ok, err = sess.Redo()
		switch {
		case err != nil:
			return opDoneMsg{kind: opRedo, err: err}
		case !ok:
			return opDoneMsg{kind: opRedo, refused: "nothing to redo"}
		}
	}
	res.from = u.From
	want := map[string]string{}
	if u.Saved != "" {
		for _, p := range u.Files {
			want[p] = u.Saved
		}
	}
	restoreAndFinish(sess, tr, want, &res)
	return res
}

// restoreAndFinish restores want and writes the finish line when every file
// went back. A failure leaves the marker, so /redo (or /undo) can finish it.
func restoreAndFinish(sess *session.Session, tr *snapshot.Tracker, want map[string]string, res *opDoneMsg) {
	display := func(p string) string {
		if tr != nil {
			return tr.DisplayPath(p)
		}
		return p
	}
	failed := map[string]error{}
	if tr == nil {
		for p := range want {
			failed[p] = fmt.Errorf("snapshots are unavailable; recovery remains unfinished")
		}
	}
	if len(want) > 0 && tr != nil {
		errs, err := tr.Restore(context.Background(), want)
		for p, e := range errs {
			failed[p] = e
		}
		if err != nil && len(errs) == 0 {
			for p := range want {
				failed[p] = err
			}
		}
	}
	var paths []string
	for p := range want {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		if e, bad := failed[p]; bad {
			res.failed = append(res.failed, fmt.Sprintf("not restored: %s (%s)", display(p), reasonOf(e)))
		} else {
			res.files = append(res.files, display(p))
		}
	}
	if len(failed) == 0 {
		if err := sess.FinishUndo(); err != nil {
			res.extra = append(res.extra, "✗ "+reasonOf(err))
		}
	}
}

// onOpDone shows an undo or redo that ended: the chat is rebuilt from the
// session, the step's text goes into the input (or leaves it).
func (a *app) onOpDone(m opDoneMsg) (tea.Model, tea.Cmd) {
	if m.session != nil && (a.deps.Agent == nil || a.deps.Agent.Session != m.session) {
		return a, nil
	}
	a.restoring = false
	var cmds []tea.Cmd
	switch {
	case m.refused != "":
		a.note(m.refused)
	case m.err != nil:
		a.note("✗ " + reasonOf(m.err))
	default:
		a.rebuildChat()
		a.chat.items = append(a.chat.items, undoRow(m))
		a.moveInput(m)
		a.layout()
		cmds = append(cmds, a.refreshFiles())
	}
	if a.autoPending && !a.stopped && !a.running {
		a.autoPending = false
		cmds = append(cmds, a.startTurn(""))
	}
	return a, tea.Batch(cmds...)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// undoRow is the row for a finished undo or redo.
func undoRow(m opDoneMsg) *item {
	verb := "undone"
	if m.kind == opRedo {
		verb = "redone"
	}
	it := &item{kind: itemUndo, files: m.files}
	switch {
	case len(m.files) > 0:
		it.text = verb + ": " + plural(len(m.files), "file", "files") + " restored"
	case len(m.failed) > 0:
		it.text = verb + ": no files restored"
	default:
		it.text = verb + ": messages only (no file changes)"
	}
	it.lines = append(append([]string(nil), m.extra...), m.failed...)
	return it
}

// moveInput puts an undone step's text in the input, below a draft that is
// already there; a redo takes it out again when the input is still exactly
// what the undo made.
func (a *app) moveInput(m opDoneMsg) {
	if m.kind == opUndo {
		before := a.input.Value()
		after := m.text
		if strings.TrimSpace(before) != "" {
			after = before + "\n\n" + m.text
		}
		a.input.SetValue(after)
		a.undoInputs = append(a.undoInputs, undoInput{from: m.from, before: before, after: a.input.Value()})
		a.slashOff, a.slashSel, a.atOff, a.atSel = "", 0, "", 0
		return
	}
	for i := len(a.undoInputs) - 1; i >= 0; i-- {
		if u := a.undoInputs[i]; u.from == m.from {
			a.undoInputs = a.undoInputs[:i]
			if a.input.Value() == u.after {
				a.input.SetValue(u.before)
			}
			return
		}
	}
}

// rebuildChat redraws the transcript from the session, with the sub-agent
// rows of the steps that are not undone.
func (a *app) rebuildChat() {
	a.showSession()
	ag := a.deps.Agent
	var ps []agentPlacement
	for _, s := range a.subOrder {
		if s.step > 0 && !ag.Session.StepVisible(s.step) {
			continue
		}
		it := a.subs[s.id]
		if it == nil {
			continue
		}
		ps = append(ps, agentPlacement{s.callID, it})
	}
	a.chat.placeAgentsInOrder(ps)
}

// pendingNote says once, on opening a session, that its last undo or redo
// did not finish. Nothing is done about it.
func (a *app) pendingNote() {
	ag := a.deps.Agent
	if ag == nil || ag.Session == nil {
		return
	}
	if _, _, ok := ag.Session.PendingOp(); !ok {
		return
	}
	a.chat.items = append(a.chat.items, &item{kind: itemNote, text: pendingText})
}

// beforeNewWork is what a typed message or an @ launch needs first. It
// reports false (with a note) when the send must wait; otherwise pending
// undos are made final, unless an undo or redo is incomplete: /redo has to
// bring its files back first.
func (a *app) beforeNewWork(at bool) bool {
	if a.restoring {
		a.note("busy: restoring files")
		return false
	}
	ag := a.deps.Agent
	if ag == nil || ag.Session == nil {
		return true
	}
	if a.opPending() {
		a.note(pendingText)
		return false
	}
	if !at { // the launch commits when it starts
		if err := ag.Session.Commit(); err != nil {
			a.note("✗ " + reasonOf(err))
			return false
		}
	}
	a.undoInputs = nil
	return true
}
