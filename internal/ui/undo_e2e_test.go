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

// TestUndoRedoEndToEnd runs a real agent against a mock server with a real
// tracker in a temp project: the agent's write tool changes a file, the user
// edits it by hand, /undo restores what it was before the step, and /redo
// brings the hand edit back. Chat and input are checked at each point.
func TestUndoRedoEndToEnd(t *testing.T) {
	base := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	root := filepath.Join(base, "repo")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "a.txt")
	if err := os.WriteFile(file, []byte("original\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(map[string]string{"path": file, "content": "by the agent\n"})
	call, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{
		"tool_calls": []any{map[string]any{"index": 0, "id": "c1", "type": "function",
			"function": map[string]any{"name": "write", "arguments": string(args)}}}}}}})
	mock := testutil.NewMock(t,
		[]string{string(call), `{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`, "[DONE]"},
		[]string{`{"choices":[{"delta":{"content":"all written"}}]}`, `{"choices":[{"delta":{},"finish_reason":"stop"}]}`, "[DONE]"})

	proj := project.Project{Dir: root, Root: root}
	tr, err := snapshot.Start(proj, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store := session.Store{Root: t.TempDir()}
	sess, err := store.New(root, "m")
	if err != nil {
		t.Fatal(err)
	}
	ag := &agent.Agent{
		Provider: provider.NewOpenAI(mock.URL, "", nil), Model: "m", Tools: tool.NewRegistry(tool.Builtins()...),
		Session: sess, Dir: root, Project: proj,
		Rules: permission.NewRules(new(permission.Mode), permission.Set{}, nil),
	}
	m, _ := New(Deps{Agent: ag, Store: store, Spring: spring(), Config: testConfig(),
		StartTracker: func() (*snapshot.Tracker, error) { return tr, nil }}).Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	a := m.(*app)
	d := newDriver(a)
	d.start(a.Init())
	d.until(t, func() bool { return a.trackerReady })

	read := func() string { b, _ := os.ReadFile(file); return string(b) }
	screen := func() string { return plain(a.chat.View(120)) }

	userRow := func(text string) bool {
		for _, it := range a.chat.items {
			if it.kind == itemUser && it.text == text {
				return true
			}
		}
		return false
	}

	// The agent writes the file through the mock.
	a.input.SetValue("write the file")
	_, cmd := press(a, "enter")
	d.start(cmd)
	d.until(t, func() bool { return !a.running && strings.Contains(screen(), "all written") })
	if got := read(); got != "by the agent\n" {
		t.Fatalf("after the turn: %q", got)
	}
	if !userRow("write the file") {
		t.Fatal("the typed message is not in the chat")
	}
	if n := len(mock.Requests()); n != 2 {
		t.Fatalf("requests = %d, want 2", n)
	}

	// The user edits it by hand, then takes the step back.
	if err := os.WriteFile(file, []byte("my edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d.start(a.undoCmd())
	d.until(t, func() bool { return !a.restoring && strings.Contains(screen(), "undone: 1 file restored") })
	if got := read(); got != "original\n" {
		t.Fatalf("after /undo: %q", got)
	}
	if got := a.input.Value(); got != "write the file" {
		t.Fatalf("input after /undo: %q", got)
	}
	if s := screen(); strings.Contains(s, "all written") || userRow("write the file") {
		t.Fatalf("the undone step is still in the chat:\n%s", s)
	}

	// /redo brings back the hand edit, the messages, and empties the input.
	d.start(a.redoCmd())
	d.until(t, func() bool { return !a.restoring && strings.Contains(screen(), "redone:") })
	if got := read(); got != "my edit\n" {
		t.Fatalf("after /redo: %q", got)
	}
	if got := a.input.Value(); got != "" {
		t.Fatalf("input after /redo: %q", got)
	}
	if s := screen(); !strings.Contains(s, "all written") || !userRow("write the file") {
		t.Fatalf("redo did not bring the step back:\n%s", s)
	}
}
