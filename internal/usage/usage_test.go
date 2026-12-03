package usage

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/testutil"
	"github.com/fewmysteriessolved/springcode/internal/tokens"
)

func TestMain(m *testing.M) {
	if dir := os.Getenv("USAGE_HELPER_DIR"); dir != "" {
		l := Open(dir)
		for i := 0; i < 200; i++ {
			if err := l.Append(Entry{Time: time.Now(), Model: "p/m", Kind: "main", Input: i, Output: 1}); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

const stop = `{"choices":[{"delta":{},"finish_reason":"stop"}]}`

func text(s string) string {
	return `{"choices":[{"delta":{"content":"` + s + `"}}]}`
}

func req(prompt string) provider.Request {
	return provider.Request{Model: "srv-id", Messages: []provider.Message{
		{Role: provider.System, Content: "be brief"},
		{Role: provider.User, Content: prompt},
	}}
}

func meta(kind string) func() Meta {
	return func() Meta { return Meta{Project: "/proj", Session: "s1", Kind: kind} }
}

// drain reads ch to its end and returns the event kinds.
func drain(t *testing.T, ch <-chan provider.Event) []provider.EventKind {
	t.Helper()
	var kinds []provider.EventKind
	timeout := time.After(5 * time.Second)
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return kinds
			}
			kinds = append(kinds, ev.Kind)
		case <-timeout:
			t.Fatal("stream did not end")
		}
	}
}

