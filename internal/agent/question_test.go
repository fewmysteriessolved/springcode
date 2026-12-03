package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/testutil"
	"github.com/fewmysteriessolved/springcode/internal/tool"
)

const qCall = `{"questions":[{"question":"Which?","header":"H","options":[{"label":"A","description":"a"}]}]}`

func questionAgent(t *testing.T, interactive bool) (*Agent, *testutil.MockServer) {
	m := testutil.NewMock(t,
		[]string{toolCall("c1", "question", qCall), finish, usageChunk(50), "[DONE]"},
		[]string{delta("ok"), finish, usageChunk(80), "[DONE]"},
	)
	a, _ := newAgent(t, m, nil) // manual mode: the question must not ask permission
	a.Tools = tool.NewRegistry(append(tool.Builtins(), tool.NewQuestion())...)
	a.Interactive = interactive
	return a, m
}

func TestQuestionAnswered(t *testing.T) {
	a, _ := questionAgent(t, true)
	var out string
	for e := range run(context.Background(), a, "go") {
		switch e := e.(type) {
		case PermissionEvent:
			t.Errorf("asked permission for %s", e.Action)
		case QuestionEvent:
			if len(e.Questions) != 1 || e.Questions[0].Question != "Which?" {
				t.Errorf("questions %+v", e.Questions)
			}
			e.Reply <- QuestionReply{Answers: [][]string{{"A"}}}
		case ToolEndEvent:
			out = e.Result.Output
		}
	}
	if !strings.Contains(out, `"Which?"="A"`) {
		t.Errorf("result %q", out)
	}
}

func TestQuestionDismissedContinuesTurn(t *testing.T) {
	a, _ := questionAgent(t, true)
	var out string
	var done TurnDoneEvent
	for e := range run(context.Background(), a, "go") {
		switch e := e.(type) {
		case QuestionEvent:
			e.Reply <- QuestionReply{Dismissed: true}
		case ToolEndEvent:
			if e.Err != nil {
				out = "error: " + e.Err.Error()
			}
		case TurnDoneEvent:
			done = e
		}
	}
	if out != "error: The user dismissed this question" || done.Err != nil {
		t.Errorf("result %q, done %+v", out, done)
	}
}

func TestQuestionCancelWhileOpen(t *testing.T) {
	a, _ := questionAgent(t, true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := run(ctx, a, "go")
	for e := range ch {
		if _, ok := e.(QuestionEvent); ok {
			cancel()
			break
		}
	}
	finished := make(chan struct{})
	go func() {
		for range ch {
		}
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(3 * time.Second):
		t.Fatal("turn did not end after the cancel")
	}
}

func TestQuestionAskFuncDismissesOnCancel(t *testing.T) {
	a, _ := questionAgent(t, true)
	ctx, cancel := context.WithCancel(context.Background())
	out := make(chan Event, 1)
	errc := make(chan error, 1)
	go func() { _, err := a.askUser(ctx, out)(ctx, []tool.Question{{Question: "q"}}); errc <- err }()
	<-out
	cancel()
	select {
	case err := <-errc:
		if err != tool.ErrDismissed {
			t.Errorf("err = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("blocked")
	}
}

func TestQuestionNotInteractive(t *testing.T) {
	a, _ := questionAgent(t, false)
	var out string
	done := make(chan struct{})
	go func() {
		for e := range run(context.Background(), a, "go") {
			switch e := e.(type) {
			case QuestionEvent:
				t.Error("question event without a user")
			case ToolEndEvent:
				if e.Err != nil {
					out = e.Err.Error()
				}
			}
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("blocked")
	}
	if !strings.Contains(out, "question is not available here: no user to ask") {
		t.Errorf("result %q", out)
	}
}

func TestSubAgentsDoNotGetQuestion(t *testing.T) {
	if !FilterToolsHas(tool.NewQuestion()) {
		t.Error("primary agent filter drops question by default")
	}
	// A sub-agent's Agent is not Interactive: its request lacks the tool.
	a := &Agent{Tools: tool.NewRegistry(tool.NewQuestion(), tool.NewTodo()), Dir: "/w"}
	for _, d := range a.ToolDefs() {
		if d.Name == "question" {
			t.Error("question sent without a user")
		}
	}
	a.Interactive = true
	found := false
	for _, d := range a.ToolDefs() {
		found = found || d.Name == "question"
	}
	if !found {
		t.Error("question missing for an interactive agent")
	}
}

// FilterToolsHas reports whether the default tools map keeps t.
func FilterToolsHas(t tool.Tool) bool { return len(FilterTools([]tool.Tool{t}, nil)) == 1 }

var _ = provider.ToolDef{}
