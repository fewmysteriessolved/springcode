package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/agent"
)

func retryEv(attempt int, delay time.Duration, reason string) agent.RetryEvent {
	return agent.RetryEvent{Attempt: attempt, Max: 10, Delay: delay, Reason: reason}
}

func TestRetryRow(t *testing.T) {
	a, clk := speedApp(t)
	clk.add(time.Second)
	feed(a, agent.ReasoningEvent{Text: "secret thoughts"}, agent.TextEvent{Text: "half an answ"})
	if !strings.Contains(plain(a.chat.View(80)), "half an answ") {
		t.Fatal("partial not shown")
	}
	feed(a, retryEv(2, 4*time.Second, "HTTP 503: overloaded"))
	v := plain(a.chat.View(80))
	if !strings.Contains(v, "retrying in 4s (2/10): HTTP 503: overloaded") {
		t.Fatalf("no retry row:\n%s", v)
	}
	if strings.Contains(v, "half an answ") || strings.Contains(v, "thinking") {
		t.Fatalf("partial or thinking row still shown:\n%s", v)
	}
	// It counts down with the clock, once per second, and never below 0.
	clk.add(1500 * time.Millisecond)
	a.refresh()
	if v := plain(a.chat.View(80)); !strings.Contains(v, "retrying in 3s (2/10)") {
		t.Fatalf("countdown:\n%s", v)
	}
	clk.add(10 * time.Second)
	if v := plain(a.chat.View(80)); !strings.Contains(v, "retrying in 0s (2/10)") {
		t.Fatalf("after the wait:\n%s", v)
	}
	// The next attempt replaces the row when it streams.
	feed(a, agent.TextEvent{Text: "fresh"})
	v = plain(a.chat.View(80))
	if strings.Contains(v, "retrying") || strings.Count(v, "fresh") != 1 || strings.Contains(v, "half") {
		t.Fatalf("after the next attempt:\n%s", v)
	}
	// Reasoning of the failed attempt never reaches the think row.
	feed(a, agent.UsageEvent{CompletionTokens: 5})
	a.chat.SetOpen(true)
	if strings.Contains(plain(a.chat.View(80)), "secret thoughts") {
		t.Fatal("reasoning of the failed attempt kept")
	}
}

func TestRetryRowEndsWithReasoningOrToolArgs(t *testing.T) {
	for _, ev := range []agent.Event{agent.ReasoningEvent{Text: "x"}, agent.ToolArgsEvent{Bytes: 3}, agent.TurnDoneEvent{}} {
		a, _ := speedApp(t)
		feed(a, retryEv(1, 2*time.Second, "r"))
		feed(a, ev)
		if strings.Contains(plain(a.chat.View(80)), "retrying") {
			t.Fatalf("%T did not end the retry row", ev)
		}
	}
}

func TestRetryRestartsTimers(t *testing.T) {
	a, clk := speedApp(t)
	clk.add(30 * time.Second) // the failed attempt took long
	feed(a, retryEv(1, 2*time.Second, "r"))
	clk.add(2*time.Second + 1500*time.Millisecond)
	feed(a, agent.TextEvent{Text: "ok"})
	clk.add(time.Second)
	feed(a, agent.UsageEvent{CompletionTokens: 10})
	// Thought time counts from the new attempt's start (after the wait).
	if v := plain(a.chat.View(80)); !strings.Contains(v, "thought 1.5s") {
		t.Fatalf("footer:\n%s", v)
	}
}

func TestRetryReasonOneLine(t *testing.T) {
	a, _ := speedApp(t)
	feed(a, retryEv(1, 2*time.Second, "a\nb\x1b[0m"))
	v := plain(a.chat.View(80))
	if !strings.Contains(v, "retrying in 2s (1/10): a b") {
		t.Fatalf("row:\n%s", v)
	}
}

func TestRetryRowUnreachable(t *testing.T) {
	a, _ := speedApp(t)
	feed(a, agent.RetryEvent{Attempt: 12, Max: 0, Delay: 30 * time.Second, Reason: "no such host"})
	if v := plain(a.chat.View(80)); !strings.Contains(v, "retrying in 30s (12): no such host") {
		t.Fatalf("row:\n%s", v)
	}
}

func TestSubagentRetryRow(t *testing.T) {
	m, _ := newDialogApp(t, nil)
	a := m.(*app)
	clk := &fakeClock{t: time.Unix(1000, 0)}
	a.now = clk.now
	a.chat.now = clk.now
	a.Update(subEv("s1", "muse", agent.SubStateEvent{ID: "s1", State: agent.StateRunning}))
	a.subs["s1"].sub.chat.now = clk.now
	a.Update(subEv("s1", "muse", agent.TextEvent{Text: "part"}))
	a.Update(subEv("s1", "muse", retryEv(3, 8*time.Second, "HTTP 429: slow")))
	s := a.subs["s1"].sub
	if got := s.stateText(clk.now()); got != "retrying in 8s (3/10)" {
		t.Fatalf("state text %q", got)
	}
	if v := plain(a.chat.View(120)); !strings.Contains(v, "retrying in 8s (3/10)") {
		t.Fatalf("row:\n%s", v)
	}
	if !s.working() {
		t.Fatal("a retrying sub-agent is still working")
	}
	clk.add(3 * time.Second)
	if got := s.stateText(clk.now()); got != "retrying in 5s (3/10)" {
		t.Fatalf("state text %q", got)
	}
	for _, it := range s.chat.items {
		if strings.Contains(it.text, "part") {
			t.Fatal("partial of the failed attempt kept in the sub-agent's chat")
		}
	}
	// The next attempt streams: back to running.
	a.Update(subEv("s1", "muse", agent.TextEvent{Text: "fresh"}))
	if got := s.stateText(clk.now()); got != agent.StateRunning {
		t.Fatalf("state text %q", got)
	}
	a.Update(subEv("s1", "muse", retryEv(1, 2*time.Second, "r")))
	a.Update(subEv("s1", "muse", agent.SubStateEvent{ID: "s1", State: agent.StateDone}))
	if got := s.stateText(clk.now()); got != agent.StateDone {
		t.Fatalf("state text after done %q", got)
	}
}
