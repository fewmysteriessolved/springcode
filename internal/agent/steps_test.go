package agent

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/agents"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/session"
	"github.com/fewmysteriessolved/springcode/internal/testutil"
)

func stepOf(t *testing.T, s *session.Session, content string) int {
	t.Helper()
	for _, it := range s.History() {
		if it.Compaction == nil && strings.Contains(it.Message.Content, content) {
			return it.Step
		}
	}
	t.Fatalf("no message containing %q in %+v", content, s.History())
	return 0
}

func TestTypedTurnsBeginSteps(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	a.Provider = &fakeProv{reply: func(context.Context, int, provider.Request) []provider.Event { return textReply("ok") }}
	drain(t, run(context.Background(), a, "first"))
	drain(t, run(context.Background(), a, "second"))
	steps := a.Session.Steps()
	if len(steps) != 2 || steps[0].Text != "first" || steps[1].N != 2 || steps[1].Agent != "" {
		t.Fatalf("steps %+v", steps)
	}
	if stepOf(t, a.Session, "first") != 1 || stepOf(t, a.Session, "second") != 2 {
		t.Fatal("user message steps")
	}
	for _, it := range a.Session.History()[2:] {
		if it.Step != 2 {
			t.Fatalf("%+v", it)
		}
	}
}

func TestTypedTurnCommitsUndo(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	a.Provider = &fakeProv{reply: func(context.Context, int, provider.Request) []provider.Event { return textReply("ok") }}
	drain(t, run(context.Background(), a, "first"))
	drain(t, run(context.Background(), a, "second"))
	if err := a.Session.Undo(session.Undone{From: 2}); err != nil {
		t.Fatal(err)
	}
	if e := a.Session.FinishUndo(); e != nil {
		t.Fatal(e)
	}
	drain(t, run(context.Background(), a, "third"))
	if _, ok, _ := a.Session.Redo(); ok {
		t.Fatal("a typed message must make the undo final")
	}
	if got := a.Session.Steps(); len(got) != 2 || got[1].N != 3 || got[1].Text != "third" {
		t.Fatalf("steps %+v", got)
	}
}

func TestReportsKeepLaunchingStep(t *testing.T) {
	a, dir := newAgent(t, testutil.NewMock(t), nil)
	gate1, gate2 := make(chan struct{}), make(chan struct{})
	parent := &fakeProv{reply: func(_ context.Context, n int, _ provider.Request) []provider.Event {
		switch n {
		case 0:
			return callsReply(provider.ToolCall{ID: "c1", Name: "subagent", Args: `{"agent":"muse","description":"d1","prompt":"p1"}`})
		case 2: // step 2 launches another
			return callsReply(provider.ToolCall{ID: "c2", Name: "subagent", Args: `{"agent":"muse","description":"d2","prompt":"p2"}`})
		}
		return textReply("ok")
	}}
	a.Provider = parent
	muse := &fakeProv{reply: func(ctx context.Context, _ int, req provider.Request) []provider.Event {
		g := gate1
		if lastUser(req) == "p2" {
			g = gate2
		}
		waitCtx(ctx, g)
		return textReply("rep-" + lastUser(req))
	}}
	r := newRunner(t, a, []agents.Def{museDef()}, map[string]provider.Provider{"local/muse": muse}, 3, nil)
	col := collect(t, r, nil)
	drain(t, run(context.Background(), a, "one"))
	drain(t, run(context.Background(), a, "two"))
	close(gate2)
	d2 := col.waitFor(t, "second done", func(e SubEvent) bool {
		d, ok := e.Ev.(SubDoneEvent)
		return ok && strings.Contains(d.Report, "p2")
	}).Ev.(SubDoneEvent)
	close(gate1)
	var d1 SubDoneEvent
	col.waitFor(t, "first done", func(e SubEvent) bool {
		d, ok := e.Ev.(SubDoneEvent)
		d1 = d
		return ok && strings.Contains(d.Report, "p1")
	})
	// Both reports are in; an auto-turn answers them.
	if r.Pending() != 2 {
		t.Fatalf("pending %d", r.Pending())
	}
	drain(t, run(context.Background(), a, ""))
	s := a.Session
	if got := stepOf(t, s, `id="`+d1.ID+`"`); got != 1 {
		t.Fatalf("report 1 in step %d", got)
	}
	if got := stepOf(t, s, `id="`+d2.ID+`"`); got != 2 {
		t.Fatalf("report 2 in step %d", got)
	}
	h := s.History()
	last := h[len(h)-1]
	if last.Message.Content != "ok" || last.Step != 2 {
		t.Fatalf("the answer belongs to the latest step among the reports: %+v", last)
	}
	// Undoing step 2 keeps step 1's report, drops step 2's.
	if err := s.Undo(session.Undone{From: 2}); err != nil {
		t.Fatal(err)
	}
	var kept []string
	for _, m := range s.Messages {
		if strings.HasPrefix(m.Content, "<background-result") {
			kept = append(kept, m.Content)
		}
	}
	if len(kept) != 1 || !strings.Contains(kept[0], d1.ID) {
		t.Fatalf("kept %q", kept)
	}
	// Child sessions know the step that launched them.
	store := session.Store{Root: filepath.Join(dir, ".sessions")}
	c1, _ := store.Open(d1.ID)
	c2, _ := store.Open(d2.ID)
	if c1.Meta.ParentStep != 1 || c2.Meta.ParentStep != 2 {
		t.Fatalf("parent steps %d %d", c1.Meta.ParentStep, c2.Meta.ParentStep)
	}
	if len(c1.Steps()) != 1 || c1.Steps()[0].Text != "p1" {
		t.Fatalf("child steps %+v", c1.Steps())
	}
}

