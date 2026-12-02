package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/agents"
	"github.com/fewmysteriessolved/springcode/internal/compact"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/testutil"
	"github.com/fewmysteriessolved/springcode/prompts"
)

const summaryText = "## Objective\n- x\n\n## Next Move\n1. y"

func isSummary(req provider.Request) bool {
	if len(req.Messages) == 0 {
		return false
	}
	c := req.Messages[len(req.Messages)-1].Content
	return c == prompts.Compact() || c == prompts.CompactUpdate() || c == prompts.CompactNudge()
}

// routed answers summary requests with a good summary and hands the others,
// numbered from 0, to main.
func routed(main func(n int, req provider.Request) []provider.Event) func(context.Context, int, provider.Request) []provider.Event {
	var mu sync.Mutex
	k := 0
	return func(ctx context.Context, _ int, req provider.Request) []provider.Event {
		if isSummary(req) {
			return textReply(summaryText)
		}
		mu.Lock()
		n := k
		k++
		mu.Unlock()
		return main(n, req)
	}
}

func overflowEvents() []provider.Event {
	return []provider.Event{{Kind: provider.Done, Err: &provider.Error{Class: provider.Overflow, Msg: "HTTP 400: context length exceeded", Status: 400}}}
}

func usageReply(text string, prompt int) []provider.Event {
	return []provider.Event{{Kind: provider.TextDelta, Text: text}, {Kind: provider.Usage, PromptTokens: prompt, CompletionTokens: 5}, {Kind: provider.Done}}
}

func readCall() []provider.Event {
	return []provider.Event{{Kind: provider.ToolCallDone, Call: provider.ToolCall{ID: "c1", Name: "read", Args: `{"path":"a.txt"}`}}, {Kind: provider.Done}}
}

// compactAgent is an agent with a 10000-token window that compacts from
// 5000, keeping about 1000 tokens, with a session of n long exchanges
// (about 2000 tokens each).
func compactAgent(t *testing.T, n int, reply func(context.Context, int, provider.Request) []provider.Event) (*Agent, *fakeProv) {
	t.Helper()
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	fp := &fakeProv{reply: reply}
	a.Provider = fp
	a.Window = func() int { return 10000 }
	a.Compaction = compact.Settings{Auto: true, Buffer: "50%", Keep: 1000}
	a.Sleep = func(ctx context.Context, d time.Duration) error { return ctx.Err() }
	for i := 0; i < n; i++ {
		step, err := a.Session.BeginStep("q", "")
		if err != nil {
			t.Fatal(err)
		}
		a.Session.AppendStep(provider.Message{Role: provider.User, Content: strings.Repeat("u", 4000)}, step)
		a.Session.AppendStep(provider.Message{Role: provider.Assistant, Content: strings.Repeat("a", 4000)}, step)
	}
	return a, fp
}

func compactEvents(evs []Event) []CompactEvent {
	var out []CompactEvent
	for _, e := range evs {
		if c, ok := e.(CompactEvent); ok {
			out = append(out, c)
		}
	}
	return out
}

func summaryRequests(fp *fakeProv) int {
	n := 0
	for _, r := range fp.requests() {
		if isSummary(r) {
			n++
		}
	}
	return n
}

func hasCheckpoint(req provider.Request) bool {
	for _, m := range req.Messages {
		if compact.IsCheckpoint(m) {
			return true
		}
	}
	return false
}

func compactions(a *Agent) int {
	n := 0
	for _, it := range a.Session.History() {
		if it.Compaction != nil {
			n++
		}
	}
	return n
}

