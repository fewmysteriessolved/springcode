package ui

import (
	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/fewmysteriessolved/springcode/internal/compact"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/session"

	"github.com/fewmysteriessolved/springcode/internal/tool"
)

// jobs is the main agent's background shell manager, or nil.
func (a *app) jobs() *tool.Jobs {
	if a.deps.Agent == nil {
		return nil
	}
	return a.deps.Agent.Jobs
}

// jobsRunning reports whether a background shell job has not ended.
func (a *app) jobsRunning() bool {
	j := a.jobs()
	return j != nil && j.Running() > 0
}

// jobMsg reports that a background shell job started or ended.
type jobMsg struct{ ev tool.JobEvent }

// waitJobs reads the next job event; nil when there are no jobs or the app
// quit.
func (a *app) waitJobs() tea.Cmd {
	j := a.jobs()
	if j == nil {
		return nil
	}
	ev := j.Events()
	return func() tea.Msg {
		select {
		case e := <-ev:
			return jobMsg{e}
		case <-a.quitCh:
			return nil
		}
	}
}

// onJob shows a job that ended as a dim row and keeps the spinner (which
// redraws the live tails) going while any job runs.
func (a *app) onJob(m jobMsg) tea.Cmd {
	if m.ev.Done && m.ev.Session != a.sessionID() {
		// A job of a session that is not open: its notice goes to that
		// session's file, to be seen when it is resumed.
		a.storeNotices(m.ev.Session)
	} else if m.ev.Done {
		a.chat.items = append(a.chat.items, &item{kind: itemNote, text: m.ev.Text})
		a.follow = true
	}
	a.refreshShells()
	a.refresh()
	return tea.Batch(a.waitJobs(), a.startSpin())
}

// openShells is /shells: the running and recent jobs.
func (a *app) openShells() tea.Cmd {
	jobs := a.jobs()
	if jobs == nil || len(jobs.List()) == 0 {
		a.note("no background shell jobs")
		return nil
	}
	a.mcpv, a.cfgv, a.menu, a.skv, a.pmv = nil, nil, nil, nil, nil
	w, h := a.dialogSize()
	a.dlg = newListDialog(dlgShells, "Shells · enter stops a running job", shellItems(jobs, a.sessionID()), w, h)
	return nil
}

func shellItems(jobs *tool.Jobs, session string) []list.Item {
	var items []list.Item
	for _, in := range jobs.List() {
		items = append(items, shellItem{in, in.Session == session})
	}
	return items
}

// refreshShells updates the open /shells list in place, keeping the filter
// and the selected job.
func (a *app) refreshShells() {
	d, jobs := a.dlg, a.jobs()
	if d == nil || d.kind != dlgShells || jobs == nil {
		return
	}
	sel := ""
	if it, ok := d.list.SelectedItem().(shellItem); ok {
		sel = it.info.ID
	}
	d.all = shellItems(jobs, a.sessionID())
	d.list.SetItems(filterItems(d.all, d.filter))
	for i, it := range d.list.Items() {
		if it.(shellItem).info.ID == sel {
			d.list.Select(i)
		}
	}
}

// sessionID is the ID of the open session, "" without one.
func (a *app) sessionID() string {
	if a.deps.Agent == nil || a.deps.Agent.Session == nil {
		return ""
	}
	return a.deps.Agent.Session.Metadata().ID
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// appendNotices adds the held notices of the jobs of sess to its file.
func appendNotices(j *tool.Jobs, sess *session.Session) error {
	for _, n := range j.TakeNotices(sess.Metadata().ID) {
		msg := provider.Message{Role: provider.User, Content: compact.BackgroundShell(n.ID, n.Text)}
		if err := sess.AppendStep(msg, sess.Step()); err != nil {
			return err
		}
	}
	return nil
}

// storeNotices writes the held notices of another session's jobs to its file.
func (a *app) storeNotices(id string) {
	jobs := a.jobs()
	if jobs == nil || id == "" || a.deps.Store.Root == "" {
		return
	}
	sess, err := a.deps.Store.TryOpen(id)
	if err != nil {
		return // the notices stay held; the session may be opened later
	}
	if err := appendNotices(jobs, sess); err != nil {
		a.note("✗ " + oneLine(err.Error()))
	}
}
