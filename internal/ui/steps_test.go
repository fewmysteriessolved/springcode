package ui

import (
	"strings"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/session"
)

func TestAtLaunchBeginsStep(t *testing.T) {
	env := newAgentsApp(t, nil)
	a := env.a
	typeText(a, "@muse fix the typo")
	_, cmd := press(a, "enter")
	env.drive(t, func() bool { s := subRow(a, "muse"); return s != nil && s.state == agent.StateDone }, cmd, a.waitSub())
	steps := env.ag.Session.Steps()
	if len(steps) != 1 || steps[0].Agent != "@muse" || steps[0].Text != "fix the typo" || steps[0].N != 1 {
		t.Fatalf("steps %+v", steps)
	}
	reps := env.runner.TakeReports()
	if len(reps) != 1 || reps[0].Step != 1 {
		t.Fatalf("reports %+v", reps)
	}
	child, err := env.store.Open(reps[0].Message.Content[len(`<background-result agent="muse" id="`):][:len(env.ag.Session.Meta.ID)])
	if err != nil {
		t.Fatal(err)
	}
	if child.Meta.ParentStep != 1 || child.Meta.Parent != env.ag.Session.Meta.ID {
		t.Fatalf("child meta %+v", child.Meta)
	}
}

func TestFlushedResultKeepsItsStep(t *testing.T) {
	env := newAgentsApp(t, nil)
	a := env.a
	a.input.SetValue("@muse fix the typo")
	_, cmd := press(a, "enter")
	env.drive(t, func() bool { s := subRow(a, "muse"); return s != nil && s.state == agent.StateDone }, cmd, a.waitSub())
	old := env.ag.Session
	a.newSession()
	reopened, err := env.store.Open(old.Meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	h := reopened.History()
	if last := h[len(h)-1]; last.Step != 1 {
		t.Fatalf("flushed result in step %d", last.Step)
	}
}

func TestItemsFromHistoryShowsCompaction(t *testing.T) {
	items := itemsFromHistory([]session.Item{
		{N: 1, Step: 1, Message: provider.Message{Role: provider.User, Content: "hi"}},
		{Step: 1, Compaction: &session.Compaction{Summary: "S", Keep: 2}},
		{N: 2, Step: 1, Message: provider.Message{Role: provider.Assistant, Content: "yo"}},
	})
	if len(items) != 3 || items[1].kind != itemCompact || items[1].text != "compacted" || items[1].summary != "S" || items[2].text != "yo" {
		t.Fatalf("%+v", items)
	}
}

func TestFlushedResultKeepsLaunchStepNotCurrent(t *testing.T) {
	env := newAgentsApp(t, nil)
	a := env.a
	a.input.SetValue("@muse fix the typo")
	_, cmd := press(a, "enter")
	env.drive(t, func() bool { s := subRow(a, "muse"); return s != nil && s.state == agent.StateDone }, cmd, a.waitSub())
	if _, err := env.ag.Session.BeginStep("later", ""); err != nil {
		t.Fatal(err)
	}
	old := env.ag.Session
	a.newSession()
	h := mustOpen(t, env, old.Meta.ID).History()
	if last := h[len(h)-1]; last.Step != 1 {
		t.Fatalf("flushed result in step %d, want the launching step 1", last.Step)
	}
}

func mustOpen(t *testing.T, env *agentsEnv, id string) *session.Session {
	t.Helper()
	s, err := env.store.Open(id)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestAtLaunchMakesUndoFinal(t *testing.T) {
	env := newAgentsApp(t, nil)
	a := env.a
	s := env.ag.Session
	s.BeginStep("one", "")
	s.Append(provider.Message{Role: provider.Assistant, Content: "re one"})
	if err := s.Undo(session.Undone{From: 1}); err != nil {
		t.Fatal(err)
	}
	s.FinishUndo() // a finished undo; an incomplete one blocks new work
	typeText(a, "@muse fix the typo")
	_, cmd := press(a, "enter")
	env.drive(t, func() bool { r := subRow(a, "muse"); return r != nil && r.state == agent.StateDone }, cmd, a.waitSub())
	if _, ok, _ := s.Redo(); ok {
		t.Fatal("the launch must make the undo final")
	}
	if st := s.Steps(); len(st) != 1 || st[0].N != 2 || st[0].Agent != "@muse" {
		t.Fatalf("%+v", st)
	}
}

func TestUnknownAtAgentLeavesUndoAlone(t *testing.T) {
	env := newAgentsApp(t, nil)
	a := env.a
	s := env.ag.Session
	s.BeginStep("one", "")
	if err := s.Undo(session.Undone{From: 1}); err != nil {
		t.Fatal(err)
	}
	typeText(a, "@nobody do it")
	press(a, "enter")
	if _, ok, _ := s.Redo(); !ok {
		t.Fatal("a failed launch made the undo final")
	}
	if len(s.Steps()) != 1 {
		t.Fatalf("%+v", s.Steps())
	}
}

func TestShowSessionShowsCompactedHistory(t *testing.T) {
	env := newAgentsApp(t, nil)
	a := env.a
	s := env.ag.Session
	for _, q := range []string{"first", "second"} {
		n, _ := s.BeginStep(q+" question", "")
		s.AppendStep(provider.Message{Role: provider.User, Content: q + " question"}, n)
		s.AppendStep(provider.Message{Role: provider.Assistant, Content: q + " answer"}, n)
	}
	if err := s.Compact(session.Compaction{Summary: "SUMMARY", Keep: 3}); err != nil {
		t.Fatal(err)
	}
	a.showSession()
	var texts []string
	for _, it := range a.chat.items {
		texts = append(texts, it.text)
	}
	got := strings.Join(texts, "|")
	if got != "first question|first answer|second question|second answer|compacted" {
		t.Errorf("chat items %q", got)
	}
}
