package ui

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/tool"
)

func readCall(c *chat, id, path string) {
	c.Apply(agent.ToolStartEvent{ID: id, Name: "read"})
	c.Apply(agent.ToolEndEvent{ID: id, Result: tool.Result{Title: path}})
}

// --- Task 1: think rows ---

func TestThinkRowCollapsed(t *testing.T) {
	c := &chat{}
	c.AddReasoning("secret plan")
	c.AddThink("thought 3.2s · 412 tok")
	out := plain(c.View(80))
	if !strings.Contains(out, "▸ thought 3.2s · 412 tok") {
		t.Fatalf("no collapsed think row:\n%s", out)
	}
	if strings.Contains(out, "secret plan") {
		t.Fatalf("reasoning visible while collapsed:\n%s", out)
	}
}

func TestThinkRowExpand(t *testing.T) {
	c := &chat{}
	c.AddReasoning("first idea")
	c.AddThink("thought 1.0s")
	c.SetOpen(true)
	out := plain(c.View(80))
	if !strings.Contains(out, "▾ thought 1.0s") || !strings.Contains(out, "    first idea") {
		t.Fatalf("expanded think row wrong:\n%s", out)
	}
}

func TestThinkRowNoReasoningNotCollapsible(t *testing.T) {
	c := &chat{}
	c.AddThink("thought 1.0s")
	out := plain(c.View(80))
	if strings.Contains(out, "▸") || !strings.Contains(out, "thought 1.0s") {
		t.Fatalf("want a plain row without marker:\n%s", out)
	}
	if c.collapsible(c.items[0]) {
		t.Fatal("think row without reasoning must not be collapsible")
	}
}

func TestFmtThoughtMinutes(t *testing.T) {
	if got := fmtThought(113400 * time.Millisecond); got != "1m53s" {
		t.Fatalf("got %q", got)
	}
	if got := fmtThought(3200 * time.Millisecond); got != "3.2s" {
		t.Fatalf("got %q", got)
	}
}

func TestThinkExpandCapped(t *testing.T) {
	c := &chat{}
	c.AddReasoning(strings.Repeat("line of thought\n", 6000))
	c.AddThink("thought 9.0s")
	c.SetOpen(true)
	out := plain(c.View(80))
	if n := strings.Count(out, "line of thought"); n != thinkMaxLines {
		t.Fatalf("want %d reasoning lines, got %d", thinkMaxLines, n)
	}
	if !strings.Contains(out, "more lines") {
		t.Fatal("missing truncation note")
	}
}

func TestReasoningResetsPerRequest(t *testing.T) {
	c := &chat{}
	c.AddUser("hi")
	c.AddReasoning("old")
	c.AddUser("again") // a cancelled request never produced a think row
	c.AddReasoning("new")
	c.AddThink("thought 1.0s")
	c.SetOpen(true)
	if out := plain(c.View(80)); strings.Contains(out, "old") {
		t.Fatalf("stale reasoning leaked:\n%s", out)
	}
}

// --- Task 2: groups ---

func TestGroupConsecutiveReads(t *testing.T) {
	c := &chat{dir: "/p"}
	readCall(c, "1", "/p/a.go")
	readCall(c, "2", "/p/b.go")
	c.Apply(agent.ToolStartEvent{ID: "3", Name: "grep"})
	c.Apply(agent.ToolEndEvent{ID: "3", Result: tool.Result{Title: "foo (2 matches)"}})
	readCall(c, "4", "/p/c.go")
	readCall(c, "5", "/p/d.go")
	if len(c.items) != 1 {
		t.Fatalf("want 1 group, got %d items", len(c.items))
	}
	out := plain(c.View(100))
	if !strings.Contains(out, "▸ read 4 · grep 1 · a.go, b.go, c.go, …") {
		t.Fatalf("group summary wrong:\n%s", out)
	}
}

func TestGroupBrokenByEdit(t *testing.T) {
	c := &chat{}
	readCall(c, "1", "a.go")
	c.Apply(agent.ToolStartEvent{ID: "2", Name: "edit"})
	c.Apply(agent.ToolEndEvent{ID: "2", Result: tool.Result{Title: "a.go +1 -1"}})
	readCall(c, "3", "b.go")
	if len(c.items) != 3 {
		t.Fatalf("want 3 rows, got %d", len(c.items))
	}
}

func TestGroupBrokenByText(t *testing.T) {
	c := &chat{}
	readCall(c, "1", "a.go")
	c.Apply(agent.TextEvent{Text: "now"})
	readCall(c, "2", "b.go")
	if len(c.items) != 3 {
		t.Fatalf("want 3 rows, got %d", len(c.items))
	}
}

