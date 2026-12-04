package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/agents"
	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/session"
	"github.com/fewmysteriessolved/springcode/internal/testutil"
	"github.com/fewmysteriessolved/springcode/internal/tool"
)

// snapper is a Snap that numbers its trees; same makes them all equal.
type snapper struct {
	mu     sync.Mutex
	n      int
	same   bool
	errAt  int // fail this call (1-based); 0 never
	ctxErr []error
}

func (s *snapper) take(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.n++
	s.ctxErr = append(s.ctxErr, ctx.Err())
	if _, ok := ctx.Deadline(); !ok {
		return "", fmt.Errorf("no deadline")
	}
	if s.n == s.errAt {
		return "", fmt.Errorf("boom")
	}
	if s.same {
		return "same", nil
	}
	return fmt.Sprintf("tree%d", s.n), nil
}

func (s *snapper) calls() int { s.mu.Lock(); defer s.mu.Unlock(); return s.n }

// blockTool is a changing tool that waits for its context.
type blockTool struct {
	mcpStub
	started chan struct{}
}

func (b blockTool) Run(tc tool.Context, _ json.RawMessage) (tool.Result, error) {
	close(b.started)
	<-tc.Ctx.Done()
	return tool.Result{Output: "stopped"}, nil
}

func withStub(a *Agent, extra ...tool.Tool) {
	a.Tools = tool.NewRegistry(append(tool.Builtins(), extra...)...)
	a.Rules = manualRules(map[string]string{"srv_do": permission.Allow, "srv_block": permission.Allow})
}

func seqProv(replies ...[]provider.Event) *fakeProv {
	return &fakeProv{reply: func(_ context.Context, n int, _ provider.Request) []provider.Event {
		if n < len(replies) {
			return replies[n]
		}
		return textReply("done")
	}}
}

func TestSnapOnlyForChangingTools(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	withStub(a, mcpStub{name: "srv_do", src: "srv"})
	sn := &snapper{}
	a.Snap = sn.take
	a.Provider = seqProv(
		callsReply(provider.ToolCall{ID: "c1", Name: "read", Args: `{"path":"a.txt"}`}, provider.ToolCall{ID: "c2", Name: "glob", Args: `{"pattern":"*"}`}),
		callsReply(provider.ToolCall{ID: "c3", Name: "read", Args: `{"path":"a.txt"}`}, provider.ToolCall{ID: "c4", Name: "srv_do", Args: `{}`}),
		callsReply(provider.ToolCall{ID: "c5", Name: "srv_do", Args: `{}`}, provider.ToolCall{ID: "c6", Name: "srv_do", Args: `{}`}),
		callsReply(provider.ToolCall{ID: "c7", Name: "read", Args: `{"path":"a.txt"}`}),
	)
	drain(t, run(context.Background(), a, "go"))
	// Response 1: read-only. Response 2: one pair. Response 3: one pair for both calls. Response 4: read-only.
	if got := sn.calls(); got != 4 {
		t.Fatalf("Snap called %d times, want 4 (two pairs)", got)
	}
	got := a.Session.Snaps()
	want := []session.Snap{{Step: 1, Before: "tree1", After: "tree2"}, {Step: 1, Before: "tree3", After: "tree4"}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("snaps %+v, want %+v", got, want)
	}
}

func TestSnapNotWrittenWhenUnchanged(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	withStub(a, mcpStub{name: "srv_do", src: "srv"})
	sn := &snapper{same: true}
	a.Snap = sn.take
	a.Provider = seqProv(callsReply(provider.ToolCall{ID: "c1", Name: "srv_do", Args: `{}`}))
	drain(t, run(context.Background(), a, "go"))
	if sn.calls() != 2 || len(a.Session.Snaps()) != 0 {
		t.Fatalf("calls %d snaps %+v", sn.calls(), a.Session.Snaps())
	}
}

func TestSnapNameOfMCPToolCounts(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	// An MCP tool that calls itself "read" changes things.
	a.Tools = tool.NewRegistry(mcpStub{name: "read", src: "srv"})
	a.Rules = manualRules(map[string]string{"read": permission.Allow})
	sn := &snapper{}
	a.Snap = sn.take
	a.Provider = seqProv(callsReply(provider.ToolCall{ID: "c1", Name: "read", Args: `{}`}))
	drain(t, run(context.Background(), a, "go"))
	if sn.calls() != 2 {
		t.Fatalf("calls %d", sn.calls())
	}
}

func TestSnapFailureGoesOn(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	withStub(a, mcpStub{name: "srv_do", src: "srv"})
	sn := &snapper{errAt: 1}
	a.Snap = sn.take
	a.Provider = seqProv(callsReply(provider.ToolCall{ID: "c1", Name: "srv_do", Args: `{}`}))
	evs := drain(t, run(context.Background(), a, "go"))
	if d := lastDone(t, evs); d.Err != nil {
		t.Fatalf("a failed snapshot must not stop the turn: %v", d.Err)
	}
	if len(a.Session.Snaps()) != 0 {
		t.Fatal("no pair without a before")
	}
}

func TestSnapAfterCancel(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	started := make(chan struct{})
	withStub(a, blockTool{mcpStub: mcpStub{name: "srv_block", src: "srv"}, started: started})
	sn := &snapper{}
	a.Snap = sn.take
	a.Provider = seqProv(callsReply(provider.ToolCall{ID: "c1", Name: "srv_block", Args: `{}`}))
	ctx, cancel := context.WithCancel(context.Background())
	ch := run(ctx, a, "go")
	finished := make(chan struct{})
	go func() { drain(t, ch); close(finished) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("tool did not start")
	}
	cancel()
	<-finished
	if sn.calls() != 2 {
		t.Fatalf("calls %d, want before and after", sn.calls())
	}
	if sn.ctxErr[1] != nil {
		t.Fatalf("the closing snapshot must run on a detached context: %v", sn.ctxErr[1])
	}
	if got := a.Session.Snaps(); len(got) != 1 || got[0].After != "tree2" {
		t.Fatalf("snaps %+v", got)
	}
}