func readAll(t *testing.T, l *Log) []Entry {
	t.Helper()
	if !l.Flush(2 * time.Second) {
		t.Fatal("flush timed out")
	}
	es, err := l.Read(time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	return es
}

func TestReadSkipsEntireOversizedRecord(t *testing.T) {
	dir := t.TempDir()
	data := `{"model":"discard"}` + strings.Repeat(" ", 17000) + "\n" + `{"model":"keep"}` + "\n"
	if writeErr := os.WriteFile(filepath.Join(dir, "usage.jsonl"), []byte(data), 0600); writeErr != nil {
		t.Fatal(writeErr)
	}
	entries := readAll(t, Open(dir))
	if len(entries) != 1 || entries[0].Model != "keep" {
		t.Fatalf("expected only the following record, got %+v", entries)
	}
}

func TestAppendConcurrent(t *testing.T) {
	dir := t.TempDir()
	var cmds []*exec.Cmd
	for i := 0; i < 2; i++ {
		c := exec.Command(os.Args[0])
		c.Env = append(os.Environ(), "USAGE_HELPER_DIR="+dir)
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		cmds = append(cmds, c)
	}
	for _, c := range cmds {
		if err := c.Wait(); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(filepath.Join(dir, "usage.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(b), "\n"); n != 400 {
		t.Fatalf("lines = %d, want 400", n)
	}
	es, err := Open(dir).Read(time.Time{})
	if err != nil || len(es) != 400 {
		t.Fatalf("parsed %d entries, err %v; want 400", len(es), err)
	}
	if fi, _ := os.Stat(filepath.Join(dir, "usage.jsonl")); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", fi.Mode().Perm())
	}
}

func TestReadSkipsBadLines(t *testing.T) {
	dir := t.TempDir()
	good := `{"t":"2026-01-02T03:04:05Z","model":"a/b","kind":"main","in":5,"out":6}`
	lines := []string{
		"not json", good,
		`{"t":"2026-01-02T03:04:05Z","model":"a/b","in":-1,"out":1}`,
		`{"t":"2026-01-02T03:04:05Z","model":"a/b","in":1,"out":2000000000000}`,
		`{"t":"2026-01-02T03:04:05Z","model":"a/b","in":1,"cached":-3}`,
		strings.Repeat("x", 100000),
		good,
	}
	if err := os.WriteFile(filepath.Join(dir, "usage.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	es, err := Open(dir).Read(time.Time{})
	if err != nil || len(es) != 2 {
		t.Fatalf("entries = %d, err %v; want 2", len(es), err)
	}
	if es[0].Input != 5 || es[0].Output != 6 {
		t.Fatalf("entry = %+v", es[0])
	}
	later, _ := Open(dir).Read(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	if len(later) != 0 {
		t.Fatalf("from filter kept %d", len(later))
	}
	none, err := Open(t.TempDir()).Read(time.Time{})
	if err != nil || len(none) != 0 {
		t.Fatalf("missing file: %v %v", none, err)
	}
}

func TestRecordsServerCounts(t *testing.T) {
	srv := testutil.NewMock(t, []string{
		text("hello"), stop,
		`{"choices":[],"usage":{"prompt_tokens":120,"completion_tokens":30,"prompt_tokens_details":{"cached_tokens":100},"completion_tokens_details":{"reasoning_tokens":7}}}`,
		"[DONE]",
	})
	l := Open(t.TempDir())
	p := l.Wrap(provider.NewOpenAI(srv.URL, "k", nil), "mock/m", meta("main"))
	ch, err := p.Stream(context.Background(), req("hi"))
	if err != nil {
		t.Fatal(err)
	}
	drain(t, ch)
	es := readAll(t, l)
	if len(es) != 1 {
		t.Fatalf("entries = %d", len(es))
	}
	e := es[0]
	if e.Model != "mock/m" || e.Project != "/proj" || e.Session != "s1" || e.Kind != "main" {
		t.Fatalf("entry = %+v", e)
	}
	if e.Input != 120 || e.Cached != 100 || e.Output != 30 || e.Reasoning != 7 || e.Estimated {
		t.Fatalf("counts = %+v", e)
	}
	if e.Time.IsZero() || time.Since(e.Time) > time.Minute {
		t.Fatalf("time = %v", e.Time)
	}
}

func TestReportedZeroVersusMissing(t *testing.T) {
	r := req("hi")
	inputEstimate := tokens.Measure("be brief", "", nil, nil, r.Messages[1:], 0).Total
	for _, tc := range []struct {
		name, fields  string
		input, output int
		estimated     bool
	}{
		{"both zero", `"prompt_tokens":0,"completion_tokens":0`, 0, 0, false},
		{"missing completion", `"prompt_tokens":0`, 0, 2, true},
		{"missing prompt", `"completion_tokens":0`, inputEstimate, 0, true},
		{"null counts", `"prompt_tokens":null,"completion_tokens":null`, inputEstimate, 2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := testutil.NewMock(t, []string{text("abcdefgh"), stop, `{"choices":[],"usage":{` + tc.fields + `}}`, "[DONE]"})
			l := Open(t.TempDir())
			p := l.Wrap(provider.NewOpenAI(srv.URL, "", nil), "mock/m", meta("main"))
			ch, streamErr := p.Stream(context.Background(), r)
			if streamErr != nil {
				t.Fatal(streamErr)
			}
			drain(t, ch)
			es := readAll(t, l)
			if len(es) != 1 || es[0].Input != tc.input || es[0].Output != tc.output || es[0].Estimated != tc.estimated {
				t.Fatalf("entries = %+v; want input %d, output %d, estimated %t", es, tc.input, tc.output, tc.estimated)
			}
		})
	}
}

func TestEstimatesWithoutUsage(t *testing.T) {
	srv := testutil.NewMock(t, []string{text("abcdefgh"), text("ijklmnop"), stop, "[DONE]"})
	l := Open(t.TempDir())
	p := l.Wrap(provider.NewOpenAI(srv.URL, "k", nil), "mock/m", meta("main"))
	r := req("a question")
	ch, err := p.Stream(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	drain(t, ch)
	es := readAll(t, l)
	if len(es) != 1 {
		t.Fatalf("entries = %d", len(es))
	}
	want := tokens.Measure("be brief", "", nil, nil, []provider.Message{{Role: provider.User, Content: "a question"}}, 0).Total
	if es[0].Input != want || es[0].Output != 4 || !es[0].Estimated || es[0].Cached != 0 || es[0].Reasoning != 0 {
		t.Fatalf("entry = %+v, want input %d output 4 estimated", es[0], want)
	}
}

func TestWrapKeepsEvents(t *testing.T) {
	script := []string{text("a"), `{"choices":[{"delta":{"reasoning_content":"th"}}]}`, stop,
		`{"choices":[],"usage":{"prompt_tokens":3,"completion_tokens":2,"prompt_tokens_details":{"cached_tokens":1}}}`, "[DONE]"}
	a := testutil.NewMock(t, script)
	b := testutil.NewMock(t, script)
	ca, _ := provider.NewOpenAI(a.URL, "", nil).Stream(context.Background(), req("x"))
	l := Open(t.TempDir())
	cb, _ := l.Wrap(provider.NewOpenAI(b.URL, "", nil), "m/m", meta("main")).Stream(context.Background(), req("x"))
	collect := func(ch <-chan provider.Event) []provider.Event {
		var evs []provider.Event
		for ev := range ch {
			evs = append(evs, ev)
		}
		return evs
	}
	ea, eb := collect(ca), collect(cb)
	if len(ea) < 4 || !reflect.DeepEqual(ea, eb) {
		t.Fatalf("events differ:\n%+v\n%+v", ea, eb)
	}
}

func TestPartialUsageIsFilledPerField(t *testing.T) {
	cases := []struct {
		name  string
		usage provider.Event
		want  Entry
	}{
		{"prompt only", provider.Event{Kind: provider.Usage, PromptTokens: 50}, Entry{Input: 50, Output: 10, Estimated: true}},
		{"completion only", provider.Event{Kind: provider.Usage, CompletionTokens: 7}, Entry{Input: -1, Output: 7, Estimated: true}},
		{"both", provider.Event{Kind: provider.Usage, PromptTokens: 5, CompletionTokens: 6}, Entry{Input: 5, Output: 6}},
	}
	for _, c := range cases {
		in := make(chan provider.Event, 4)
		in <- provider.Event{Kind: provider.TextDelta, Text: strings.Repeat("x", 40)}
		in <- c.usage
		close(in)
		l := Open(t.TempDir())
		p := providerFunc(func(context.Context, provider.Request) (<-chan provider.Event, error) { return in, nil })
		ch, _ := l.Wrap(p, "m/m", meta("main")).Stream(context.Background(), req("x"))
		drain(t, ch)
		es := readAll(t, l)
		if len(es) != 1 {
			t.Fatalf("%s: %+v", c.name, es)
		}
		e := es[0]
		if c.want.Input == -1 {
			if e.Input <= 0 {
				t.Fatalf("%s: input %d not estimated", c.name, e.Input)
			}
			c.want.Input = e.Input
		}
		if e.Input != c.want.Input || e.Output != c.want.Output || e.Estimated != c.want.Estimated {
			t.Fatalf("%s: got %+v want %+v", c.name, e, c.want)
		}
	}
	// Nothing streamed and completion 0 is exact.
	in := make(chan provider.Event, 1)
	in <- provider.Event{Kind: provider.Usage, PromptTokens: 9}
	close(in)
	l := Open(t.TempDir())
	p := providerFunc(func(context.Context, provider.Request) (<-chan provider.Event, error) { return in, nil })
	ch, _ := l.Wrap(p, "m/m", meta("main")).Stream(context.Background(), req("x"))
	drain(t, ch)
	if e := readAll(t, l)[0]; e.Input != 9 || e.Output != 0 || e.Estimated {
		t.Fatalf("nothing streamed: %+v", e)
	}
}

func TestFlushBudgetIsSpentOnce(t *testing.T) {
	in := make(chan provider.Event)
	p := providerFunc(func(context.Context, provider.Request) (<-chan provider.Event, error) { return in, nil })
	l := Open(t.TempDir())
	if _, err := l.Wrap(p, "m/m", meta("main")).Stream(context.Background(), req("x")); err != nil {
		t.Fatal(err)
	}
	if l.Flush(30 * time.Millisecond) {
		t.Fatal("flush succeeded with a running request")
	}
	start := time.Now()
	if l.Flush(2 * time.Second) {
		t.Fatal("second flush succeeded")
	}
	if time.Since(start) > 100*time.Millisecond {
		t.Fatalf("second flush waited %v", time.Since(start))
	}
	close(in)
	settle(t, l)
}

// hang serves one chunk and then waits for the client to go away.
func hang(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: %s\n\n", text("12345678"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestRecordsCancelled(t *testing.T) {
	srv := hang(t)
	l := Open(t.TempDir())
	p := l.Wrap(provider.NewOpenAI(srv.URL, "k", nil), "mock/m", meta("main"))
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := p.Stream(ctx, req("hi"))
	if err != nil {
		t.Fatal(err)
	}
	ev := <-ch
	if ev.Kind != provider.TextDelta {
		t.Fatalf("first event %v", ev.Kind)
	}
	cancel()
	select {
	case _, ok := <-ch:
		for ok {
			_, ok = <-ch
		}
	case <-time.After(2 * time.Second):
		t.Fatal("reader not released by cancel")
	}
	es := readAll(t, l)
	if len(es) != 1 || !es[0].Estimated || es[0].Output != 2 || es[0].Input == 0 {
		t.Fatalf("entries = %+v", es)
	}
}

func TestCancelEndsReadWhileInnerStalls(t *testing.T) {
	release := make(chan struct{})
	in := make(chan provider.Event)
	stuck := providerFunc(func(ctx context.Context, r provider.Request) (<-chan provider.Event, error) { return in, nil })
	l := Open(t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := l.Wrap(stuck, "m/m", meta("main")).Stream(ctx, req("x"))
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case _, ok := <-ch:
		if ok {
			t.Fatal("event after cancel")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("read not ended by cancel")
	}
	if l.Flush(20 * time.Millisecond) {
		t.Fatal("flush returned while the inner stream still runs")
	}
	in <- provider.Event{Kind: provider.Usage, PromptTokens: 9, CompletionTokens: 4}
	close(in)
	settle(t, l)
	close(release)
	es := readAll(t, l)
	if len(es) != 1 || es[0].Input != 9 || es[0].Output != 4 || es[0].Estimated {
		t.Fatalf("entries = %+v", es)
	}
}

type providerFunc func(ctx context.Context, r provider.Request) (<-chan provider.Event, error)

func (f providerFunc) Stream(ctx context.Context, r provider.Request) (<-chan provider.Event, error) {
	return f(ctx, r)
}

func TestRecordsBrokenStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: %s\n\n", text("12345678"))
	}))
	defer srv.Close()
	l := Open(t.TempDir())
	ch, err := l.Wrap(provider.NewOpenAI(srv.URL, "", nil), "mock/m", meta("main")).Stream(context.Background(), req("hi"))
	if err != nil {
		t.Fatal(err)
	}
	var done provider.Event
	for ev := range ch {
		if ev.Kind == provider.Done {
			done = ev
		}
	}
	if done.Err == nil {
		t.Fatal("agent must still see the stream error")
	}
	es := readAll(t, l)
	if len(es) != 1 || es[0].Output != 2 || !es[0].Estimated {
		t.Fatalf("entries = %+v", es)
	}
}

func TestRefusedNotRecorded(t *testing.T) {
	for _, code := range []int{http.StatusUnauthorized, http.StatusInternalServerError} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "nope", code)
		}))
		l := Open(t.TempDir())
		ch, err := l.Wrap(provider.NewOpenAI(srv.URL, "k", nil), "mock/m", meta("main")).Stream(context.Background(), req("hi"))
		srv.Close()
		if err == nil || ch != nil {
			t.Fatalf("%d: want the inner error, got %v", code, err)
		}
		if es := readAll(t, l); len(es) != 0 {
			t.Fatalf("%d: recorded %+v", code, es)
		}
	}
}

