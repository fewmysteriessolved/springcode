package ui

import (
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
	if len(items) != 3 || items[1].kind != itemNote || items[1].text != "compacted" || items[2].text != "yo" {
		t.Fatalf("%+v", items)
	}
}