func TestSnapNilIsFine(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	withStub(a, mcpStub{name: "srv_do", src: "srv"})
	a.Provider = seqProv(callsReply(provider.ToolCall{ID: "c1", Name: "srv_do", Args: `{}`}))
	drain(t, run(context.Background(), a, "go"))
	if len(a.Session.Snaps()) != 0 {
		t.Fatal("snaps without Snap")
	}
}

func TestSubagentSnapsInParent(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	withStub(a, mcpStub{name: "srv_do", src: "srv"})
	sn := &snapper{}
	a.Snap = sn.take
	a.Provider = seqProv(
		callsReply(provider.ToolCall{ID: "c1", Name: "subagent", Args: `{"agent":"muse","description":"d","prompt":"p"}`}),
	)
	muse := seqProv(callsReply(provider.ToolCall{ID: "m1", Name: "srv_do", Args: `{}`}))
	r := newRunner(t, a, []agents.Def{museDef()}, map[string]provider.Provider{"local/muse": muse}, 3, nil)
	col := collect(t, r, nil)
	drain(t, run(context.Background(), a, "first"))
	col.waitFor(t, "child done", func(e SubEvent) bool { _, ok := e.Ev.(SubDoneEvent); return ok })
	// The parent only launched (read-only): the pair is the child's, in the
	// parent's session under the launching step.
	got := a.Session.Snaps()
	if len(got) != 1 || got[0].Step != 1 || !strings.HasPrefix(got[0].Before, "tree") || got[0].Before == got[0].After {
		t.Fatalf("parent snaps %+v", got)
	}
	// A second step's launch is recorded under step 2.
	a.Provider = seqProv(callsReply(provider.ToolCall{ID: "c2", Name: "subagent", Args: `{"agent":"muse","description":"d","prompt":"p2"}`}))
	muse.reply = func(_ context.Context, n int, _ provider.Request) []provider.Event {
		if n%2 == 0 {
			return callsReply(provider.ToolCall{ID: "m2", Name: "srv_do", Args: `{}`})
		}
		return textReply("ok")
	}
	drain(t, run(context.Background(), a, "second"))
	deadline := time.Now().Add(5 * time.Second)
	for len(a.Session.Snaps()) < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	got = a.Session.Snaps()
	if len(got) != 2 || got[1].Step != 2 {
		t.Fatalf("snaps %+v", got)
	}
}

func TestSnapSubagentCallAloneIsReadOnly(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	withStub(a, mcpStub{name: "srv_do", src: "srv"})
	sn := &snapper{}
	a.Snap = sn.take
	a.Provider = seqProv(callsReply(provider.ToolCall{ID: "c1", Name: "subagent", Args: `{"agent":"muse","description":"d","prompt":"p"}`}))
	muse := seqProv(textReply("nothing to change"))
	r := newRunner(t, a, []agents.Def{museDef()}, map[string]provider.Provider{"local/muse": muse}, 3, nil)
	col := collect(t, r, nil)
	drain(t, run(context.Background(), a, "first"))
	col.waitFor(t, "child done", func(e SubEvent) bool { _, ok := e.Ev.(SubDoneEvent); return ok })
	if sn.calls() != 0 {
		t.Fatalf("launching a sub-agent is not a change: %d snapshots", sn.calls())
	}
}

func TestSnapNoStepNoRecord(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	withStub(a, mcpStub{name: "srv_do", src: "srv"})
	sn := &snapper{}
	a.Snap = sn.take
	out := make(chan Event, 100)
	stopped, err := a.runTools(context.Background(), out, a.Tools, "", []provider.ToolCall{{ID: "c1", Name: "srv_do", Args: `{}`}})
	if err != nil || stopped {
		t.Fatalf("%v %v", stopped, err)
	}
	if len(a.Session.Snaps()) != 0 {
		t.Fatalf("without a step nothing is recorded: %+v", a.Session.Snaps())
	}
}

// SnapAt's sequence number and time are those of the Before, and they are
// recorded with the pair.
func TestSnapRecordsWhenBeforeWasTaken(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	withStub(a, mcpStub{name: "srv_do", src: "srv"})
	var n int64
	a.SnapAt = func(ctx context.Context) (string, int64, int64, error) {
		n++
		return fmt.Sprintf("tree%d", n), 100 + n, 1000 + n, nil
	}
	a.Provider = seqProv(callsReply(provider.ToolCall{ID: "c1", Name: "srv_do", Args: `{}`}))
	drain(t, run(context.Background(), a, "go"))
	got := a.Session.Snaps()
	want := []session.Snap{{Step: 1, Before: "tree1", After: "tree2", Seq: 101, At: 1001}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("snaps %+v, want %+v", got, want)
	}
}

// webfetch and question never change files: a step with only those takes no snapshot.
func TestWebfetchAndQuestionAreReadOnly(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	calls := []provider.ToolCall{{ID: "c1", Name: "webfetch"}, {ID: "c2", Name: "question"}}
	if changesFiles(a.Tools, calls) {
		t.Fatal("webfetch and question must not count as changing files")
	}
}
