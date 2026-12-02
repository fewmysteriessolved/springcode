package ui

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/session"
)

const uiSummary = "## Objective\n- keep going\n\n## Next Move\n1. run the tests"

func compactDone(before, after, request int) agent.CompactEvent {
	return agent.CompactEvent{Before: before, After: after, Request: request, Summary: uiSummary, Auto: true}
}

func TestCompactRow(t *testing.T) {
	release := make(chan struct{})
	m := newTestApp(func(ctx context.Context, text string, out chan<- agent.Event) {
		out <- agent.CompactEvent{Running: true, Auto: true}
		<-release
		out <- compactDone(91000, 18000, 2100)
		out <- agent.TextEvent{Text: "answer"}
		out <- agent.TurnDoneEvent{}
	})
	m = typeText(m, "hi")
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	// Pump the first event only.
	msg := cmd()
	for _, c := range msg.(tea.BatchMsg) {
		if c == nil {
			continue
		}
		if am, ok := c().(agentMsg); ok {
			var next tea.Cmd
			m, next = m.Update(am)
			cmd = next
			break
		}
	}
	if v := plain(m.View()); !strings.Contains(v, "compacting…") {
		t.Fatalf("no running row:\n%s", v)
	}
	close(release)
	m = pump(t, m, cmd)
	v := plain(m.View())
	if strings.Contains(v, "compacting…") || !strings.Contains(v, "compacted · 91k → ~18k tok") || !strings.Contains(v, "hi") || !strings.Contains(v, "answer") {
		t.Fatalf("rows:\n%s", v)
	}
	if strings.Contains(v, "keep going") {
		t.Error("the summary is shown only when the row is open")
	}
	m.(*app).chat.SetOpen(true)
	m.(*app).refresh()
	if v := plain(m.View()); !strings.Contains(v, "keep going") || !strings.Contains(v, "run the tests") {
		t.Fatalf("open row:\n%s", v)
	}
}

func TestCompactFailureRow(t *testing.T) {
	m := newTestApp(func(ctx context.Context, text string, out chan<- agent.Event) {
		out <- agent.CompactEvent{Running: true, Auto: true}
		out <- agent.CompactEvent{Err: errors.New("compact: the model did not write a summary"), Auto: true}
		out <- agent.TurnDoneEvent{}
	})
	m = typeText(m, "hi")
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = pump(t, m, cmd)
	var rows []string
	for _, it := range m.(*app).chat.items {
		rows = append(rows, it.text)
	}
	if got := strings.Join(rows, "|"); got != "hi|compaction failed: the model did not write a summary" || strings.Contains(plain(m.View()), "compacting…") {
		t.Fatalf("rows %q", got)
	}
}

func compactApp(compactFn func(ctx context.Context, out chan<- agent.Event) error, run func(ctx context.Context, text string, out chan<- agent.Event)) tea.Model {
	m := New(Deps{Run: run, Compact: compactFn})
	m, _ = m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	return m
}

func slash(t *testing.T, m tea.Model, text string) (tea.Model, tea.Cmd) {
	t.Helper()
	m = typeText(m, text)
	return m.Update(tea.KeyMsg{Type: tea.KeyEnter})
}

func TestCompactIdleRuns(t *testing.T) {
	release := make(chan struct{})
	calls := 0
	m := compactApp(func(ctx context.Context, out chan<- agent.Event) error {
		calls++
		out <- agent.CompactEvent{Running: true}
		<-release
		out <- agent.CompactEvent{Before: 5000, After: 900, Summary: uiSummary}
		return nil
	}, nil)
	m, cmd := slash(t, m, "/compact")
	a := m.(*app)
	if !a.running {
		t.Fatal("a manual compaction is an activity: sends wait")
	}
	// A message typed meanwhile is not sent.
	m = typeText(m, "hello")
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if strings.Contains(plain(m.View()), "│ hello") && len(a.chat.items) > 1 {
		t.Error("sent while compacting")
	}
	close(release)
	m = pump(t, m, cmd)
	if a.running || calls != 1 || !strings.Contains(plain(m.View()), "compacted · 5k → ~900 tok") {
		t.Fatalf("running=%v calls=%d\n%s", a.running, calls, plain(m.View()))
	}
}

func TestCompactNothing(t *testing.T) {
	m := compactApp(func(ctx context.Context, out chan<- agent.Event) error { return agent.ErrNothingToCompact }, nil)
	m, cmd := slash(t, m, "/compact")
	m = pump(t, m, cmd)
	if v := plain(m.View()); !strings.Contains(v, "nothing to compact yet") || m.(*app).running {
		t.Fatalf("running=%v\n%s", m.(*app).running, v)
	}
}

func TestCompactEscCancels(t *testing.T) {
	m := compactApp(func(ctx context.Context, out chan<- agent.Event) error {
		out <- agent.CompactEvent{Running: true}
		<-ctx.Done()
		out <- agent.CompactEvent{Err: context.Canceled}
		return ctx.Err()
	}, nil)
	m, cmd := slash(t, m, "/compact")
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = pump(t, m, cmd)
	if v := plain(m.View()); m.(*app).running || strings.Contains(v, "compacting…") || strings.Contains(v, "failed") {
		t.Fatalf("running=%v\n%s", m.(*app).running, v)
	}
}

