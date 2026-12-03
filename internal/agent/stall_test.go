package agent

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/agents"
	"github.com/fewmysteriessolved/springcode/internal/compact"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/testutil"
	"github.com/fewmysteriessolved/springcode/internal/tool"
	"github.com/fewmysteriessolved/springcode/internal/usage"
	"github.com/fewmysteriessolved/springcode/prompts"
)

func isStall(req provider.Request) bool {
	return len(req.Messages) > 0 && req.Messages[0].Role == provider.System && req.Messages[0].Content == prompts.Stall()
}

func stallCount(fp *fakeProv) (stall, main int) {
	for _, r := range fp.requests() {
		if isStall(r) {
			stall++
		} else if len(r.Messages) > 0 && r.Messages[0].Content != prompts.Title() {
			main++
		}
	}
	return
}

// stallAgent is an agent with the check on whose model answers the main
// turns with mainReply(n) (n counts main requests) and the classifier with
// verdict.
func stallAgent(t *testing.T, retries int, mainReply func(n int) []provider.Event, verdict func() []provider.Event) (*Agent, *fakeProv, *[]string) {
	t.Helper()
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	var mains atomic.Int32
	fp := &fakeProv{reply: func(ctx context.Context, n int, req provider.Request) []provider.Event {
		if isStall(req) {
			return verdict()
		}
		return mainReply(int(mains.Add(1)) - 1)
	}}
	a.Provider = fp
	a.Stall = StallSettings{Enabled: true, MaxRetries: retries}
	notes := &[]string{}
	a.StallNote = func(s string) { *notes = append(*notes, s) }
	return a, fp, notes
}

func stalledVerdict(reason string) func() []provider.Event {
	return func() []provider.Event {
		return textReply(fmt.Sprintf(`{"stalled": true, "reason": %q}`, reason))
	}
}

func notStalled() []provider.Event { return textReply(`{"stalled": false, "reason": "finished"}`) }

func runAll(t *testing.T, a *Agent, text string) []Event {
	t.Helper()
	return drain(t, run(context.Background(), a, text))
}

func TestStallOffByDefault(t *testing.T) {
	a, fp, _ := stallAgent(t, 1, func(int) []provider.Event { return textReply("I will edit the file.") }, stalledVerdict("x"))
	a.Stall = StallSettings{}
	runAll(t, a, "go")
	if s, m := stallCount(fp); s != 0 || m != 1 {
		t.Fatalf("stall %d, main %d", s, m)
	}
}

func TestStallKindsContinueOnce(t *testing.T) {
	for _, reason := range []string{
		"described an edit without calling the tool",
		"asked permission for the obvious next step",
		"stopped while work clearly remained",
		"claimed the tests pass without running them",
	} {
		a, fp, _ := stallAgent(t, 1, func(n int) []provider.Event {
			if n == 0 {
				return textReply("Next I would change a.txt.")
			}
			return textReply("Still just talking.")
		}, stalledVerdict(reason))
		evs := runAll(t, a, "go")
		s, m := stallCount(fp)
		if s != 1 || m != 2 {
			t.Fatalf("%s: stall %d, main %d (a second stall must not run another turn)", reason, s, m)
		}
		var ev *StallEvent
		for _, e := range evs {
			if se, ok := e.(StallEvent); ok {
				ev = &se
			}
		}
		if ev == nil || ev.Reason != reason {
			t.Errorf("%s: event %+v", reason, ev)
		}
		// The second main request carries the note, written by the harness.
		reqs := fp.requests()
		var second provider.Request
		cnt := 0
		for _, r := range reqs {
			if !isStall(r) {
				if cnt == 1 {
					second = r
				}
				cnt++
			}
		}
		last := second.Messages[len(second.Messages)-1]
		if last.Content != compact.StallNote(reason) || !strings.Contains(last.Content, "Continue with the work.") {
			t.Errorf("%s: note %q", reason, last.Content)
		}
	}
}