func TestGroupSpansThinkRows(t *testing.T) {
	c := &chat{}
	readCall(c, "1", "a.go")
	c.AddReasoning("hmm")
	c.AddThink("thought 2.0s") // a request with no text: stays inside the group
	readCall(c, "2", "b.go")
	if len(c.items) != 1 || c.items[0].kind != itemGroup {
		t.Fatalf("want one group, got %d items", len(c.items))
	}
	c.SetOpen(true)
	if out := plain(c.View(80)); !strings.Contains(out, "thought 2.0s") {
		t.Fatalf("think row missing from open group:\n%s", out)
	}
}

func TestGroupSingleIsPlainRow(t *testing.T) {
	c := &chat{}
	readCall(c, "1", "a.go")
	out := plain(c.View(80))
	if strings.Contains(out, "▸") || !strings.Contains(out, "read  a.go") {
		t.Fatalf("single call should be a plain row:\n%s", out)
	}
}

func TestGroupExpandShowsCalls(t *testing.T) {
	c := &chat{}
	readCall(c, "1", "a.go")
	readCall(c, "2", "b.go")
	c.SetOpen(true)
	out := plain(c.View(80))
	if !strings.Contains(out, "▾ read 2") || !strings.Contains(out, "read  a.go") || !strings.Contains(out, "read  b.go") {
		t.Fatalf("open group wrong:\n%s", out)
	}
}

func TestGroupRunningSpinner(t *testing.T) {
	c := &chat{frame: "⠋"}
	readCall(c, "1", "a.go")
	c.Apply(agent.ToolStartEvent{ID: "2", Name: "read"})
	if out := plain(c.View(80)); !strings.Contains(out, "read 2") || !strings.Contains(out, "⠋") {
		t.Fatalf("running group wrong:\n%s", out)
	}
	if !c.toolRunning() {
		t.Fatal("toolRunning must see calls inside groups")
	}
}

func TestGroupFailureVisible(t *testing.T) {
	c := &chat{}
	readCall(c, "1", "a.go")
	c.Apply(agent.ToolStartEvent{ID: "2", Name: "read"})
	c.Apply(agent.ToolEndEvent{ID: "2", Err: errString("no such file")})
	if out := plain(c.View(80)); !strings.Contains(out, "✗ 1") {
		t.Fatalf("failure not in summary:\n%s", out)
	}
}

type errString string

func (e errString) Error() string { return string(e) }

func TestRelativePaths(t *testing.T) {
	c := &chat{dir: "/Users/x/proj"}
	readCall(c, "1", "/Users/x/proj/internal/ui/util.go")
	c.Apply(agent.TextEvent{Text: "x"})
	readCall(c, "2", "/etc/hosts")
	out := plain(c.View(100))
	if !strings.Contains(out, "read  internal/ui/util.go") || !strings.Contains(out, "read  /etc/hosts") {
		t.Fatalf("paths wrong:\n%s", out)
	}
}

func TestToolRowsSitUnderText(t *testing.T) {
	c := &chat{}
	c.AddUser("go")
	c.Apply(agent.TextEvent{Text: "looking"})
	c.AddThink("thought 1.0s")
	readCall(c, "1", "a.go")
	c.waiting = false
	out := plain(c.View(80))
	if strings.Contains(out, "\n\n\n") {
		t.Fatalf("more than one blank line between rows:\n%q", out)
	}
	if !strings.Contains(out, "thought 1.0s\n  read  a.go") {
		t.Fatalf("tool row should sit directly under the think row:\n%q", out)
	}
	if !regexp.MustCompile(`go *\n\n`).MatchString(out) {
		t.Fatalf("want a blank line after the user message:\n%q", out)
	}
}

func TestResumeRebuildsGroups(t *testing.T) {
	msgs := []provider.Message{
		{Role: provider.User, Content: "hi"},
		{Role: provider.Assistant, ToolCalls: []provider.ToolCall{{ID: "1", Name: "read"}, {ID: "2", Name: "grep"}}},
		{Role: provider.ToolRole, ToolCallID: "1", Content: "x"},
		{Role: provider.ToolRole, ToolCallID: "2", Content: "y"},
	}
	items := itemsFromMessages(msgs)
	if len(items) != 2 || items[1].kind != itemGroup {
		t.Fatalf("want user + group, got %d items", len(items))
	}
}

// --- Task 3: cursor and commands ---

