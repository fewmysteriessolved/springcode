package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/tool"
)

type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time      { return c.t }
func (c *fakeClock) add(d time.Duration) { c.t = c.t.Add(d) }

// speedApp starts a turn whose agent never sends anything; tests feed events
// to onAgent directly under a fake clock.
func speedApp(t *testing.T) (*app, *fakeClock) {
	t.Helper()
	clk := &fakeClock{t: time.Unix(1000, 0)}
	a := New(Deps{Spring: spring(), Run: func(ctx context.Context, _ string, _ chan<- agent.Event) { <-ctx.Done() }}).(*app)
	a.now = clk.now
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	a.input.SetValue("go")
	a.submit()
	t.Cleanup(func() {
		if a.cancel != nil {
			a.cancel()
		}
	})
	return a, clk
}

func feed(a *app, evs ...agent.Event) {
	for _, e := range evs {
		a.onAgent(e)
	}
}

func TestSpeedFooter(t *testing.T) {
	a, clk := speedApp(t)
	clk.add(2 * time.Second)
	feed(a, agent.TextEvent{Text: "hello"})
	clk.add(2 * time.Second)
	feed(a, agent.UsageEvent{CompletionTokens: 120})
	if v := plain(a.chat.View(80)); !strings.Contains(v, "thought 2.0s · 120 tok · 60.0 tok/s") {
		t.Fatalf("no footer:\n%s", v)
	}
}

func TestSpeedFooterMs(t *testing.T) {
	a, clk := speedApp(t)
	clk.add(640 * time.Millisecond)
	feed(a, agent.TextEvent{Text: "hello"})
	clk.add(time.Second)
	feed(a, agent.UsageEvent{CompletionTokens: 10})
	if v := plain(a.chat.View(80)); !strings.Contains(v, "thought 640ms · 10 tok · 10.0 tok/s") {
		t.Fatalf("no ms footer:\n%s", v)
	}
	// Under 100 ms of generation: no tok/s.
	a2, clk2 := speedApp(t)
	clk2.add(time.Second)
	feed(a2, agent.TextEvent{Text: "x"})
	clk2.add(50 * time.Millisecond)
	feed(a2, agent.UsageEvent{CompletionTokens: 3})
	v := plain(a2.chat.View(80))
	if !strings.Contains(v, "thought 1.0s · 3 tok") || strings.Contains(v, "tok/s") {
		t.Fatalf("short generation footer:\n%s", v)
	}
}

func TestSpeedEstimated(t *testing.T) {
	a, clk := speedApp(t)
	clk.add(time.Second)
	feed(a, agent.TextEvent{Text: "hello"})
	clk.add(2 * time.Second)
	feed(a, agent.UsageEvent{CompletionTokens: 100, Estimated: true})
	if v := plain(a.chat.View(80)); !strings.Contains(v, "thought 1.0s · ~100 tok · ~50.0 tok/s") {
		t.Fatalf("no estimated footer:\n%s", v)
	}
}

func TestSpeedStatusItem(t *testing.T) {
	a, clk := speedApp(t)
	if s := plain(renderStatusbar(a.state(), defaultStatusItems, 120)); strings.Contains(s, "tok/s") {
		t.Fatalf("speed before first request: %s", s)
	}
	clk.add(time.Second)
	feed(a, agent.TextEvent{Text: "a"})
	clk.add(2 * time.Second)
	feed(a, agent.TextEvent{Text: strings.Repeat("x", 400)}) // 100 est tokens over 2 s
	s := plain(renderStatusbar(a.state(), defaultStatusItems, 120))
	if !strings.Contains(s, "ctx") || !strings.Contains(s, "50 tok/s") {
		t.Fatalf("live speed: %s", s)
	}
	if strings.Index(s, "ctx") > strings.Index(s, "tok/s") {
		t.Fatalf("speed not after ctx: %s", s)
	}
	feed(a, agent.UsageEvent{CompletionTokens: 200}, agent.TurnDoneEvent{})
	if s := plain(renderStatusbar(a.state(), defaultStatusItems, 120)); !strings.Contains(s, "100 tok/s") {
		t.Fatalf("idle speed should show last request: %s", s)
	}
	if v := plain(a.sidebarView(30)); !strings.Contains(v, "last: 1.0s · 100.0 tok/s") {
		t.Fatalf("sidebar:\n%s", v)
	}
}

