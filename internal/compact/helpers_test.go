package compact

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/provider"
)

func user(s string) provider.Message { return provider.Message{Role: provider.User, Content: s} }
func asst(s string) provider.Message { return provider.Message{Role: provider.Assistant, Content: s} }
func result(id, s string) provider.Message {
	return provider.Message{Role: provider.ToolRole, ToolCallID: id, Content: s}
}
func calls(text string, cs ...provider.ToolCall) provider.Message {
	return provider.Message{Role: provider.Assistant, Content: text, ToolCalls: cs}
}
func call(id, args string) provider.ToolCall {
	return provider.ToolCall{ID: id, Name: "read", Args: args}
}

func checkpoint(s string) provider.Message {
	m := user("<conversation-checkpoint>\n<summary>\n" + s + "\n</summary>\n</conversation-checkpoint>")
	m.Checkpoint = true
	return m
}

// valid reports why ms is not a valid conversation: every call is answered
// right after it, and every result answers such a call.
func valid(ms []provider.Message) error {
	for i := 0; i < len(ms); i++ {
		m := ms[i]
		switch {
		case m.Role == provider.ToolRole:
			return fmt.Errorf("message %d: a result without its call", i)
		case m.Role == provider.Assistant && len(m.ToolCalls) > 0:
			want := map[string]bool{}
			for _, c := range m.ToolCalls {
				want[c.ID] = true
			}
			j := i + 1
			for j < len(ms) && ms[j].Role == provider.ToolRole {
				if !want[ms[j].ToolCallID] {
					return fmt.Errorf("message %d: result of an unknown call %q", j, ms[j].ToolCallID)
				}
				delete(want, ms[j].ToolCallID)
				j++
			}
			if len(want) > 0 {
				return fmt.Errorf("message %d: calls without results %v", i, want)
			}
			i = j - 1
		}
	}
	return nil
}

// step is one answer of the mock: events, or the error Stream returns.
type step struct {
	events []provider.Event
	err    error
}

type mock struct {
	mu    sync.Mutex
	steps []step
	reqs  []provider.Request
}

func (m *mock) Stream(ctx context.Context, req provider.Request) (<-chan provider.Event, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reqs = append(m.reqs, req)
	if len(m.steps) == 0 {
		return nil, errors.New("mock: no more answers")
	}
	st := m.steps[0]
	m.steps = m.steps[1:]
	if st.err != nil {
		return nil, st.err
	}
	ch := make(chan provider.Event, len(st.events)+1)
	for _, e := range st.events {
		ch <- e
	}
	close(ch)
	return ch, nil
}

// say is an answer of text in two pieces with usage.
func say(text string, prompt, completion int) step {
	half := len(text) / 2
	ev := []provider.Event{{Kind: provider.ReasoningDelta, Text: "thinking about it"},
		{Kind: provider.TextDelta, Text: text[:half]}, {Kind: provider.TextDelta, Text: text[half:]}}
	if prompt+completion > 0 {
		ev = append(ev, provider.Event{Kind: provider.Usage, PromptTokens: prompt, CompletionTokens: completion})
	}
	return step{events: append(ev, provider.Event{Kind: provider.Done})}
}

func failing(err error) step {
	return step{events: []provider.Event{{Kind: provider.Done, Err: err}}}
}

const goodSummary = "## Objective\n- fix the bug\n\n## Next Move\n1. run the tests"

var noSleep = func(ctx context.Context, d time.Duration) error { return ctx.Err() }

func tools() []provider.ToolDef {
	return []provider.ToolDef{{Name: "read", Description: "read a file", Schema: []byte(`{"type":"object"}`)}}
}

func mustContain(t *testing.T, s, sub string) {
	t.Helper()
	if !strings.Contains(s, sub) {
		t.Fatalf("%q does not contain %q", s, sub)
	}
}
