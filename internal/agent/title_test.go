package agent

import (
	"context"
	"github.com/fewmysteriessolved/springcode/internal/session"
	"github.com/fewmysteriessolved/springcode/internal/usage"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/testutil"
	"github.com/fewmysteriessolved/springcode/prompts"
)

func isTitle(req provider.Request) bool {
	return len(req.Messages) > 0 && req.Messages[0].Role == provider.System && req.Messages[0].Content == prompts.Title()
}

func titleCount(fp *fakeProv) int {
	n := 0
	for _, r := range fp.requests() {
		if isTitle(r) {
			n++
		}
	}
	return n
}

func titleAgent(t *testing.T, title func() []provider.Event) (*Agent, *fakeProv) {
	t.Helper()
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	fp := &fakeProv{reply: func(ctx context.Context, n int, req provider.Request) []provider.Event {
		if isTitle(req) {
			return title()
		}
		return textReply("done")
	}}
	a.Provider = fp
	a.Titles = true
	return a, fp
}

func waitTitle(t *testing.T, a *Agent, want string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for a.Session.Metadata().Title != want {
		if time.Now().After(deadline) {
			t.Fatalf("title %q, want %q", a.Session.Metadata().Title, want)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestModelTitle(t *testing.T) {
	a, fp := titleAgent(t, func() []provider.Event {
		return textReply("<think>hmm</think>\n\n  \"Fix the login bug.\"  \nsecond line")
	})
	var told atomic.Int32
	a.OnTitle = func() { told.Add(1) }
	if d := lastDone(t, drain(t, run(context.Background(), a, "please fix the login bug in auth.go"))); d.Err != nil {
		t.Fatal(d.Err)
	}
	waitTitle(t, a, "Fix the login bug")
	if titleCount(fp) != 1 || told.Load() != 1 {
		t.Fatalf("title requests %d, told %d", titleCount(fp), told.Load())
	}
	for _, r := range fp.requests() {
		if isTitle(r) {
			if len(r.Tools) != 0 || !strings.Contains(r.Messages[1].Content, "<message>\nplease fix the login bug in auth.go\n</message>") {
				t.Fatalf("request %+v", r)
			}
		}
	}
	// Only the first turn is named.
	drain(t, run(context.Background(), a, "and the second thing"))
	time.Sleep(50 * time.Millisecond)
	if titleCount(fp) != 1 {
		t.Fatalf("%d title requests", titleCount(fp))
	}
}

func TestTitlesOff(t *testing.T) {
	a, fp := titleAgent(t, func() []provider.Event { return textReply("Never") })
	a.Titles = false
	drain(t, run(context.Background(), a, "hello there"))
	time.Sleep(50 * time.Millisecond)
	if titleCount(fp) != 0 || a.Session.Metadata().Title != "hello there" {
		t.Fatalf("%d requests, title %q", titleCount(fp), a.Session.Metadata().Title)
	}
}

func TestTitleErrorKeepsFirstMessage(t *testing.T) {
	for name, reply := range map[string][]provider.Event{
		"error": {{Kind: provider.Done, Err: &provider.Error{Class: provider.Overflow, Msg: "boom"}}},
		"empty": textReply("<think>only thinking</think>"),
	} {
		a, fp := titleAgent(t, func() []provider.Event { return reply })
		drain(t, run(context.Background(), a, "hello there"))
		deadline := time.Now().Add(3 * time.Second)
		for titleCount(fp) == 0 && time.Now().Before(deadline) {
			time.Sleep(2 * time.Millisecond)
		}
		time.Sleep(50 * time.Millisecond)
		if got := a.Session.Metadata().Title; got != "hello there" {
			t.Errorf("%s: title %q", name, got)
		}
	}
}

func TestTitleRenameRace(t *testing.T) {
	gate := make(chan struct{})
	a, fp := titleAgent(t, func() []provider.Event {
		<-gate
		return textReply("Model title")
	})
	drain(t, run(context.Background(), a, "hello there"))
	if err := a.Session.SetTitle("my own name"); err != nil {
		t.Fatal(err)
	}
	close(gate)
	deadline := time.Now().Add(3 * time.Second)
	for titleCount(fp) == 0 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	if got := a.Session.Metadata().Title; got != "my own name" {
		t.Fatalf("title %q", got)
	}
}

func TestTitleUsesTitleModel(t *testing.T) {
	a, fp := titleAgent(t, func() []provider.Event { return textReply("main") })
	small := &fakeProv{reply: func(ctx context.Context, n int, req provider.Request) []provider.Event {
		return textReply("From small")
	}}
	a.TitleModel = func() (provider.Provider, string) { return small, "small" }
	drain(t, run(context.Background(), a, "hello there"))
	waitTitle(t, a, "From small")
	if titleCount(fp) != 0 || len(small.requests()) != 1 || small.requests()[0].Model != "small" {
		t.Fatalf("main %d, small %v", titleCount(fp), small.requests())
	}
	// A nil provider is the current model.
	b, fb := titleAgent(t, func() []provider.Event { return textReply("From main") })
	b.TitleModel = func() (provider.Provider, string) { return nil, "" }
	drain(t, run(context.Background(), b, "hello there"))
	waitTitle(t, b, "From main")
	if titleCount(fb) != 1 {
		t.Fatal("current model not used")
	}
}

func TestTitleSkippedOnInterruptAndExistingTitle(t *testing.T) {
	a, fp := titleAgent(t, func() []provider.Event { return textReply("X") })
	if err := a.Session.SetTitle("set before"); err != nil {
		t.Fatal(err)
	}
	drain(t, run(context.Background(), a, "hello there"))
	time.Sleep(50 * time.Millisecond)
	if titleCount(fp) != 0 || a.Session.Metadata().Title != "set before" {
		t.Fatalf("%d requests, title %q", titleCount(fp), a.Session.Metadata().Title)
	}
}

func TestCleanTitle(t *testing.T) {
	for in, want := range map[string]string{
		"Plain title":                      "Plain title",
		"  \"Quoted\"  ":                   "Quoted",
		"“Curly quotes”":                   "Curly quotes",
		"<think>a\nb</think>\nAfter think": "After think",
		"Title: Labelled.":                 "Labelled",
		"`code`":                           "code",
		"\n\nFirst\nSecond":                "First",
		"<think>never closed\nTitle":       "",
		"   ":                              "",
		"A  lot   of   space":              "A lot of space",
	} {
		if got := cleanTitle(in); got != want {
			t.Errorf("cleanTitle(%q) = %q, want %q", in, got, want)
		}
	}
}

// The model is switched for the next turn while a title request is in flight.
func TestTitleModelSwitchRace(t *testing.T) {
	gate := make(chan struct{})
	a, fp := titleAgent(t, func() []provider.Event {
		<-gate
		return textReply("Named")
	})
	drain(t, run(context.Background(), a, "hello there"))
	a.Model = "other"
	a.Provider = &fakeProv{reply: func(context.Context, int, provider.Request) []provider.Event { return textReply("x") }}
	a.TitleModel = nil
	a.OnTitle = func() {}
	close(gate)
	waitTitle(t, a, "Named")
	for _, r := range fp.requests() {
		if isTitle(r) && r.Model != "m" {
			t.Fatalf("title asked of %q", r.Model)
		}
	}
}

// A configured title model is wrapped by the usage log, whose meta reads the
// agent's session; the session is swapped while the title request starts.
func TestTitleConfiguredModelSessionSwapRace(t *testing.T) {
	ulog := usage.Open(t.TempDir())
	gate := make(chan struct{})
	a, _ := titleAgent(t, func() []provider.Event { return textReply("main") })
	small := &fakeProv{reply: func(context.Context, int, provider.Request) []provider.Event { return textReply("From small") }}
	a.TitleModel = func() (provider.Provider, string) {
		<-gate
		return ulog.Wrap(small, "lms/small", a.UsageMeta("title")), "small"
	}
	old := a.Session
	drain(t, run(context.Background(), a, "hello there"))
	other, err := session.Store{Root: filepath.Join(t.TempDir(), ".sessions")}.New(a.Dir, "m")
	if err != nil {
		t.Fatal(err)
	}
	close(gate)
	for i := 0; i < 2000; i++ {
		if i%2 == 0 {
			a.Session = other
		} else {
			a.Session = old
		}
		runtime.Gosched()
	}
	a.Session = old
	deadline := time.Now().Add(3 * time.Second)
	for len(small.requests()) == 0 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	waitTitle(t, a, "From small")
	ulog.Flush(time.Second)
}