func TestCompactWaitsForTurn(t *testing.T) {
	release := make(chan struct{})
	calls := 0
	m := compactApp(func(ctx context.Context, out chan<- agent.Event) error {
		calls++
		out <- agent.CompactEvent{Before: 5000, After: 900, Summary: uiSummary}
		return nil
	}, func(ctx context.Context, text string, out chan<- agent.Event) {
		<-release
		out <- agent.TextEvent{Text: "x"}
		out <- agent.TurnDoneEvent{}
	})
	m = typeText(m, "go")
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m, none := slash(t, m, "/compact")
	_ = none
	if calls != 0 || !strings.Contains(plain(m.View()), "compact after this turn") {
		t.Fatalf("calls %d\n%s", calls, plain(m.View()))
	}
	close(release)
	m = pump(t, m, cmd)
	if calls != 1 || m.(*app).running || !strings.Contains(plain(m.View()), "compacted · 5k") {
		t.Fatalf("calls %d running %v\n%s", calls, m.(*app).running, plain(m.View()))
	}
}

func TestCompactNotAfterInterrupt(t *testing.T) {
	calls := 0
	m := compactApp(func(ctx context.Context, out chan<- agent.Event) error { calls++; return nil },
		func(ctx context.Context, text string, out chan<- agent.Event) {
			<-ctx.Done()
			out <- agent.TurnDoneEvent{Interrupted: true}
		})
	m = typeText(m, "go")
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m, _ = slash(t, m, "/compact")
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = pump(t, m, cmd)
	if calls != 0 {
		t.Fatal("an interrupted turn does not start the compaction")
	}
}

func TestHistoryStaysAfterReopen(t *testing.T) {
	store := session.Store{Root: t.TempDir()}
	ag := sessionAgent(t, store)
	for _, q := range []string{"first", "second", "third"} {
		n, _ := ag.Session.BeginStep(q, "")
		ag.Session.AppendStep(provider.Message{Role: provider.User, Content: q}, n)
		ag.Session.AppendStep(provider.Message{Role: provider.Assistant, Content: "re " + q}, n)
	}
	if err := ag.Session.Compact(session.Compaction{Summary: uiSummary, Keep: 5, Before: 91000, After: 18000, Request: 2100, Auto: true}); err != nil {
		t.Fatal(err)
	}
	m, _ := New(Deps{Agent: ag, Config: testConfig(), Store: store, Spring: spring()}).Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	v := plain(m.View())
	for _, want := range []string{"first", "re first", "third", "compacted · 91k → ~18k tok"} {
		if !strings.Contains(v, want) {
			t.Errorf("missing %q:\n%s", want, v)
		}
	}
	m.(*app).chat.SetOpen(true)
	m.(*app).refresh()
	if !strings.Contains(plain(m.View()), "keep going") {
		t.Error("the reopened row opens to the summary")
	}
	// Estimated markers keep their ~ when reopened.
	ag.Session.Compact(session.Compaction{Summary: uiSummary, Keep: 6, Before: 4000, After: 900, Estimated: true})
	m2, _ := New(Deps{Agent: ag, Config: testConfig(), Store: store, Spring: spring()}).Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	if !strings.Contains(plain(m2.View()), "compacted · ~4k → ~900 tok") {
		t.Errorf("estimated:\n%s", plain(m2.View()))
	}
}

func TestOtherRequestsRow(t *testing.T) {
	store := session.Store{Root: t.TempDir()}
	ag := sessionAgent(t, store)
	n, _ := ag.Session.BeginStep("q", "")
	ag.Session.AppendStep(provider.Message{Role: provider.User, Content: "q"}, n)
	ag.Session.AppendStep(provider.Message{Role: provider.Assistant, Content: "a"}, n)
	m, _ := New(Deps{Agent: ag, Config: testConfig(), Store: store, Spring: spring()}).Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	if strings.Contains(plain(m.View()), "other requests") {
		t.Error("hidden while 0")
	}
	ag.Session.Compact(session.Compaction{Summary: uiSummary, Keep: 2, Request: 2100})
	a := New(Deps{Agent: ag, Config: testConfig(), Store: store, Spring: spring()})
	a, _ = a.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	if v := plain(a.View()); !strings.Contains(v, "other requests") || !strings.Contains(v, "2.1k") {
		t.Fatalf("no row:\n%s", v)
	}
	// A compaction of the running turn adds to it at once.
	a, _ = a.Update(agentMsg{ev: agent.CompactEvent{Before: 9000, After: 2000, Request: 900, Summary: uiSummary}})
	if v := plain(a.View()); !strings.Contains(v, "3.0k") {
		t.Fatalf("not summed:\n%s", v)
	}
}

