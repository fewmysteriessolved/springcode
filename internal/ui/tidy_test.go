package ui

import (
	"context"
	"fmt"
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

// --- Task 2: tool blocks ---

// Every call is its own block: "✓ Read path", no grouping.
func TestToolCallsAreSeparateBlocks(t *testing.T) {
	c := &chat{dir: "/p"}
	readCall(c, "1", "/p/a.go")
	readCall(c, "2", "/p/b.go")
	c.AddThink("thought 2.0s")
	if len(c.items) != 3 {
		t.Fatalf("want 3 rows, got %d", len(c.items))
	}
	out := plain(c.View(100))
	for _, want := range []string{"✓ Read a.go\n\n  ✓ Read b.go", "thought 2.0s"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q:\n%s", want, out)
		}
	}
}

func TestToolOutputBoxFolds(t *testing.T) {
	c := &chat{}
	var lines []string
	for i := 1; i <= 25; i++ {
		lines = append(lines, fmt.Sprintf("out%d", i))
	}
	c.Apply(agent.ToolStartEvent{ID: "1", Name: "shell", Args: `{"command":"ls"}`})
	c.Apply(agent.ToolEndEvent{ID: "1", Result: tool.Result{Title: "ls", Output: strings.Join(lines, "\n")}})
	out := plain(c.View(80))
	if !strings.Contains(out, "✓ Shell ls") || !strings.Contains(out, "out10") || strings.Contains(out, "out11") {
		t.Fatalf("folded output wrong:\n%s", out)
	}
	if !strings.Contains(out, "… (15 lines hidden)") {
		t.Fatalf("missing hidden marker:\n%s", out)
	}
	if !c.collapsible(c.items[0]) {
		t.Fatal("a long output should be collapsible")
	}
	c.items[0].open = true
	if out := plain(c.View(80)); !strings.Contains(out, "out25") || strings.Contains(out, "hidden") {
		t.Fatalf("open output wrong:\n%s", out)
	}
}

// A long or multi-line command is shown in full under the header.
func TestShellCommandShownWhenLong(t *testing.T) {
	c := &chat{}
	cmd := "echo one &&\necho two"
	c.Apply(agent.ToolStartEvent{ID: "1", Name: "shell", Args: `{"command":"echo one &&\necho two"}`})
	c.Apply(agent.ToolEndEvent{ID: "1", Result: tool.Result{Title: "echo one &&"}})
	out := plain(c.View(80))
	if !strings.Contains(out, "    echo two") {
		t.Fatalf("command %q not shown:\n%s", cmd, out)
	}
}

func TestToolRunningSpinner(t *testing.T) {
	c := &chat{frame: "⠋"}
	c.Apply(agent.ToolStartEvent{ID: "2", Name: "read", Args: `{"path":"a.go"}`})
	if out := plain(c.View(80)); !strings.Contains(out, "⠋ Read a.go") {
		t.Fatalf("running row wrong:\n%s", out)
	}
	if !c.toolRunning() {
		t.Fatal("toolRunning must see the call")
	}
}

func TestToolFailureVisible(t *testing.T) {
	c := &chat{}
	c.Apply(agent.ToolStartEvent{ID: "2", Name: "read", Args: `{"path":"a.go"}`})
	c.Apply(agent.ToolEndEvent{ID: "2", Err: errString("no such file")})
	if out := plain(c.View(80)); !strings.Contains(out, "✗ Read a.go") || !strings.Contains(out, "no such file") {
		t.Fatalf("failure not shown:\n%s", out)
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
	if !strings.Contains(out, "Read internal/ui/util.go") || !strings.Contains(out, "Read /etc/hosts") {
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
	if !strings.Contains(out, "thought 1.0s\n\n  ✓ Read a.go") {
		t.Fatalf("tool block should follow the think row:\n%q", out)
	}
	if !regexp.MustCompile(`go *\n\n`).MatchString(out) {
		t.Fatalf("want a blank line after the user message:\n%q", out)
	}
}

func TestResumeRebuildsToolBlocks(t *testing.T) {
	msgs := []provider.Message{
		{Role: provider.User, Content: "hi"},
		{Role: provider.Assistant, ToolCalls: []provider.ToolCall{{ID: "1", Name: "read", Args: `{"path":"a.go"}`}, {ID: "2", Name: "grep"}}},
		{Role: provider.ToolRole, ToolCallID: "1", Content: "x"},
		{Role: provider.ToolRole, ToolCallID: "2", Content: "y"},
	}
	items := itemsFromMessages(msgs)
	if len(items) != 3 || items[1].kind != itemTool || items[2].kind != itemTool {
		t.Fatalf("want user + 2 tools, got %d items", len(items))
	}
	c := &chat{items: items}
	if out := plain(c.View(80)); !strings.Contains(out, "✓ Read a.go") || !strings.Contains(out, " x") {
		t.Fatalf("rebuilt block wrong:\n%s", out)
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
	a.chat.Apply(agent.ToolStartEvent{ID: "3", Name: "read"})
	a.chat.Apply(agent.ToolEndEvent{ID: "3", Result: tool.Result{Title: "c.go", Output: strings.Repeat("line\n", 30)}})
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
	tap(a, "alt+up") // starts at the last collapsible row: c.go's long output
	if a.chat.Selected() < 0 || a.chat.items[a.chat.Selected()].name != "read" {
		t.Fatalf("cursor should be on the c.go call, at %d", a.chat.Selected())
	}
	tap(a, "alt+up") // the think row (short reads are skipped)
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

func TestMCPToolLabelKept(t *testing.T) {
	c := &chat{}
	c.Apply(agent.ToolStartEvent{ID: "2", Name: "github_search"})
	c.Apply(agent.ToolEndEvent{ID: "2", Result: tool.Result{Title: "3 results"}})
	if out := plain(c.View(80)); !strings.Contains(out, "✓ github_search 3 results") {
		t.Fatalf("MCP row wrong:\n%s", out)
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

func TestTurnFooter(t *testing.T) {
	c := &chat{}
	c.AddUser("hi")
	c.Apply(agent.TextEvent{Text: "hello"})
	c.Apply(agent.TurnDoneEvent{})
	c.AddFooter("nuwacom/deepseek-v4", 134*time.Second)
	out := plain(c.View(80))
	if !strings.Contains(out, "hello\n\n  ◇ deepseek-v4 via nuwacom 2m 14s") {
		t.Fatalf("footer wrong:\n%q", out)
	}
	for d, want := range map[time.Duration]string{850 * time.Millisecond: "850ms", 12 * time.Second: "12s", 63 * time.Minute: "1h 3m"} {
		if got := fmtElapsed(d); got != want {
			t.Errorf("fmtElapsed(%v) = %q, want %q", d, got, want)
		}
	}
}
