package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/agents"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/testutil"
)

// sleeps records the waits an agent asked for without waiting.
type sleeps struct {
	mu sync.Mutex
	ds []time.Duration
}

func (s *sleeps) sleep(ctx context.Context, d time.Duration) error {
	s.mu.Lock()
	s.ds = append(s.ds, d)
	s.mu.Unlock()
	return ctx.Err()
}

func (s *sleeps) got() []time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]time.Duration(nil), s.ds...)
}

// scripted serves one handler per request number (the last repeats).
func scripted(t *testing.T, handlers ...func(w http.ResponseWriter, n int)) (*httptest.Server, *[][]byte, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	var mu sync.Mutex
	var bodies [][]byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b bytes.Buffer
		b.ReadFrom(r.Body)
		mu.Lock()
		bodies = append(bodies, b.Bytes())
		mu.Unlock()
		i := int(n.Add(1)) - 1
		h := handlers[min(i, len(handlers)-1)]
		h(w, i)
	}))
	t.Cleanup(srv.Close)
	return srv, &bodies, &n
}

func status(code int, body string) func(http.ResponseWriter, int) {
	return func(w http.ResponseWriter, _ int) { http.Error(w, body, code) }
}

func answer(parts ...string) func(http.ResponseWriter, int) {
	return func(w http.ResponseWriter, _ int) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, p := range parts {
			fmt.Fprintf(w, "data: %s\n\n", p)
		}
		fmt.Fprint(w, "data: "+finish+"\n\ndata: [DONE]\n\n")
	}
}

// dropAfter sends parts and then cuts the connection.
func dropAfter(parts ...string) func(http.ResponseWriter, int) {
	return func(w http.ResponseWriter, _ int) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, p := range parts {
			fmt.Fprintf(w, "data: %s\n\n", p)
		}
		w.(http.Flusher).Flush()
		conn, _, _ := w.(http.Hijacker).Hijack()
		conn.Close()
	}
}

func retryAgent(t *testing.T, srv *httptest.Server) (*Agent, *sleeps) {
	t.Helper()
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	a.Provider = provider.NewOpenAI(srv.URL, "", nil)
	s := &sleeps{}
	a.Sleep = s.sleep
	a.Jitter = func() float64 { return 0.5 }
	return a, s
}

func retries(evs []Event) []RetryEvent {
	var out []RetryEvent
	for _, e := range evs {
		if r, ok := e.(RetryEvent); ok {
			out = append(out, r)
		}
	}
	return out
}

func TestRetriesThenSucceeds(t *testing.T) {
	srv, bodies, n := scripted(t, status(503, `{"error":{"message":"overloaded"}}`), status(429, "slow"), answer(delta("done")))
	a, s := retryAgent(t, srv)
	evs := drain(t, run(context.Background(), a, "hi"))
	if d := lastDone(t, evs); d.Err != nil || d.Interrupted {
		t.Fatalf("done = %+v", d)
	}
	rs := retries(evs)
	if len(rs) != 2 || rs[0] != (RetryEvent{Attempt: 1, Max: 10, Delay: 2 * time.Second, Reason: "HTTP 503: overloaded"}) ||
		rs[1].Attempt != 2 || rs[1].Delay != 4*time.Second || rs[1].Reason != "HTTP 429: slow" {
		t.Fatalf("retry events %+v", rs)
	}
	if got := s.got(); len(got) != 2 || got[0] != 2*time.Second || got[1] != 4*time.Second {
		t.Fatalf("sleeps %v", got)
	}
	if n.Load() != 3 {
		t.Fatalf("requests %d", n.Load())
	}
	b := *bodies
	if !bytes.Equal(b[0], b[1]) || !bytes.Equal(b[1], b[2]) {
		t.Fatal("a retry's request differs from the failed one")
	}
	msgs := a.Session.Messages
	if len(msgs) != 2 || msgs[1].Content != "done" {
		t.Fatalf("session %+v", msgs)
	}
}