func TestStallMaxRetriesTwo(t *testing.T) {
	a, fp, _ := stallAgent(t, 2, func(int) []provider.Event { return textReply("I could edit it.") }, stalledVerdict("talking"))
	runAll(t, a, "go")
	if s, m := stallCount(fp); s != 2 || m != 3 {
		t.Fatalf("stall %d, main %d", s, m)
	}
}

func TestStallRetriesAreCountedPerPrompt(t *testing.T) {
	a, fp, _ := stallAgent(t, 1, func(int) []provider.Event { return textReply("I could edit it.") }, stalledVerdict("talking"))
	runAll(t, a, "one")
	runAll(t, a, "two")
	if s, m := stallCount(fp); s != 2 || m != 4 {
		t.Fatalf("stall %d, main %d", s, m)
	}
}

func TestStallZeroRetries(t *testing.T) {
	a, fp, _ := stallAgent(t, 0, func(int) []provider.Event { return textReply("I could edit it.") }, stalledVerdict("talking"))
	runAll(t, a, "go")
	if s, m := stallCount(fp); s != 0 || m != 1 {
		t.Fatalf("stall %d, main %d", s, m)
	}
}

func TestStallGenuineStops(t *testing.T) {
	for name, text := range map[string]string{
		"finished":         "Done: I fixed the bug and the tests pass.",
		"asks the user":    "Which of the two databases should I use?",
		"waits on a job":   "The build runs in the background; I will wait for its notice.",
		"waits on a agent": "The sub-agent is still reading the code.",
	} {
		a, fp, notes := stallAgent(t, 1, func(int) []provider.Event { return textReply(text) }, notStalled)
		evs := runAll(t, a, "go")
		if s, m := stallCount(fp); s != 1 || m != 1 {
			t.Errorf("%s: stall %d, main %d", name, s, m)
		}
		for _, e := range evs {
			if _, ok := e.(StallEvent); ok {
				t.Errorf("%s: stall event", name)
			}
		}
		if len(*notes) != 0 {
			t.Errorf("%s: notes %v", name, *notes)
		}
	}
}

func TestStallVerdictFailuresEndTheTurn(t *testing.T) {
	cases := map[string]func() []provider.Event{
		"malformed": func() []provider.Event { return textReply("sure, it is stalled") },
		"no field":  func() []provider.Event { return textReply(`{"reason": "x"}`) },
		"500": func() []provider.Event {
			return []provider.Event{{Kind: provider.Done, Err: &provider.Error{Class: provider.Overflow, Msg: "HTTP 500"}}}
		},
		"wrong type": func() []provider.Event { return textReply(`{"stalled": "yes"}`) },
	}
	for name, verdict := range cases {
		a, fp, notes := stallAgent(t, 1, func(int) []provider.Event { return textReply("I could edit it.") }, verdict)
		var done TurnDoneEvent
		for _, e := range runAll(t, a, "go") {
			if d, ok := e.(TurnDoneEvent); ok {
				done = d
			}
		}
		if s, m := stallCount(fp); s != 1 || m != 1 || done.Err != nil || done.Interrupted {
			t.Errorf("%s: stall %d, main %d, done %+v", name, s, m, done)
		}
		if len(*notes) != 1 || !strings.Contains((*notes)[0], "stall check") {
			t.Errorf("%s: notes %v", name, *notes)
		}
	}
}

func TestStallLenientJSON(t *testing.T) {
	a, fp, _ := stallAgent(t, 1, func(n int) []provider.Event {
		if n == 0 {
			return textReply("I could edit it.")
		}
		return textReply("done")
	}, func() []provider.Event {
		return textReply("<think>hmm {not json}</think>Here you go:\n```json\n{\"stalled\": true, \"reason\": \"talked\"}\n```\nthanks")
	})
	runAll(t, a, "go")
	if s, m := stallCount(fp); s != 1 || m != 2 {
		t.Fatalf("stall %d, main %d", s, m)
	}
}