func TestAtLaunchReportCarriesItsStep(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	muse := &fakeProv{reply: func(context.Context, int, provider.Request) []provider.Event { return textReply("rep") }}
	r := newRunner(t, a, []agents.Def{museDef()}, map[string]provider.Provider{"local/muse": muse}, 3, nil)
	col := collect(t, r, nil)
	if _, err := a.Session.BeginStep("one", ""); err != nil {
		t.Fatal(err)
	}
	n, err := a.Session.BeginStep("@muse task", "@muse")
	if err != nil {
		t.Fatal(err)
	}
	id, err := r.Start(context.Background(), "muse", "task", "task", "", false)
	if err != nil {
		t.Fatal(err)
	}
	col.waitDone(t, id)
	reps := r.TakeReports()
	if len(reps) != 1 || reps[0].Step != n || n != 2 {
		t.Fatalf("reports %+v", reps)
	}
	if reps[0].Message.Content != bgResult(id, "rep") {
		t.Fatalf("%+v", reps[0])
	}
}

func TestFollowUpJoinsChildStep(t *testing.T) {
	a, dir := newAgent(t, testutil.NewMock(t), nil)
	gate := make(chan struct{})
	muse := &fakeProv{reply: func(ctx context.Context, n int, _ provider.Request) []provider.Event {
		if n == 0 {
			waitCtx(ctx, gate)
		}
		return textReply("r")
	}}
	r := newRunner(t, a, []agents.Def{museDef()}, map[string]provider.Provider{"local/muse": muse}, 3, nil)
	col := collect(t, r, nil)
	a.Session.BeginStep("one", "")
	id, _ := r.Start(context.Background(), "muse", "d", "first", "", false)
	waitN(t, muse, 1)
	r.Start(context.Background(), "muse", "", "mid", id, false) // steering into the running turn
	close(gate)
	col.waitDone(t, id)
	c, err := session.Store{Root: filepath.Join(dir, ".sessions")}.Open(id)
	if err != nil {
		t.Fatal(err)
	}
	// The follow-up that came during the run is one more run: its own step.
	if stepOf(t, c, "first") != 1 || stepOf(t, c, "mid") != 2 {
		t.Fatalf("%+v", c.History())
	}
}

