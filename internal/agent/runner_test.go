package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/agents"
	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/session"
	"github.com/fewmysteriessolved/springcode/internal/testutil"
	"github.com/fewmysteriessolved/springcode/internal/tool"
	"github.com/fewmysteriessolved/springcode/prompts"
)

// fakeProv is an in-process provider. reply is called once per request, in
// the provider's goroutine, with the request number; it may block on ctx.
type fakeProv struct {
	mu    sync.Mutex
	reqs  []provider.Request
	reply func(ctx context.Context, n int, req provider.Request) []provider.Event
}

func (f *fakeProv) Stream(ctx context.Context, req provider.Request) (<-chan provider.Event, error) {
	f.mu.Lock()
	n := len(f.reqs)
	f.reqs = append(f.reqs, req)
	f.mu.Unlock()
	ch := make(chan provider.Event)
	go func() {
		defer close(ch)
		for _, e := range f.reply(ctx, n, req) {
			select {
			case ch <- e:
			case <-ctx.Done():
				return
			}
		}
	}()
	return ch, nil
}

func (f *fakeProv) requests() []provider.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]provider.Request(nil), f.reqs...)
}

func textReply(s string) []provider.Event {
	return []provider.Event{{Kind: provider.TextDelta, Text: s}, {Kind: provider.Done}}
}

func callsReply(calls ...provider.ToolCall) []provider.Event {
	var evs []provider.Event
	for _, c := range calls {
		evs = append(evs, provider.Event{Kind: provider.ToolCallDone, Call: c})
	}
	return append(evs, provider.Event{Kind: provider.Done})
}

// waitCtx blocks until gate closes (true) or ctx ends (false).
func waitCtx(ctx context.Context, gate <-chan struct{}) bool {
	select {
	case <-gate:
		return true
	case <-ctx.Done():
		return false
	}
}

func blockReply(ctx context.Context, _ int, _ provider.Request) []provider.Event {
	<-ctx.Done()
	return nil
}

func lastUser(req provider.Request) string {
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == provider.User {
			return req.Messages[i].Content
		}
	}
	return ""
}

func museDef() agents.Def {
	return agents.Def{Name: "muse", Description: "does easy tasks", Mode: agents.ModeSubagent, Model: "local/muse", Prompt: "You are muse.", Steps: agents.DefaultSteps}
}

// newRunner wires a Runner to parent, with the subagent tool in the
// parent's registry. provs maps model refs to providers. Every child is
// stopped and waited for when the test ends.
func newRunner(t *testing.T, parent *Agent, defs []agents.Def, provs map[string]provider.Provider, maxPar int, ensure func(context.Context, string) error) *Runner {
	t.Helper()
	r := NewRunner(RunnerOptions{
		Defs:        defs,
		Parent:      parent,
		Store:       session.Store{Root: filepath.Join(parent.Dir, ".sessions")},
		MaxParallel: maxPar,
		Resolve: func(ref string) (provider.Provider, string, error) {
			p, ok := provs[ref]
			if !ok {
				return nil, "", errors.New("unknown model " + ref)
			}
			return p, strings.TrimPrefix(ref, "local/"), nil
		},
		Ensure: ensure,
	})
	parent.Runner = r
	parent.Tools = tool.NewRegistry(append(tool.Builtins(), NewSubagentTool(r))...)
	t.Cleanup(r.Close)
	return r
}

// collector reads Runner.Events until stopped. Permission events go to
// onPerm, or are denied when it is nil.
type collector struct {
	mu   sync.Mutex
	evs  []SubEvent
	stop chan struct{}
	done chan struct{}
}

func collect(t *testing.T, r *Runner, onPerm func(SubEvent, PermissionEvent)) *collector {
	t.Helper()
	c := &collector{stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(c.done)
		for {
			select {
			case e, ok := <-r.Events():
				if !ok {
					return
				}
				if p, ok := e.Ev.(PermissionEvent); ok {
					if onPerm != nil {
						onPerm(e, p)
					} else {
						p.Reply <- false
					}
				}
				c.mu.Lock()
				c.evs = append(c.evs, e)
				c.mu.Unlock()
			case <-c.stop:
				return
			}
		}
	}()
	t.Cleanup(c.close)
	return c
}

func (c *collector) close() {
	select {
	case <-c.stop:
	default:
		close(c.stop)
	}
	<-c.done
}

func (c *collector) all() []SubEvent {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]SubEvent(nil), c.evs...)
}

