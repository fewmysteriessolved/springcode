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
	"github.com/fewmysteriessolved/springcode/internal/snapshot"
	"github.com/fewmysteriessolved/springcode/internal/testutil"
	"github.com/fewmysteriessolved/springcode/internal/tool"
)

// TestUndoAfterMultiFilePatch has a gpt model change three files with one
// apply_patch call (add, update, delete); /undo restores every one of them.
func TestUndoAfterMultiFilePatch(t *testing.T) {
	base := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	root := filepath.Join(base, "repo")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"a.txt": "one\ntwo\n", "gone.txt": "bye\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	patch := "*** Begin Patch\n*** Update File: a.txt\n@@\n one\n-two\n+TWO\n*** Delete File: gone.txt\n*** Add File: new.txt\n+fresh\n*** End Patch"
	args, _ := json.Marshal(map[string]string{"patchText": patch})
	call, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{
		"tool_calls": []any{map[string]any{"index": 0, "id": "c1", "type": "function",
			"function": map[string]any{"name": "apply_patch", "arguments": string(args)}}}}}}})
	mock := testutil.NewMock(t,
		[]string{string(call), `{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`, "[DONE]"},
		[]string{`{"choices":[{"delta":{"content":"patched it"}}]}`, `{"choices":[{"delta":{},"finish_reason":"stop"}]}`, "[DONE]"})

	proj := project.Project{Dir: root, Root: root}
	tr, err := snapshot.Start(proj, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store := session.Store{Root: t.TempDir()}
	sess, err := store.New(root, "gpt-5")
	if err != nil {
		t.Fatal(err)
	}
	ag := &agent.Agent{
		Provider: provider.NewOpenAI(mock.URL, "", nil), Model: "gpt-5",
		Tools:   tool.NewRegistry(append(tool.Builtins(), tool.NewPatch())...),
		Session: sess, Dir: root, Project: proj,
		Rules: permission.NewRules(new(permission.Mode), permission.Set{}, nil),
	}
	m, _ := New(Deps{Agent: ag, Store: store, Spring: spring(), Config: testConfig(),
		StartTracker: func() (*snapshot.Tracker, error) { return tr, nil }}).Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	a := m.(*app)
	d := newDriver(a)
	d.start(a.Init())
	d.until(t, func() bool { return a.trackerReady })
	read := func(name string) (string, bool) {
		b, err := os.ReadFile(filepath.Join(root, name))
		return string(b), err == nil
	}
	screen := func() string { return plain(a.chat.View(120)) }

	a.input.SetValue("patch it")
	_, cmd := press(a, "enter")
	d.start(cmd)
	d.until(t, func() bool { return !a.running && strings.Contains(screen(), "patched it") })
	if got, _ := read("a.txt"); got != "one\nTWO\n" {
		t.Fatalf("a.txt after the turn: %q", got)
	}
	if _, ok := read("gone.txt"); ok {
		t.Fatal("gone.txt was not deleted")
	}
	if got, _ := read("new.txt"); got != "fresh\n" {
		t.Fatalf("new.txt after the turn: %q", got)
	}
	// The chat row shows the diff of every file.
	for _, want := range []string{"a.txt", "gone.txt", "new.txt"} {
		if !strings.Contains(screen(), want) {
			t.Errorf("the tool row does not show %s:\n%s", want, screen())
		}
	}
	names := map[string]bool{}
	var body struct {
		Tools []struct{ Function struct{ Name string } }
	}
	if err := json.Unmarshal(mock.Requests()[0], &body); err != nil {
		t.Fatal(err)
	}
	for _, x := range body.Tools {
		names[x.Function.Name] = true
	}
	if !names["apply_patch"] || names["edit"] || names["write"] {
		t.Errorf("the request offered %v", names)
	}

	d.start(a.undoCmd())
	d.until(t, func() bool { return !a.restoring && strings.Contains(screen(), "undone: 3 files restored") })
	if got, _ := read("a.txt"); got != "one\ntwo\n" {
		t.Errorf("a.txt after /undo: %q", got)
	}
	if got, ok := read("gone.txt"); !ok || got != "bye\n" {
		t.Errorf("gone.txt after /undo: %q %v", got, ok)
	}
	if _, ok := read("new.txt"); ok {
		t.Error("new.txt is still there after /undo")
	}
}
