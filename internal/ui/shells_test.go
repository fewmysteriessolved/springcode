package ui

import (
	"fmt"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/session"
	"github.com/fewmysteriessolved/springcode/internal/tool"
)

func shellsApp(t *testing.T) (*app, *tool.Jobs) {
	t.Helper()
	store := session.Store{Root: filepath.Join(t.TempDir(), "s")}
	sess, err := store.New("/p", "m")
	if err != nil {
		t.Fatal(err)
	}
	jobs := tool.NewJobs(t.TempDir())
	t.Cleanup(jobs.StopAll)
	a := sized(t, Deps{Spring: spring(), Store: store, Agent: &agent.Agent{Dir: t.TempDir(), Session: sess, Jobs: jobs}}, 120, 40)
	return a, jobs
}

func startJob(t *testing.T, a *app, jobs *tool.Jobs, command string) *tool.Job {
	t.Helper()
	j, err := jobs.Start(a.sessionID(), command, a.deps.Agent.Dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func gone(pid int) bool { return syscall.Kill(-pid, 0) != nil }

func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for i := 0; i < 300; i++ {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestShellsListFilterAndStop(t *testing.T) {
	a, jobs := shellsApp(t)
	one := startJob(t, a, jobs, "sleep 30")
	startJob(t, a, jobs, "echo quick")
	waitUntil(t, "quick job", func() bool { return jobs.Running() == 1 })

	cmd, ok := a.runSlashArgs("/shells")
	if !ok || cmd != nil {
		t.Fatalf("handled %v, cmd %v", ok, cmd)
	}
	if a.dlg == nil || a.dlg.kind != dlgShells {
		t.Fatal("no shells dialog")
	}
	view := plain(a.View())
	for _, want := range []string{"sh1", "running", "sleep 30", "sh2", "exited 0", "echo quick"} {
		if !strings.Contains(view, want) {
			t.Errorf("list lacks %q:\n%s", want, view)
		}
	}
	// the shared filter
	press(a, "q")
	press(a, "u")
	press(a, "i")
	if got := plain(a.View()); strings.Contains(got, "sleep 30") || !strings.Contains(got, "echo quick") {
		t.Errorf("filter 'qui':\n%s", got)
	}
	press(a, "esc") // clears the filter first
	if a.dlg == nil {
		t.Fatal("esc closed the dialog with a filter typed")
	}
	// enter on the running job asks first
	a.dlg.list.Select(0)
	if sel, _ := a.dlg.list.SelectedItem().(shellItem); sel.info.ID != "sh1" {
		t.Fatalf("selected %+v", a.dlg.list.SelectedItem())
	}
	press(a, "enter")
	if a.dlg.stopTarget == nil || !strings.Contains(plain(a.View()), "Stop shell sh1") {
		t.Fatalf("no confirmation:\n%s", plain(a.View()))
	}
	if !one.Running() {
		t.Fatal("stopped before the answer")
	}
	press(a, "y")
	waitUntil(t, "stopped", func() bool { return !one.Running() })
	if st := one.Info().State; st != tool.StateStopped {
		t.Errorf("state %q", st)
	}
	waitUntil(t, "process group gone", func() bool { return gone(one.Pid) })
}

func TestShellsNConfirmKeepsJob(t *testing.T) {
	a, jobs := shellsApp(t)
	j := startJob(t, a, jobs, "sleep 30")
	a.runSlashArgs("/shells")
	press(a, "enter")
	press(a, "n")
	if a.dlg == nil || a.dlg.stopTarget != nil || !j.Running() {
		t.Error("n did not cancel the stop")
	}
}

func TestShellsEmpty(t *testing.T) {
	a, _ := shellsApp(t)
	a.runSlashArgs("/shells")
	if a.dlg != nil {
		t.Error("dialog opened with no jobs")
	}
	if got := plain(a.chat.View(100)); !strings.Contains(got, "no background") {
		t.Errorf("no note: %q", got)
	}
}

func TestQuitStopsAllJobs(t *testing.T) {
	a, jobs := shellsApp(t)
	var pids []int
	for i := 0; i < 3; i++ {
		pids = append(pids, startJob(t, a, jobs, "sleep 30 & sleep 30").Pid)
	}
	cmd := a.quit()
	if cmd == nil {
		t.Fatal("no quit cmd")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("did not quit")
	}
	// SIGKILL is sent before quit returns, but init reaps the orphaned
	// children on its own time: until then the group still answers kill 0.
	for _, p := range pids {
		waitUntil(t, fmt.Sprintf("process group %d gone after quit", p), func() bool { return gone(p) })
	}
}

func TestUndoRefusedWhileJobRuns(t *testing.T) {
	a, jobs := shellsApp(t)
	startJob(t, a, jobs, "sleep 30")
	if err := a.deps.Agent.Session.Append(provider.Message{Role: provider.User, Content: "hi"}); err != nil {
		t.Fatal(err)
	}
	if cmd := a.undoCmd(); cmd != nil {
		t.Error("undo started")
	}
	got := plain(a.chat.View(120))
	if !strings.Contains(got, "background shell jobs are still running") {
		t.Errorf("note: %q", got)
	}
}

func TestJobEndShowsDimNote(t *testing.T) {
	a, jobs := shellsApp(t)
	startJob(t, a, jobs, "echo hi")
	var msg tea.Msg
	for msg = a.waitJobs()(); ; msg = a.waitJobs()() {
		if m, ok := msg.(jobMsg); ok && m.ev.Done {
			break
		}
	}
	a.update(msg)
	var found bool
	for _, it := range a.chat.items {
		if it.kind == itemNote && strings.Contains(it.text, "Background shell sh1 finished: exit 0") {
			found = true
		}
	}
	if !found {
		t.Errorf("no note: %q", plain(a.chat.View(120)))
	}
}

func TestBackgroundToolRowShowsLiveTail(t *testing.T) {
	a, jobs := shellsApp(t)
	j := startJob(t, a, jobs, "for i in $(seq 1 15); do echo line$i; done; sleep 30")
	waitUntil(t, "output", func() bool { return strings.Contains(strings.Join(j.Tail(20), "\n"), "line15") })
	args := `{"command":"build","background":true}`
	a.chat.Apply(agent.ToolStartEvent{ID: "c1", Name: "shell", Args: args})
	a.chat.Apply(agent.ToolEndEvent{ID: "c1", Result: tool.Result{Title: "build", Output: "Command started in the background (shell ID: sh1, pid 1). Output: x. You will be notified when it exits. Do not start another copy and do not poll."}})
	a.refresh()
	got := plain(a.chat.View(100))
	if !strings.Contains(got, "line15") || !strings.Contains(got, "line6") || strings.Contains(got, "line5\n") {
		t.Errorf("not the last 10 lines:\n%s", got)
	}
	if !strings.Contains(got, "running") {
		t.Errorf("no running state:\n%s", got)
	}
	jobs.Stop(a.sessionID(), "sh1")
	waitUntil(t, "stop", func() bool { return !j.Running() })
	got = plain(a.chat.View(100))
	if !strings.Contains(got, "stopped") || strings.Contains(got, "running") {
		t.Errorf("final state not shown:\n%s", got)
	}
}

// A job that ends after /new belongs to the session that started it: its
// notice goes to that session's file, not into the open one, and /shells
// says which session a job belongs to.
func TestJobOfAnotherSessionIsStoredThere(t *testing.T) {
	a, jobs := shellsApp(t)
	first := a.deps.Agent.Session
	old := startJob(t, a, jobs, "echo from-first")
	waitUntil(t, "end", func() bool { return !old.Running() })

	second, err := a.deps.Store.New("/p", "m")
	if err != nil {
		t.Fatal(err)
	}
	a.deps.Agent.Session = second
	// the end event of the first session's job, as the UI reads it
	var msg tea.Msg
	for msg = a.waitJobs()(); ; msg = a.waitJobs()() {
		if m, ok := msg.(jobMsg); ok && m.ev.Done {
			break
		}
	}
	a.update(msg)
	for _, it := range a.chat.items {
		if strings.Contains(it.text, "from-first") || strings.Contains(it.text, "Background shell") {
			t.Errorf("the open session shows the other's job: %q", it.text)
		}
	}
	if left := jobs.TakeNotices(first.Metadata().ID); len(left) != 0 {
		t.Errorf("notice still held: %+v", left)
	}
	reopened, err := a.deps.Store.TryOpen(first.Metadata().ID)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, m := range reopened.Messages {
		found = found || strings.Contains(m.Content, "Background shell sh1 finished")
	}
	if !found {
		t.Errorf("first session's file lacks the notice: %+v", reopened.Messages)
	}
	// a job of the second session is sh1 again; the list tells them apart
	startJob(t, a, jobs, "sleep 30")
	a.runSlashArgs("/shells")
	view := plain(a.View())
	if !strings.Contains(view, "session "+shortID(first.Metadata().ID)) || strings.Count(view, "sh1") != 2 {
		t.Errorf("list:\n%s", view)
	}
}