func (c *collector) waitFor(t *testing.T, what string, pred func(SubEvent) bool) SubEvent {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, e := range c.all() {
			if pred(e) {
				return e
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s; events: %+v", what, c.all())
	return SubEvent{}
}

func (c *collector) waitState(t *testing.T, id, state string) {
	t.Helper()
	c.waitFor(t, id+" "+state, func(e SubEvent) bool {
		s, ok := e.Ev.(SubStateEvent)
		return ok && s.ID == id && s.State == state
	})
}

func (c *collector) waitDone(t *testing.T, id string) SubDoneEvent {
	t.Helper()
	return c.waitFor(t, "done of "+id, func(e SubEvent) bool {
		d, ok := e.Ev.(SubDoneEvent)
		return ok && (id == "" || d.ID == id)
	}).Ev.(SubDoneEvent)
}

func (c *collector) dones(id string) []SubDoneEvent {
	var out []SubDoneEvent
	for _, e := range c.all() {
		if d, ok := e.Ev.(SubDoneEvent); ok && d.ID == id {
			out = append(out, d)
		}
	}
	return out
}

func (c *collector) states(id string) []string {
	var out []string
	for _, e := range c.all() {
		if s, ok := e.Ev.(SubStateEvent); ok && s.ID == id {
			out = append(out, s.State)
		}
	}
	return out
}

// firstID is the ID of the first sub-agent that emitted an event.
func (c *collector) firstID(t *testing.T) string {
	t.Helper()
	return c.waitFor(t, "any event", func(SubEvent) bool { return true }).ID
}

// runBG runs a parent turn, collecting its events in the background.
func runBG(ctx context.Context, a *Agent, text string) <-chan []Event {
	res := make(chan []Event, 1)
	ch := run(ctx, a, text)
	go func() {
		var evs []Event
		for e := range ch {
			evs = append(evs, e)
		}
		res <- evs
	}()
	return res
}

func waitN(t *testing.T, f *fakeProv, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(f.requests()) < n {
		if time.Now().After(deadline) {
			t.Fatalf("provider got %d requests, want %d", len(f.requests()), n)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func bgResult(id, report string) string {
	return `<background-result agent="muse" id="` + id + `">` + report + `</background-result>`
}

type wireBody struct {
	Messages []struct{ Role, Content string }
}

func bodyMessages(t *testing.T, b []byte) wireBody {
	t.Helper()
	var w wireBody
	if err := json.Unmarshal(b, &w); err != nil {
		t.Fatal(err)
	}
	return w
}

func reqToolNames(req provider.Request) []string {
	var names []string
	for _, d := range req.Tools {
		names = append(names, d.Name)
	}
	return names
}

func TestSubagentToolReturnsRunning(t *testing.T) {
	m := testutil.NewMock(t,
		[]string{toolCall("c1", "subagent", `{"agent":"muse","description":"fix typo","prompt":"fix it"}`), finish, "[DONE]"},
		[]string{delta("launched"), finish, "[DONE]"},
	)
	a, _ := newAgent(t, m, nil)
	gate := make(chan struct{})
	muse := &fakeProv{reply: func(ctx context.Context, _ int, _ provider.Request) []provider.Event {
		if !waitCtx(ctx, gate) {
			return nil
		}
		return textReply("REPORT")
	}}
	r := newRunner(t, a, []agents.Def{museDef()}, map[string]provider.Provider{"local/muse": muse}, 3, nil)
	col := collect(t, r, nil)
	if d := lastDone(t, drain(t, run(context.Background(), a, "go"))); d.Err != nil || d.Interrupted {
		t.Fatalf("parent done = %+v", d)
	}
	id := col.firstID(t)
	got := lastToolContent(t, m, 1)
	if !strings.HasPrefix(got, "running (sessionID: "+id+")") || !strings.Contains(got, `<background-result agent="muse" id="`+id+`">`) {
		t.Fatalf("tool result = %q", got)
	}
	if len(col.dones(id)) != 0 {
		t.Fatal("sub-agent finished before its gate opened")
	}
	if !strings.Contains(string(m.Requests()[0]), "- muse: does easy tasks") {
		t.Error("subagent tool description lacks the agent list")
	}
	close(gate)
	if d := col.waitDone(t, id); d.Report != "REPORT" || !d.FromModel {
		t.Fatalf("done = %+v", d)
	}
}

func TestSubagentReportDelivered(t *testing.T) {
	m := testutil.NewMock(t,
		[]string{toolCall("c1", "subagent", `{"agent":"muse","description":"fix typo","prompt":"fix it"}`), finish, "[DONE]"},
		[]string{delta("launched"), finish, "[DONE]"},
		[]string{delta("seen it"), finish, "[DONE]"},
	)
	a, _ := newAgent(t, m, nil)
	gate := make(chan struct{})
	muse := &fakeProv{reply: func(ctx context.Context, _ int, _ provider.Request) []provider.Event {
		if !waitCtx(ctx, gate) {
			return nil
		}
		return textReply("REPORT-X")
	}}
	r := newRunner(t, a, []agents.Def{museDef()}, map[string]provider.Provider{"local/muse": muse}, 3, nil)
	col := collect(t, r, nil)
	drain(t, run(context.Background(), a, "go"))
	close(gate)
	id := col.waitDone(t, "").ID
	// An auto-turn: no user text, the result goes in through TakeResults.
	if d := lastDone(t, drain(t, run(context.Background(), a, ""))); d.Err != nil {
		t.Fatal(d.Err)
	}
	want := bgResult(id, "REPORT-X")
	if strings.Contains(string(m.Requests()[1]), "REPORT-X") {
		t.Fatal("result arrived before the sub-agent finished")
	}
	msgs := bodyMessages(t, m.Requests()[2]).Messages
	last := msgs[len(msgs)-1]
	if last.Role != "user" || last.Content != want {
		t.Fatalf("last message = %+v, want user %q", last, want)
	}
	for _, msg := range msgs {
		if msg.Role == "user" && msg.Content == "" {
			t.Fatal("auto-turn stored an empty user message")
		}
	}
	if got := r.TakeResults(); len(got) != 0 {
		t.Fatalf("results taken twice: %+v", got)
	}
}

func TestTwoResultsOrderedOnce(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	gateA, gateB := make(chan struct{}), make(chan struct{})
	mid, resume := make(chan struct{}), make(chan struct{})
	a.Provider = &fakeProv{reply: func(ctx context.Context, n int, _ provider.Request) []provider.Event {
		switch n {
		case 0:
			return callsReply(
				provider.ToolCall{ID: "c1", Name: "subagent", Args: `{"agent":"muse","description":"a","prompt":"task-a"}`},
				provider.ToolCall{ID: "c2", Name: "subagent", Args: `{"agent":"muse","description":"b","prompt":"task-b"}`},
			)
		case 1:
			close(mid)
			if !waitCtx(ctx, resume) {
				return nil
			}
			return textReply("mid")
		}
		return textReply("ok")
	}}
	muse := &fakeProv{reply: func(ctx context.Context, _ int, req provider.Request) []provider.Event {
		if strings.Contains(lastUser(req), "task-a") {
			if !waitCtx(ctx, gateA) {
				return nil
			}
			return textReply("report-a")
		}
		if !waitCtx(ctx, gateB) {
			return nil
		}
		return textReply("report-b")
	}}
	r := newRunner(t, a, []agents.Def{museDef()}, map[string]provider.Provider{"local/muse": muse}, 3, nil)
	col := collect(t, r, nil)
	ch := run(context.Background(), a, "go")
	parentDone := make(chan struct{})
	go func() {
		for range ch {
		}
		close(parentDone)
	}()
	select {
	case <-mid: // the parent is mid-request: both finish now, b first
	case <-time.After(5 * time.Second):
		t.Fatal("parent never reached its second request")
	}
	close(gateB)
	idB := col.waitDone(t, "").ID
	close(gateA)
	var idA string
	col.waitFor(t, "second done", func(e SubEvent) bool {
		d, ok := e.Ev.(SubDoneEvent)
		if ok && d.ID != idB {
			idA = d.ID
		}
		return idA != ""
	})
	close(resume)
	<-parentDone
	drain(t, run(context.Background(), a, "again"))
	drain(t, run(context.Background(), a, "and again"))
	reqs := a.Provider.(*fakeProv).requests()
	if len(reqs) != 4 {
		t.Fatalf("parent requests = %d", len(reqs))
	}
	count := func(req provider.Request, s string) int {
		n := 0
		for _, msg := range req.Messages {
			if msg.Content == s {
				n++
			}
		}
		return n
	}
	ra, rb := bgResult(idA, "report-a"), bgResult(idB, "report-b")
	if count(reqs[1], ra)+count(reqs[1], rb) != 0 {
		t.Fatal("results in the request that was already running")
	}
	for i := 2; i < 4; i++ {
		if count(reqs[i], ra) != 1 || count(reqs[i], rb) != 1 {
			t.Fatalf("request %d: a=%d b=%d", i, count(reqs[i], ra), count(reqs[i], rb))
		}
	}
	pa, pb := -1, -1
	for i, msg := range reqs[2].Messages {
		switch msg.Content {
		case ra:
			pa = i
		case rb:
			pb = i
		}
		if (msg.Content == ra || msg.Content == rb) && msg.Role != provider.User {
			t.Errorf("result role = %s", msg.Role)
		}
	}
	if pb > pa {
		t.Fatalf("results not in completion order: b at %d, a at %d", pb, pa)
	}
}

func TestNoNestedSubagentTool(t *testing.T) {
	a, dir := newAgent(t, testutil.NewMock(t), nil)
	a.Extra = func() []tool.Tool {
		return []tool.Tool{mcpStub{name: "srv_do", src: "srv"}, mcpStub{name: "other_do", src: "other"}}
	}
	muse := &fakeProv{reply: func(context.Context, int, provider.Request) []provider.Event { return textReply("r") }}
	def := museDef()
	def.Tools = map[string]bool{"write": false, "srv_*": false}
	r := newRunner(t, a, []agents.Def{def}, map[string]provider.Provider{"local/muse": muse}, 3, nil)
	col := collect(t, r, nil)
	id, err := r.Start(context.Background(), "muse", "look", "look around", "", false)
	if err != nil {
		t.Fatal(err)
	}
	col.waitDone(t, id)
	if !contains(reqToolNames(provider.Request{Tools: a.ToolDefs()}), "subagent") {
		t.Fatal("parent lacks the subagent tool")
	}
	req := muse.requests()[0]
	names := reqToolNames(req)
	for _, bad := range []string{"subagent", "write", "edit", "srv_do"} {
		if contains(names, bad) {
			t.Errorf("child offered %q: %v", bad, names)
		}
	}
	for _, good := range []string{"read", "grep", "other_do"} {
		if !contains(names, good) {
			t.Errorf("child lacks %q: %v", good, names)
		}
	}
	if req.Model != "muse" {
		t.Errorf("child model = %q", req.Model)
	}
	if sys := req.Messages[0]; sys.Role != provider.System || sys.Content != SystemPrompt(dir)+"\n\nYou are muse." {
		t.Errorf("child system = %q", sys.Content)
	}
	if _, err := r.Start(context.Background(), "nobody", "x", "y", "", true); err == nil {
		t.Error("unknown agent started")
	}
}

func TestStepsLimitForcesReport(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	muse := &fakeProv{reply: func(_ context.Context, n int, req provider.Request) []provider.Event {
		if len(req.Tools) == 0 {
			return textReply("final report")
		}
		return callsReply(provider.ToolCall{ID: "r" + string(rune('0'+n)), Name: "read", Args: `{"path":"a.txt"}`})
	}}
	def := museDef()
	def.Steps = 2
	r := newRunner(t, a, []agents.Def{def}, map[string]provider.Provider{"local/muse": muse}, 3, nil)
	col := collect(t, r, nil)
	id, err := r.Start(context.Background(), "muse", "loop", "keep reading", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if d := col.waitDone(t, id); d.Report != "final report" {
		t.Fatalf("report = %q", d.Report)
	}
	reqs := muse.requests()
	if len(reqs) != 3 {
		t.Fatalf("child requests = %d", len(reqs))
	}
	if len(reqs[0].Tools) == 0 || len(reqs[1].Tools) == 0 || len(reqs[2].Tools) != 0 {
		t.Fatalf("tools per request: %d %d %d", len(reqs[0].Tools), len(reqs[1].Tools), len(reqs[2].Tools))
	}
	want := "You have used all your steps. Stop calling tools and write your final report now: what you did, what you found, what is left."
	if strings.TrimSpace(prompts.AgentReport()) != want {
		t.Fatalf("agent_report.txt = %q", prompts.AgentReport())
	}
	msgs := reqs[2].Messages
	if last := msgs[len(msgs)-1]; last.Role != provider.User || last.Content != want {
		t.Fatalf("last message = %+v", last)
	}
}

func TestParentCancelStopsModelLaunched(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	a.Provider = &fakeProv{reply: func(ctx context.Context, n int, req provider.Request) []provider.Event {
		if n == 0 {
			return callsReply(provider.ToolCall{ID: "c1", Name: "subagent", Args: `{"agent":"muse","description":"d","prompt":"p"}`})
		}
		return blockReply(ctx, n, req)
	}}
	muse := &fakeProv{reply: blockReply}
	r := newRunner(t, a, []agents.Def{museDef()}, map[string]provider.Provider{"local/muse": muse}, 3, nil)
	col := collect(t, r, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	evs := runBG(ctx, a, "go")
	id := col.firstID(t)
	waitN(t, muse, 1)
	cancel()
	if d := lastDone(t, <-evs); !d.Interrupted {
		t.Fatalf("parent done = %+v", d)
	}
	col.waitState(t, id, StateCancelled)
	if n := len(col.dones(id)); n != 0 {
		t.Fatalf("cancelled sub-agent sent %d done events", n)
	}
	res := r.TakeResults()
	if len(res) != 1 || res[0].Content != bgResult(id, "cancelled") {
		t.Fatalf("results = %+v", res)
	}
}

func TestAtLaunchSurvivesParentCancel(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	a.Provider = &fakeProv{reply: blockReply}
	gate := make(chan struct{})
	muse := &fakeProv{reply: func(ctx context.Context, _ int, _ provider.Request) []provider.Event {
		if !waitCtx(ctx, gate) {
			return nil
		}
		return textReply("still here")
	}}
	r := newRunner(t, a, []agents.Def{museDef()}, map[string]provider.Provider{"local/muse": muse}, 3, nil)
	col := collect(t, r, nil)
	id, err := r.Start(context.Background(), "muse", "d", "p", "", false)
	if err != nil {
		t.Fatal(err)
	}
	waitN(t, muse, 1)
	ctx, cancel := context.WithCancel(context.Background())
	evs := runBG(ctx, a, "go")
	waitN(t, a.Provider.(*fakeProv), 1)
	cancel()
	<-evs
	r.CancelFromModel()
	close(gate)
	if d := col.waitDone(t, id); d.Report != "still here" || d.FromModel {
		t.Fatalf("done = %+v", d)
	}
	if got := col.states(id); strings.Join(got, ",") != "running,done" {
		t.Fatalf("states = %v", got)
	}
}

func TestMaxParallelQueues(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	gates := map[string]chan struct{}{"task-1": make(chan struct{}), "task-2": make(chan struct{})}
	var inflight, peak atomic.Int32
	muse := &fakeProv{reply: func(ctx context.Context, _ int, req provider.Request) []provider.Event {
		n := inflight.Add(1)
		defer inflight.Add(-1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		if !waitCtx(ctx, gates[lastUser(req)]) {
			return nil
		}
		return textReply("ok " + lastUser(req))
	}}
	r := newRunner(t, a, []agents.Def{museDef()}, map[string]provider.Provider{"local/muse": muse}, 1, nil)
	col := collect(t, r, nil)
	id1, _ := r.Start(context.Background(), "muse", "one", "task-1", "", false)
	id2, err := r.Start(context.Background(), "muse", "two", "task-2", "", false)
	if err != nil {
		t.Fatal(err)
	}
	col.waitState(t, id2, StateQueued)
	waitN(t, muse, 1)
	close(gates["task-1"])
	col.waitDone(t, id1)
	col.waitState(t, id2, StateRunning)
	close(gates["task-2"])
	if d := col.waitDone(t, id2); d.Report != "ok task-2" {
		t.Fatalf("done = %+v", d)
	}
	if got := strings.Join(col.states(id2), ","); got != "queued,running,done" {
		t.Fatalf("states = %s", got)
	}
	if peak.Load() != 1 {
		t.Fatalf("%d ran at once with maxParallel 1", peak.Load())
	}
}

func TestFollowUpSessionID(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	gate := make(chan struct{})
	muse := &fakeProv{reply: func(ctx context.Context, n int, _ provider.Request) []provider.Event {
		if n == 0 && !waitCtx(ctx, gate) {
			return nil
		}
		return textReply("r" + string(rune('1'+n)))
	}}
	r := newRunner(t, a, []agents.Def{museDef()}, map[string]provider.Provider{"local/muse": muse}, 3, nil)
	col := collect(t, r, nil)
	id, err := r.Start(context.Background(), "muse", "d", "first", "", true)
	if err != nil {
		t.Fatal(err)
	}
	waitN(t, muse, 1)
	// While it runs: the follow-up joins the current run.
	if got, err := r.Start(context.Background(), "muse", "", "mid", id, true); err != nil || got != id {
		t.Fatalf("follow-up = %q, %v", got, err)
	}
	close(gate)
	if d := col.waitDone(t, id); d.Report != "r2" {
		t.Fatalf("report = %q", d.Report)
	}
	reqs := muse.requests()
	if len(reqs) != 2 || lastUser(reqs[1]) != "mid" || !strings.Contains(toJSON(reqs[1]), `"r1"`) {
		t.Fatalf("follow-up request = %s", toJSON(reqs[len(reqs)-1]))
	}
	if n := len(col.dones(id)); n != 1 {
		t.Fatalf("done events = %d", n)
	}
	// Finished: the follow-up reopens it with a new turn on its session.
	if got, err := r.Start(context.Background(), "", "", "again", id, true); err != nil || got != id {
		t.Fatalf("reopen = %q, %v", got, err)
	}
	col.waitFor(t, "second done", func(e SubEvent) bool {
		d, ok := e.Ev.(SubDoneEvent)
		return ok && d.ID == id && d.Report == "r3"
	})
	reqs = muse.requests()
	if len(reqs) != 3 || lastUser(reqs[2]) != "again" || !strings.Contains(toJSON(reqs[2]), `"r2"`) {
		t.Fatalf("reopen request = %s", toJSON(reqs[len(reqs)-1]))
	}
	res := r.TakeResults()
	if len(res) != 2 || res[0].Content != bgResult(id, "r2") || res[1].Content != bgResult(id, "r3") {
		t.Fatalf("results = %+v", res)
	}
	if _, err := r.Start(context.Background(), "muse", "", "x", "nope", true); err == nil {
		t.Fatal("follow-up to an unknown session accepted")
	}
}

func toJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func toolResult(req provider.Request, id string) string {
	for _, msg := range req.Messages {
		if msg.Role == provider.ToolRole && msg.ToolCallID == id {
			return msg.Content
		}
	}
	return "<none>"
}

func TestChildPermissionsOverlay(t *testing.T) {
	a, dir := newAgent(t, testutil.NewMock(t), nil)
	steps := [][]provider.ToolCall{
		{{ID: "s1", Name: "shell", Args: `{"command":"echo hi"}`}},
		{{ID: "r1", Name: "grep", Args: `{"pattern":"hello"}`}},
		{{ID: "w1", Name: "write", Args: `{"path":"b.txt","content":"one"}`}},
		{{ID: "w2", Name: "write", Args: `{"path":"c.txt","content":"two"}`}},
	}
	muse := &fakeProv{reply: func(_ context.Context, n int, _ provider.Request) []provider.Event {
		if n < len(steps) {
			return callsReply(steps[n]...)
		}
		return textReply("done")
	}}
	def := museDef()
	def.Rules = []permission.Rule{{Action: "shell", Resource: "*", Effect: "allow"}, {Action: "grep", Resource: "*", Effect: "deny"}}
	var r *Runner
	var asked atomic.Int32
	var bad atomic.Value
	r = newRunner(t, a, []agents.Def{def}, map[string]provider.Provider{"local/muse": muse}, 3, nil)
	col := collect(t, r, func(e SubEvent, p PermissionEvent) {
		asked.Add(1)
		if e.Agent != "muse" || p.Action != "edit" || p.ID != "w1" {
			bad.Store(toJSON(e))
		}
		if err := r.Always(e.ID, p.Asks); err != nil { // for this agent only
			bad.Store(err.Error())
		}
		p.Reply <- true
	})
	id, err := r.Start(context.Background(), "muse", "d", "p", "", true)
	if err != nil {
		t.Fatal(err)
	}
	col.waitDone(t, id)
	if v := bad.Load(); v != nil {
		t.Fatalf("unexpected permission event %v", v)
	}
	if asked.Load() != 1 {
		t.Fatalf("asked %d times", asked.Load())
	}
	reqs := muse.requests()
	if got := toolResult(reqs[1], "s1"); !strings.Contains(got, "hi") {
		t.Errorf("shell result = %q", got)
	}
	if got := toolResult(reqs[2], "r1"); got != "denied by config" {
		t.Errorf("grep result = %q", got)
	}
	for _, f := range []string{"b.txt", "c.txt"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("%s not written: %v", f, err)
		}
	}
	if decide(a.Rules, "shell", "") != "ask" || decide(a.Rules, "grep", "") != "allow" || decide(a.Rules, "write", "") != "ask" {
		t.Error("the child's rules leaked into the parent's")
	}
}

func TestEnsureWaitsForModel(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	muse := &fakeProv{reply: func(context.Context, int, provider.Request) []provider.Event { return textReply("ok") }}
	gate := make(chan struct{})
	var refs sync.Map
	r := newRunner(t, a, []agents.Def{museDef(), {Name: "same", Description: "parent model", Mode: agents.ModeSubagent, Steps: 25}},
		map[string]provider.Provider{"local/muse": muse}, 3,
		func(ctx context.Context, ref string) error {
			refs.Store(ref, true)
			if !waitCtx(ctx, gate) {
				return ctx.Err()
			}
			return nil
		})
	col := collect(t, r, nil)
	id, _ := r.Start(context.Background(), "muse", "d", "p", "", true)
	col.waitState(t, id, StateWaiting)
	if len(muse.requests()) != 0 {
		t.Fatal("request sent before the model was ready")
	}
	close(gate)
	col.waitDone(t, id)
	if got := strings.Join(col.states(id), ","); got != "waiting for model,running,done" {
		t.Fatalf("states = %s", got)
	}
	if _, ok := refs.Load("local/muse"); !ok {
		t.Fatal("Ensure not called with the agent's model")
	}
	// No model of its own: the parent's provider and model, no check.
	a.Provider = &fakeProv{reply: func(context.Context, int, provider.Request) []provider.Event { return textReply("parent model") }}
	id2, _ := r.Start(context.Background(), "same", "d", "p", "", true)
	if d := col.waitDone(t, id2); d.Report != "parent model" {
		t.Fatalf("report = %q", d.Report)
	}
	n := 0
	refs.Range(func(any, any) bool { n++; return true })
	if n != 1 {
		t.Fatalf("Ensure called for %d models", n)
	}
}

func TestNoGoroutineLeak(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	a.Provider = &fakeProv{reply: func(context.Context, int, provider.Request) []provider.Event { return textReply("p") }}
	muse := &fakeProv{reply: func(ctx context.Context, _ int, req provider.Request) []provider.Event {
		if lastUser(req) == "block" {
			return blockReply(ctx, 0, req)
		}
		return textReply("ok")
	}}
	slow := agents.Def{Name: "slow", Description: "not loaded", Mode: agents.ModeSubagent, Model: "local/slow", Steps: 25}
	r := newRunner(t, a, []agents.Def{museDef(), slow}, map[string]provider.Provider{"local/muse": muse, "local/slow": muse}, 1,
		func(_ context.Context, ref string) error {
			if ref == "local/slow" {
				return errors.New("model not loaded")
			}
			return nil
		})
	runtime.GC()
	base := runtime.NumGoroutine()
	col := collect(t, r, nil)
	ctx := context.Background()

	done, _ := r.Start(ctx, "muse", "d", "quick", "", false)
	col.waitDone(t, done)
	r.Start(ctx, "", "", "quick", done, false) // reopen once
	col.waitFor(t, "reopened done", func(SubEvent) bool { return len(col.dones(done)) == 2 })
	blocked, _ := r.Start(ctx, "muse", "d", "block", "", true)
	waitN(t, muse, 3)
	queued, _ := r.Start(ctx, "muse", "d", "block", "", true)
	failed, _ := r.Start(ctx, "slow", "d", "quick", "", false)
	col.waitState(t, queued, StateQueued)
	col.waitState(t, failed, StateQueued)
	r.CancelFromModel()
	col.waitState(t, blocked, StateCancelled)
	col.waitState(t, queued, StateCancelled)
	if d := col.waitDone(t, failed); d.Report != "failed: model not loaded" {
		t.Fatalf("failed report = %q", d.Report)
	}
	r.wg.Wait()
	col.close()

	var now int
	for i := 0; i < 200; i++ {
		runtime.GC()
		if now = runtime.NumGoroutine(); now <= base+1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if now > base+1 {
		buf := make([]byte, 1<<16)
		t.Fatalf("goroutines: %d before, %d after\n%s", base, now, buf[:runtime.Stack(buf, true)])
	}
}

func TestChildSessionParent(t *testing.T) {
	a, dir := newAgent(t, testutil.NewMock(t), nil)
	muse := &fakeProv{reply: func(context.Context, int, provider.Request) []provider.Event { return textReply("rep") }}
	r := newRunner(t, a, []agents.Def{museDef()}, map[string]provider.Provider{"local/muse": muse}, 3, nil)
	col := collect(t, r, nil)
	id, err := r.Start(context.Background(), "muse", "fix typo", "fix it", "", true)
	if err != nil {
		t.Fatal(err)
	}
	col.waitDone(t, id)
	store := session.Store{Root: filepath.Join(dir, ".sessions")}
	s, err := store.Open(id)
	if err != nil {
		t.Fatal(err)
	}
	if s.Meta.Parent != a.Session.Meta.ID || s.Meta.Title != "fix typo" || s.Meta.Model != "muse" {
		t.Fatalf("meta = %+v", s.Meta)
	}
	if len(s.Messages) != 2 || s.Messages[0].Content != "fix it" || s.Messages[1].Content != "rep" {
		t.Fatalf("messages = %+v", s.Messages)
	}
	if a.Session.Meta.Parent != "" {
		t.Fatal("parent session has a parent")
	}
	metas, err := store.List(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range metas {
		if m.ID == id {
			t.Fatal("child session listed with the main sessions")
		}
	}
	if len(metas) != 1 || metas[0].ID != a.Session.Meta.ID {
		t.Fatalf("list = %+v", metas)
	}
}

func TestEmptyAutoTurnSkipped(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	var r *Runner
	inReq1 := make(chan struct{})
	parent := &fakeProv{reply: func(ctx context.Context, n int, _ provider.Request) []provider.Event {
		switch n {
		case 0:
			return callsReply(provider.ToolCall{ID: "c1", Name: "subagent", Args: `{"agent":"muse","description":"d","prompt":"p"}`})
		case 1: // the child finishes while the parent is still in its tool loop
			close(inReq1)
			for r.Pending() == 0 {
				select {
				case <-ctx.Done():
					return nil
				case <-time.After(2 * time.Millisecond):
				}
			}
			return callsReply(provider.ToolCall{ID: "c2", Name: "read", Args: `{"path":"a.txt"}`})
		}
		return textReply("ok")
	}}
	a.Provider = parent
	muse := &fakeProv{reply: func(ctx context.Context, _ int, _ provider.Request) []provider.Event {
		if !waitCtx(ctx, inReq1) {
			return nil
		}
		return textReply("rep")
	}}
	r = newRunner(t, a, []agents.Def{museDef()}, map[string]provider.Provider{"local/muse": muse}, 3, nil)
	col := collect(t, r, nil)
	drain(t, run(context.Background(), a, "go"))
	col.waitDone(t, "")
	reqs := parent.requests()
	if len(reqs) != 3 || lastUser(reqs[2]) != bgResult(col.waitDone(t, "").ID, "rep") {
		t.Fatalf("result not taken by the third request: %d requests", len(reqs))
	}
	n := len(a.Session.Messages)
	evs := drain(t, run(context.Background(), a, ""))
	if len(evs) != 1 {
		t.Fatalf("events = %+v", evs)
	}
	if d := lastDone(t, evs); d.Err != nil || d.Interrupted {
		t.Fatalf("done = %+v", d)
	}
	if len(parent.requests()) != 3 || len(a.Session.Messages) != n {
		t.Fatal("empty auto-turn sent a request or changed the history")
	}
}

func TestChildDoesNotInheritAlways(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	_ = a.Rules.Always([]permission.Request{{Action: "shell"}}) // "always" for the main agent
	muse := &fakeProv{reply: func(_ context.Context, n int, _ provider.Request) []provider.Event {
		if n == 0 {
			return callsReply(provider.ToolCall{ID: "s1", Name: "shell", Args: `{"command":"echo hi"}`})
		}
		return textReply("done")
	}}
	r := newRunner(t, a, []agents.Def{museDef()}, map[string]provider.Provider{"local/muse": muse}, 3, nil)
	var asked atomic.Int32
	col := collect(t, r, func(_ SubEvent, p PermissionEvent) {
		if p.Action == "shell" {
			asked.Add(1)
		}
		p.Reply <- false
	})
	id, _ := r.Start(context.Background(), "muse", "d", "p", "", true)
	col.waitDone(t, id)
	if asked.Load() != 1 {
		t.Fatalf("child asked %d times for shell; the parent's always grant leaked", asked.Load())
	}
	if got := toolResult(muse.requests()[1], "s1"); got != "user denied permission" {
		t.Fatalf("shell result = %q", got)
	}
	if decide(a.Rules, "shell", "") != "allow" {
		t.Fatal("parent lost its grant")
	}
}

func TestWaitReturnsWhenIdle(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	gate := make(chan struct{})
	muse := &fakeProv{reply: func(ctx context.Context, _ int, _ provider.Request) []provider.Event {
		if !waitCtx(ctx, gate) {
			return nil
		}
		return textReply("ok")
	}}
	r := newRunner(t, a, []agents.Def{museDef()}, map[string]provider.Provider{"local/muse": muse}, 1, nil)
	collect(t, r, nil)
	if err := r.Wait(context.Background()); err != nil {
		t.Fatalf("idle Wait = %v", err)
	}
	r.Start(context.Background(), "muse", "one", "p", "", false)
	r.Start(context.Background(), "muse", "two", "p", "", false) // queued behind it
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := r.Wait(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("busy Wait = %v", err)
	}
	waited := make(chan error, 1)
	go func() { waited <- r.Wait(context.Background()) }()
	close(gate)
	select {
	case err := <-waited:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Wait did not return after the children finished")
	}
	if n := r.Pending(); n != 2 {
		t.Fatalf("pending = %d after Wait", n)
	}
}

func TestCloseUnblocksPump(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	muse := &fakeProv{reply: func(ctx context.Context, _ int, _ provider.Request) []provider.Event {
		evs := make([]provider.Event, 0, 101)
		for i := 0; i < 100; i++ {
			evs = append(evs, provider.Event{Kind: provider.TextDelta, Text: "x"})
		}
		return append(evs, blockReply(ctx, 0, provider.Request{})...)
	}}
	r := newRunner(t, a, []agents.Def{museDef()}, map[string]provider.Provider{"local/muse": muse}, 3, nil)
	runtime.GC()
	base := runtime.NumGoroutine()
	r.Start(context.Background(), "muse", "d", "p", "", false)
	r.Start(context.Background(), "muse", "d", "p", "", true)
	waitN(t, muse, 2)
	<-r.Events() // read one, then nobody reads: the pump is stuck on a send
	closed := make(chan struct{})
	go func() { r.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close blocked")
	}
	if _, ok := <-r.Events(); ok {
		t.Fatal("Events still open after Close")
	}
	if _, err := r.Start(context.Background(), "muse", "d", "p", "", false); err == nil {
		t.Fatal("Start worked after Close")
	}
	var now int
	for i := 0; i < 200; i++ {
		if now = runtime.NumGoroutine(); now <= base {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if now > base {
		buf := make([]byte, 1<<16)
		t.Fatalf("goroutines: %d before, %d after Close\n%s", base, now, buf[:runtime.Stack(buf, true)])
	}
}

// CloseWithin gives up waiting after its bound when a sub-agent ignores
// cancellation, and a second call (the deferred one at exit) is bounded too.
func TestCloseWithinBounded(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	stuck := make(chan struct{})
	started := make(chan struct{})
	muse := &fakeProv{reply: func(context.Context, int, provider.Request) []provider.Event { return textReply("ok") }}
	r := newRunner(t, a, []agents.Def{museDef()}, map[string]provider.Provider{"local/muse": muse}, 3,
		func(context.Context, string) error { close(started); <-stuck; return nil }) // ignores ctx
	collect(t, r, nil)
	if _, err := r.Start(context.Background(), "muse", "d", "p", "", true); err != nil {
		t.Fatal(err)
	}
	<-started
	for i := 0; i < 2; i++ {
		begin := time.Now()
		if r.CloseWithin(50 * time.Millisecond) {
			t.Fatalf("call %d: closed although a sub-agent is stuck", i)
		}
		if d := time.Since(begin); d > time.Second {
			t.Fatalf("call %d took %v", i, d)
		}
	}
	close(stuck)
	if !r.CloseWithin(5 * time.Second) {
		t.Fatal("not closed once the sub-agent let go")
	}
}

// A sub-agent's shell answer is the project's: every agent has it. Its session
// grants stay its own.
func TestSubagentSharesSavedNotSession(t *testing.T) {
	data := t.TempDir()
	saved, err := permission.OpenSaved(data, "/p")
	if err != nil {
		t.Fatal(err)
	}
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	mode := new(permission.Mode)
	mode.SetManual(true)
	a.Rules = permission.NewRules(mode, permission.Set{}, saved)
	muse := &fakeProv{reply: func(_ context.Context, n int, _ provider.Request) []provider.Event {
		switch n {
		case 0:
			return callsReply(provider.ToolCall{ID: "s1", Name: "shell", Args: `{"command":"echo hi"}`},
				provider.ToolCall{ID: "w1", Name: "write", Args: `{"path":"b.txt","content":"one"}`},
				provider.ToolCall{ID: "w2", Name: "write", Args: `{"path":"c.txt","content":"two"}`})
		case 2:
			return callsReply(provider.ToolCall{ID: "s2", Name: "shell", Args: `{"command":"echo again"}`},
				provider.ToolCall{ID: "w3", Name: "write", Args: `{"path":"d.txt","content":"three"}`})
		}
		return textReply("done")
	}}
	var r *Runner
	var mu sync.Mutex
	var asked []string
	r = newRunner(t, a, []agents.Def{museDef()}, map[string]provider.Provider{"local/muse": muse}, 3, nil)
	col := collect(t, r, func(e SubEvent, p PermissionEvent) {
		mu.Lock()
		asked = append(asked, p.ID)
		mu.Unlock()
		if err := r.Always(e.ID, p.Asks); err != nil {
			t.Error(err)
		}
		p.Reply <- true
	})
	for range 2 {
		id, err := r.Start(context.Background(), "muse", "d", "p", "", true)
		if err != nil {
			t.Fatal(err)
		}
		col.waitDone(t, id)
	}
	mu.Lock()
	defer mu.Unlock()
	if got := strings.Join(asked, " "); got != "s1 w1 w3" {
		t.Errorf("asked %s", got)
	}
	if decide(a.Rules, "shell", "echo x") != "allow" || decide(a.Rules, "shell", "ls") != "ask" || decide(a.Rules, "edit", "x") != "ask" {
		t.Error("the main agent's rules are wrong")
	}
	if err := saved.Remove(saved.Rules()[0]); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, c := range r.children {
		if decide(c.ag.Rules, "shell", "echo x") != "ask" {
			t.Error("a sub-agent keeps the removed answer")
		}
	}
}

func TestAlwaysUnknownSubagent(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	r := newRunner(t, a, nil, nil, 1, nil)
	if r.Always("nosuch", []permission.Request{{Action: "edit"}}) == nil {
		t.Error("no error")
	}
}

// Sub-agents start from the plain config rules, never from agents.build's.
func TestSubagentIgnoresBuildRules(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	plain := Base{Tools: a.Tools, Rules: a.Rules}
	a.Rules = a.Rules.With([]permission.Rule{{Action: "shell", Resource: "*", Effect: "deny"}})
	a.Prompt, a.Steps = "build prompt", 3
	t05 := 0.5
	a.Temperature = &t05
	muse := &fakeProv{reply: func(_ context.Context, n int, _ provider.Request) []provider.Event {
		if n == 0 {
			return callsReply(provider.ToolCall{ID: "s1", Name: "shell", Args: `{"command":"echo hi"}`})
		}
		return textReply("done")
	}}
	r := newRunner(t, a, []agents.Def{museDef()}, map[string]provider.Provider{"local/muse": muse}, 3, nil)
	r.SetBase(&plain)
	col := collect(t, r, nil)
	id, err := r.Start(context.Background(), "muse", "d", "p", "", true)
	if err != nil {
		t.Fatal(err)
	}
	col.waitDone(t, id)
	ag := r.children[id].ag
	if ag.Prompt != "You are muse." || ag.Steps != agents.DefaultSteps || ag.Temperature != nil {
		t.Errorf("prompt %q steps %d temperature %v", ag.Prompt, ag.Steps, ag.Temperature)
	}
	// Plain rules ask (and collect denies); build's deny would say so.
	if got := toolResult(muse.requests()[1], "s1"); got != "user denied permission" {
		t.Errorf("shell result = %q", got)
	}
	if r.Base() != &plain {
		t.Error("Base")
	}
}

func TestTemperatureInRequests(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	main := &fakeProv{reply: func(context.Context, int, provider.Request) []provider.Event { return textReply("ok") }}
	a.Provider = main
	t07 := 0.7
	a.Temperature = &t07
	for range run(context.Background(), a, "hi") {
	}
	a.Temperature = nil
	for range run(context.Background(), a, "again") {
	}
	reqs := main.requests()
	if len(reqs) != 2 || reqs[0].Temperature == nil || *reqs[0].Temperature != 0.7 || reqs[1].Temperature != nil {
		t.Fatalf("%+v", reqs)
	}
	// A sub-agent uses its own definition's.
	muse := &fakeProv{reply: func(context.Context, int, provider.Request) []provider.Event { return textReply("done") }}
	def := museDef()
	t0 := 0.0
	def.Temperature = &t0
	a.Temperature = &t07
	r := newRunner(t, a, []agents.Def{def}, map[string]provider.Provider{"local/muse": muse}, 3, nil)
	col := collect(t, r, nil)
	id, err := r.Start(context.Background(), "muse", "d", "p", "", true)
	if err != nil {
		t.Fatal(err)
	}
	col.waitDone(t, id)
	if got := muse.requests()[0].Temperature; got == nil || *got != 0 {
		t.Errorf("sub-agent temperature %v", got)
	}
}

// I4: an error about a model made by a reference names it as written.
func TestSubagentModelErrorsHideReference(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	def := museDef()
	def.Model, def.ModelWritten = "secretprov/secretmodel", "{env:MUSE_MODEL}"
	leak := errors.New(`unknown model "secretmodel" for provider "secretprov"`)
	r := newRunner(t, a, []agents.Def{def}, map[string]provider.Provider{}, 3, func(context.Context, string) error { return leak })
	_, err := r.Start(context.Background(), "muse", "d", "p", "", true)
	if err == nil || strings.Contains(err.Error(), "secret") || !strings.Contains(err.Error(), "{env:MUSE_MODEL}") {
		t.Errorf("Start: %v", err)
	}
	// Resolving works, loading fails.
	r2 := newRunner(t, a, []agents.Def{def}, map[string]provider.Provider{"secretprov/secretmodel": &fakeProv{reply: func(context.Context, int, provider.Request) []provider.Event { return textReply("x") }}}, 3,
		func(context.Context, string) error { return leak })
	col := collect(t, r2, nil)
	id, err := r2.Start(context.Background(), "muse", "d", "p", "", true)
	if err != nil {
		t.Fatal(err)
	}
	col.waitDone(t, id)
	res := r2.TakeResults()
	if len(res) != 1 || strings.Contains(res[0].Content, "secret") || !strings.Contains(res[0].Content, "{env:MUSE_MODEL}") {
		t.Errorf("report %+v", res)
	}
}

// A Runner without a way to resolve models still doesn't print a reference's value.
func TestNoResolverErrorHidesReference(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	def := museDef()
	def.Model, def.ModelWritten = "secretprov/secretmodel", "{env:MUSE_MODEL}"
	r := NewRunner(RunnerOptions{Defs: []agents.Def{def}, Parent: a, Store: session.Store{Root: filepath.Join(a.Dir, ".sessions")}})
	t.Cleanup(r.Close)
	_, err := r.Start(context.Background(), "muse", "d", "p", "", true)
	if err == nil || strings.Contains(err.Error(), "secret") || !strings.Contains(err.Error(), "{env:MUSE_MODEL}") {
		t.Errorf("%v", err)
	}
}
