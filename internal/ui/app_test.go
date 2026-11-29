package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/fewmysteriessolved/springcode/internal/agent"
)

func typeText(m tea.Model, s string) tea.Model {
	for _, r := range s {
		m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	return m
}

// pump runs cmd and feeds every resulting message back into the model until
// no commands remain or the turn is over. Spinner ticks are dropped.
func pump(t *testing.T, m tea.Model, cmd tea.Cmd) tea.Model {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	queue := []tea.Cmd{cmd}
	for len(queue) > 0 {
		if time.Now().After(deadline) {
			t.Fatal("pump timed out")
		}
		c := queue[0]
		queue = queue[1:]
		if c == nil {
			continue
		}
		msg := c()
		switch v := msg.(type) {
		case tea.BatchMsg:
			queue = append(queue, v...)
			continue
		case spinner.TickMsg:
			continue
		}
		var next tea.Cmd
		m, next = m.Update(msg)
		queue = append(queue, next)
	}
	return m
}

func newTestApp(run func(ctx context.Context, text string, out chan<- agent.Event)) tea.Model {
	m := New(Deps{Run: run})
	m, _ = m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	return m
}

func TestAppSubmitStartsTurn(t *testing.T) {
	var got string
	m := newTestApp(func(ctx context.Context, text string, out chan<- agent.Event) {
		got = text
		out <- agent.TextEvent{Text: "pong"}
		out <- agent.TurnDoneEvent{}
	})
	m = typeText(m, "hi")
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = pump(t, m, cmd)
	if got != "hi" {
		t.Fatalf("run got %q", got)
	}
	view := plain(m.View())
	if !strings.Contains(view, "hi") || !strings.Contains(view, "pong") {
		t.Errorf("chat missing text:\n%s", view)
	}
	if v := m.(*app).input.Value(); v != "" {
		t.Errorf("input not cleared: %q", v)
	}
	if m.(*app).running {
		t.Error("still running after TurnDone")
	}
}

func TestCtrlCCancelsTurnThenQuits(t *testing.T) {
	m := newTestApp(func(ctx context.Context, text string, out chan<- agent.Event) {
		<-ctx.Done()
		out <- agent.TurnDoneEvent{Interrupted: true}
	})
	m = typeText(m, "go")
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	a := m.(*app)
	if !a.running {
		t.Fatal("turn not started")
	}
	m, quit := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if quit != nil {
		if _, ok := quit().(tea.QuitMsg); ok {
			t.Fatal("first ctrl+c quit instead of cancelling")
		}
	}
	m = pump(t, m, cmd)
	if a.running {
		t.Fatal("turn still running after cancel")
	}
	if !strings.Contains(plain(m.View()), "[interrupted]") {
		t.Error("missing interrupted marker")
	}
	// Idle: the first ctrl+c only arms the exit hint, the second quits.
	m, arm := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if isQuit(arm) {
		t.Fatal("first idle ctrl+c quit")
	}
	_, quit = m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if !isQuit(quit) {
		t.Fatal("second idle ctrl+c did not quit")
	}
}

func TestEscInterruptsRunningTurn(t *testing.T) {
	m := newTestApp(func(ctx context.Context, text string, out chan<- agent.Event) {
		out <- agent.TextEvent{Text: "partial "}
		<-ctx.Done()
		out <- agent.TurnDoneEvent{Interrupted: true}
	})
	m = typeText(m, "go")
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	a := m.(*app)
	if !a.running {
		t.Fatal("turn not started")
	}

	// Esc while the turn runs cancels it (like the first ctrl+c), without
	// quitting and without arming the exit hint.
	m, quit := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if isQuit(quit) {
		t.Fatal("esc quit instead of interrupting")
	}
	if a.exitArmed {
		t.Error("esc armed the exit hint while cancelling")
	}
	m = pump(t, m, cmd)
	if a.running {
		t.Fatal("turn still running after esc")
	}
	view := plain(m.View())
	if !strings.Contains(view, "[interrupted]") {
		t.Errorf("missing interrupted marker:\n%s", view)
	}

	// Idle: esc no longer cancels anything and does not arm the exit hint.
	m, quit = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if isQuit(quit) || a.exitArmed {
		t.Fatal("idle esc should do nothing")
	}
}