func TestAutoCompactsBeforeRequest(t *testing.T) {
	a, fp := compactAgent(t, 6, routed(func(int, provider.Request) []provider.Event { return textReply("done") }))
	evs := drain(t, run(context.Background(), a, "next"))
	if d := lastDone(t, evs); d.Err != nil || d.Interrupted {
		t.Fatalf("done %+v", d)
	}
	reqs := fp.requests()
	if len(reqs) != 2 || !isSummary(reqs[0]) || isSummary(reqs[1]) {
		t.Fatalf("%d requests, want the summary and then the turn's", len(reqs))
	}
	if !hasCheckpoint(reqs[1]) || hasCheckpoint(reqs[0]) {
		t.Error("the turn's request starts from the checkpoint; the summary request from the conversation")
	}
	if reqs[0].Messages[0].Role != provider.System || len(reqs[0].Tools) == 0 || reqs[0].Temperature != nil {
		t.Errorf("the summary request has the turn's system text and tools, no temperature: %+v", reqs[0].Messages[0].Role)
	}
	ces := compactEvents(evs)
	if len(ces) != 2 || !ces[0].Running || !ces[0].Auto || ces[1].Running || ces[1].Err != nil || !strings.HasPrefix(ces[1].Summary, "## Objective") ||
		ces[1].Before <= ces[1].After || ces[1].After == 0 {
		t.Fatalf("events %+v", ces)
	}
	var comp *struct{ auto bool }
	for _, it := range a.Session.History() {
		if it.Compaction != nil {
			comp = &struct{ auto bool }{it.Compaction.Auto}
			if it.Compaction.Request == 0 || it.Compaction.Before != ces[1].Before {
				t.Errorf("marker %+v", it.Compaction)
			}
		}
	}
	if comp == nil || !comp.auto {
		t.Fatal("no automatic compaction in the session")
	}
}

func TestContinuesTurnAfter(t *testing.T) {
	a, fp := compactAgent(t, 6, routed(func(n int, _ provider.Request) []provider.Event {
		if n == 0 {
			return readCall()
		}
		return textReply("all done")
	}))
	d := lastDone(t, drain(t, run(context.Background(), a, "next")))
	if d.Err != nil {
		t.Fatal(d.Err)
	}
	// summary, tool request, final request: the second request is not due again.
	if n := len(fp.requests()); n != 3 || summaryRequests(fp) != 1 {
		t.Fatalf("%d requests, %d summaries", n, summaryRequests(fp))
	}
	v := a.Session.View()
	if v[len(v)-1].Content != "all done" || !compact.IsCheckpoint(v[0]) {
		t.Fatalf("view %d messages", len(v))
	}
}

func TestDueUsesServerCount(t *testing.T) {
	// A small conversation the server counts as large: due on the next request.
	a, fp := compactAgent(t, 0, routed(func(n int, _ provider.Request) []provider.Event {
		if n == 0 {
			return append(readCall()[:1], provider.Event{Kind: provider.Usage, PromptTokens: 6000, CompletionTokens: 10}, provider.Event{Kind: provider.Done})
		}
		return textReply("ok")
	}))
	a.Compaction.Keep = 100
	for i := 0; i < 3; i++ {
		step, _ := a.Session.BeginStep("q", "")
		a.Session.AppendStep(provider.Message{Role: provider.User, Content: strings.Repeat("u", 400)}, step)
		a.Session.AppendStep(provider.Message{Role: provider.Assistant, Content: strings.Repeat("a", 400)}, step)
	}
	d := lastDone(t, drain(t, run(context.Background(), a, "next")))
	if d.Err != nil || summaryRequests(fp) != 1 || compactions(a) != 1 {
		t.Fatalf("done %+v, %d summaries, %d compactions", d, summaryRequests(fp), compactions(a))
	}
}

func TestAutoOff(t *testing.T) {
	a, fp := compactAgent(t, 6, routed(func(int, provider.Request) []provider.Event { return overflowEvents() }))
	a.Compaction.Auto = false
	d := lastDone(t, drain(t, run(context.Background(), a, "next")))
	if d.Err == nil || d.Err.Error() != "context full: run /compact" {
		t.Fatalf("error %v", d.Err)
	}
	var pe *provider.Error
	if !errors.As(d.Err, &pe) {
		t.Error("the provider's error stays reachable")
	}
	if len(fp.requests()) != 1 || compactions(a) != 0 {
		t.Fatalf("%d requests, %d compactions", len(fp.requests()), compactions(a))
	}
}