func tidyApp(t *testing.T) *app {
	a := newTestApp(func(ctx context.Context, _ string, out chan<- agent.Event) { out <- agent.TurnDoneEvent{} }).(*app)
	a.chat.AddReasoning("r1")
	a.chat.AddThink("thought 1.0s")
	readCall(&a.chat, "1", "a.go")
	a.chat.Apply(agent.TextEvent{Text: "text"})
	readCall(&a.chat, "2", "b.go")
	readCall(&a.chat, "3", "c.go")
	a.chat.waiting = false
	a.refresh()
	return a
}

func tap(a *app, k string) {
	var msg tea.KeyMsg
	switch k {
	case "alt+up":
		msg = tea.KeyMsg{Type: tea.KeyUp, Alt: true}
	case "alt+down":
		msg = tea.KeyMsg{Type: tea.KeyDown, Alt: true}
	case "enter":
		msg = tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		msg = tea.KeyMsg{Type: tea.KeyEsc}
	case "space":
		msg = tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}
	}
	a.Update(msg)
}

func TestCursorMovesOverCollapsible(t *testing.T) {
	a := tidyApp(t)
	tap(a, "alt+up") // starts at the last collapsible row: the b/c group
	if a.chat.Selected() < 0 || a.chat.items[a.chat.Selected()].kind != itemGroup {
		t.Fatalf("cursor should be on the group, at %d", a.chat.Selected())
	}
	tap(a, "alt+up") // the think row (single read a.go is skipped)
	if a.chat.items[a.chat.Selected()].kind != itemThink {
		t.Fatalf("cursor should be on the think row, at %d", a.chat.Selected())
	}
	if out := plain(a.chat.View(80)); !strings.Contains(out, "› ▸ thought 1.0s") {
		t.Fatalf("cursor marker missing:\n%s", out)
	}
}

func TestEnterTogglesCursorRow(t *testing.T) {
	a := tidyApp(t)
	tap(a, "alt+up")
	tap(a, "enter")
	if !a.chat.items[a.chat.Selected()].open {
		t.Fatal("enter should open the cursor row")
	}
	tap(a, "space")
	if a.chat.items[a.chat.Selected()].open {
		t.Fatal("space should close it again")
	}
}

func TestEnterSendsWhenNoCursor(t *testing.T) {
	var got string
	m := newTestApp(func(ctx context.Context, text string, out chan<- agent.Event) {
		got = text
		out <- agent.TurnDoneEvent{}
	})
	m = typeText(m, "hello")
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	pump(t, m, cmd)
	if got != "hello" {
		t.Fatalf("enter with no cursor should send, run got %q", got)
	}
}

func TestEscClearsCursor(t *testing.T) {
	a := tidyApp(t)
	tap(a, "alt+up")
	tap(a, "esc")
	if a.chat.Selected() != -1 {
		t.Fatalf("esc should clear the cursor, got %d", a.chat.Selected())
	}
}

func TestExpandCollapseCommands(t *testing.T) {
	a := tidyApp(t)
	runCommand(a, "expand")
	for _, it := range a.chat.items {
		if a.chat.collapsible(it) && !it.open {
			t.Fatal("/expand left a row closed")
		}
	}
	runCommand(a, "collapse")
	for _, it := range a.chat.items {
		if it.open {
			t.Fatal("/collapse left a row open")
		}
	}
}

func TestCursorResetOnClear(t *testing.T) {
	a := tidyApp(t)
	tap(a, "alt+up")
	a.chat.reset(nil)
	if a.chat.Selected() != -1 {
		t.Fatal("cursor not reset")
	}
	tap(a, "alt+up") // no rows: must not panic
}

func runCommand(a *app, name string) {
	for _, c := range commandList() {
		if c.Name == name {
			c.Run(a)
			return
		}
	}
	panic("no command " + name)
}

func TestMCPToolsGroup(t *testing.T) {
	c := &chat{}
	readCall(c, "1", "a.go")
	c.Apply(agent.ToolStartEvent{ID: "2", Name: "github_search"})
	c.Apply(agent.ToolEndEvent{ID: "2", Result: tool.Result{Title: "3 results"}})
	if len(c.items) != 1 || c.items[0].kind != itemGroup {
		t.Fatalf("MCP call should join the group, got %d items", len(c.items))
	}
	c.Apply(agent.ToolStartEvent{ID: "3", Name: "shell"})
	if len(c.items) != 2 {
		t.Fatal("shell must get its own row")
	}
}

func TestEscInterruptsBeforeClearingCursor(t *testing.T) {
	a := tidyApp(t)
	tap(a, "alt+up")
	cancelled := false
	a.running, a.cancel = true, func() { cancelled = true }
	tap(a, "esc")
	if !cancelled {
		t.Fatal("esc while running must interrupt the turn")
	}
	if a.chat.Selected() < 0 {
		t.Fatal("the selection should survive the interrupt")
	}
}
