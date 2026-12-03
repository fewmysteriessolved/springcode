package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/fewmysteriessolved/springcode/internal/compact"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/usage"
	"github.com/fewmysteriessolved/springcode/prompts"
)

const (
	stallTailMessages = 6    // how many of the last messages the classifier sees
	stallCallArgs     = 80   // characters of a tool call's arguments
	stallTailRunes    = 6000 // the whole tail
)

// stallTimeout bounds the classifier request; a variable for tests.
var stallTimeout = 15 * time.Second

// StallSettings is the `stall_check` config as the agent uses it.
type StallSettings struct {
	Enabled    bool
	MaxRetries int // extra turns per user prompt
}

// StallEvent says the stall check found the turn stalled and the agent
// goes on with one more turn. Reason is the classifier's sentence.
type StallEvent struct{ Reason string }

// stallEligible says whether the check may run now, before its own cost is
// paid: it is on, there is a user and nothing is being waited for.
func (a *Agent) stallEligible(ctx context.Context, done int) bool {
	switch {
	case !a.Stall.Enabled, done >= a.Stall.MaxRetries:
		return false
	case ctx.Err() != nil, a.Plan, a.inbox != nil, a.asking.Load() > 0:
		return false
	case a.Jobs != nil && a.Jobs.Running() > 0:
		return false
	case a.Runner != nil && (a.Runner.Busy() || a.Runner.Pending() > 0):
		return false
	}
	return true
}

// stalled asks the classifier whether the turn that just ended stalled. On
// true it stores the harness note, tells the consumer and returns true: the
// loop runs one more request. Every failure is "not stalled".
func (a *Agent) stalled(ctx context.Context, out chan<- Event, done int) bool {
	if !a.stallEligible(ctx, done) {
		return false
	}
	p, model := a.Provider, a.Model
	if a.StallModel != nil {
		if sp, sm := a.StallModel(); sp != nil {
			p, model = sp, sm
		}
	}
	if p == nil {
		return false
	}
	rctx, cancel := context.WithTimeout(usage.WithKind(usage.WithMeta(ctx, a.UsageMeta("stall")()), "stall"), stallTimeout)
	defer cancel()
	tail := stallTail(a.Session.View())
	req := provider.Request{Model: model, Messages: []provider.Message{
		{Role: provider.System, Content: prompts.Stall()},
		{Role: provider.User, Content: "Here is the end of the conversation:\n\n" + compact.Wrap(compact.TagMessage, tail) + "\n\nReply with only the JSON object."},
	}}
	reply, err := stallAsk(rctx, p, req)
	if ctx.Err() != nil {
		return false // interrupted meanwhile: no verdict, no note
	}
	if err != nil {
		a.stallNote("stall check failed: " + oneLineErr(err))
		return false
	}
	stalled, reason, ok := parseStall(reply)
	if !ok {
		a.stallNote("stall check: the reply was not the expected JSON; the turn ends")
		return false
	}
	if !stalled {
		return false
	}
	if err := a.add(provider.Message{Role: provider.User, Content: compact.StallNote(reason)}); err != nil {
		return false
	}
	return a.emit(ctx, out, StallEvent{Reason: oneLineText(reason)})
}

func (a *Agent) stallNote(s string) {
	if a.StallNote != nil {
		a.StallNote(s)
	}
}

func oneLineText(s string) string { return strings.Join(strings.Fields(s), " ") }

func oneLineErr(err error) string {
	if err == context.DeadlineExceeded {
		return "timed out"
	}
	return oneLineText(provider.Reason(err))
}

// stallAsk sends req and returns the whole reply text.
func stallAsk(ctx context.Context, p provider.Provider, req provider.Request) (string, error) {
	ch, err := p.Stream(ctx, req)
	if err != nil {
		return "", err
	}
	var reply strings.Builder
	for {
		select {
		case <-ctx.Done():
			go func() {
				for range ch {
				}
			}()
			return "", ctx.Err()
		case e, ok := <-ch:
			if !ok {
				return reply.String(), nil
			}
			switch e.Kind {
			case provider.TextDelta:
				reply.WriteString(e.Text)
			case provider.Done:
				if e.Err != nil {
					go func() {
						for range ch {
						}
					}()
					return "", e.Err
				}
			}
		}
	}
}

// parseStall reads the verdict leniently: thinking blocks are dropped and
// the first {...} object that has a boolean "stalled" counts, whatever
// surrounds it.
func parseStall(reply string) (stalled bool, reason string, ok bool) {
	s := titleThinkRe.ReplaceAllString(reply, "")
	for i := 0; i < len(s); i++ {
		if s[i] != '{' {
			continue
		}
		var v struct {
			Stalled *bool  `json:"stalled"`
			Reason  string `json:"reason"`
		}
		if err := json.NewDecoder(strings.NewReader(s[i:])).Decode(&v); err == nil && v.Stalled != nil {
			return *v.Stalled, strings.TrimSpace(v.Reason), true
		}
	}
	return false, "", false
}

// stallTail is the end of the conversation as text for the classifier: the
// last 6 messages, a tool call as name(first 80 characters of its
// arguments), a tool result as its first line, all of it at most 6000
// characters (the newest are kept).
func stallTail(msgs []provider.Message) string {
	if len(msgs) > stallTailMessages {
		msgs = msgs[len(msgs)-stallTailMessages:]
	}
	var lines []string
	for _, m := range msgs {
		switch m.Role {
		case provider.ToolRole:
			first, _, _ := strings.Cut(strings.TrimSpace(m.Content), "\n")
			lines = append(lines, "tool result: "+first)
		case provider.Assistant:
			if strings.TrimSpace(m.Content) != "" {
				lines = append(lines, "assistant: "+strings.TrimSpace(m.Content))
			}
			for _, c := range m.ToolCalls {
				lines = append(lines, fmt.Sprintf("assistant called: %s(%s)", c.Name, cutRunes(c.Args, stallCallArgs)))
			}
		default:
			lines = append(lines, string(m.Role)+": "+strings.TrimSpace(m.Content))
		}
	}
	s := strings.Join(lines, "\n")
	if utf8.RuneCountInString(s) > stallTailRunes {
		r := []rune(s)
		s = string(r[len(r)-stallTailRunes:])
	}
	return s
}

func cutRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
