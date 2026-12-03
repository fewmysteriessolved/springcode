package ui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/project"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/session"
	"github.com/fewmysteriessolved/springcode/internal/testutil"
	"github.com/fewmysteriessolved/springcode/internal/tool"
)

type sessEnv struct {
	a     *app
	d     *driver
	store session.Store
	root  string
	mock  *testutil.MockServer
}

// newSessEnv builds an app over a real agent whose mock provider answers each
// turn with "reply N".
func newSessEnv(t *testing.T, replies int) *sessEnv {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	var script [][]string
	for i := 1; i <= replies; i++ {
		c, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": "reply " + string(rune('0'+i))}}}})
		script = append(script, []string{string(c), `{"choices":[{"delta":{},"finish_reason":"stop"}]}`, "[DONE]"})
	}
	mock := testutil.NewMock(t, script...)
	store := session.Store{Root: t.TempDir()}
	sess, err := store.New(root, "m")
	if err != nil {
		t.Fatal(err)
	}
	ag := &agent.Agent{
		Provider: provider.NewOpenAI(mock.URL, "", nil), Model: "m", Tools: tool.NewRegistry(tool.Builtins()...),
		Session: sess, Dir: root, Project: project.Project{Dir: root, Root: root},
		Rules: permission.NewRules(new(permission.Mode), permission.Set{}, nil),
	}
	m, _ := New(Deps{Agent: ag, Store: store, Spring: spring(), Config: testConfig()}).Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	a := m.(*app)
	d := newDriver(a)
	d.start(a.Init())
	return &sessEnv{a: a, d: d, store: store, root: root, mock: mock}
}

// say sends a message through the input and waits for the turn to finish.
func (e *sessEnv) say(t *testing.T, text, want string) {
	t.Helper()
	e.a.input.SetValue(text)
	_, cmd := press(e.a, "enter")
	e.d.start(cmd)
	e.d.until(t, func() bool { return !e.a.running && strings.Contains(plain(e.a.chat.View(120)), want) })
}

// slash runs a typed slash command the way the input does.
func (e *sessEnv) slash(t *testing.T, text string) {
	t.Helper()
	cmd, ok := e.a.runSlashArgs(text)
	if !ok {
		t.Fatalf("%q was not handled as a command", text)
	}
	e.d.start(cmd)
}

func (e *sessEnv) id() string { return e.a.deps.Agent.Session.Metadata().ID }

func (e *sessEnv) notes() string {
	var b strings.Builder
	for _, it := range e.a.chat.items {
		if it.kind == itemNote {
			b.WriteString(it.text + "\n")
		}
	}
	return b.String()
}

func contents(t *testing.T, s *session.Session) []string {
	t.Helper()
	var out []string
	for _, m := range s.View() {
		out = append(out, string(m.Role)+":"+m.Content)
	}
	return out
}

func TestRenamePersistsAcrossReopen(t *testing.T) {
	e := newSessEnv(t, 1)
	e.say(t, "hello", "reply 1")
	e.slash(t, "/rename  My shiny title ")
	if e.a.sessionTitle != "My shiny title" {
		t.Fatalf("sidebar title = %q", e.a.sessionTitle)
	}
	s, err := e.store.Open(e.id())
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Metadata().Title; got != "My shiny title" {
		t.Fatalf("reopened title = %q", got)
	}
	metas, _ := e.store.List(e.root)
	if len(metas) != 1 || metas[0].Title != "My shiny title" {
		t.Fatalf("list = %+v", metas)
	}
}