func TestSpeedAcrossToolRounds(t *testing.T) {
	a, clk := speedApp(t)
	clk.add(time.Second)
	feed(a, agent.TextEvent{Text: "let me look"})
	clk.add(time.Second)
	feed(a, agent.UsageEvent{CompletionTokens: 20},
		agent.ToolStartEvent{ID: "1", Name: "read"},
		agent.ToolEndEvent{ID: "1", Result: tool.Result{Title: "a"}})
	clk.add(3 * time.Second)
	feed(a, agent.TextEvent{Text: "done"})
	clk.add(2 * time.Second)
	feed(a, agent.UsageEvent{CompletionTokens: 40}, agent.TurnDoneEvent{})
	v := plain(a.chat.View(80))
	if !strings.Contains(v, "thought 1.0s · 20 tok · 20.0 tok/s") || !strings.Contains(v, "thought 3.0s · 40 tok · 20.0 tok/s") {
		t.Fatalf("want two footers:\n%s", v)
	}
	if n := strings.Count(v, "thought "); n != 2 {
		t.Fatalf("footers = %d", n)
	}
}

func TestThinkingRowDuringReasoning(t *testing.T) {
	a, clk := speedApp(t)
	clk.add(time.Second)
	feed(a, agent.ReasoningEvent{Text: "hmm"})
	clk.add(3 * time.Second)
	feed(a, agent.ReasoningEvent{Text: "hmm"})
	a.refresh()
	v := plain(a.chat.View(80))
	if !strings.Contains(v, "thinking… 4s") || strings.Contains(v, "hmm") {
		t.Fatalf("thinking row:\n%s", v)
	}
	feed(a, agent.TextEvent{Text: "answer"})
	if strings.Contains(plain(a.chat.View(80)), "thinking") {
		t.Fatal("thinking row should end with text")
	}
}

func TestLiveThinkingToggle(t *testing.T) {
	a, _ := speedApp(t)
	view := func() string { return plain(a.View()) }
	stream := func(events ...agent.Event) {
		for _, event := range events {
			a.Update(agentMsg{ev: event})
			a.Update(spinner.TickMsg{})
		}
	}
	stream(agent.ReasoningEvent{Text: "private", Summary: "  "})
	tap(a, "alt+up")
	if a.chat.Selected() >= 0 {
		t.Fatal("empty summary is selectable")
	}
	stream(agent.ReasoningEvent{Summary: "Checking"})
	if strings.Contains(view(), "Checking") {
		t.Fatal("summary started expanded")
	}
	tap(a, "alt+up")
	tap(a, "enter")
	stream(agent.ReasoningEvent{Summary: " inputs"})
	if !strings.Contains(view(), "Checking inputs") {
		t.Fatal(view())
	}
	tap(a, "enter")
	stream(agent.ReasoningEvent{Summary: " now"})
	if strings.Contains(view(), "Checking") {
		t.Fatal(view())
	}
	tap(a, "enter")
	if v := view(); strings.Count(v, "Checking inputs now") != 1 || strings.Contains(v, "private") {
		t.Fatal(v)
	}
	stream(agent.TextEvent{Text: "Done"}, agent.UsageEvent{CompletionTokens: 1}, agent.TurnDoneEvent{})
	if !strings.Contains(view(), "Checking inputs now") {
		t.Fatal("finishing the turn collapsed the summary")
	}
	tap(a, "enter")
	if strings.Contains(view(), "Checking") {
		t.Fatal("completed summary did not collapse")
	}
	tap(a, "enter")
	if !strings.Contains(view(), "Checking inputs now") {
		t.Fatal("completed summary did not reopen")
	}
}

func TestToolOnlyReplySpeed(t *testing.T) {
	a, clk := speedApp(t)
	clk.add(1500 * time.Millisecond)
	feed(a, agent.ToolArgsEvent{Bytes: 12})
	clk.add(1500 * time.Millisecond)
	feed(a, agent.UsageEvent{CompletionTokens: 90})
	if v := plain(a.chat.View(80)); !strings.Contains(v, "thought 1.5s · 90 tok · 60.0 tok/s") {
		t.Fatalf("tool-only footer:\n%s", v)
	}
}

func TestReasoningDoesNotRefresh(t *testing.T) {
	a, clk := speedApp(t)
	before := a.refreshes
	for i := 0; i < 5; i++ {
		clk.add(time.Second)
		feed(a, agent.ReasoningEvent{Text: "hm"}, agent.ToolArgsEvent{Bytes: 4})
	}
	if a.refreshes != before {
		t.Fatalf("refreshes %d -> %d", before, a.refreshes)
	}
	// The spinner tick still redraws, and the status bar renders from state.
	a.Update(a.spin.Tick())
	if a.refreshes == before {
		t.Fatal("spinner tick did not refresh")
	}
}