func TestLogFailureIsANote(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	l := Open(filepath.Join(blocker, "sub")) // cannot be created
	var notes atomic.Int32
	l.OnError(func(error) { notes.Add(1) })
	script := []string{text("hi"), stop, "[DONE]"}
	srv := testutil.NewMock(t, script, script)
	p := l.Wrap(provider.NewOpenAI(srv.URL, "", nil), "mock/m", meta("main"))
	for i := 0; i < 2; i++ {
		ch, err := p.Stream(context.Background(), req("hi"))
		if err != nil {
			t.Fatal(err)
		}
		var sawDone bool
		for ev := range ch {
			if ev.Kind == provider.Done && ev.Err == nil {
				sawDone = true
			}
		}
		if !sawDone {
			t.Fatal("request failed because of the log")
		}
		l.Flush(time.Second)
	}
	if notes.Load() != 1 {
		t.Fatalf("notes = %d, want 1", notes.Load())
	}
}

func TestNoSecrets(t *testing.T) {
	srv := testutil.NewMock(t, []string{text("an answer"), stop, "[DONE]"})
	dir := t.TempDir()
	l := Open(dir)
	r := req("TOPSECRET prompt text")
	r.Messages = append(r.Messages, provider.Message{Role: provider.Assistant, ToolCalls: []provider.ToolCall{{ID: "c", Name: "bash", Args: `{"command":"ARGSECRET"}`}}})
	ch, _ := l.Wrap(provider.NewOpenAI(srv.URL, "sk-APIKEY123", nil), "mock/m", meta("main")).Stream(context.Background(), r)
	drain(t, ch)
	readAll(t, l)
	b, err := os.ReadFile(filepath.Join(dir, "usage.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"TOPSECRET", "ARGSECRET", "sk-APIKEY123", srv.URL, "an answer", "be brief"} {
		if strings.Contains(string(b), s) {
			t.Fatalf("log holds %q: %s", s, b)
		}
	}
}

func TestKinds(t *testing.T) {
	script := []string{text("hi"), stop, "[DONE]"}
	srv := testutil.NewMock(t, script, script, script, script)
	l := Open(t.TempDir())
	run := func(ctx context.Context, kind string) {
		ch, err := l.Wrap(provider.NewOpenAI(srv.URL, "", nil), "mock/m", meta(kind)).Stream(ctx, req("hi"))
		if err != nil {
			t.Fatal(err)
		}
		drain(t, ch)
		l.Flush(time.Second)
	}
	run(context.Background(), "main")
	run(context.Background(), "print")
	run(WithKind(context.Background(), "sub"), "main")
	run(WithKind(context.Background(), "compact"), "print")
	var got []string
	for _, e := range readAll(t, l) {
		got = append(got, e.Kind)
	}
	if fmt.Sprint(got) != "[main print sub compact]" {
		t.Fatalf("kinds = %v", got)
	}
}

func TestMetaTakenWhenRequestStarts(t *testing.T) {
	srv := hang(t)
	l := Open(t.TempDir())
	var mu sync.Mutex
	session := "first"
	p := l.Wrap(provider.NewOpenAI(srv.URL, "", nil), "mock/m", func() Meta {
		mu.Lock()
		defer mu.Unlock()
		return Meta{Project: "/p", Session: session, Kind: "main"}
	})
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := p.Stream(ctx, req("hi"))
	if err != nil {
		t.Fatal(err)
	}
	<-ch
	mu.Lock()
	session = "second"
	mu.Unlock()
	cancel()
	es := readAll(t, l)
	if len(es) != 1 || es[0].Session != "first" {
		t.Fatalf("entries = %+v", es)
	}
}

func TestFieldsAreBounded(t *testing.T) {
	dir := t.TempDir()
	l := Open(dir)
	long := strings.Repeat("\x01é", 3000)
	if err := l.Append(Entry{Time: time.Now(), Model: long, Project: long, Session: long, Kind: "main", Input: 1}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "usage.jsonl"))
	if len(b) > 4096 {
		t.Fatalf("line is %d bytes", len(b))
	}
	if es, _ := l.Read(time.Time{}); len(es) != 1 || len(es[0].Model) > 512 {
		t.Fatalf("read back %+v", es)
	}
}