func TestSessionListFilter(t *testing.T) {
	e := newSessEnv(t, 0)
	for _, title := range []string{"alpha work", "beta work", "gamma play"} {
		s, err := e.store.New(e.root, "m")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SetTitle(title); err != nil {
			t.Fatal(err)
		}
	}
	press(e.a, "ctrl+s")
	if e.a.dlg == nil || e.a.dlg.kind != dlgSessions {
		t.Fatal("the session list did not open")
	}
	total := len(e.a.dlg.list.VisibleItems())
	if total < 3 {
		t.Fatalf("items = %d", total)
	}
	press(e.a, "/")
	for _, r := range "work" {
		_, cmd := press(e.a, string(r))
		e.d.start(cmd)
	}
	// Filtering runs as a command; wait for its result to narrow the list.
	e.d.until(t, func() bool { return len(e.a.dlg.list.VisibleItems()) == 2 })
	press(e.a, "enter") // accept the filter
	items := e.a.dlg.list.VisibleItems()
	if len(items) != 2 {
		t.Fatalf("filtered to %d items, want 2", len(items))
	}
	for _, it := range items {
		if !strings.Contains(it.(sessionItem).meta.Title, "work") {
			t.Fatalf("unexpected item %+v", it)
		}
	}
	_, cmd := press(e.a, "esc") // clears the filter, dialog stays
	e.d.start(cmd)
	if e.a.dlg == nil {
		t.Fatal("esc closed the dialog instead of clearing the filter")
	}
	if got := len(e.a.dlg.list.VisibleItems()); got != total {
		t.Fatalf("after clearing: %d items, want %d", got, total)
	}
}

func TestTimelineJumpsToMessage(t *testing.T) {
	e := newSessEnv(t, 2)
	e.say(t, "first question", "reply 1")
	e.say(t, "second question", "reply 2")
	e.slash(t, "/timeline")
	if e.a.dlg == nil || e.a.dlg.kind != dlgMessages {
		t.Fatal("timeline did not open")
	}
	if n := len(e.a.dlg.list.VisibleItems()); n != 4 {
		t.Fatalf("timeline items = %d, want 4", n)
	}
	e.a.dlg.list.Select(2) // "second question"
	want := e.a.dlg.list.SelectedItem().(messageItem)
	if !strings.Contains(want.label, "second question") {
		t.Fatalf("selected %q", want.label)
	}
	press(e.a, "enter")
	if e.a.dlg != nil {
		t.Fatal("dialog still open")
	}
	if e.a.chat.sel != want.index+1 {
		t.Fatalf("selection = %d, want %d", e.a.chat.sel, want.index+1)
	}
	if got := e.a.chat.items[e.a.chat.Selected()].text; got != "second question" {
		t.Fatalf("cursor on %q", got)
	}
	if e.a.follow {
		t.Fatal("still following the bottom after a jump")
	}
}

func TestFindMatchesAndNoMatch(t *testing.T) {
	e := newSessEnv(t, 2)
	e.say(t, "needle in here", "reply 1")
	e.say(t, "plain text", "reply 2")
	e.slash(t, "/find NEEDLE")
	if e.a.dlg == nil || e.a.dlg.kind != dlgMessages {
		t.Fatal("find did not open")
	}
	items := e.a.dlg.list.VisibleItems()
	if len(items) != 1 || !strings.Contains(items[0].(messageItem).label, "needle in here") {
		t.Fatalf("matches = %+v", items)
	}
	press(e.a, "esc")
	e.slash(t, "/find nonexistentxyz")
	if e.a.dlg == nil {
		t.Fatal("find with no match did not open a dialog")
	}
	if n := len(e.a.dlg.list.VisibleItems()); n != 0 {
		t.Fatalf("matches = %d, want 0", n)
	}
	if s := plain(e.a.View()); !strings.Contains(s, "No items") {
		t.Fatalf("no-match state is not reported:\n%s", s)
	}
}

func TestExportFileAndClipboard(t *testing.T) {
	e := newSessEnv(t, 1)
	e.say(t, "export me", "reply 1")
	var copied []string
	old := writeOSC52
	writeOSC52 = func(s string) { copied = append(copied, s) }
	t.Cleanup(func() { writeOSC52 = old })

	dir := t.TempDir()
	md := filepath.Join(dir, "s.md")
	e.slash(t, "/export md "+md)
	b, err := os.ReadFile(md)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"## user\n\nexport me", "## assistant\n\nreply 1"} {
		if !strings.Contains(string(b), w) {
			t.Fatalf("markdown lacks %q:\n%s", w, b)
		}
	}
	js := filepath.Join(dir, "s.json")
	e.slash(t, "/export json "+js)
	b, err = os.ReadFile(js)
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if err := json.Unmarshal(b, &rows); err != nil {
		t.Fatalf("export is not JSON: %v\n%s", err, b)
	}
	if len(rows) != 2 || !strings.Contains(string(b), "export me") || !strings.Contains(string(b), "reply 1") {
		t.Fatalf("json rows = %d:\n%s", len(rows), b)
	}
	// An existing file is never overwritten.
	e.slash(t, "/export md "+md)
	if !strings.Contains(e.notes(), "exists") {
		t.Fatalf("overwrite not refused: %q", e.notes())
	}
	if len(copied) != 0 {
		t.Fatal("file export touched the clipboard")
	}

	e.slash(t, "/export md clipboard")
	e.slash(t, "/export json")
	if len(copied) != 2 {
		t.Fatalf("clipboard writes = %d", len(copied))
	}
	if !strings.Contains(copied[0], "## user\n\nexport me") {
		t.Fatalf("clipboard markdown: %q", copied[0])
	}
	if !json.Valid([]byte(copied[1])) || !strings.Contains(copied[1], "reply 1") {
		t.Fatalf("clipboard json: %q", copied[1])
	}
}

