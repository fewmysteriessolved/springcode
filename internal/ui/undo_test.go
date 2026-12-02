package ui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/project"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/session"
	"github.com/fewmysteriessolved/springcode/internal/snapshot"
)

// undoEnv is an app over a real session and a real tracker, all in temp
// folders: root/ is the project, root/sub the working folder.
type undoEnv struct {
	t     *testing.T
	a     *app
	tr    *snapshot.Tracker
	root  string
	sub   string
	data  string
	sess  *session.Session
	store session.Store
	ag    *agent.Agent
	run   func(ctx context.Context, text string, out chan<- agent.Event)
}

func newUndoEnv(t *testing.T, withTracker bool) *undoEnv {
	t.Helper()
	base := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	root := filepath.Join(base, "repo")
	sub := filepath.Join(root, "sub")
	for _, d := range []string{sub, filepath.Join(root, "other")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	data := t.TempDir()
	tr, err := snapshot.Start(project.Project{Dir: sub, Root: root}, data)
	if err != nil {
		t.Fatal(err)
	}
	store := session.Store{Root: t.TempDir()}
	sess, err := store.New(sub, "m")
	if err != nil {
		t.Fatal(err)
	}
	e := &undoEnv{t: t, tr: tr, root: root, sub: sub, sess: sess, store: store, data: data}
	e.ag = &agent.Agent{Session: sess, Dir: sub}
	e.a = e.newApp(sess, withTracker)
	return e
}

func (e *undoEnv) newApp(sess *session.Session, withTracker bool) *app {
	e.ag = &agent.Agent{Session: sess, Dir: e.sub}
	m := New(Deps{Agent: e.ag, Store: e.store, Spring: spring(), Config: testConfig(),
		Run: func(ctx context.Context, text string, out chan<- agent.Event) {
			if e.run != nil {
				e.run(ctx, text, out)
				return
			}
			e.sess.Append(provider.Message{Role: provider.User, Content: text})
			out <- agent.TurnDoneEvent{}
		}})
	m, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	a := m.(*app)
	if withTracker {
		a.tracker = e.tr
	}
	return a
}

func (e *undoEnv) path(rel string) string { return filepath.Join(e.sub, filepath.FromSlash(rel)) }

func (e *undoEnv) write(rel, content string) {
	e.t.Helper()
	p := e.path(rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

func (e *undoEnv) read(rel string) string {
	b, err := os.ReadFile(e.path(rel))
	if err != nil {
		return "<" + err.Error() + ">"
	}
	return string(b)
}

func (e *undoEnv) exists(rel string) bool {
	_, err := os.Lstat(e.path(rel))
	return err == nil
}

func (e *undoEnv) take() string {
	e.t.Helper()
	tree, err := e.tr.Take(context.Background(), "test")
	if err != nil {
		e.t.Fatal(err)
	}
	return tree
}

// step is one finished turn: the typed message, the edits, the answer.
func (e *undoEnv) step(text string, edit func()) {
	e.t.Helper()
	if err := e.sess.Append(provider.Message{Role: provider.User, Content: text}); err != nil {
		e.t.Fatal(err)
	}
	before := e.take()
	edit()
	after := e.take()
	if before != after {
		if err := e.sess.AddSnap(session.Snap{Step: e.sess.Step(), Before: before, After: after}); err != nil {
			e.t.Fatal(err)
		}
	}
	if err := e.sess.Append(provider.Message{Role: provider.Assistant, Content: "done: " + text}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *undoEnv) do(cmd tea.Cmd) { e.t.Helper(); pump(e.t, e.a, cmd) }
func (e *undoEnv) undo()          { e.t.Helper(); e.do(e.a.undoCmd()) }
func (e *undoEnv) redo()          { e.t.Helper(); e.do(e.a.redoCmd()) }

func (e *undoEnv) screen() string { return plain(e.a.chat.View(120)) }

func (e *undoEnv) notes() []string {
	var out []string
	for _, it := range e.a.chat.items {
		if it.kind == itemNote {
			out = append(out, it.text)
		}
	}
	return out
}

func (e *undoEnv) hasNote(s string) bool {
	for _, n := range e.notes() {
		if n == s {
			return true
		}
	}
	return false
}

func (e *undoEnv) texts() []string {
	var out []string
	for _, s := range e.sess.Steps() {
		out = append(out, s.Text)
	}
	return out
}

func eq(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Fatalf("%s: got %q, want %q", what, got, want)
	}
}

func TestUndoRestoresFilesAndText(t *testing.T) {
	e := newUndoEnv(t, true)
	e.step("make a", func() { e.write("a.txt", "v1") })
	e.step("edit a", func() { e.write("a.txt", "v2") })
	e.undo()
	eq(t, "file", e.read("a.txt"), "v1")
	eq(t, "input", e.a.input.Value(), "edit a")
	if got := e.texts(); len(got) != 1 || got[0] != "make a" {
		t.Fatalf("steps %q", got)
	}
	if s := e.screen(); !strings.Contains(s, "undone: 1 file restored") {
		t.Fatalf("no row:\n%s", s)
	}
	for _, it := range e.a.chat.items {
		if it.kind == itemUser && it.text == "edit a" {
			t.Fatal("the undone message is still in the chat")
		}
	}
	e.a.chat.SetOpen(true)
	if s := e.screen(); !strings.Contains(s, "a.txt") {
		t.Fatalf("expanded row lacks the path:\n%s", s)
	}
}

func TestUndoTwiceRedoTwice(t *testing.T) {
	e := newUndoEnv(t, true)
	e.step("s1", func() { e.write("f.txt", "1"); e.write("g.txt", "g") })
	e.step("s2", func() { e.write("f.txt", "2") })
	e.step("s3", func() { e.write("f.txt", "3") })
	e.undo()
	eq(t, "after undo 1", e.read("f.txt"), "2")
	e.undo()
	eq(t, "after undo 2", e.read("f.txt"), "1")
	e.undo()
	if e.exists("f.txt") || e.exists("g.txt") {
		t.Fatal("undoing the first step leaves its files")
	}
	e.redo()
	eq(t, "after redo 1", e.read("f.txt"), "1")
	eq(t, "g", e.read("g.txt"), "g")
	e.redo()
	eq(t, "after redo 2", e.read("f.txt"), "2")
	e.redo()
	eq(t, "after redo 3", e.read("f.txt"), "3")
	if got := e.texts(); len(got) != 3 {
		t.Fatalf("steps %q", got)
	}
	e.redo()
	if !e.hasNote("nothing to redo") {
		t.Fatalf("notes %q", e.notes())
	}
}

func TestUndoAgentCreatedAndDeleted(t *testing.T) {
	e := newUndoEnv(t, true)
	e.step("setup", func() { e.write("old.txt", "old") })
	e.step("shuffle", func() {
		os.Remove(e.path("old.txt"))
		e.write("new.txt", "new")
		e.write("deep/er/n.txt", "n")
	})
	e.undo()
	eq(t, "old", e.read("old.txt"), "old")
	if e.exists("new.txt") || e.exists("deep") {
		t.Fatal("created files and their empty folders must go")
	}
	e.redo()
	if e.exists("old.txt") {
		t.Fatal("redo must delete old.txt again")
	}
	eq(t, "new", e.read("new.txt"), "new")
	eq(t, "deep", e.read("deep/er/n.txt"), "n")
}

func TestUndoLeavesOtherFiles(t *testing.T) {
	e := newUndoEnv(t, true)
	e.write("other.txt", "o1")
	e.step("edit a", func() { e.write("a.txt", "v1") })
	e.write("other.txt", "mine")
	e.write("user.txt", "u")
	e.undo()
	eq(t, "other", e.read("other.txt"), "mine")
	eq(t, "user", e.read("user.txt"), "u")
	if e.exists("a.txt") {
		t.Fatal("a.txt should be gone")
	}
	e.write("other.txt", "mine2")
	e.redo()
	eq(t, "other after redo", e.read("other.txt"), "mine2")
	eq(t, "user after redo", e.read("user.txt"), "u")
	eq(t, "a", e.read("a.txt"), "v1")
}

func TestUndoThenUserEditRedo(t *testing.T) {
	e := newUndoEnv(t, true)
	e.step("make", func() { e.write("a.txt", "v1") })
	e.step("edit", func() { e.write("a.txt", "v2") })
	e.write("a.txt", "the user's version")
	e.undo()
	eq(t, "after undo", e.read("a.txt"), "v1")
	e.redo()
	eq(t, "after redo", e.read("a.txt"), "the user's version")
}

func TestUndoAfterManualEdit(t *testing.T) {
	e := newUndoEnv(t, true)
	e.step("make", func() { e.write("a.txt", "a1"); e.write("b.txt", "b1") })
	e.step("edit both", func() { e.write("a.txt", "a2"); e.write("b.txt", "b2") })
	e.write("a.txt", "mine")
	os.Remove(e.path("b.txt"))
	e.undo()
	eq(t, "a", e.read("a.txt"), "a1")
	eq(t, "b", e.read("b.txt"), "b1")
	e.redo()
	eq(t, "a redo", e.read("a.txt"), "mine")
	if e.exists("b.txt") {
		t.Fatal("the user deleted b.txt: redo brings that back")
	}
}

// driver runs commands the way Bubble Tea does and feeds the messages back
// to the app on the test's goroutine.
type driver struct {
	a    *app
	msgs chan tea.Msg
}

func newDriver(a *app) *driver { return &driver{a: a, msgs: make(chan tea.Msg, 64)} }

func (d *driver) start(c tea.Cmd) {
	if c != nil {
		go func() { d.msgs <- c() }()
	}
}

func (d *driver) until(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for !cond() {
		select {
		case msg := <-d.msgs:
			switch v := msg.(type) {
			case nil:
				continue
			case tea.BatchMsg:
				for _, c := range v {
					d.start(c)
				}
				continue
			case spinner.TickMsg:
				continue
			}
			_, next := d.a.Update(msg)
			d.start(next)
		case <-deadline:
			t.Fatalf("timed out: running=%t restoring=%t trackerReady=%t\n%s", d.a.running, d.a.restoring, d.a.trackerReady, plain(d.a.View()))
		}
	}
}

func TestUndoDuringTurn(t *testing.T) {
	e := newUndoEnv(t, true)
	e.step("make", func() { e.write("a.txt", "v1") })
	started := make(chan struct{})
	e.run = func(ctx context.Context, text string, out chan<- agent.Event) {
		e.sess.Append(provider.Message{Role: provider.User, Content: text})
		before := e.take()
		close(started)
		<-ctx.Done()
		e.write("a.txt", "v2") // the turn lands one more edit while it stops
		after := e.take()
		e.sess.AddSnap(session.Snap{Step: e.sess.Step(), Before: before, After: after})
		out <- agent.TurnDoneEvent{Interrupted: true}
	}
	d := newDriver(e.a)
	e.a.input.SetValue("change it")
	_, cmd := press(e.a, "enter")
	d.start(cmd)
	<-started
	if !e.a.running {
		t.Fatal("turn not running")
	}
	d.start(e.a.undoCmd())
	d.until(t, func() bool { return !e.a.running && !e.a.restoring && e.hasUndoRow() })
	eq(t, "file", e.read("a.txt"), "v1")
	eq(t, "input", e.a.input.Value(), "change it")
	if got := e.texts(); len(got) != 1 {
		t.Fatalf("steps %q", got)
	}
}

func (e *undoEnv) hasUndoRow() bool {
	for _, it := range e.a.chat.items {
		if it.kind == itemUndo {
			return true
		}
	}
	return false
}

func TestUndoRefusedWithSubagents(t *testing.T) {
	e := newUndoEnv(t, true)
	e.step("make", func() { e.write("a.txt", "v1") })
	e.a.Update(subEv("s1", "muse", agent.SubStateEvent{ID: "s1", State: agent.StateRunning}))
	e.undo()
	if !e.hasNote("sub-agents are still working: wait or press esc first") {
		t.Fatalf("notes %q", e.notes())
	}
	eq(t, "file", e.read("a.txt"), "v1")
	if len(e.texts()) != 1 {
		t.Fatal("nothing may be undone")
	}
	e.a.Update(subEv("s1", "muse", agent.SubStateEvent{ID: "s1", State: agent.StateDone}))
	e.undo()
	if len(e.texts()) != 0 || e.exists("a.txt") {
		t.Fatal("undo after the sub-agent finished")
	}
}

func TestUndoNothing(t *testing.T) {
	e := newUndoEnv(t, true)
	e.undo()
	if !e.hasNote("nothing to undo") {
		t.Fatalf("notes %q", e.notes())
	}
	e.redo()
	if !e.hasNote("nothing to redo") {
		t.Fatalf("notes %q", e.notes())
	}
}

func TestUndoFinishedSubagentEdits(t *testing.T) {
	e := newUndoEnv(t, true)
	e.step("ask", func() { e.write("a.txt", "a1") })
	// The sub-agent lands its edit after the turn, in the launching step.
	before := e.take()
	e.write("s.txt", "from the sub-agent")
	e.write("a.txt", "a2")
	after := e.take()
	if err := e.sess.AddSnap(session.Snap{Step: 1, Before: before, After: after}); err != nil {
		t.Fatal(err)
	}
	e.undo()
	if e.exists("s.txt") || e.exists("a.txt") {
		t.Fatalf("s.txt %v a.txt %q", e.exists("s.txt"), e.read("a.txt"))
	}
	e.redo()
	eq(t, "s", e.read("s.txt"), "from the sub-agent")
	eq(t, "a", e.read("a.txt"), "a2")
}

func TestUndoEarliestBeforeWins(t *testing.T) {
	e := newUndoEnv(t, true)
	e.write("a.txt", "a0")
	e.sess.Append(provider.Message{Role: provider.User, Content: "two edits"})
	t0 := e.take()
	e.write("a.txt", "a1")
	t1 := e.take()
	e.write("a.txt", "a2")
	t2 := e.take()
	e.sess.AddSnap(session.Snap{Step: 1, Before: t0, After: t1})
	e.sess.AddSnap(session.Snap{Step: 1, Before: t1, After: t2})
	e.undo()
	eq(t, "file", e.read("a.txt"), "a0")
}

func TestUndoAgentLaunch(t *testing.T) {
	e := newUndoEnv(t, true)
	n, err := e.sess.BeginStep("fix it", "@muse")
	if err != nil {
		t.Fatal(err)
	}
	before := e.take()
	e.write("a.txt", "fixed")
	e.sess.AddSnap(session.Snap{Step: n, Before: before, After: e.take()})
	e.undo()
	eq(t, "input", e.a.input.Value(), "@muse fix it")
	if e.exists("a.txt") {
		t.Fatal("the launch's edit stays")
	}
}

func TestUndoAcrossCompaction(t *testing.T) {
	e := newUndoEnv(t, true)
	e.step("one", func() { e.write("a.txt", "1") })
	e.step("two", func() { e.write("a.txt", "2") })
	if err := e.sess.Compact(session.Compaction{Summary: "S", Keep: 3, Before: 100, After: 10}); err != nil {
		t.Fatal(err)
	}
	e.a.showSession()
	if !strings.Contains(e.screen(), "compacted") {
		t.Fatalf("setup:\n%s", e.screen())
	}
	e.undo()
	if strings.Contains(e.screen(), "compacted") {
		t.Fatalf("the undone step's compaction is still shown:\n%s", e.screen())
	}
	e.redo()
	if !strings.Contains(e.screen(), "compacted") {
		t.Fatalf("redo must bring the compaction back:\n%s", e.screen())
	}
	eq(t, "file", e.read("a.txt"), "2")
}

func TestNewMessageCommits(t *testing.T) {
	e := newUndoEnv(t, true)
	e.step("one", func() { e.write("a.txt", "1") })
	e.step("two", func() { e.write("a.txt", "2") })
	e.undo()
	// None of these make the undo final.
	e.do(e.a.setMode(modePlan))
	e.a.note("! a note")
	if _, ok := e.sess.PeekRedo(); !ok {
		t.Fatal("a mode change or note committed")
	}
	e.do(e.a.setMode(modeBuild))
	e.a.input.Reset()
	e.a.input.SetValue("three")
	_, cmd := press(e.a, "enter")
	e.do(cmd)
	if _, ok := e.sess.PeekRedo(); ok {
		t.Fatal("a new message must commit")
	}
	got := e.texts()
	if len(got) != 2 || got[1] != "three" {
		t.Fatalf("steps %q", got)
	}
	e.redo()
	if !e.hasNote("nothing to redo") {
		t.Fatalf("notes %q", e.notes())
	}
}

func TestUndoOldSession(t *testing.T) {
	e := newUndoEnv(t, true)
	e.sess.Append(provider.Message{Role: provider.User, Content: "old"})
	e.sess.Append(provider.Message{Role: provider.Assistant, Content: "ok"})
	e.write("a.txt", "keep")
	e.undo()
	s := e.screen()
	for _, want := range []string{"undone: messages only (no file changes)", "messages only: no snapshots for this step"} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing %q:\n%s", want, s)
		}
	}
	eq(t, "file", e.read("a.txt"), "keep")
	if len(e.texts()) != 0 || e.a.input.Value() != "old" {
		t.Fatalf("%q %q", e.texts(), e.a.input.Value())
	}
}

func TestUndoPrunedSnapshots(t *testing.T) {
	e := newUndoEnv(t, true)
	e.sess.Append(provider.Message{Role: provider.User, Content: "old"})
	e.sess.AddSnap(session.Snap{Step: 1, Before: strings.Repeat("a", 40), After: strings.Repeat("b", 40)})
	e.write("a.txt", "keep")
	e.undo()
	s := e.screen()
	if !strings.Contains(s, "files not restored: snapshot no longer available") || !strings.Contains(s, "undone: messages only") {
		t.Fatalf("row:\n%s", s)
	}
	eq(t, "file", e.read("a.txt"), "keep")
	if len(e.texts()) != 0 {
		t.Fatal("the messages must still be undone")
	}
}

func TestUndoNoTracker(t *testing.T) {
	e := newUndoEnv(t, true)
	e.step("make", func() { e.write("a.txt", "v1") })
	e.step("edit", func() { e.write("a.txt", "v2") })
	e.a.tracker = nil
	e.undo()
	s := e.screen()
	if !strings.Contains(s, "undone: messages only (no file changes)") || !strings.Contains(s, "snapshots are off: messages only") {
		t.Fatalf("row:\n%s", s)
	}
	eq(t, "file", e.read("a.txt"), "v2")
	if len(e.texts()) != 1 {
		t.Fatal("messages must be undone")
	}
}

func TestUndoRefusesStepChangedByAnotherHandle(t *testing.T) {
	e := newUndoEnv(t, true)
	e.step("first", func() { e.write("a.txt", "first") })
	last := e.sess.Steps()[0]
	other, err := e.store.Open(e.sess.Meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.BeginStep("second", ""); err != nil {
		t.Fatal(err)
	}
	res := runUndo(e.sess, e.tr, last)
	if res.refused == "" || res.err != nil {
		t.Fatalf("expected stale undo refusal, got %+v", res)
	}
	eq(t, "file after refused undo", e.read("a.txt"), "first")
	if e.sess.Step() != 2 || e.sess.UndoPending() {
		t.Fatal("refused undo changed session state")
	}
}

func TestRedoCannotInterruptActiveUndo(t *testing.T) {
	e := newUndoEnv(t, true)
	e.step("make", func() { e.write("a.txt", "v1") })
	other, err := e.store.Open(e.sess.Meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := e.sess.LockRecovery()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lease.Close() })
	_, pending, _ := e.sess.PendingOp()
	pending.From = 1
	pending.Saved = e.take()
	pending.Files = []string{"sub/a.txt"}
	if err := e.sess.Undo(pending); err != nil {
		t.Fatal(err)
	}
	e.write("a.txt", "partway")
	if res := runRedo(other, e.tr); res.err == nil {
		t.Fatalf("competing recovery did not report a lock error: %+v", res)
	}
	eq(t, "file during recovery", e.read("a.txt"), "partway")
	if err := lease.Close(); err != nil {
		t.Fatal(err)
	}
	if res := runRedo(other, e.tr); res.err != nil {
		t.Fatal(res.err)
	}
	eq(t, "file after recovery", e.read("a.txt"), "v1")
}

func TestKilledBetween(t *testing.T) {
	e := newUndoEnv(t, true)
	e.step("make", func() { e.write("a.txt", "v1") })
	e.step("edit", func() { e.write("a.txt", "v2"); e.write("b.txt", "b") })
	// The undo marker is written, one file was restored, then the process
	// died: no finish line.
	saved := e.take()
	if err := e.sess.Undo(session.Undone{From: 2, Saved: saved, Files: []string{"sub/a.txt", "sub/b.txt"}}); err != nil {
		t.Fatal(err)
	}
	e.write("a.txt", "v1")
	id := e.sess.Meta.ID
	re, err := e.store.Open(id)
	if err != nil {
		t.Fatal(err)
	}
	e.sess = re
	e.a = e.newApp(re, true)
	n := 0
	for _, s := range e.notes() {
		if s == pendingText {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("notes %q", e.notes())
	}
	eq(t, "nothing done on open", e.read("a.txt"), "v1")
	e.redo()
	eq(t, "a", e.read("a.txt"), "v2")
	eq(t, "b", e.read("b.txt"), "b")
	if re.UndoPending() {
		t.Fatal("redo must finish")
	}
	// Opened again: nothing to say.
	re2, _ := e.store.Open(id)
	if _, _, ok := re2.PendingOp(); ok {
		t.Fatal("still pending")
	}
}

func TestPendingRedoNote(t *testing.T) {
	e := newUndoEnv(t, true)
	e.step("make", func() { e.write("a.txt", "v1") })
	e.undo()
	if _, _, err := e.sess.Redo(); err != nil { // the redo marker, no finish
		t.Fatal(err)
	}
	re, _ := e.store.Open(e.sess.Meta.ID)
	e.a = e.newApp(re, true)
	if !e.hasNote(pendingText) {
		t.Fatalf("notes %q", e.notes())
	}
}

func TestRestoreErrorReported(t *testing.T) {
	e := newUndoEnv(t, true)
	e.step("make", func() { e.write("a.txt", "v1"); e.write("ok.txt", "ok1") })
	e.step("edit", func() { e.write("a.txt", "v2"); e.write("ok.txt", "ok2") })
	// The user replaced a.txt by a folder: git is not to touch it.
	os.Remove(e.path("a.txt"))
	e.write("a.txt/inside.txt", "keep me")
	e.undo()
	s := e.screen()
	if !strings.Contains(s, "undone: 1 file restored") || !strings.Contains(s, "not restored: a.txt (") {
		t.Fatalf("row:\n%s", s)
	}
	eq(t, "ok", e.read("ok.txt"), "ok1")
	eq(t, "folder kept", e.read("a.txt/inside.txt"), "keep me")
	if !e.sess.UndoPending() {
		t.Fatal("the marker must stay after an error")
	}
	// A new message may not make the undo final while it is incomplete.
	e.a.input.SetValue("next")
	_, cmd := press(e.a, "enter")
	e.do(cmd)
	if !e.hasNote(pendingText) {
		t.Fatalf("notes %q", e.notes())
	}
	if _, ok := e.sess.PeekRedo(); !ok {
		t.Fatal("committed an incomplete undo")
	}
	e.a.input.Reset()
	e.redo()
	eq(t, "ok after redo", e.read("ok.txt"), "ok2")
	eq(t, "folder kept after redo", e.read("a.txt/inside.txt"), "keep me")
}

func TestUndoKeepsDraft(t *testing.T) {
	e := newUndoEnv(t, true)
	e.step("make", func() { e.write("a.txt", "v1") })
	e.step("edit", func() { e.write("a.txt", "v2") })
	e.a.input.SetValue("my draft")
	e.undo()
	eq(t, "input", e.a.input.Value(), "my draft\n\nedit")
	e.redo()
	eq(t, "input after redo", e.a.input.Value(), "my draft")

	e.undo()
	e.a.input.SetValue(e.a.input.Value() + " more")
	e.redo()
	eq(t, "edited input stays", e.a.input.Value(), "my draft\n\nedit more")
}

func TestRestoringBlocksSend(t *testing.T) {
	e := newUndoEnv(t, true)
	e.step("make", func() { e.write("a.txt", "v1") })
	e.step("edit", func() { e.write("a.txt", "v2") })
	cmd := e.a.undoCmd()
	if !e.a.restoring || cmd == nil {
		t.Fatal("not restoring")
	}
	e.a.input.SetValue("hello")
	_, c := press(e.a, "enter")
	if c != nil || e.a.input.Value() != "hello" || e.a.running {
		t.Fatalf("send must wait and keep the input: %v %q %v", c, e.a.input.Value(), e.a.running)
	}
	if !e.hasNote("busy: restoring files") {
		t.Fatalf("notes %q", e.notes())
	}
	press(e.a, "esc")
	if !e.hasNote("restoring files: wait") {
		t.Fatalf("notes %q", e.notes())
	}
	if e.a.undoCmd() != nil || e.a.redoCmd() != nil || e.a.compactCmd() != nil {
		t.Fatal("undo, redo and compact wait too")
	}
	e.a.input.Reset()
	e.a.Update(cmd())
	if e.a.restoring {
		t.Fatal("still restoring")
	}
	eq(t, "file", e.read("a.txt"), "v1")
}

func TestUndoRedoSlashAndHelp(t *testing.T) {
	e := newUndoEnv(t, true)
	e.step("make", func() { e.write("a.txt", "v1") })
	m, cmd := slash(t, e.a, "/undo")
	pump(t, m, cmd)
	if e.exists("a.txt") {
		t.Fatal("/undo did nothing")
	}
	e.a.input.Reset()
	m, cmd = slash(t, e.a, "/redo")
	pump(t, m, cmd)
	eq(t, "file", e.read("a.txt"), "v1")
	h := helpText()
	for _, want := range []string{"/undo  take back the last message and its file changes", "/redo  bring it back"} {
		if !strings.Contains(h, want) {
			t.Fatalf("help lacks %q", want)
		}
	}
}

func TestUndoTakeFailureRefuses(t *testing.T) {
	e := newUndoEnv(t, true)
	e.step("make", func() { e.write("a.txt", "v1") })
	e.step("edit", func() { e.write("a.txt", "v2") })
	// The shadow repo can no longer be written: Take fails, Changed still reads.
	if os.Geteuid() == 0 {
		t.Skip("root ignores file modes")
	}
	lockDown(t, e.data)
	e.undo()
	var got string
	for _, n := range e.notes() {
		if strings.HasPrefix(n, "can't save the current files: ") && strings.HasSuffix(n, "; nothing was undone") {
			got = n
		}
	}
	if got == "" {
		t.Fatalf("notes %q", e.notes())
	}
	eq(t, "file", e.read("a.txt"), "v2")
	if len(e.texts()) != 2 {
		t.Fatal("nothing may be undone")
	}
}

// lockDown makes every folder under dir read-only until the test ends.
func lockDown(t *testing.T, dir string) {
	t.Helper()
	var dirs []string
	filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
		if err == nil && fi.IsDir() {
			dirs = append(dirs, p)
		}
		return nil
	})
	for i := len(dirs) - 1; i >= 0; i-- {
		os.Chmod(dirs[i], 0o555)
	}
	t.Cleanup(func() {
		for _, d := range dirs {
			os.Chmod(d, 0o755)
		}
	})
}

