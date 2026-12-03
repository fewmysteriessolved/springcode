package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/tool"
)

func qs(multi bool, extra ...string) []tool.Question {
	out := []tool.Question{{Question: "Which one?", Header: "Pick", Multiple: multi, Options: []tool.QuestionOption{
		{Label: "A", Description: "first"}, {Label: "B", Description: "second"}, {Label: "C", Description: "third"}}}}
	for _, e := range extra {
		out = append(out, tool.Question{Question: e, Header: "More", Options: []tool.QuestionOption{{Label: "X", Description: "x"}}})
	}
	return out
}

func openQuestion(t *testing.T, questions []tool.Question) (tea.Model, *app, chan agent.QuestionReply) {
	t.Helper()
	m, _ := newDialogApp(t, nil)
	a := m.(*app)
	reply := make(chan agent.QuestionReply, 1)
	m, _ = m.Update(agentMsg{ev: agent.QuestionEvent{Questions: questions, Reply: reply}})
	if a.perm == nil || a.perm.q == nil {
		t.Fatal("no question dialog")
	}
	return m, a, reply
}

func qkey(m tea.Model, s string) tea.Model {
	var msg tea.KeyMsg
	switch s {
	case "enter":
		msg = tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		msg = tea.KeyMsg{Type: tea.KeyEsc}
	case "down":
		msg = tea.KeyMsg{Type: tea.KeyDown}
	case "up":
		msg = tea.KeyMsg{Type: tea.KeyUp}
	case "space":
		msg = tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}
	default:
		msg = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
	}
	m, _ = m.Update(msg)
	return m
}

func got(t *testing.T, ch chan agent.QuestionReply) agent.QuestionReply {
	t.Helper()
	select {
	case r := <-ch:
		return r
	default:
		t.Fatal("no reply")
	}
	return agent.QuestionReply{}
}

func flat(a [][]string) string {
	var parts []string
	for _, x := range a {
		parts = append(parts, strings.Join(x, "+"))
	}
	return strings.Join(parts, "|")
}

func TestQuestionSelectOne(t *testing.T) {
	m, a, ch := openQuestion(t, qs(false))
	v := plain(m.View())
	for _, want := range []string{"Pick", "Which one?", "A", "first", "Type your own answer"} {
		if !strings.Contains(v, want) {
			t.Errorf("view lacks %q:\n%s", want, v)
		}
	}
	m = qkey(m, "down")
	qkey(m, "enter")
	if r := got(t, ch); r.Dismissed || flat(r.Answers) != "B" {
		t.Errorf("reply %+v", r)
	}
	if a.perm != nil {
		t.Error("dialog still open")
	}
}

func TestQuestionMultiple(t *testing.T) {
	m, _, ch := openQuestion(t, qs(true))
	m = qkey(m, "space")
	m = qkey(m, "down")
	m = qkey(m, "down")
	m = qkey(m, "space")
	if len(ch) != 0 {
		t.Fatal("answered before enter")
	}
	qkey(m, "enter")
	if r := got(t, ch); flat(r.Answers) != "A+C" {
		t.Errorf("reply %+v", r)
	}
}

func TestQuestionCustomAnswer(t *testing.T) {
	m, a, ch := openQuestion(t, qs(false))
	for i := 0; i < 3; i++ {
		m = qkey(m, "down")
	}
	m = qkey(m, "enter")
	if !a.perm.q.typing {
		t.Fatal("input not open")
	}
	m = qkey(m, "my idea")
	if !strings.Contains(plain(m.View()), "my idea") {
		t.Error("typed text not shown")
	}
	// esc goes back to the options without dismissing
	m = qkey(m, "esc")
	if a.perm == nil || a.perm.q.typing || len(ch) != 0 {
		t.Fatal("esc in the input must return to the options")
	}
	m = qkey(m, "enter")
	m = qkey(m, "my idea")
	qkey(m, "enter")
	if r := got(t, ch); flat(r.Answers) != "my idea" {
		t.Errorf("reply %+v", r)
	}
}

func TestQuestionEscDismisses(t *testing.T) {
	m, a, ch := openQuestion(t, qs(false, "second?"))
	qkey(m, "esc")
	if r := got(t, ch); !r.Dismissed {
		t.Errorf("reply %+v", r)
	}
	if a.perm != nil {
		t.Error("dialog still open")
	}
}

func TestQuestionSecondFollowsFirst(t *testing.T) {
	m, a, ch := openQuestion(t, qs(false, "Second one?"))
	m = qkey(m, "enter")
	if len(ch) != 0 {
		t.Fatal("answered after the first")
	}
	if v := plain(m.View()); !strings.Contains(v, "Second one?") {
		t.Errorf("second not shown:\n%s", v)
	}
	qkey(m, "enter")
	if r := got(t, ch); flat(r.Answers) != "A|X" {
		t.Errorf("reply %+v", r)
	}
	if a.perm != nil {
		t.Error("dialog still open")
	}
}

func TestQuestionTurnCancelClosesIt(t *testing.T) {
	m, a, ch := openQuestion(t, qs(false))
	a.cancel = func() {}
	a.running = true
	a.cancelTurn()
	if r := got(t, ch); !r.Dismissed {
		t.Errorf("reply %+v", r)
	}
	if a.perm != nil {
		t.Error("dialog still open")
	}
	_ = m
}

func TestQuestionOwnsKeysMouseAndClipboard(t *testing.T) {
	m, a, ch := openQuestion(t, qs(false))
	// Typing is held by the dialog, not the input; "@" and "/" open no picker.
	m = qkey(m, "@")
	m = qkey(m, "/")
	if a.input.Value() != "" {
		t.Errorf("input took keys: %q", a.input.Value())
	}
	if _, open := a.slashCmds(); open {
		t.Error("slash list opened")
	}
	before := plain(m.View())
	m, _ = m.Update(tea.MouseMsg{X: 3, Y: 2, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	m, _ = m.Update(tea.MouseMsg{X: 3, Y: 2, Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease})
	m, _ = m.Update(tea.MouseMsg{Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress})
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlV})
	if len(ch) != 0 || a.perm == nil {
		t.Fatal("an event answered the dialog")
	}
	if after := plain(m.View()); after != before {
		t.Errorf("view changed:\n%s\n---\n%s", before, after)
	}
}

func TestQuestionRaceWithCancelIsDismissed(t *testing.T) {
	m, _ := newDialogApp(t, nil)
	a := m.(*app)
	a.cancelled = true
	reply := make(chan agent.QuestionReply, 1)
	m.Update(agentMsg{ev: agent.QuestionEvent{Questions: qs(false), Reply: reply}})
	if r := got(t, reply); !r.Dismissed || a.perm != nil {
		t.Errorf("reply %+v, perm %v", r, a.perm)
	}
}

func TestQuestionChatRowShowsAnswers(t *testing.T) {
	it := &item{name: "question",
		args:   `{"questions":[{"question":"Which one?","header":"Pick","options":[]},{"question":"Next?","header":"N","options":[]}]}`,
		output: `User has answered your questions: "Which one?"="A, B", "Next?"="Unanswered". You can now continue with the user's answers in mind.`}
	got := shownOutput(it)
	if got != "Which one?\n  → A, B\nNext?\n  → Unanswered" {
		t.Errorf("shown %q", got)
	}
	it.err = tool.ErrDismissed
	if shownOutput(it) != it.output {
		t.Error("an error shows its own output")
	}
}