func TestUnknownWindowNeverAuto(t *testing.T) {
	for name, w := range map[string]func() int{"nil": nil, "zero": func() int { return 0 }} {
		t.Run(name, func(t *testing.T) {
			a, fp := compactAgent(t, 6, routed(func(int, provider.Request) []provider.Event { return textReply("ok") }))
			a.Window = w
			d := lastDone(t, drain(t, run(context.Background(), a, "next")))
			if d.Err != nil || len(fp.requests()) != 1 || compactions(a) != 0 {
				t.Fatalf("done %+v, %d requests", d, len(fp.requests()))
			}
		})
	}
}

func TestOverflowShrinks(t *testing.T) {
	a, fp := compactAgent(t, 6, routed(func(n int, _ provider.Request) []provider.Event {
		if n == 0 {
			return overflowEvents()
		}
		return textReply("fits now")
	}))
	a.Window = nil // no ceiling: only the server's refusal
	a.Compaction.Keep = 100000
	d := lastDone(t, drain(t, run(context.Background(), a, "next")))
	if d.Err != nil {
		t.Fatal(d.Err)
	}
	reqs := fp.requests()
	if len(reqs) != 3 || isSummary(reqs[0]) || !isSummary(reqs[1]) || isSummary(reqs[2]) || !hasCheckpoint(reqs[2]) {
		t.Fatalf("%d requests: %v", len(reqs), reqs)
	}
	rejected := estimateRequest(reqs[0])
	if got := estimateRequest(reqs[1]); got > rejected*85/100 {
		t.Errorf("the summary request has %d tokens, over 0.85 of the rejected %d", got, rejected)
	}
	if compactions(a) != 1 {
		t.Errorf("%d compactions", compactions(a))
	}
}

func estimateRequest(r provider.Request) int {
	n := 0
	for _, m := range r.Messages {
		n += (len(m.Content) + 3) / 4
	}
	return n
}

func TestOverflowGivesUp(t *testing.T) {
	a, fp := compactAgent(t, 0, routed(func(int, provider.Request) []provider.Event { return overflowEvents() }))
	step, _ := a.Session.BeginStep("q", "")
	a.Session.AppendStep(provider.Message{Role: provider.User, Content: "short"}, step)
	a.Session.AppendStep(provider.Message{Role: provider.Assistant, Content: "short"}, step)
	a.Window = nil
	a.Compaction.Keep = 100000
	d := lastDone(t, drain(t, run(context.Background(), a, "next")))
	want := "the conversation doesn't fit the model's context, even after compaction"
	if d.Err == nil || d.Err.Error() != want {
		t.Fatalf("error %v", d.Err)
	}
	if n := compactions(a); n > 4 {
		t.Errorf("%d compactions", n)
	}
	if main := len(fp.requests()) - summaryRequests(fp); main > 5 {
		t.Errorf("%d turn requests", main)
	}
}

func TestOverflowSummaryFailsOtherwise(t *testing.T) {
	a, _ := compactAgent(t, 6, func(ctx context.Context, n int, req provider.Request) []provider.Event {
		if isSummary(req) {
			return textReply("no template at all")
		}
		return overflowEvents()
	})
	a.Window = nil
	d := lastDone(t, drain(t, run(context.Background(), a, "next")))
	if d.Err == nil || !strings.Contains(d.Err.Error(), "(compaction failed: ") || !strings.Contains(d.Err.Error(), "context length exceeded") {
		t.Fatalf("error %v", d.Err)
	}
}