func TestUndoHidesSubRowsRedoShowsThem(t *testing.T) {
	e := newUndoEnv(t, true)
	e.step("one", func() { e.write("a.txt", "1") })
	e.step("two", func() { e.write("a.txt", "2") })
	e.a.Update(subEv("s1", "muse", agent.SubStateEvent{ID: "s1", State: agent.StateDone}))
	if subRow(e.a, "muse") == nil {
		t.Fatal("no sub row")
	}
	e.undo()
	if subRow(e.a, "muse") != nil {
		t.Fatal("the undone step's sub-agent row is still shown")
	}
	e.redo()
	if subRow(e.a, "muse") == nil {
		t.Fatal("redo must show the row again")
	}
}

// reopen is the session opened again by a new app, as after a kill.
func (e *undoEnv) reopen() {
	e.t.Helper()
	re, err := e.store.Open(e.sess.Meta.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	e.sess = re
	e.a = e.newApp(re, true)
}

// takeAt is take with the sequence number and time of the Take.
func (e *undoEnv) takeAt() (string, int64, int64) {
	e.t.Helper()
	tree, seq, at, err := e.tr.TakeAt(context.Background(), "test")
	if err != nil {
		e.t.Fatal(err)
	}
	return tree, seq, at
}

// A redo that died after its marker: /redo retries it, the user's version
// comes back (the Saved tree is not lost to the popped stack).
func TestRedoCrashRetries(t *testing.T) {
	e := newUndoEnv(t, true)
	e.step("make", func() { e.write("a.txt", "v1") })
	e.step("edit", func() { e.write("a.txt", "v2") })
	e.write("a.txt", "mine")
	e.undo()
	eq(t, "after undo", e.read("a.txt"), "v1")
	if _, _, err := e.sess.Redo(); err != nil { // killed after the redo marker
		t.Fatal(err)
	}
	e.reopen()
	if !e.hasNote(pendingText) {
		t.Fatalf("notes %q", e.notes())
	}
	e.redo()
	eq(t, "retried redo", e.read("a.txt"), "mine")
	if e.sess.UndoPending() {
		t.Fatal("the retried redo must finish")
	}
	if got := e.texts(); len(got) != 2 {
		t.Fatalf("steps %q", got)
	}
}

// A redo whose restore fails keeps the pending op; work is refused until
// /redo has brought the files back.
func TestRedoFailureKeepsPending(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores file modes")
	}
	e := newUndoEnv(t, true)
	e.step("make", func() { e.write("d/a.txt", "v1") })
	e.step("edit", func() { e.write("d/a.txt", "v2") })
	e.write("d/a.txt", "mine")
	e.undo()
	eq(t, "after undo", e.read("d/a.txt"), "v1")
	os.Chmod(e.path("d"), 0o555)
	t.Cleanup(func() { os.Chmod(e.path("d"), 0o755) })
	e.redo()
	os.Chmod(e.path("d"), 0o755)
	if !strings.Contains(e.screen(), "not restored: d/a.txt (") || !e.sess.UndoPending() {
		t.Fatalf("pending %v\n%s", e.sess.UndoPending(), e.screen())
	}
	// Meanwhile: no new message, no /undo, no /compact.
	e.a.input.SetValue("next")
	_, c := press(e.a, "enter")
	e.do(c)
	e.a.input.Reset()
	e.undo()
	e.do(e.a.compactCmd())
	n := 0
	for _, s := range e.notes() {
		if s == pendingText {
			n++
		}
	}
	if n != 3 {
		t.Fatalf("want the pending text 3 times, notes %q", e.notes())
	}
	if got := e.texts(); len(got) != 2 {
		t.Fatalf("steps %q", got)
	}
	e.redo()
	eq(t, "retry", e.read("d/a.txt"), "mine")
	if e.sess.UndoPending() {
		t.Fatal("finished")
	}
	e.undo() // allowed again
	eq(t, "undo again", e.read("d/a.txt"), "v1")
}

