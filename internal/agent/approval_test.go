package agent

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/agents"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/testutil"
)

func writeCall(id string) provider.ToolCall {
	return provider.ToolCall{ID: id, Name: "write", Args: `{"path":"` + id + `.txt","content":"x"}`}
}

// Two calls in one turn, switched to manual between them: only the second
// asks, in the main agent and in a sub-agent that was already running.
func TestSwitchToManualAsksNextCall(t *testing.T) {
	ran := func(t *testing.T, dir, id string, want bool) {
		t.Helper()
		if _, err := os.Stat(filepath.Join(dir, id+".txt")); (err == nil) != want {
			t.Errorf("%s ran: %v, want %v", id, err == nil, want)
		}
	}

	t.Run("one reply", func(t *testing.T) {
		a, dir := newAgent(t, testutil.NewMock(t), nil)
		a.Provider = &fakeProv{reply: func(_ context.Context, n int, _ provider.Request) []provider.Event {
			if n == 0 {
				return callsReply(writeCall("w1"), writeCall("w2"))
			}
			return textReply("done")
		}}
		mode := a.Rules.Mode()
		mode.SetManual(false)
		var asked []string
		for e := range run(context.Background(), a, "go") {
			switch e := e.(type) {
			case ToolEndEvent:
				// w2 is decided only after its start event is read too.
				mode.SetManual(true)
			case PermissionEvent:
				asked = append(asked, e.ID)
				e.Reply <- false
			}
		}
		if !slices.Equal(asked, []string{"w2"}) {
			t.Errorf("asked for %v", asked)
		}
		ran(t, dir, "w1", true)
		ran(t, dir, "w2", false)
	})

	t.Run("main and sub-agent", func(t *testing.T) {
		a, dir := newAgent(t, testutil.NewMock(t), nil)
		mode := a.Rules.Mode()
		mode.SetManual(false)
		switched := make(chan struct{})
		prov := func(who string) *fakeProv {
			return &fakeProv{reply: func(ctx context.Context, n int, _ provider.Request) []provider.Event {
				switch n {
				case 0:
					return callsReply(writeCall(who + "1"))
				case 1:
					if !waitCtx(ctx, switched) {
						return nil
					}
					return callsReply(writeCall(who + "2"))
				}
				return textReply("done")
			}}
		}
		parent, child := prov("main"), prov("sub")
		a.Provider = parent
		r := newRunner(t, a, []agents.Def{museDef()}, map[string]provider.Provider{"local/muse": child}, 3, nil)
		subAsked := make(chan string, 4)
		col := collect(t, r, func(_ SubEvent, p PermissionEvent) {
			subAsked <- p.ID
			p.Reply <- false
		})
		id, err := r.Start(context.Background(), "muse", "d", "p", "", true)
		if err != nil {
			t.Fatal(err)
		}
		// Background: events are read, and prompts refused, as they come.
		mainAsked := make(chan string, 4)
		done := make(chan struct{})
		events := run(context.Background(), a, "go")
		go func() {
			defer close(done)
			for e := range events {
				if p, ok := e.(PermissionEvent); ok {
					mainAsked <- p.ID
					p.Reply <- false
				}
			}
		}()
		waitN(t, parent, 2) // both have made their first call
		waitN(t, child, 2)
		mode.SetManual(true)
		close(switched)
		<-done
		col.waitDone(t, id)
		for who, asked := range map[string]chan string{"main": mainAsked, "sub": subAsked} {
			if len(asked) != 1 {
				t.Errorf("%s asked %d times, want once", who, len(asked))
			} else if got := <-asked; got != who+"2" {
				t.Errorf("%s asked for %s", who, got)
			}
			ran(t, dir, who+"1", true)
			ran(t, dir, who+"2", false)
		}
	})
}