func TestSteeringJoinsRunningStep(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	a.Provider = &fakeProv{reply: func(_ context.Context, n int, _ provider.Request) []provider.Event {
		if n == 0 {
			return callsReply(provider.ToolCall{ID: "c1", Name: "read", Args: `{"path":"a.txt"}`})
		}
		return textReply("ok")
	}}
	given := false
	a.inbox = func() []provider.Message {
		if given || len(a.Session.View()) == 1 {
			return nil
		}
		given = true
		return []provider.Message{{Role: provider.User, Content: "steer"}}
	}
	drain(t, run(context.Background(), a, "go"))
	drain(t, run(context.Background(), a, "later"))
	if stepOf(t, a.Session, "steer") != 1 || stepOf(t, a.Session, "later") != 2 {
		t.Fatalf("%+v", a.Session.History())
	}
}

func TestAutoTurnOnHiddenReportsIsQuiet(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	gate := make(chan struct{})
	parent := &fakeProv{reply: func(_ context.Context, n int, _ provider.Request) []provider.Event {
		if n == 0 {
			return callsReply(provider.ToolCall{ID: "c1", Name: "subagent", Args: `{"agent":"muse","description":"d","prompt":"p"}`})
		}
		return textReply("ok")
	}}
	a.Provider = parent
	muse := &fakeProv{reply: func(ctx context.Context, _ int, _ provider.Request) []provider.Event {
		waitCtx(ctx, gate)
		return textReply("rep")
	}}
	r := newRunner(t, a, []agents.Def{museDef()}, map[string]provider.Provider{"local/muse": muse}, 3, nil)
	col := collect(t, r, nil)
	drain(t, run(context.Background(), a, "one"))
	reqs := len(parent.requests())
	if err := a.Session.Undo(session.Undone{From: 1}); err != nil {
		t.Fatal(err)
	}
	if e := a.Session.FinishUndo(); e != nil {
		t.Fatal(e)
	}
	if err := a.Session.Commit(); err != nil {
		t.Fatal(err)
	}
	close(gate)
	col.waitDone(t, "")
	evs := drain(t, run(context.Background(), a, ""))
	if len(evs) != 1 || lastDone(t, evs).Err != nil {
		t.Fatalf("events %+v", evs)
	}
	if len(parent.requests()) != reqs {
		t.Fatal("a request answered a report of an undone step")
	}
	if len(a.Session.Messages) != 0 {
		t.Fatalf("view %+v", a.Session.Messages)
	}
}

func TestAutoTurnBelongsToReportStepNotCurrent(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	gate := make(chan struct{})
	a.Provider = &fakeProv{reply: func(_ context.Context, n int, _ provider.Request) []provider.Event {
		if n == 0 {
			return callsReply(provider.ToolCall{ID: "c1", Name: "subagent", Args: `{"agent":"muse","description":"d","prompt":"p"}`})
		}
		return textReply("ok-" + string(rune('0'+n)))
	}}
	muse := &fakeProv{reply: func(ctx context.Context, _ int, _ provider.Request) []provider.Event {
		waitCtx(ctx, gate)
		return textReply("rep")
	}}
	r := newRunner(t, a, []agents.Def{museDef()}, map[string]provider.Provider{"local/muse": muse}, 3, nil)
	col := collect(t, r, nil)
	drain(t, run(context.Background(), a, "one"))
	drain(t, run(context.Background(), a, "two")) // step 2, no launch
	close(gate)
	col.waitDone(t, "")
	drain(t, run(context.Background(), a, ""))
	if a.Session.Step() != 2 {
		t.Fatal("current step")
	}
	h := a.Session.History()
	last := h[len(h)-1]
	if last.Message.Role != provider.Assistant || last.Step != 1 {
		t.Fatalf("the answer to a step 1 report belongs to step 1: %+v", last)
	}
}