func TestNilLogIsInert(t *testing.T) {
	var l *Log
	p := providerFunc(func(context.Context, provider.Request) (<-chan provider.Event, error) { return nil, nil })
	if l.Wrap(p, "a/b", meta("main")) == nil || !l.Flush(time.Millisecond) {
		t.Fatal("nil log must pass through")
	}
}

// settle waits until the recorders have ended, also after a Flush gave up.
func settle(t *testing.T, l *Log) {
	t.Helper()
	for i := 0; i < 1000; i++ {
		if l.Flush(time.Second) {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("recorders did not end")
}

func TestWrapPassesProviderErrors(t *testing.T) {
	// A failure the server sent, in a stream and before one; each attempt is
	// recorded on its own, and errors.As still finds the provider.Error.
	srv := testutil.NewMock(t, []string{text("a"), `{"error":{"message":"overloaded","code":"server_error"}}`})
	l := Open(t.TempDir())
	p := l.Wrap(provider.NewOpenAI(srv.URL, "k", nil), "mock/m", meta("main"))
	ch, err := p.Stream(context.Background(), req("hi"))
	if err != nil {
		t.Fatal(err)
	}
	var last provider.Event
	for ev := range ch {
		last = ev
	}
	var pe *provider.Error
	if !errors.As(last.Err, &pe) || pe.Class != provider.Retryable || pe.Msg != "overloaded" {
		t.Fatalf("stream error %#v", last.Err)
	}
	// Past the mock's script it answers 500: Stream itself fails.
	if _, err := p.Stream(context.Background(), req("hi")); !errors.As(err, &pe) || pe.Status != 500 || provider.Classify(err) != provider.Retryable {
		t.Fatalf("start error %#v", err)
	}
	if es := readAll(t, l); len(es) != 1 {
		t.Fatalf("entries = %d, want only the accepted request", len(es))
	}
}

// TestEstimateCountsImages: with no usage from the server, the logged input
// estimate includes the images of the request.
func TestEstimateCountsImages(t *testing.T) {
	srv := testutil.NewMock(t, []string{text("ok"), stop, "[DONE]"})
	l := Open(t.TempDir())
	p := l.Wrap(provider.NewOpenAI(srv.URL, "k", nil), "mock/m", meta("main"))
	r := req("a question")
	r.Messages[1].Images = []provider.Image{{MIME: "image/png", Data: []byte("x"), Width: 1000, Height: 1000}}
	ch, err := p.Stream(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	drain(t, ch)
	es := readAll(t, l)
	bare := tokens.Measure("be brief", "", nil, nil, []provider.Message{{Role: provider.User, Content: "a question"}}, 0).Total
	if len(es) != 1 || !es[0].Estimated || es[0].Input != bare+765 {
		t.Fatalf("entries %+v, want input %d", es, bare+765)
	}
}