func TestForkAtEarlierMessageIsIndependent(t *testing.T) {
	e := newSessEnv(t, 4)
	e.say(t, "one", "reply 1")
	e.say(t, "two", "reply 2")
	origID := e.id()

	e.slash(t, "/fork")
	if e.a.dlg == nil || e.a.dlg.kind != dlgFork {
		t.Fatal("fork did not open")
	}
	if n := len(e.a.dlg.list.VisibleItems()); n != 2 {
		t.Fatalf("fork choices = %d, want 2", n)
	}
	e.a.dlg.list.Select(1)
	press(e.a, "enter")
	forkID := e.id()
	if forkID == origID {
		t.Fatal("fork stayed on the original session")
	}
	if got := contents(t, e.a.deps.Agent.Session); strings.Join(got, "|") != "user:one|assistant:reply 1" {
		t.Fatalf("fork history = %v", got)
	}
	if e.a.input.Value() != "two" {
		t.Fatalf("input = %q, want the chosen message", e.a.input.Value())
	}
	var texts []string
	for _, it := range e.a.chat.items {
		texts = append(texts, it.text)
	}
	if strings.Contains(strings.Join(texts, "|"), "two") {
		t.Fatalf("chat shows messages past the fork point: %v", texts)
	}

	// Continue the fork; the mock's third reply serves it.
	e.a.input.SetValue("fork only")
	_, cmd := press(e.a, "enter")
	e.d.start(cmd)
	e.d.until(t, func() bool { return !e.a.running && strings.Contains(plain(e.a.chat.View(120)), "reply 3") })
	// Go back to the original and check it is untouched.
	e.a.resume(origID)
	if e.id() != origID {
		t.Fatal("could not return to the original")
	}
	e.say(t, "orig only", "reply 4")

	fork, err := e.store.Open(forkID)
	if err != nil {
		t.Fatal(err)
	}
	orig, err := e.store.Open(origID)
	if err != nil {
		t.Fatal(err)
	}
	wantFork := []string{"user:one", "assistant:reply 1", "user:fork only", "assistant:reply 3"}
	wantOrig := []string{"user:one", "assistant:reply 1", "user:two", "assistant:reply 2", "user:orig only", "assistant:reply 4"}
	if got := contents(t, fork); strings.Join(got, "|") != strings.Join(wantFork, "|") {
		t.Fatalf("fork = %v, want %v", got, wantFork)
	}
	if got := contents(t, orig); strings.Join(got, "|") != strings.Join(wantOrig, "|") {
		t.Fatalf("original = %v, want %v", got, wantOrig)
	}
}

func TestForkFirstMessageGivesEmptyForkAndSendAlternates(t *testing.T) {
	e := newSessEnv(t, 3)
	e.say(t, "one", "reply 1")
	e.slash(t, "/fork")
	e.a.dlg.list.Select(0)
	press(e.a, "enter")
	if got := contents(t, e.a.deps.Agent.Session); len(got) != 0 {
		t.Fatalf("fork history = %v, want empty", got)
	}
	if e.a.input.Value() != "one" {
		t.Fatalf("input = %q", e.a.input.Value())
	}
	_, cmd := press(e.a, "enter")
	e.d.start(cmd)
	e.d.until(t, func() bool { return !e.a.running && strings.Contains(plain(e.a.chat.View(120)), "reply 2") })
	if got := contents(t, e.a.deps.Agent.Session); strings.Join(got, "|") != "user:one|assistant:reply 2" {
		t.Fatalf("fork after send = %v", got)
	}
}