func TestPartialReplaced(t *testing.T) {
	srv, _, _ := scripted(t,
		dropAfter(delta("Hel"), `{"choices":[{"delta":{"reasoning_content":"hmm"}}]}`),
		answer(delta("Hello"), delta(" there")))
	a, _ := retryAgent(t, srv)
	evs := drain(t, run(context.Background(), a, "hi"))
	if d := lastDone(t, evs); d.Err != nil || d.Interrupted {
		t.Fatalf("done = %+v", d)
	}
	// The consumer saw the first partial, then the retry notice, then the answer.
	var seq []string
	for _, e := range evs {
		switch e := e.(type) {
		case TextEvent:
			seq = append(seq, "text:"+e.Text)
		case RetryEvent:
			seq = append(seq, "retry")
		}
	}
	if strings.Join(seq, ",") != "text:Hel,retry,text:Hello,text: there" {
		t.Fatalf("events %v", seq)
	}
	msgs := a.Session.Messages
	if len(msgs) != 2 || msgs[1].Content != "Hello there" {
		t.Fatalf("session %+v", msgs)
	}
	for _, m := range msgs {
		if strings.Contains(m.Content, "Hel ") || strings.Contains(m.Content, "interrupted") || strings.Contains(m.Content, "hmm") {
			t.Fatalf("partial stored: %+v", m)
		}
	}
}

func TestNoRetryFatal(t *testing.T) {
	for _, h := range []func(http.ResponseWriter, int){
		status(400, `{"error":{"message":"bad"}}`),
		status(401, "no"),
		status(404, "gone"),
	} {
		srv, _, n := scripted(t, h)
		a, s := retryAgent(t, srv)
		evs := drain(t, run(context.Background(), a, "hi"))
		d := lastDone(t, evs)
		if d.Err == nil || d.Interrupted || n.Load() != 1 || len(retries(evs)) != 0 || len(s.got()) != 0 {
			t.Fatalf("done %+v, requests %d", d, n.Load())
		}
		if strings.Contains(d.Err.Error(), "retries") {
			t.Fatalf("error %q", d.Err)
		}
	}
}

func TestQuotaFatal(t *testing.T) {
	for _, h := range []func(http.ResponseWriter, int){
		status(402, "pay up"),
		status(429, `{"error":{"code":"insufficient_quota","message":"You exceeded your current quota"}}`),
		status(429, `{"error":{"message":"Quota exceeded for this key"}}`),
	} {
		srv, _, n := scripted(t, h)
		a, _ := retryAgent(t, srv)
		d := lastDone(t, drain(t, run(context.Background(), a, "hi")))
		if d.Err == nil || n.Load() != 1 {
			t.Fatalf("done %+v, requests %d", d, n.Load())
		}
	}
}

func TestOverflowNotRetried(t *testing.T) {
	srv, _, n := scripted(t, status(400, `{"error":{"message":"This model's maximum context length is 8192 tokens"}}`))
	a, _ := retryAgent(t, srv)
	d := lastDone(t, drain(t, run(context.Background(), a, "hi")))
	var pe *provider.Error
	if !errors.As(d.Err, &pe) || pe.Class != provider.Overflow || n.Load() != 1 {
		t.Fatalf("done %+v, requests %d", d, n.Load())
	}
}

func TestRetriesExhausted(t *testing.T) {
	srv, _, n := scripted(t, status(503, "busy"))
	a, s := retryAgent(t, srv)
	evs := drain(t, run(context.Background(), a, "hi"))
	d := lastDone(t, evs)
	if d.Err == nil || d.Interrupted || n.Load() != 11 || len(retries(evs)) != 10 || len(s.got()) != 10 {
		t.Fatalf("done %+v, requests %d", d, n.Load())
	}
	if d.Err.Error() != "HTTP 503: busy after 10 retries" {
		t.Fatalf("error %q", d.Err)
	}
	var pe *provider.Error
	if !errors.As(d.Err, &pe) || pe.Status != 503 {
		t.Fatal("the failure is not kept")
	}
	// Each turn starts fresh: a later request has all its attempts again.
	if got := a.Session.Messages; len(got) != 1 {
		t.Fatalf("session %+v", got)
	}
}

func TestExhaustedAfterTextKeepsPartial(t *testing.T) {
	srv, _, n := scripted(t, dropAfter(delta("Hel")))
	a, _ := retryAgent(t, srv)
	d := lastDone(t, drain(t, run(context.Background(), a, "hi")))
	if d.Err == nil || !d.Interrupted || n.Load() != 11 || !strings.HasSuffix(d.Err.Error(), "after 10 retries") {
		t.Fatalf("done %+v, requests %d", d, n.Load())
	}
	last := a.Session.Messages[len(a.Session.Messages)-1]
	if last.Content != "Hel [interrupted]" {
		t.Fatalf("last %+v", last)
	}
}