func TestSubagentCompactingState(t *testing.T) {
	m, _ := newDialogApp(t, nil)
	a := m.(*app)
	a.Update(subEv("s1", "muse", agent.SubStateEvent{ID: "s1", State: agent.StateRunning}))
	a.Update(subEv("s1", "muse", agent.CompactEvent{Running: true, Auto: true}))
	if s := a.subs["s1"].sub.stateText(a.now()); s != "compacting…" {
		t.Fatalf("state %q", s)
	}
	a.Update(subEv("s1", "muse", agent.CompactEvent{Before: 5000, After: 900, Summary: uiSummary, Auto: true}))
	if s := a.subs["s1"].sub.stateText(a.now()); s != agent.StateRunning {
		t.Fatalf("state %q", s)
	}
}

// runLog records the texts the turns were started with.
type runLog struct {
	mu    sync.Mutex
	texts []string
}

func (r *runLog) run(ctx context.Context, text string, out chan<- agent.Event) {
	r.mu.Lock()
	r.texts = append(r.texts, text)
	r.mu.Unlock()
	out <- agent.TurnDoneEvent{}
}

func (r *runLog) got() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.texts...)
}

func gatedCompact(gate chan struct{}) func(context.Context, chan<- agent.Event) error {
	return func(ctx context.Context, out chan<- agent.Event) error {
		out <- agent.CompactEvent{Running: true}
		select {
		case <-gate:
		case <-ctx.Done():
			out <- agent.CompactEvent{Err: context.Canceled}
			return ctx.Err()
		}
		out <- agent.CompactEvent{Before: 5000, After: 900, Summary: uiSummary}
		return nil
	}
}

func subFinishes(m tea.Model) {
	m.Update(subEv("s1", "muse", agent.SubStateEvent{ID: "s1", State: agent.StateRunning}))
	m.Update(subEv("s1", "muse", agent.SubDoneEvent{ID: "s1", Report: "r", FromModel: true}))
}

func TestCompactSubagentFinishesDuringIdleCompact(t *testing.T) {
	gate := make(chan struct{})
	log := &runLog{}
	m := compactApp(gatedCompact(gate), log.run)
	m, cmd := slash(t, m, "/compact")
	subFinishes(m)
	close(gate)
	m = pump(t, m, cmd)
	if got := log.got(); len(got) != 1 || got[0] != "" {
		t.Fatalf("turns started: %q, want the auto-turn that answers the sub-agent", got)
	}
}

func TestCompactSubagentFinishesDuringQueuedCompact(t *testing.T) {
	turn, gate := make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	var texts []string
	m := compactApp(gatedCompact(gate), func(ctx context.Context, text string, out chan<- agent.Event) {
		mu.Lock()
		texts = append(texts, text)
		first := len(texts) == 1
		mu.Unlock()
		if first {
			<-turn
		}
		out <- agent.TurnDoneEvent{}
	})
	m = typeText(m, "go")
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m, _ = slash(t, m, "/compact")
	close(turn)
	// The turn ends and starts the compaction; the sub-agent finishes during it.
	var next tea.Cmd
	for _, c := range []tea.Cmd{cmd} {
		msg := c()
		for _, b := range msg.(tea.BatchMsg) {
			if b == nil {
				continue
			}
			if am, ok := b().(agentMsg); ok {
				m, next = m.Update(am)
				break
			}
		}
	}
	for i := 0; i < 20 && !m.(*app).compacting; i++ {
		m = pump(t, m, next)
		next = nil
	}
	if !m.(*app).compacting {
		t.Fatal("the queued compaction did not start")
	}
	subFinishes(m)
	close(gate)
	m = pump(t, m, m.(*app).wait(m.(*app).events))
	mu.Lock()
	defer mu.Unlock()
	if len(texts) != 2 || texts[1] != "" {
		t.Fatalf("turns started: %q", texts)
	}
}

func TestCompactAppliesPendingRulesAndSkills(t *testing.T) {
	gate := make(chan struct{})
	m := compactApp(gatedCompact(gate), nil)
	m, cmd := slash(t, m, "/compact")
	a := m.(*app)
	a.pendingRules = map[string]string{"edit": "deny"}
	a.skillsDirty = true
	close(gate)
	pump(t, m, cmd)
	if a.pendingRules != nil || a.skillsDirty {
		t.Fatalf("pendingRules %v, skillsDirty %v: not applied when the compaction ended", a.pendingRules, a.skillsDirty)
	}
}

func TestCompactEscWithPendingResultStartsNoTurn(t *testing.T) {
	gate := make(chan struct{})
	log := &runLog{}
	m := compactApp(gatedCompact(gate), log.run)
	m, cmd := slash(t, m, "/compact")
	subFinishes(m)
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = pump(t, m, cmd)
	if got := log.got(); len(got) != 0 || m.(*app).autoPending {
		t.Fatalf("turns %q, autoPending %v", got, m.(*app).autoPending)
	}
}

func TestCompactGoroutineEndsAfterQuit(t *testing.T) {
	before := runtime.NumGoroutine()
	m := compactApp(func(ctx context.Context, out chan<- agent.Event) error { return nil }, nil)
	m, _ = slash(t, m, "/compact") // its command is never run: nobody reads the events
	m.(*app).quit()
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > before {
		if time.Now().After(deadline) {
			t.Fatalf("%d goroutines, %d before: the compaction's goroutine still waits to send", runtime.NumGoroutine(), before)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
