package ui

import (
	"fmt"
	"strings"
	"testing"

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
	for _, want := range []string{"edit", "a.go +1 -1", "@@ -1 +1 @@", "-old line", "+new line"} {
		if !strings.Contains(out, want) {
			t.Errorf("view missing %q:\n%s", want, out)
		}
	}
}

func TestChatToolError(t *testing.T) {
	c := &chat{}
	c.Apply(agent.ToolStartEvent{ID: "1", Name: "bash"})
	c.Apply(agent.ToolEndEvent{ID: "1", Err: fmt.Errorf("boom")})
	if out := plain(c.View(80)); !strings.Contains(out, "✗ boom") {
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