func TestStallHungClassifierTimesOut(t *testing.T) {
	old := stallTimeout
	stallTimeout = 50 * time.Millisecond
	defer func() { stallTimeout = old }()
	a, fp, notes := stallAgent(t, 1, func(int) []provider.Event { return textReply("I could edit it.") }, func() []provider.Event {
		time.Sleep(2 * time.Second)
		return nil
	})
	start := time.Now()
	var done TurnDoneEvent
	for _, e := range runAll(t, a, "go") {
		if d, ok := e.(TurnDoneEvent); ok {
			done = d
		}
	}
	if time.Since(start) > time.Second || done.Err != nil || done.Interrupted {
		t.Fatalf("took %v, done %+v", time.Since(start), done)
	}
	if _, m := stallCount(fp); m != 1 || len(*notes) != 1 {
		t.Fatalf("main %d, notes %v", m, *notes)
	}
}

func TestStallNeverWhenInterrupted(t *testing.T) {
	a, fp, _ := stallAgent(t, 1, func(int) []provider.Event { return nil }, stalledVerdict("x"))
	fp.reply = func(ctx context.Context, n int, req provider.Request) []provider.Event {
		if isStall(req) {
			return stalledVerdict("x")()
		}
		<-ctx.Done()
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	ch := run(ctx, a, "go")
	time.Sleep(50 * time.Millisecond)
	cancel()
	drain(t, ch)
	if s, _ := stallCount(fp); s != 0 {
		t.Fatalf("%d stall requests", s)
	}
}

func TestStallNeverInPlanModeOrSubAgent(t *testing.T) {
	for name, set := range map[string]func(a *Agent){
		"plan":      func(a *Agent) { a.Plan = true },
		"sub-agent": func(a *Agent) { a.inbox = func() []provider.Message { return nil } },
	} {
		a, fp, _ := stallAgent(t, 1, func(int) []provider.Event { return textReply("I could edit it.") }, stalledVerdict("x"))
		set(a)
		runAll(t, a, "go")
		if s, m := stallCount(fp); s != 0 || m != 1 {
			t.Errorf("%s: stall %d, main %d", name, s, m)
		}
	}
}

func TestStallNeverWithRunningJob(t *testing.T) {
	a, fp, _ := stallAgent(t, 1, func(int) []provider.Event { return textReply("Waiting for the build.") }, stalledVerdict("x"))
	a.Jobs = tool.NewJobs(t.TempDir())
	t.Cleanup(func() { a.Jobs.StopAll(); a.Jobs.Cleanup() })
	if _, err := a.Jobs.Start(a.sessionID(), "sleep 30", t.TempDir(), 0); err != nil {
		t.Fatal(err)
	}
	runAll(t, a, "go")
	if s, m := stallCount(fp); s != 0 || m != 1 {
		t.Fatalf("stall %d, main %d", s, m)
	}
}

func TestStallNeverWithRunningSubAgent(t *testing.T) {
	a, fp, _ := stallAgent(t, 1, func(int) []provider.Event { return textReply("The sub-agent works on it.") }, stalledVerdict("x"))
	gate := make(chan struct{})
	muse := &fakeProv{reply: func(ctx context.Context, _ int, _ provider.Request) []provider.Event {
		if !waitCtx(ctx, gate) {
			return nil
		}
		return textReply("report")
	}}
	r := newRunner(t, a, []agents.Def{museDef()}, map[string]provider.Provider{"local/muse": muse}, 1, nil)
	c := collect(t, r, nil)
	defer c.close()
	defer close(gate)
	if _, err := r.Start(context.Background(), "muse", "task", "do it", "", true); err != nil {
		t.Fatal(err)
	}
	if !r.Busy() {
		t.Fatal("runner not busy with a running sub-agent")
	}
	runAll(t, a, "go")
	if s, _ := stallCount(fp); s != 0 {
		t.Fatalf("%d stall requests", s)
	}
}

func TestStallNeverWhileQuestionOpen(t *testing.T) {
	a, _ := questionAgent(t, true)
	fp := &fakeProv{reply: func(ctx context.Context, n int, req provider.Request) []provider.Event {
		if isStall(req) {
			return stalledVerdict("x")()
		}
		if n == 0 {
			return callsReply(provider.ToolCall{ID: "c1", Name: "question", Args: qCall})
		}
		return textReply("ok")
	}}
	a.Provider = fp
	a.Stall = StallSettings{Enabled: true, MaxRetries: 1}
	ch := run(context.Background(), a, "go")
	for e := range ch {
		if q, ok := e.(QuestionEvent); ok {
			if s, _ := stallCount(fp); s != 0 {
				t.Errorf("%d stall requests while the dialog is open", s)
			}
			if a.asking.Load() == 0 {
				t.Error("agent does not know a question is open")
			}
			q.Reply <- QuestionReply{Answers: [][]string{{"A"}}}
		}
	}
}

func TestStallTail(t *testing.T) {
	long := strings.Repeat("x", 200)
	msgs := []provider.Message{
		{Role: provider.User, Content: "old message that falls off"},
		{Role: provider.User, Content: "fix it"},
		{Role: provider.Assistant, Content: "Looking.", ToolCalls: []provider.ToolCall{{ID: "1", Name: "read", Args: `{"path":"` + long + `"}`}}},
		{Role: provider.ToolRole, ToolCallID: "1", Content: "line one\nline two\nline three"},
		{Role: provider.Assistant, Content: "I will now edit."},
		{Role: provider.User, Content: "ok"},
		{Role: provider.Assistant, Content: "Done soon."},
	}
	got := stallTail(msgs)
	if strings.Contains(got, "old message") {
		t.Errorf("more than 6 messages: %q", got)
	}
	if strings.Contains(got, "line two") || !strings.Contains(got, "line one") {
		t.Errorf("result not cut to its first line: %q", got)
	}
	if !strings.Contains(got, "read("+`{"path":"`+strings.Repeat("x", 80-len(`{"path":"`))+")") || strings.Contains(got, strings.Repeat("x", 80)) {
		t.Errorf("call arguments not cut to 80 characters: %q", got)
	}
	huge := []provider.Message{{Role: provider.Assistant, Content: strings.Repeat("y", 20000)}}
	if n := len([]rune(stallTail(huge))); n > 6000 {
		t.Errorf("tail is %d characters", n)
	}
}

func TestStallUsageKind(t *testing.T) {
	ulog := usage.Open(t.TempDir())
	a, fp, _ := stallAgent(t, 1, func(n int) []provider.Event {
		if n == 0 {
			return textReply("I could edit it.")
		}
		return textReply("done")
	}, stalledVerdict("talked"))
	a.Provider = ulog.Wrap(fp, "p/m", a.UsageMeta("main"))
	runAll(t, a, "go")
	ulog.Flush(time.Second)
	es, err := ulog.Read(time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]int{}
	for _, e := range es {
		kinds[e.Kind]++
	}
	if kinds["stall"] != 1 || kinds["main"] != 2 {
		t.Fatalf("kinds %v", kinds)
	}
}

func TestStallModelIsUsed(t *testing.T) {
	a, fp, _ := stallAgent(t, 1, func(int) []provider.Event { return textReply("I could edit it.") }, stalledVerdict("x"))
	var sideModel string
	side := &fakeProv{reply: func(ctx context.Context, n int, req provider.Request) []provider.Event {
		sideModel = req.Model
		return notStalled()
	}}
	a.StallModel = func() (provider.Provider, string) { return side, "small" }
	runAll(t, a, "go")
	if s, m := stallCount(fp); s != 0 || m != 1 || sideModel != "small" || len(side.requests()) != 1 {
		t.Fatalf("stall %d, main %d, side %q", s, m, sideModel)
	}
}