func TestCancelDuringWait(t *testing.T) {
	srv, _, n := scripted(t, dropAfter(delta("Hel")), answer(delta("never")))
	a, _ := retryAgent(t, srv)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a.Sleep = func(ctx context.Context, d time.Duration) error {
		cancel() // the user presses esc during the wait
		<-ctx.Done()
		return ctx.Err()
	}
	evs := drain(t, run(ctx, a, "hi"))
	d := lastDone(t, evs)
	if !d.Interrupted || d.Err != nil || n.Load() != 1 {
		t.Fatalf("done %+v, requests %d", d, n.Load())
	}
	msgs := a.Session.Messages
	if last := msgs[len(msgs)-1]; last.Role != provider.Assistant || last.Content != interrupted {
		t.Fatalf("last %+v", last)
	}
	if len(retries(evs)) != 1 {
		t.Fatalf("retry events %d", len(retries(evs)))
	}
}

func TestPrintNoRetryAfterText(t *testing.T) {
	srv, _, n := scripted(t, dropAfter(delta("Hel")), answer(delta("never")))
	a, s := retryAgent(t, srv)
	a.KeepPartial = true
	evs := drain(t, run(context.Background(), a, "hi"))
	d := lastDone(t, evs)
	if d.Err == nil || !d.Interrupted || n.Load() != 1 || len(retries(evs)) != 0 || len(s.got()) != 0 {
		t.Fatalf("done %+v, requests %d", d, n.Load())
	}
	if last := a.Session.Messages[len(a.Session.Messages)-1]; last.Content != "Hel [interrupted]" {
		t.Fatalf("last %+v", last)
	}
	// Nothing was printed yet: it still retries.
	srv2, _, n2 := scripted(t, status(503, "x"), answer(delta("ok")))
	b, _ := retryAgent(t, srv2)
	b.KeepPartial = true
	evs = drain(t, run(context.Background(), b, "hi"))
	if d := lastDone(t, evs); d.Err != nil || n2.Load() != 2 || len(retries(evs)) != 1 {
		t.Fatalf("done %+v", d)
	}
}

func TestRetryDoesNotTakePendingTwice(t *testing.T) {
	srv, bodies, _ := scripted(t, status(503, "x"), answer(delta("ok")))
	a, _ := retryAgent(t, srv)
	var taken atomic.Int32
	a.inbox = func() []provider.Message {
		if taken.Add(1) == 1 {
			return []provider.Message{{Role: provider.User, Content: "FOLLOWUP"}}
		}
		return nil
	}
	drain(t, run(context.Background(), a, "hi"))
	if taken.Load() != 1 {
		t.Fatalf("inbox read %d times", taken.Load())
	}
	count := 0
	for _, m := range a.Session.Messages {
		if m.Content == "FOLLOWUP" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("follow-up stored %d times", count)
	}
	for i, b := range *bodies {
		if strings.Count(string(b), "FOLLOWUP") != 1 {
			t.Fatalf("request %d carries it %d times", i, strings.Count(string(b), "FOLLOWUP"))
		}
	}
}

func TestEachRequestHasItsOwnBackoff(t *testing.T) {
	// A tool round: both requests fail twice first; the delays start over.
	srv, _, _ := scripted(t,
		status(503, "x"), status(503, "x"),
		answer(toolCall("c1", "read", `{"path":"a.txt"}`)),
		status(503, "x"), status(503, "x"),
		answer(delta("fin")))
	a, s := retryAgent(t, srv)
	a.Rules = manualRules(map[string]string{"read": "allow"})
	evs := drain(t, run(context.Background(), a, "hi"))
	if d := lastDone(t, evs); d.Err != nil {
		t.Fatalf("done %+v", d)
	}
	want := []time.Duration{2 * time.Second, 4 * time.Second, 2 * time.Second, 4 * time.Second}
	got := s.got()
	if len(got) != 4 {
		t.Fatalf("sleeps %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("sleeps %v", got)
		}
	}
}

