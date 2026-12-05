package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/tool"
)

func plain(s string) string { return ansi.Strip(s) }

func TestChatToolRow(t *testing.T) {
	c := &chat{}
	diff := "@@ -1 +1 @@\n-old line\n+new line"
	c.Apply(agent.ToolStartEvent{ID: "1", Name: "edit"})
	c.Apply(agent.ToolEndEvent{ID: "1", Result: tool.Result{Title: "a.go +1 -1", Diff: diff}})
	out := plain(c.View(80))
	for _, want := range []string{"✓ Edit", "a.go +1 -1", "@@ -1 +1 @@", "-old line", "+new line"} {
		if !strings.Contains(out, want) {
			t.Errorf("view missing %q:\n%s", want, out)
		}
	}
}

func TestChatToolError(t *testing.T) {
	c := &chat{}
	c.Apply(agent.ToolStartEvent{ID: "1", Name: "bash"})
	c.Apply(agent.ToolEndEvent{ID: "1", Err: fmt.Errorf("boom")})
	if out := plain(c.View(80)); !strings.Contains(out, "✗ Bash") || !strings.Contains(out, "boom") {
		t.Errorf("missing error row:\n%s", out)
	}
}

func TestChatDiffFold(t *testing.T) {
	c := &chat{}
	lines := []string{"@@ -1,99 +1,99 @@"}
	for i := 1; i < 100; i++ {
		lines = append(lines, fmt.Sprintf("+line%d", i))
	}
	c.Apply(agent.ToolStartEvent{ID: "1", Name: "write"})
	c.Apply(agent.ToolEndEvent{ID: "1", Result: tool.Result{Title: "x", Diff: strings.Join(lines, "\n")}})
	out := plain(c.View(80))
	if !strings.Contains(out, "… 80 more lines") {
		t.Errorf("missing fold marker:\n%s", out)
	}
	if strings.Contains(out, "+line50") {
		t.Errorf("folded diff shows too much")
	}
	c.ExpandDiffs()
	out = plain(c.View(80))
	if !strings.Contains(out, "+line99") || strings.Contains(out, "more lines") {
		t.Errorf("expand failed:\n%s", out)
	}
}

func TestChatInterrupted(t *testing.T) {
	c := &chat{}
	c.Apply(agent.TextEvent{Text: "partial"})
	c.Apply(agent.TurnDoneEvent{Interrupted: true})
	if out := plain(c.View(80)); !strings.Contains(out, "[interrupted]") {
		t.Errorf("missing marker:\n%s", out)
	}
}

func TestChatUserAndAssistant(t *testing.T) {
	c := &chat{}
	c.AddUser("hello there")
	c.Apply(agent.TextEvent{Text: "general "})
	c.Apply(agent.TextEvent{Text: "kenobi"})
	out := plain(c.View(80))
	if !strings.Contains(out, "hello there") || !strings.Contains(out, "general kenobi") {
		t.Errorf("unexpected view:\n%s", out)
	}
}

func TestStreamingDoesNotRerenderMarkdown(t *testing.T) {
	calls := 0
	old := renderMarkdown
	longest := 0
	renderMarkdown = func(text string, width int) (string, error) {
		calls++
		longest = max(longest, len(text))
		return old(text, width)
	}
	defer func() { renderMarkdown = old }()

	c := &chat{}
	for i := 0; i < 1000; i++ {
		c.Apply(agent.TextEvent{Text: "word **bold** `code` "})
		c.View(80) // what refresh does after every delta
	}
	// One unbroken line: rendered live only while short, then plain.
	if longest > maxLiveTail || calls > maxLiveTail/20+1 {
		t.Fatalf("glamour ran %d times while streaming, on up to %d bytes", calls, longest)
	}
	calls = 0
	c.Apply(agent.ToolStartEvent{ID: "1", Name: "read"}) // the text segment is complete
	c.View(80)
	c.View(80)
	if calls != 1 {
		t.Fatalf("glamour ran %d times after completion, want 1 (cached)", calls)
	}
	c.View(60) // width change re-renders
	if calls != 2 {
		t.Fatalf("glamour calls = %d after width change, want 2", calls)
	}
	c.Apply(agent.TextEvent{Text: "tail"})
	c.Apply(agent.TurnDoneEvent{})
	c.View(60)
	if calls != 3 {
		t.Fatalf("second segment: glamour calls = %d, want 3", calls)
	}
	if out := plain(c.View(80)); !strings.Contains(out, "bold") || !strings.Contains(out, "tail") {
		t.Errorf("rendered text missing:\n%s", out)
	}
}

func TestStreamingRendersCompleteLines(t *testing.T) {
	calls := 0
	old := renderMarkdown
	renderMarkdown = func(text string, width int) (string, error) {
		if strings.HasPrefix(text, "Some **bold** words.") { // a completed prefix, not the partial line
			calls++
		}
		return old(text, width)
	}
	defer func() { renderMarkdown = old }()

	c := &chat{}
	for _, d := range []string{"Some **bold", "** words.\n", "```go\nfunc ", "f() {}\n", "x := 1"} {
		c.Apply(agent.TextEvent{Text: d})
		c.View(80)
		c.View(80) // a second refresh with no new line reuses the cache
	}
	if calls != 3 {
		t.Fatalf("glamour re-rendered the reply %d times, want 3 (once per completed line)", calls)
	}
	out := plain(c.View(80))
	if strings.Contains(out, "**") || strings.Contains(out, "```") {
		t.Errorf("raw markdown shown while streaming:\n%s", out)
	}
	for _, want := range []string{"Some bold words.", "func f() {}", "x := 1"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
}

func BenchmarkStreamDelta(b *testing.B) {
	c := &chat{}
	for i := 0; i < 2000; i++ {
		c.Apply(agent.TextEvent{Text: "some streamed words with **markdown** "})
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c.Apply(agent.TextEvent{Text: "more "})
		c.View(80)
	}
}

func TestThinkingRow(t *testing.T) {
	c := &chat{frame: "⠋"}
	thinking := func() bool { return strings.Contains(plain(c.View(80)), "⠋ thinking") }

	c.AddUser("hi")
	if !thinking() {
		t.Fatal("no thinking row after the user message")
	}
	c.Apply(agent.TextEvent{Text: "Hel"})
	if thinking() {
		t.Fatal("thinking row still shown while text streams")
	}
	c.Apply(agent.ToolStartEvent{ID: "1", Name: "read"})
	if thinking() {
		t.Fatal("thinking row shown while a tool runs")
	}
	c.Apply(agent.ToolEndEvent{ID: "1"})
	if !thinking() {
		t.Fatal("no thinking row after the tool finished")
	}
	c.Apply(agent.TurnDoneEvent{})
	if thinking() {
		t.Fatal("thinking row shown after the turn ended")
	}
}

func TestThinkingElapsed(t *testing.T) {
	c := &chat{frame: "⠋"}
	c.AddUser("hi")
	c.waitSince = c.waitSince.Add(-3 * time.Second)
	if out := plain(c.View(80)); !strings.Contains(out, "thinking… 3s") {
		t.Fatalf("want elapsed seconds, got:\n%s", out)
	}
}