func TestModelLaunchUsesTurnStep(t *testing.T) {
	a, dir := newAgent(t, testutil.NewMock(t), nil)
	a.Provider = &fakeProv{reply: func(_ context.Context, n int, _ provider.Request) []provider.Event {
		if n == 0 {
			a.Session.BeginStep("@other", "@other") // an @ launch begins a newer step meanwhile
			return callsReply(provider.ToolCall{ID: "c1", Name: "subagent", Args: `{"agent":"muse","description":"d","prompt":"p"}`})
		}
		return textReply("ok")
	}}
	muse := &fakeProv{reply: func(context.Context, int, provider.Request) []provider.Event { return textReply("rep") }}
	r := newRunner(t, a, []agents.Def{museDef()}, map[string]provider.Provider{"local/muse": muse}, 3, nil)
	col := collect(t, r, nil)
	drain(t, run(context.Background(), a, "one"))
	id := col.waitDone(t, "").ID
	c, _ := session.Store{Root: filepath.Join(dir, ".sessions")}.Open(id)
	if c.Meta.ParentStep != 1 {
		t.Fatalf("launched in the turn's step 1, got %d", c.Meta.ParentStep)
	}
	// The report may already be in the session (taken by the turn's next
	// request) or still waiting; either way it carries step 1.
	for _, it := range a.Session.History() {
		if strings.HasPrefix(it.Message.Content, "<background-result") && it.Step != 1 {
			t.Fatalf("report in step %d", it.Step)
		}
	}
	for _, rep := range r.TakeReports() {
		if rep.Step != 1 {
			t.Fatalf("%+v", rep)
		}
	}
}

func TestFollowUpSteps(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	gate := make(chan struct{})
	muse := &fakeProv{reply: func(ctx context.Context, n int, _ provider.Request) []provider.Event {
		if n == 0 {
			waitCtx(ctx, gate)
		}
		return textReply("r")
	}}
	r := newRunner(t, a, []agents.Def{museDef()}, map[string]provider.Provider{"local/muse": muse}, 3, nil)
	col := collect(t, r, nil)
	a.Session.BeginStep("one", "")
	id, _ := r.Start(context.Background(), "muse", "d", "first", "", false)
	waitN(t, muse, 1)
	a.Session.BeginStep("two", "")
	r.Start(context.Background(), "muse", "", "mid", id, false) // while it runs
	close(gate)
	col.waitDone(t, id)
	if reps := r.TakeReports(); len(reps) != 1 || reps[0].Step != 2 {
		t.Fatalf("a follow-up while running moves the report to its step: %+v", reps)
	}
	a.Session.BeginStep("three", "")
	r.Start(context.Background(), "muse", "", "again", id, false) // after it finished
	col.waitFor(t, "second done", func(e SubEvent) bool {
		d, ok := e.Ev.(SubDoneEvent)
		return ok && d.ID == id && len(col.dones(id)) == 2
	})
	if reps := r.TakeReports(); len(reps) != 1 || reps[0].Step != 3 {
		t.Fatalf("%+v", reps)
	}
}

func TestStartWithBeginsAfterResolving(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	muse := &fakeProv{reply: func(context.Context, int, provider.Request) []provider.Event { return textReply("rep") }}
	r := newRunner(t, a, []agents.Def{museDef()}, map[string]provider.Provider{"local/muse": muse}, 3, nil)
	col := collect(t, r, nil)
	called := 0
	begin := func() (int, error) { called++; return a.Session.BeginStep("@muse x", "@muse") }
	if _, err := r.StartWith(context.Background(), "nope", "d", "p", "", false, begin); err == nil || called != 0 {
		t.Fatalf("unknown agent: err %v, begin called %d times", err, called)
	}
	bad := museDef()
	bad.Name, bad.Model = "bad", "local/missing"
	r2 := newRunner(t, a, []agents.Def{bad}, map[string]provider.Provider{}, 3, nil)
	if _, err := r2.StartWith(context.Background(), "bad", "d", "p", "", false, begin); err == nil || called != 0 {
		t.Fatalf("unresolvable model: err %v, begin called %d times", err, called)
	}
	if len(a.Session.Steps()) != 0 {
		t.Fatal("a failed launch left a step")
	}
	id, err := r.StartWith(context.Background(), "muse", "d", "p", "", false, begin)
	if err != nil || called != 1 {
		t.Fatal(err, called)
	}
	col.waitDone(t, id)
	if reps := r.TakeReports(); len(reps) != 1 || reps[0].Step != 1 {
		t.Fatalf("%+v", reps)
	}
}