func TestSubagentRetries(t *testing.T) {
	m := testutil.NewMock(t)
	a, _ := newAgent(t, m, nil)
	gate := make(chan struct{})
	var asleep atomic.Int32
	a.Sleep = func(ctx context.Context, d time.Duration) error {
		asleep.Add(1)
		select {
		case <-gate:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	a.Jitter = func() float64 { return 0.5 }
	muse := &fakeProv{reply: func(ctx context.Context, n int, req provider.Request) []provider.Event {
		if strings.Contains(lastUser(req), "first") && n == 0 {
			return []provider.Event{{Kind: provider.TextDelta, Text: "par"},
				{Kind: provider.Done, Err: &provider.Error{Msg: "HTTP 503: down", Class: provider.Retryable}}}
		}
		return textReply("REPORT " + lastUser(req))
	}}
	r := newRunner(t, a, []agents.Def{museDef()}, map[string]provider.Provider{"local/muse": muse}, 1, nil)
	col := collect(t, r, nil)
	id1, err := r.Start(context.Background(), "muse", "one", "first", "", true)
	if err != nil {
		t.Fatal(err)
	}
	id2, err := r.Start(context.Background(), "muse", "two", "second", "", true)
	if err != nil {
		t.Fatal(err)
	}
	ev := col.waitFor(t, "retry event", func(e SubEvent) bool { _, ok := e.Ev.(RetryEvent); return ok })
	if ev.ID != id1 || ev.Ev.(RetryEvent).Reason != "HTTP 503: down" || ev.Ev.(RetryEvent).Attempt != 1 {
		t.Fatalf("retry event %+v", ev)
	}
	// The sleeping sub-agent keeps its parallel slot: the second one waits.
	time.Sleep(30 * time.Millisecond)
	for _, s := range col.states(id2) {
		if s != StateQueued {
			t.Fatalf("second sub-agent %v while the first waits", col.states(id2))
		}
	}
	close(gate)
	col.waitDone(t, id1)
	col.waitDone(t, id2)
	if asleep.Load() != 1 {
		t.Fatalf("slept %d times", asleep.Load())
	}
	if got := report(r.children[id1].ag.Session); got != "REPORT first" {
		t.Fatalf("report %q", got)
	}
	for _, mm := range r.children[id1].ag.Session.Messages {
		if strings.Contains(mm.Content, "par") && mm.Role == provider.Assistant {
			t.Fatalf("partial stored: %+v", mm)
		}
	}
}

func TestFinishedAnswerNotRequestedAgain(t *testing.T) {
	for name, tail := range map[string]func(http.ResponseWriter, int){
		"cut": func(w http.ResponseWriter, _ int) {
			w.(http.Flusher).Flush()
			c, _, _ := w.(http.Hijacker).Hijack()
			c.Close()
		},
		"junk":  func(w http.ResponseWriter, _ int) { fmt.Fprint(w, "data: {\"choices\":[\n\n") },
		"error": func(w http.ResponseWriter, _ int) { fmt.Fprint(w, "data: {\"error\":{\"message\":\"boom\"}}\n\n") },
	} {
		h := func(w http.ResponseWriter, n int) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: %s\n\ndata: %s\n\n", delta("whole answer"), finish)
			tail(w, n)
		}
		srv, _, n := scripted(t, h)
		a, s := retryAgent(t, srv)
		evs := drain(t, run(context.Background(), a, "hi"))
		if d := lastDone(t, evs); d.Err != nil || d.Interrupted || n.Load() != 1 || len(retries(evs)) != 0 || len(s.got()) != 0 {
			t.Fatalf("%s: done %+v, requests %d", name, d, n.Load())
		}
		if m := a.Session.Messages; len(m) != 2 || m[1].Content != "whole answer" {
			t.Fatalf("%s: session %+v", name, m)
		}
	}
}

func TestFinishedToolCallsRunOnce(t *testing.T) {
	first := func(w http.ResponseWriter, _ int) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: %s\n\ndata: %s\n\n", toolCall("c1", "read", `{"path":"a.txt"}`), `{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`)
		w.(http.Flusher).Flush()
		c, _, _ := w.(http.Hijacker).Hijack()
		c.Close()
	}
	srv, _, n := scripted(t, first, answer(delta("fin")))
	a, _ := retryAgent(t, srv)
	a.Rules = manualRules(map[string]string{"read": "allow"})
	evs := drain(t, run(context.Background(), a, "hi"))
	starts := 0
	for _, e := range evs {
		if _, ok := e.(ToolStartEvent); ok {
			starts++
		}
	}
	if d := lastDone(t, evs); d.Err != nil || starts != 1 || n.Load() != 2 || len(retries(evs)) != 0 {
		t.Fatalf("done %+v, tool runs %d, requests %d", d, starts, n.Load())
	}
}