// Overlapping snapshots of one step: a sub-agent's Before is taken first,
// the main agent's pair is recorded first; the oldest Before wins.
func TestUndoOverlapOldestBefore(t *testing.T) {
	e := newUndoEnv(t, true)
	e.step("make", func() { e.write("f.txt", "orig") })
	e.sess.Append(provider.Message{Role: provider.User, Content: "go"})
	bS, sSeq, sAt := e.takeAt()
	e.write("f.txt", "sub")
	bM, mSeq, mAt := e.takeAt()
	e.write("f.txt", "main")
	aM, _, _ := e.takeAt()
	step := e.sess.Step()
	e.sess.AddSnap(session.Snap{Step: step, Before: bM, After: aM, Seq: mSeq, At: mAt})
	aS, _, _ := e.takeAt()
	e.sess.AddSnap(session.Snap{Step: step, Before: bS, After: aS, Seq: sSeq, At: sAt})
	e.undo()
	eq(t, "undo", e.read("f.txt"), "orig")
	e.redo()
	eq(t, "redo", e.read("f.txt"), "main")
}

func TestByBeforeOldRecordsKeepFileOrder(t *testing.T) {
	a := session.Snap{Before: "a", Seq: 5, At: 50}
	b := session.Snap{Before: "b", Seq: 2, At: 20}
	got := byBefore([]session.Snap{a, b})
	if got[0].Before != "b" {
		t.Fatalf("with times the older Before comes first: %+v", got)
	}
	old := session.Snap{Before: "o"}
	got = byBefore([]session.Snap{a, old, b})
	if got[0].Before != "a" || got[1].Before != "o" || got[2].Before != "b" {
		t.Fatalf("one record without a time keeps file order: %+v", got)
	}
}

