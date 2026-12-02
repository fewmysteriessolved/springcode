package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/project"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/session"
	"github.com/fewmysteriessolved/springcode/internal/testutil"
	"github.com/fewmysteriessolved/springcode/internal/usage"
)

func usageApp(t *testing.T, base string) (*app, *agent.Agent, *usage.Log) {
	t.Helper()
	store := session.Store{Root: t.TempDir()}
	sess, err := store.New("/proj", "meta/other")
	if err != nil {
		t.Fatal(err)
	}
	cfg := testConfig()
	p := cfg.Providers["lmonster"]
	p.BaseURL = base
	cfg.Providers["lmonster"] = p
	ag := &agent.Agent{Model: "meta/other", Rules: manualRules(nil), Session: sess, Dir: "/proj", Project: project.Project{Dir: "/proj", Root: "/proj"}}
	ul := usage.Open(t.TempDir())
	m := New(Deps{Agent: ag, Config: cfg, Store: store, Usage: ul})
	m, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	return m.(*app), ag, ul
}

func TestSwitchModelKeepsRecording(t *testing.T) {
	mock := testutil.NewMock(t, []string{`{"choices":[{"delta":{"content":"hi"}}]}`, `{"choices":[{"delta":{},"finish_reason":"stop"}]}`, "[DONE]"})
	a, ag, ul := usageApp(t, mock.URL)
	a.switchModel("lmonster/muse-glimmer#fast")
	ch, err := ag.Provider.Stream(context.Background(), provider.Request{Model: ag.Model, Messages: []provider.Message{{Role: provider.User, Content: "x"}}})
	if err != nil {
		t.Fatal(err)
	}
	for range ch {
	}
	if !ul.Flush(time.Second) {
		t.Fatal("flush")
	}
	es, _ := ul.Read(time.Time{})
	if len(es) != 1 || es[0].Model != "lmonster/muse-glimmer" || es[0].Kind != "main" || es[0].Project != "/proj" || es[0].Session != ag.Session.Meta.ID {
		t.Fatalf("entries = %+v", es)
	}
}

func TestQuitFlushes(t *testing.T) {
	a, _, ul := usageApp(t, "http://127.0.0.1:1/v1")
	in := make(chan provider.Event)
	slow := providerFunc(func(context.Context, provider.Request) (<-chan provider.Event, error) { return in, nil })
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := ul.Wrap(slow, "lmonster/other", func() usage.Meta { return usage.Meta{Kind: "main"} }).Stream(ctx, provider.Request{})
	if err != nil {
		t.Fatal(err)
	}
	cancel() // esc mid-stream
	<-ch
	go func() {
		time.Sleep(30 * time.Millisecond)
		in <- provider.Event{Kind: provider.Usage, PromptTokens: 4, CompletionTokens: 2}
		close(in)
	}()
	msg := a.quit()()
	if _, ok := msg.(tea.QuitMsg); !ok {
		t.Fatalf("quit gave %T", msg)
	}
	es, _ := ul.Read(time.Time{})
	if len(es) != 1 || es[0].Input != 4 {
		t.Fatalf("entries after quit = %+v", es)
	}
}

func TestUsageNoteShown(t *testing.T) {
	a, _, _ := usageApp(t, "http://127.0.0.1:1/v1")
	m, _ := a.Update(NoteMsg("usage log: disk full"))
	if !strings.Contains(m.(*app).View(), "usage log: disk full") {
		t.Fatal("note not shown")
	}
}

type providerFunc func(context.Context, provider.Request) (<-chan provider.Event, error)

func (f providerFunc) Stream(ctx context.Context, r provider.Request) (<-chan provider.Event, error) {
	return f(ctx, r)
}

func TestStopTurnCancelsTheRunningTurn(t *testing.T) {
	got := make(chan context.Context, 1)
	a := New(Deps{Spring: spring(), Run: func(ctx context.Context, _ string, _ chan<- agent.Event) {
		got <- ctx
		<-ctx.Done()
	}}).(*app)
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	a.input.SetValue("go")
	_, cmd := a.submit()
	_ = cmd
	var ctx context.Context
	select {
	case ctx = <-got:
	case <-time.After(2 * time.Second):
		t.Fatal("turn did not start")
	}
	StopTurn(a)
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("turn still running after StopTurn")
	}
	StopTurn(New(Deps{Spring: spring()})) // idle: nothing to do
}
