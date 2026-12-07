package ui

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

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
	// A closed row is its header alone, with the line count.
	if !strings.Contains(out, "✓ Shell ls ▸ 25 lines") || strings.Contains(out, "out1") {
		t.Fatalf("folded output wrong:\n%s", out)
	}
	if !c.collapsible(c.items[0]) {
		t.Fatal("a long output should be collapsible")
	}
	c.items[0].open = true
	if out := plain(c.View(80)); !strings.Contains(out, "out25") || strings.Contains(out, "hidden") {
		t.Fatalf("open output wrong:\n%s", out)
	}
}

// A long or multi-line command is shown in full under the header once the
// row is open; a closed row is the header alone, and can be opened.
func TestShellCommandShownWhenLong(t *testing.T) {
	c := &chat{}
	cmd := "echo one &&\necho two"
	c.Apply(agent.ToolStartEvent{ID: "1", Name: "shell", Args: `{"command":"echo one &&\necho two"}`})
	c.Apply(agent.ToolEndEvent{ID: "1", Result: tool.Result{Title: "echo one &&"}})
	if out := plain(c.View(80)); strings.Contains(out, "echo two") {
		t.Fatalf("closed row shows the command:\n%s", out)
	}
	if !c.collapsible(c.items[0]) {
		t.Fatal("a cut-short command should be openable")
	}
	c.items[0].open = true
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
	if !strings.Contains(out, "thought 1.0s\n\n  looking\n\n  ✓ Read a.go") {
		t.Fatalf("think row first, then the text, then the tool block:\n%q", out)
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
	c.SetOpen(true)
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

// --- Project 4, Task 3: Markdown and turn polish ---

// finalReply is a finished assistant reply rendered at width.
func finalReply(text string, width int) (string, string) {
	c := &chat{}
	c.Apply(agent.TextEvent{Text: text})
	c.Apply(agent.TurnDoneEvent{})
	out := c.View(width)
	return out, plain(out)
}

func TestInlineCodeHasNoBackgroundOrPadding(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(prev)
	raw, txt := finalReply("Keeps `(go.mod, go.sum, cmd/)` tight, see `x`.", 80)
	if strings.Contains(raw, "\x1b[48") || strings.Contains(raw, ";48;") {
		t.Fatalf("code span has a background: %q", raw)
	}
	if !strings.Contains(raw, "\x1b[") {
		t.Fatalf("no colour at all, test is blind: %q", raw)
	}
	if want := "  Keeps (go.mod, go.sum, cmd/) tight, see x."; strings.TrimRight(txt, " ") != want {
		t.Fatalf("spaces added around a span:\n got %q\nwant %q", txt, want)
	}
}

func TestInlineCodeKeepsPunctuationInList(t *testing.T) {
	_, txt := finalReply("- one (`go.mod`, `go.sum`)\n- two `cmd/`.", 80)
	for _, want := range []string{"(go.mod, go.sum)", "two cmd/."} {
		if !strings.Contains(txt, want) {
			t.Errorf("%q missing in:\n%s", want, txt)
		}
	}
}

func TestUnclosedBacktickIsLiteral(t *testing.T) {
	for _, tc := range []struct{ name, text, want string }{
		{"trailing", "I wrote the block with the wrong tag (`", "I wrote the block with the wrong tag (`"},
		{"mid text", "a ` b and more words", "a ` b and more words"},
		{"odd count", "use `a` and `b` then ` stray text", "use a and b then ` stray text"},
		{"fence left open", "before\n\n```go\nfunc main() {}\nmore text", "more text"},
		{"closed span stays a span", "run `ls` now", "run ls now"},
	} {
		_, txt := finalReply(tc.text, 80)
		if !strings.Contains(txt, tc.want) {
			t.Errorf("%s: %q not in\n%s", tc.name, tc.want, txt)
		}
	}
	_, txt := finalReply("before\n\n```go\nfunc main() {}\nmore text", 80)
	if !strings.Contains(txt, "more text") || !strings.Contains(txt, "func main()") {
		t.Errorf("open fence in a finished reply hides text:\n%s", txt)
	}
}

func TestStreamingOpenFenceRendersAsCode(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(prev)
	c := &chat{}
	c.Apply(agent.TextEvent{Text: "see:\n```go\nx := 1\n"})
	raw := c.View(60)
	if !strings.Contains(plain(raw), "x := 1") || strings.Contains(plain(raw), "```") {
		t.Fatalf("open fence while streaming:\n%s", plain(raw))
	}
	// Highlighted as the finished reply will be, so it does not change look.
	got := (&item{text: "see:\n```go\nx := 1\n"}).markdown(60)
	if want := renderAssistant("see:\n```go\nx := 1\n```", 60, true); got != want {
		t.Fatalf("open fence renders unlike the closed one:\n got %q\nwant %q", got, want)
	}
}

func TestLeakedToolCallDetector(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		leaked     bool
	}{
		{"triple", "<<<Tool_CALL>>>{\"name\":\"read\"}<<<END_Tool_CALL>>>", true},
		{"triple lower", "<<<tool_call>>>x<<<end_tool_call>>>", true},
		{"xml", "<tool_call>{\"a\":1}</tool_call>", true},
		{"json only", "{\"name\": \"read\", \"arguments\": {\"path\": \"a\"}}", true},
		{"json in prose", "Call it like {\"name\": \"read\", \"arguments\": {}} please.", false},
		{"json other keys", "{\"name\": \"x\"}", false},
		{"plain", "hello", false},
	} {
		parts := splitLeakedToolCalls(tc.text)
		got := false
		var joined string
		for _, p := range parts {
			got = got || p.leaked
			joined += p.text
		}
		if got != tc.leaked {
			t.Errorf("%s: leaked=%v want %v", tc.name, got, tc.leaked)
		}
		if tc.leaked && strings.TrimSpace(joined) != strings.TrimSpace(tc.text) {
			t.Errorf("%s: parts lose text: %q", tc.name, joined)
		}
	}
	parts := splitLeakedToolCalls("Let me look.\n<tool_call>{}</tool_call>\nDone.")
	if len(parts) != 3 || parts[0].leaked || !parts[1].leaked || parts[2].leaked {
		t.Errorf("mixed reply parts: %+v", parts)
	}
}

func TestLeakedToolCallRendersDimmed(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(prev)
	const note = "tool call written as text, not run"
	for _, text := range []string{
		"<<<Tool_CALL>>>{\"name\":\"read\"}<<<END_Tool_CALL>>>",
		"intro\n<tool_call>{\"name\":\"read\"}</tool_call>",
		"{\"name\": \"read\", \"arguments\": {\"path\": \"a.go\"}}",
	} {
		raw, txt := finalReply(text, 80)
		if !strings.Contains(txt, note) {
			t.Errorf("no note for %q:\n%s", text, txt)
		}
		if !strings.Contains(raw, "\x1b[48") {
			t.Errorf("leaked block is not a shaded code block: %q", raw)
		}
		if !strings.Contains(txt, "read") {
			t.Errorf("leaked text hidden:\n%s", txt)
		}
	}
	_, txt := finalReply("Send {\"name\": \"read\", \"arguments\": {}} to the API.", 80)
	if strings.Contains(txt, note) {
		t.Errorf("prose quoting JSON was flagged:\n%s", txt)
	}
}

func TestLeakedToolCallStoredTextUnchanged(t *testing.T) {
	text := "x <<<Tool_CALL>>>{\"name\":\"a\",\"arguments\":{}}<<<END_Tool_CALL>>> y"
	c := &chat{}
	c.Apply(agent.TextEvent{Text: text})
	c.Apply(agent.TurnDoneEvent{})
	c.View(60)
	c.View(100)
	c.wideLines(c.items[0])
	if c.items[0].text != text {
		t.Fatalf("stored text changed: %q", c.items[0].text)
	}
}

// turn builds user, thinking, a text-then-tool request and a final reply.
func tidyTurn(c *chat) {
	c.AddUser("fix it")
	c.AddReasoning("look at the file first")
	c.Apply(agent.TextEvent{Text: "I'll read it."})
	c.Apply(agent.ToolStartEvent{ID: "1", Name: "read"})
	c.Apply(agent.UsageEvent{})
	c.AddThink("thought 1.2s · ~7 tok · ~3.5 tok/s")
	c.Apply(agent.ToolEndEvent{ID: "1", Result: tool.Result{Title: "main.go"}})
	c.Apply(agent.TextEvent{Text: "Done."})
	c.AddThink("thought 0.4s")
	c.Apply(agent.TurnDoneEvent{})
	c.AddFooter("p/m", 3*time.Second)
}

func TestTurnOrderThinkingToolsReplyFooter(t *testing.T) {
	c := &chat{}
	tidyTurn(c)
	out := plain(c.View(80))
	idx := func(s string) int { return strings.Index(out, s) }
	order := []string{"▌ fix it", "thought 1.2s", "I'll read it.", "✓ Read", "thought 0.4s", "Done.", "◇ m via p"}
	for i := 1; i < len(order); i++ {
		if idx(order[i-1]) < 0 || idx(order[i]) < 0 || idx(order[i-1]) > idx(order[i]) {
			t.Fatalf("%q should come before %q:\n%s", order[i-1], order[i], out)
		}
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if !strings.Contains(lines[len(lines)-1], "◇") {
		t.Fatalf("footer is not last:\n%s", out)
	}
}

func TestThinkRowStaysAboveItsOutputWithoutReasoning(t *testing.T) {
	c := &chat{}
	c.AddUser("hi")
	c.Apply(agent.TextEvent{Text: "answer"})
	c.Apply(agent.ToolStartEvent{ID: "1", Name: "read"})
	c.AddThink("thought 1s")
	c.Apply(agent.ToolEndEvent{ID: "1", Result: tool.Result{Title: "a.go"}})
	c.Apply(agent.TurnDoneEvent{})
	c.AddFooter("p/m", time.Second)
	out := plain(c.View(80))
	if i, j := strings.Index(out, "thought 1s"), strings.Index(out, "answer"); i < 0 || i > j {
		t.Fatalf("think row below its output:\n%s", out)
	}
}

func TestTurnSpacing(t *testing.T) {
	c := &chat{}
	c.AddUser("one")
	c.Apply(agent.TextEvent{Text: "first para\n\nsecond para\n\n- a\n- b"})
	c.Apply(agent.TurnDoneEvent{})
	c.AddFooter("p/m", time.Second)
	c.AddUser("two")
	out := plain(c.View(80))
	if strings.Contains(out, "\n\n\n") {
		t.Fatalf("more than one blank line:\n%q", out)
	}
	out = regexp.MustCompile(`(?m) +$`).ReplaceAllString(out, "")
	for _, want := range []string{"▌ one\n\n  first para\n\n  second para\n\n  • a", "◇ m via p 1s\n\n▌ two"} {
		if !strings.Contains(out, want) {
			t.Errorf("%q missing in:\n%s", want, out)
		}
	}
}

func TestChatGoldens(t *testing.T) {
	builders := map[string]func(c *chat){
		"inline_code_list": func(c *chat) {
			c.AddUser("what changed")
			c.Apply(agent.TextEvent{Text: "Touched:\n\n- the manifest (`go.mod`, `go.sum`, `cmd/`)\n- the `main` package, then `run()`."})
			c.Apply(agent.TurnDoneEvent{})
			c.AddFooter("p/m", 2*time.Second)
		},
		"tool_row": func(c *chat) {
			c.AddUser("read it")
			c.Apply(agent.ToolStartEvent{ID: "1", Name: "read"})
			c.Apply(agent.ToolEndEvent{ID: "1", Result: tool.Result{Title: "main.go", Output: "package main\n\nfunc main() {}"}})
			c.Apply(agent.TextEvent{Text: "It is empty."})
			c.Apply(agent.TurnDoneEvent{})
			c.AddFooter("p/m", 2*time.Second)
		},
		"leaked_tool_call": func(c *chat) {
			c.AddUser("go")
			c.Apply(agent.TextEvent{Text: "Reading now.\n<<<Tool_CALL>>>{\"name\":\"read\",\"arguments\":{\"path\":\"a.go\"}}<<<END_Tool_CALL>>>"})
			c.Apply(agent.TurnDoneEvent{})
			c.AddFooter("p/m", 2*time.Second)
		},
		"unclosed_backtick": func(c *chat) {
			c.AddUser("go")
			c.Apply(agent.TextEvent{Text: "I wrote the block with the wrong tag (`"})
			c.Apply(agent.TurnDoneEvent{})
			c.AddFooter("p/m", 2*time.Second)
		},
		"thinking_tools_reply": tidyTurn,
	}
	for name, build := range builders {
		for _, w := range []int{60, 100} {
			c := &chat{}
			build(c)
			golden(t, fmt.Sprintf("chat_%s_%d.txt", name, w), plain(c.View(w))+"\n")
		}
	}
}

func TestToolCallExamplesAreNotLeaks(t *testing.T) {
	for _, text := range []string{
		"The format is:\n\n```\n<tool_call>{\"name\":\"read\"}</tool_call>\n```\n\nDone.",
		"The format is:\n\n~~~xml\n<<<Tool_CALL>>>x<<<END_Tool_CALL>>>\n~~~\n",
		"Wrap it as `<tool_call>` ... `</tool_call>` tags.",
		"Wrap it as `<tool_call>x</tool_call>` tags.",
	} {
		for _, p := range splitLeakedToolCalls(text) {
			if p.leaked {
				t.Errorf("example flagged as a leak: %q", text)
			}
		}
		_, txt := finalReply(text, 80)
		if strings.Contains(txt, leakedNote) {
			t.Errorf("note shown for %q:\n%s", text, txt)
		}
	}
	// A real leak next to a fenced example is still caught.
	parts := splitLeakedToolCalls("```\n<tool_call>a</tool_call>\n```\n<tool_call>b</tool_call>")
	if len(parts) != 2 || parts[0].leaked || !parts[1].leaked {
		t.Errorf("parts: %+v", parts)
	}
}

func TestTildeFenceKeepsBackticksLiteral(t *testing.T) {
	_, txt := finalReply("~~~\nan odd ` tick\n~~~", 80)
	if !strings.Contains(txt, "an odd ` tick") || strings.Contains(txt, "\\`") {
		t.Errorf("tilde fence content changed:\n%s", txt)
	}
}

func TestThinkInsertKeepsSelectionAndToggles(t *testing.T) {
	a := newTestApp(func(ctx context.Context, _ string, out chan<- agent.Event) { out <- agent.TurnDoneEvent{} }).(*app)
	c := &a.chat
	c.AddUser("go")
	c.Apply(agent.TextEvent{Text: "text"})
	c.Apply(agent.ToolStartEvent{ID: "1", Name: "read"})
	c.Apply(agent.ToolEndEvent{ID: "1", Result: tool.Result{Title: "c.go", Output: strings.Repeat("line\n", 30)}})
	c.waiting = false
	a.refresh()
	tap(a, "alt+up")
	sel := c.items[c.Selected()]
	if sel.kind != itemTool {
		t.Fatalf("want the tool row selected, got kind %v", sel.kind)
	}
	c.reqAfter = c.items[0]    // the request began right after the user message (its usage report comes late)
	c.AddThink("thought 1.0s") // lands above the text and the tool row
	if c.Selected() < 0 || c.items[c.Selected()] != sel {
		t.Fatalf("selection moved off its row (selected %d)", c.Selected())
	}
	if c.items[1].kind != itemThink {
		t.Fatalf("think row not inserted before the reply: %v", c.items[1].kind)
	}
	// The moved row, now holding reasoning, toggles by key and by click.
	think := c.items[1]
	think.reasoning = "private thought"
	a.refresh()
	tap(a, "alt+up")
	tap(a, "alt+up")
	if c.items[c.Selected()] != think {
		t.Fatalf("alt+up did not reach the moved think row (at %d)", c.Selected())
	}
	tap(a, "enter")
	if !think.open || !strings.Contains(plain(a.View()), "private thought") {
		t.Fatal("enter did not open the moved think row")
	}
	tap(a, "enter")
	if think.open {
		t.Fatal("enter did not close it")
	}
	a.refresh()
	click(a, 3, screenRow(t, a, "thought 1.0s"))
	if !think.open || !strings.Contains(plain(a.View()), "private thought") {
		t.Fatalf("click did not open the moved think row:\n%s", plain(a.View()))
	}
	click(a, 3, screenRow(t, a, "thought 1.0s"))
	if think.open {
		t.Fatal("second click did not close it")
	}
}