// A sub-agent that starts while /undo waits for the turn to stop: noted, no
// undo, the pending-op flag is clear.
func TestUndoSubStartsDuringCancel(t *testing.T) {
	e := newUndoEnv(t, true)
	e.step("make", func() { e.write("a.txt", "v1") })
	started, release := make(chan struct{}), make(chan struct{})
	e.run = func(ctx context.Context, text string, out chan<- agent.Event) {
		e.sess.Append(provider.Message{Role: provider.User, Content: text})
		close(started)
		<-ctx.Done()
		<-release
		out <- agent.TurnDoneEvent{Interrupted: true}
	}
	d := newDriver(e.a)
	e.a.input.SetValue("change it")
	_, cmd := press(e.a, "enter")
	d.start(cmd)
	<-started
	d.start(e.a.undoCmd())
	e.a.Update(subEv("s1", "muse", agent.SubStateEvent{ID: "s1", State: agent.StateRunning}))
	close(release)
	d.until(t, func() bool { return !e.a.running })
	if !e.hasNote("sub-agents are still working: wait or press esc first") || e.a.restoring {
		t.Fatalf("notes %q restoring %v", e.notes(), e.a.restoring)
	}
	if len(e.texts()) != 2 {
		t.Fatalf("nothing may be undone: %q", e.texts())
	}
}