func TestForkImageSurvivesOriginalDeletion(t *testing.T) {
	e := newSessEnv(t, 0)
	orig := e.a.deps.Agent.Session
	img := provider.Image{MIME: "image/png", Data: []byte("not-really-a-png"), Width: 1, Height: 1}
	if err := orig.Append(provider.Message{Role: provider.User, Content: "look at this", Images: []provider.Image{img}}); err != nil {
		t.Fatal(err)
	}
	if err := orig.Append(provider.Message{Role: provider.Assistant, Content: "seen"}); err != nil {
		t.Fatal(err)
	}
	if err := orig.Append(provider.Message{Role: provider.User, Content: "next"}); err != nil {
		t.Fatal(err)
	}
	origID := e.id()
	e.slash(t, "/fork")
	e.a.dlg.list.Select(1)
	press(e.a, "enter")
	forkID := e.id()
	if forkID == origID {
		t.Fatal("did not switch to the fork")
	}
	// Leave the fork, so the original can be deleted from the list.
	e.a.resume(forkID)
	if err := e.store.DeleteTree(e.root, origID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(e.store.Root, origID+".jsonl.images")); !os.IsNotExist(err) {
		t.Fatalf("original images remain: %v", err)
	}
	fork, err := e.store.Open(forkID)
	if err != nil {
		t.Fatal(err)
	}
	h := fork.View()
	if len(h) != 2 || len(h[0].Images) != 1 || string(h[0].Images[0].Data) != string(img.Data) || h[0].Images[0].MIME != "image/png" {
		t.Fatalf("fork image lost: %+v", h)
	}
}

func TestDeleteSessionWithConfirmation(t *testing.T) {
	e := newSessEnv(t, 0)
	victim, _ := e.store.New(e.root, "m")
	_ = victim.SetTitle("victim")
	child, err := e.store.NewChild(e.root, "m", victim.Metadata().ID, "kid")
	if err != nil {
		t.Fatal(err)
	}
	press(e.a, "ctrl+s")
	for i, it := range e.a.dlg.list.Items() {
		if it.(sessionItem).meta.ID == victim.Metadata().ID {
			e.a.dlg.list.Select(i)
		}
	}
	press(e.a, "ctrl+d")
	if e.a.dlg.deleteTarget == nil || !strings.Contains(plain(e.a.View()), "Delete session") {
		t.Fatal("no confirmation shown")
	}
	press(e.a, "n")
	if _, err := e.store.Open(victim.Metadata().ID); err != nil {
		t.Fatalf("cancelled delete removed the session: %v", err)
	}
	press(e.a, "ctrl+d")
	press(e.a, "y")
	if _, err := e.store.Open(victim.Metadata().ID); err == nil {
		t.Fatal("session survived delete")
	}
	if _, err := e.store.Open(child.Metadata().ID); err == nil {
		t.Fatal("sub-agent session survived delete")
	}
}

func TestRenameEmptyKeepsTitle(t *testing.T) {
	e := newSessEnv(t, 1)
	e.say(t, "hello", "reply 1")
	e.slash(t, "/rename Keep me")
	e.slash(t, "/rename   ")
	if got := e.a.deps.Agent.Session.Metadata().Title; got != "Keep me" {
		t.Fatalf("title = %q", got)
	}
	if !strings.Contains(e.notes(), "usage: /rename <title>") {
		t.Fatalf("no usage note:\n%s", e.notes())
	}
}

func TestExportClipboardTooLargeSuggestsFile(t *testing.T) {
	var copied []string
	old := writeOSC52
	writeOSC52 = func(s string) { copied = append(copied, s) }
	defer func() { writeOSC52 = old }()
	e := newSessEnv(t, 1)
	e.say(t, strings.Repeat("x", 2*maxClipboardExport), "reply 1")
	e.slash(t, "/export md clipboard")
	if len(copied) != 0 || !strings.Contains(e.notes(), "too large") || !strings.Contains(e.notes(), "file") {
		t.Fatalf("copied %d; notes:\n%s", len(copied), e.notes())
	}
	// A small session still copies.
	e2 := newSessEnv(t, 1)
	e2.say(t, "hi", "reply 1")
	e2.slash(t, "/export md")
	if len(copied) != 1 {
		t.Fatalf("small export copied %d times", len(copied))
	}
}