func TestFailedCompactionNotRepeated(t *testing.T) {
	a, fp := compactAgent(t, 6, func(ctx context.Context, n int, req provider.Request) []provider.Event {
		switch {
		case isSummary(req):
			return textReply("no template at all")
		case len(req.Messages) > 0 && req.Messages[len(req.Messages)-1].Role == provider.ToolRole:
			return textReply("done")
		}
		return readCall()
	})
	evs := drain(t, run(context.Background(), a, "next"))
	if d := lastDone(t, evs); d.Err != nil {
		t.Fatal(d.Err)
	}
	ces := compactEvents(evs)
	failed := 0
	for _, c := range ces {
		if c.Err != nil && !c.Running {
			failed++
		}
	}
	// One failed attempt: the summary and its nudge; the second request of the turn does not try again.
	if failed != 1 || summaryRequests(fp) != 2 || compactions(a) != 0 {
		t.Fatalf("%d failures, %d summary requests, %d compactions", failed, summaryRequests(fp), compactions(a))
	}
	// The next message tries again.
	drain(t, run(context.Background(), a, "again"))
	if summaryRequests(fp) != 4 {
		t.Fatalf("%d summary requests after the next message", summaryRequests(fp))
	}
}

func TestCompactCancelled(t *testing.T) {
	started := make(chan struct{})
	var once sync.Once
	a, _ := compactAgent(t, 6, func(ctx context.Context, n int, req provider.Request) []provider.Event {
		if isSummary(req) {
			once.Do(func() { close(started) })
			<-ctx.Done()
			return nil
		}
		return textReply("never")
	})
	ctx, cancel := context.WithCancel(context.Background())
	got := make(chan []Event)
	go func() { got <- drain(t, run(ctx, a, "next")) }()
	<-started
	cancel()
	evs := <-got
	if d := lastDone(t, evs); !d.Interrupted {
		t.Fatalf("done %+v", d)
	}
	if compactions(a) != 0 {
		t.Fatal("a cancelled compaction writes nothing")
	}
	ces := compactEvents(evs)
	if len(ces) == 0 || ces[len(ces)-1].Running {
		t.Fatalf("the running row must be closed: %+v", ces)
	}
}

func TestManualCompact(t *testing.T) {
	a, fp := compactAgent(t, 6, routed(func(int, provider.Request) []provider.Event { return textReply("x") }))
	a.Compaction.Auto = false // manual works with auto off
	a.Window = nil
	out := make(chan Event, 16)
	if err := a.Compact(context.Background(), out); err != nil {
		t.Fatal(err)
	}
	close(out)
	var ces []CompactEvent
	for e := range out {
		ces = append(ces, e.(CompactEvent))
	}
	if len(ces) != 2 || ces[1].Auto || compactions(a) != 1 || summaryRequests(fp) != 1 {
		t.Fatalf("%+v", ces)
	}
	// Nothing left to compact.
	if err := a.Compact(context.Background(), make(chan Event, 4)); !errors.Is(err, ErrNothingToCompact) {
		t.Fatalf("got %v", err)
	}
}

func TestSummarizerNotOwn(t *testing.T) {
	a, fp := compactAgent(t, 6, routed(func(int, provider.Request) []provider.Event { return textReply("x") }))
	other := &fakeProv{reply: func(ctx context.Context, n int, req provider.Request) []provider.Event { return textReply(summaryText) }}
	a.Summarizer = func() (provider.Provider, string) { return other, "small" }
	a.SummarizerWindow = func(model string) int {
		if model != "small" {
			t.Errorf("window asked for %q", model)
		}
		return 8000
	}
	d := lastDone(t, drain(t, run(context.Background(), a, "next")))
	if d.Err != nil {
		t.Fatal(d.Err)
	}
	or := other.requests()
	if len(or) != 1 || or[0].Model != "small" || summaryRequests(fp) != 0 {
		t.Fatalf("summarizer got %d requests", len(or))
	}
	if got := estimateRequest(or[0]); got > 8000 {
		t.Errorf("the summary request has %d tokens, the summarizer's window is 8000", got)
	}
}