func TestAtLaunchClearsUndoInputs(t *testing.T) {
	e := newUndoEnv(t, true)
	e.step("one", func() { e.write("a.txt", "1") })
	e.undo()
	if len(e.a.undoInputs) != 1 {
		t.Fatal("setup")
	}
	if !e.a.beforeNewWork(true) || len(e.a.undoInputs) != 0 {
		t.Fatalf("undoInputs %v", e.a.undoInputs)
	}
}

func TestHelpStatesUndoLimits(t *testing.T) {
	h := helpText()
	for _, w := range []string{"ignored files", "files outside the project", "effects of commands elsewhere", "nested repositories"} {
		if !strings.Contains(h, w) {
			t.Fatalf("help lacks %q", w)
		}
	}
}

// A name that turns from a folder into a file and back inside one step:
// /undo and /redo have no false "not restored", also after a kill.
func TestUndoFileFolderSwapsInOneStep(t *testing.T) {
	e := newUndoEnv(t, true)
	e.step("setup", func() { e.write("x/y", "y0") })
	e.sess.Append(provider.Message{Role: provider.User, Content: "swap"})
	b1, s1, a1 := e.takeAt()
	os.RemoveAll(e.path("x"))
	e.write("x", "now a file")
	m := e.take()
	e.sess.AddSnap(session.Snap{Step: e.sess.Step(), Before: b1, After: m, Seq: s1, At: a1})
	b2, s2, a2 := e.takeAt()
	os.Remove(e.path("x"))
	e.write("x/y", "y2")
	e.sess.AddSnap(session.Snap{Step: e.sess.Step(), Before: b2, After: e.take(), Seq: s2, At: a2})
	for i := 0; i < 2; i++ {
		e.undo()
		eq(t, "undo", e.read("x/y"), "y0")
		if strings.Contains(e.screen(), "not restored") {
			t.Fatalf("screen:\n%s", e.screen())
		}
		e.redo()
		eq(t, "redo", e.read("x/y"), "y2")
		if strings.Contains(e.screen(), "not restored") {
			t.Fatalf("screen:\n%s", e.screen())
		}
	}
	// Killed after the marker of an undo: reopen, /redo, then /undo again.
	e.undo()
	e.redo()
	saved := e.take()
	if err := e.sess.Undo(session.Undone{From: e.sess.Step(), Saved: saved, Files: []string{"sub/x", "sub/x/y"}}); err != nil {
		t.Fatal(err)
	}
	e.reopen()
	e.redo()
	eq(t, "redo after kill", e.read("x/y"), "y2")
	e.undo()
	eq(t, "undo after kill", e.read("x/y"), "y0")
	if strings.Contains(e.screen(), "not restored") {
		t.Fatalf("screen:\n%s", e.screen())
	}
}