func TestSubagentCompacts(t *testing.T) {
	parent, _ := newAgent(t, testutil.NewMock(t), nil)
	parent.Compaction = compact.Settings{Auto: true, Buffer: "50%", Keep: 100}
	child := &fakeProv{reply: routed(func(n int, _ provider.Request) []provider.Event {
		if n == 0 {
			return readCall()
		}
		return textReply("report")
	})}
	r := newRunner(t, parent, []agents.Def{museDef()}, map[string]provider.Provider{"local/muse": child}, 1, nil)
	r.opts.Window = func(ref string) int {
		if ref != "local/muse" {
			t.Errorf("window asked for %q", ref)
		}
		return 10000
	}
	c := collect(t, r, nil)
	id, err := r.Start(context.Background(), "muse", "look", strings.Repeat("p", 30000), "", false)
	if err != nil {
		t.Fatal(err)
	}
	c.waitDone(t, id)
	e := c.waitFor(t, "a finished compaction", func(e SubEvent) bool {
		ce, ok := e.Ev.(CompactEvent)
		return ok && !ce.Running && ce.Err == nil
	})
	if e.ID != id || summaryRequests(child) != 1 {
		t.Fatalf("event %+v, %d summary requests", e, summaryRequests(child))
	}
}

// P26: a compaction that frees little must not be followed by one on every
// request of the turn.
func TestAutoCompactionWaitsForGrowth(t *testing.T) {
	a, fp := compactAgent(t, 0, routed(func(n int, _ provider.Request) []provider.Event {
		if n < 5 {
			return readCall()
		}
		return textReply("done")
	}))
	if err := os.WriteFile(filepath.Join(a.Dir, "a.txt"), []byte(strings.Repeat(strings.Repeat("x", 69)+"\n", 200)), 0o644); err != nil {
		t.Fatal(err)
	}
	d := lastDone(t, drain(t, run(context.Background(), a, "go")))
	if d.Err != nil {
		t.Fatal(d.Err)
	}
	if n := summaryRequests(fp); n > 2 {
		t.Fatalf("%d summaries in %d requests, want at most 2", n, len(fp.requests()))
	}
}

// A summary that does not make the conversation smaller is no progress: the
// next, smaller step follows before the request is sent again.
func TestOverflowNoProgressGoesToNextStep(t *testing.T) {
	var mu sync.Mutex
	summaries := 0
	a, _ := compactAgent(t, 6, func(ctx context.Context, n int, req provider.Request) []provider.Event {
		if isSummary(req) {
			mu.Lock()
			summaries++
			k := summaries
			mu.Unlock()
			if k == 1 {
				return textReply("## Objective\n" + strings.Repeat("x", 80000)) // larger than what it replaces
			}
			return textReply(summaryText)
		}
		mu.Lock()
		defer mu.Unlock()
		if summaries < 2 {
			return overflowEvents()
		}
		return textReply("fits")
	})
	a.Window = nil
	a.Compaction.Keep = 100000
	d := lastDone(t, drain(t, run(context.Background(), a, "next")))
	if d.Err != nil {
		t.Fatal(d.Err)
	}
	if n := compactions(a); n != 2 {
		t.Fatalf("%d compactions: the first one made no progress, so a second comes before the retry", n)
	}
}

func TestServerCountMatchesPromptContent(t *testing.T) {
	a, _ := compactAgent(t, 0, nil)
	defs := []provider.ToolDef{{Name: "read", Schema: []byte(`{}`)}}
	view := []provider.Message{{Role: provider.User, Content: "hello"}}
	nums := []int{1}
	a.noteServer("instructions", defs, view, nums, 1234)
	check := func(system string, want bool) {
		t.Helper()
		_, got := a.used(system, defs, view, nums)
		if got != want {
			t.Fatalf("used server count = %v, want %v", got, want)
		}
	}
	check("instructions", true)
	check("new instructions", false)
	view[0].Content = "edited"
	check("instructions", false)
	view[0].Content = "hello"
	defs[0].Schema = []byte(`{"type":"object"}`)
	check("instructions", false)
}
