package compact

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/prompts"
)

func conv() []provider.Message {
	return []provider.Message{
		user("fix the failing test"),
		calls("let me look", call("c1", `{"path":"a.go"}`)),
		result("c1", "package a"),
		asst("found it"),
		user("and the other one"),
	}
}

func TestSummarizePrefix(t *testing.T) {
	m := &mock{steps: []step{say(goodSummary, 0, 0)}}
	msgs := conv()
	sum, _, err := Summarize(context.Background(), Request{Provider: m, Model: "m1", System: "be helpful",
		Tools: tools(), Messages: msgs})
	if err != nil {
		t.Fatal(err)
	}
	if sum != goodSummary {
		t.Errorf("summary %q", sum)
	}
	if len(m.reqs) != 1 {
		t.Fatalf("%d requests", len(m.reqs))
	}
	req := m.reqs[0]
	if req.Model != "m1" || req.Temperature != nil {
		t.Errorf("model %q, temperature %v", req.Model, req.Temperature)
	}
	if !reflect.DeepEqual(req.Tools, tools()) {
		t.Errorf("tools changed: %+v", req.Tools)
	}
	want := append([]provider.Message{{Role: provider.System, Content: "be helpful"}}, msgs...)
	if got := req.Messages[:len(req.Messages)-1]; !reflect.DeepEqual(got, want) {
		t.Errorf("the prefix is not the same:\n got %+v\nwant %+v", got, want)
	}
	last := req.Messages[len(req.Messages)-1]
	if last.Role != provider.User || last.Content != prompts.Compact() {
		t.Errorf("the last message is %+v", last)
	}
	// The user message before the prompt stays its own message.
	if req.Messages[len(req.Messages)-2].Role != provider.User {
		t.Error("expected the conversation to end with a user message here")
	}
}

func TestUpdatePrompt(t *testing.T) {
	m := &mock{steps: []step{say(goodSummary, 0, 0)}}
	msgs := append([]provider.Message{checkpoint("## Objective\n- old")}, conv()...)
	if _, _, err := Summarize(context.Background(), Request{Provider: m, Model: "m", System: "s",
		Messages: msgs, Previous: "## Objective\n- old"}); err != nil {
		t.Fatal(err)
	}
	req := m.reqs[0]
	if got := req.Messages[len(req.Messages)-1].Content; got != prompts.CompactUpdate() {
		t.Errorf("not the update prompt: %q", got)
	}
	if !reflect.DeepEqual(req.Messages[1], msgs[0]) {
		t.Error("the checkpoint message must stay in the prefix as it is")
	}
	if prompts.Compact() == prompts.CompactUpdate() {
		t.Error("the two prompts must differ")
	}
}

func TestPromptFiles(t *testing.T) {
	for name, p := range map[string]string{"first": prompts.Compact(), "update": prompts.CompactUpdate()} {
		for _, want := range []string{"## Objective", "## Requirements", "## Decisions", "## Work State", "### Completed",
			"## Next Move", "## Relevant Files", "## Important Context", "Rules:", "Do not continue the task or call tools."} {
			if !strings.Contains(p, want) {
				t.Errorf("%s prompt lacks %q", name, want)
			}
		}
	}
	if !strings.Contains(prompts.CompactNudge(), "did not fill in the required summary template") {
		t.Error(prompts.CompactNudge())
	}
	tpl := func(p string) string {
		a, b := strings.Index(p, "<template>"), strings.Index(p, "</template>")
		return p[a : b+len("</template>")]
	}
	if tpl(prompts.Compact()) != tpl(prompts.CompactUpdate()) {
		t.Error("the template differs between the prompts")
	}
}

func TestSummarizeNoMessages(t *testing.T) {
	m := &mock{}
	if _, _, err := Summarize(context.Background(), Request{Provider: m, Model: "m"}); !errors.Is(err, ErrNothing) {
		t.Errorf("got %v", err)
	}
	if len(m.reqs) != 0 {
		t.Error("nothing should be sent")
	}
}

func TestNudge(t *testing.T) {
	m := &mock{steps: []step{say("Sure! Here is a quick recap, no template.", 100, 10), say(goodSummary, 120, 20)}}
	sum, tok, err := Summarize(context.Background(), Request{Provider: m, Model: "m", System: "s", Messages: conv()})
	if err != nil {
		t.Fatal(err)
	}
	if sum != goodSummary {
		t.Errorf("summary %q", sum)
	}
	if tok != 100+10+120+20 {
		t.Errorf("requestTokens %d", tok)
	}
	if len(m.reqs) != 2 {
		t.Fatalf("%d requests", len(m.reqs))
	}
	a, b := m.reqs[0].Messages, m.reqs[1].Messages
	if !reflect.DeepEqual(b[:len(a)], a) {
		t.Error("the nudge request must repeat the first one")
	}
	if len(b) != len(a)+2 {
		t.Fatalf("%d messages after %d", len(b), len(a))
	}
	if r := b[len(a)]; r.Role != provider.Assistant || r.Content != "Sure! Here is a quick recap, no template." {
		t.Errorf("reply %+v", r)
	}
	if n := b[len(a)+1]; n.Role != provider.User || n.Content != prompts.CompactNudge() {
		t.Errorf("nudge %+v", n)
	}
}

func TestNudgeAfterToolCallOrNothing(t *testing.T) {
	for name, first := range map[string]step{
		"tool call": {events: []provider.Event{{Kind: provider.ToolCallDone, Call: call("x", "{}")}, {Kind: provider.Done}}},
		"empty":     {events: []provider.Event{{Kind: provider.Done}}},
		"reasoning": {events: []provider.Event{{Kind: provider.ReasoningDelta, Text: "## Objective"}, {Kind: provider.Done}}},
		"spaces":    say("   \n ", 0, 0),
	} {
		t.Run(name, func(t *testing.T) {
			m := &mock{steps: []step{first, say(goodSummary, 0, 0)}}
			sum, _, err := Summarize(context.Background(), Request{Provider: m, Model: "m", Messages: conv()})
			if err != nil || sum != goodSummary {
				t.Fatalf("%q, %v", sum, err)
			}
			a, b := m.reqs[0].Messages, m.reqs[1].Messages
			if len(b) != len(a)+1 || b[len(a)].Content != prompts.CompactNudge() {
				t.Errorf("without an answer text the nudge follows the prompt directly: %d vs %d messages", len(b), len(a))
			}
		})
	}
}

func TestNudgeFails(t *testing.T) {
	m := &mock{steps: []step{say("no", 5, 1), say("still no", 6, 2), say(goodSummary, 0, 0)}}
	sum, tok, err := Summarize(context.Background(), Request{Provider: m, Model: "m", Messages: conv()})
	if !errors.Is(err, ErrNoSummary) || sum != "" {
		t.Fatalf("%q, %v", sum, err)
	}
	if len(m.reqs) != 2 {
		t.Errorf("%d requests: exactly one nudge", len(m.reqs))
	}
	if tok != 5+1+6+2 {
		t.Errorf("tokens %d are still counted", tok)
	}
}

func TestAcceptedReply(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"plain", goodSummary, goodSummary},
		{"padding", "\n\n  " + goodSummary + "\n\n", goodSummary},
		{"preamble", "Here is the summary:\n\n" + goodSummary, goodSummary},
		{"fence", "```markdown\n" + goodSummary + "\n```", goodSummary},
		{"fence and preamble", "Sure.\n```\n" + goodSummary + "\n```\n", goodSummary},
		{"summary tags", "<summary>\n" + goodSummary + "\n</summary>", goodSummary},
		{"checkpoint tags", "<conversation-checkpoint>\n<summary>\n" + goodSummary + "\n</summary>\n</conversation-checkpoint>", goodSummary},
		{"template tags", "<template>\n" + goodSummary + "\n</template>", goodSummary},
		{"closing tag inside", "## Objective\n- do </summary> things\n- and </conversation-checkpoint> too",
			"## Objective\n- do &lt;/summary> things\n- and &lt;/conversation-checkpoint> too"},
		{"inner code fence is kept", "## Objective\n- x\n\n## Important Context\n```go\nfmt.Println()\n```", "## Objective\n- x\n\n## Important Context\n```go\nfmt.Println()\n```"},
		{"the last objective heading wins", "## Objective\n- the template\n\n## Objective\n- real", "## Objective\n- real"},
		{"closed think block", "<think>plan\n## Objective\nfake</think>\n## Objective\n- real", "## Objective\n- real"},
		{"unclosed think block", "<think>blah blah\n## Objective\n- real", "## Objective\n- real"},
		{"template tags inside are kept", "## Objective\n- x\n\n```vue\n<template>\n  <div/>\n</template>\n```", "## Objective\n- x\n\n```vue\n<template>\n  <div/>\n</template>\n```"},
		{"no tag is made by removing one", "## Objective\n- a </sum<template>mary> b", "## Objective\n- a </sum<template>mary> b"},
		{"case, spaces, attributes", "## Objective\n- </SUMMARY> and < / Conversation-Checkpoint x=1> and <Summary id=2> and <conversation-checkpoint>",
			"## Objective\n- &lt;/SUMMARY> and &lt; / Conversation-Checkpoint x=1> and &lt;Summary id=2> and &lt;conversation-checkpoint>"},
		{"a closing tag not alone on its line is escaped, not trimmed", "## Objective\n- x </summary>", "## Objective\n- x &lt;/summary>"},
		{"a fence in the middle of a line is kept", "## Objective\n- see ```x```", "## Objective\n- see ```x```"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := &mock{steps: []step{say(c.in, 0, 0)}}
			sum, _, err := Summarize(context.Background(), Request{Provider: m, Model: "m", Messages: conv()})
			if err != nil || sum != c.want {
				t.Errorf("got %q, %v; want %q", sum, err, c.want)
			}
		})
	}
	for _, in := range []string{"Objective: x", "# Objective\n- x", "text ## Objective", "### Objective\n- x"} {
		m := &mock{steps: []step{say(in, 0, 0), say(in, 0, 0)}}
		if _, _, err := Summarize(context.Background(), Request{Provider: m, Model: "m", Messages: conv()}); !errors.Is(err, ErrNoSummary) {
			t.Errorf("%q accepted", in)
		}
	}
}

func TestRequestTokensEstimated(t *testing.T) {
	m := &mock{steps: []step{say(goodSummary, 0, 0)}}
	_, tok, err := Summarize(context.Background(), Request{Provider: m, Model: "m", System: "s", Tools: tools(), Messages: conv()})
	if err != nil {
		t.Fatal(err)
	}
	if tok <= len(goodSummary)/4 {
		t.Errorf("estimate %d should include the request", tok)
	}
}

func TestSummarizeRetries(t *testing.T) {
	retry := &provider.Error{Class: provider.Retryable, Msg: "HTTP 503: busy", Status: 503}
	var slept []time.Duration
	r := Request{Model: "m", Messages: conv(), Jitter: func() float64 { return 0.5 }, Sleep: func(ctx context.Context, d time.Duration) error {
		slept = append(slept, d)
		return nil
	}}
	// A failure at the start, one in the stream with text already sent, then the answer.
	partial := step{events: []provider.Event{{Kind: provider.TextDelta, Text: "## Obj"}, {Kind: provider.Done, Err: retry}}}
	m := &mock{steps: []step{{err: retry}, partial, say(goodSummary, 10, 5)}}
	r.Provider = m
	sum, tok, err := Summarize(context.Background(), r)
	if err != nil || sum != goodSummary {
		t.Fatalf("%q, %v", sum, err)
	}
	if len(m.reqs) != 3 || len(slept) != 2 || slept[0] != 2*time.Second || slept[1] != 4*time.Second {
		t.Errorf("requests %d, sleeps %v", len(m.reqs), slept)
	}
	// The answer's 15 and the failed attempt that streamed text without usage, estimated.
	failed := measure("", nil, append(conv(), provider.Message{Role: provider.User, Content: prompts.Compact()})) + estimate("## Obj")
	if tok != 15+failed {
		t.Errorf("tokens %d, want %d", tok, 15+failed)
	}
	for i := 1; i < 3; i++ {
		if !reflect.DeepEqual(m.reqs[i], m.reqs[0]) {
			t.Error("a retry sends the same request")
		}
	}
}

func TestSummarizeErrors(t *testing.T) {
	over := &provider.Error{Class: provider.Overflow, Msg: "HTTP 400: context length exceeded", Status: 400}
	fatal := &provider.Error{Class: provider.Fatal, Msg: "HTTP 401: bad key", Status: 401}
	for name, c := range map[string]struct {
		st   step
		want error
	}{
		"overflow at start":  {step{err: over}, over},
		"overflow in stream": {failing(over), over},
		"fatal":              {step{err: fatal}, fatal},
	} {
		t.Run(name, func(t *testing.T) {
			m := &mock{steps: []step{c.st, say(goodSummary, 0, 0)}}
			_, _, err := Summarize(context.Background(), Request{Provider: m, Model: "m", Messages: conv(),
				Sleep: func(context.Context, time.Duration) error { t.Error("no waiting"); return nil }})
			if err != c.want {
				t.Errorf("got %v", err)
			}
			if len(m.reqs) != 1 {
				t.Errorf("%d requests", len(m.reqs))
			}
		})
	}
	t.Run("retries run out", func(t *testing.T) {
		retry := &provider.Error{Class: provider.Retryable, Msg: "HTTP 503", Status: 503}
		m := &mock{}
		for i := 0; i < 20; i++ {
			m.steps = append(m.steps, step{err: retry})
		}
		n := 0
		_, _, err := Summarize(context.Background(), Request{Provider: m, Model: "m", Messages: conv(),
			Sleep: func(context.Context, time.Duration) error { n++; return nil }})
		if err != retry || len(m.reqs) != 11 || n != 10 {
			t.Errorf("%v after %d requests and %d sleeps", err, len(m.reqs), n)
		}
	})
	t.Run("cancel while waiting", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		retry := &provider.Error{Class: provider.Retryable, Msg: "HTTP 503", Status: 503}
		m := &mock{steps: []step{{err: retry}, say(goodSummary, 0, 0)}}
		_, _, err := Summarize(ctx, Request{Provider: m, Model: "m", Messages: conv(),
			Sleep: func(ctx context.Context, d time.Duration) error { cancel(); return ctx.Err() }})
		if !errors.Is(err, context.Canceled) {
			t.Errorf("got %v", err)
		}
	})
	t.Run("cancelled before", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		m := &mock{steps: []step{say(goodSummary, 0, 0)}}
		_, _, err := Summarize(ctx, Request{Provider: m, Model: "m", Messages: conv()})
		if !errors.Is(err, context.Canceled) {
			t.Errorf("got %v", err)
		}
	})
}

// hang never answers: it cancels the context and leaves the stream open.
type hang struct{ cancel context.CancelFunc }

func (h hang) Stream(ctx context.Context, req provider.Request) (<-chan provider.Event, error) {
	h.cancel()
	return make(chan provider.Event), nil
}

func TestSummarizeCancelMidStream(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	_, _, err := Summarize(ctx, Request{Provider: hang{cancel}, Model: "m", Messages: conv()})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
}

func TestFailedAttemptWithUsageCounts(t *testing.T) {
	retry := &provider.Error{Class: provider.Retryable, Msg: "HTTP 503", Status: 503}
	failed := step{events: []provider.Event{{Kind: provider.Usage, PromptTokens: 7, CompletionTokens: 3}, {Kind: provider.Done, Err: retry}}}
	m := &mock{steps: []step{failed, say(goodSummary, 10, 5)}}
	_, tok, err := Summarize(context.Background(), Request{Provider: m, Model: "m", Messages: conv(), Sleep: noSleep})
	if err != nil || tok != 25 {
		t.Errorf("%d, %v", tok, err)
	}
	// An error that ends the request still reports what was spent.
	fatal := &provider.Error{Class: provider.Fatal, Msg: "HTTP 400", Status: 400}
	m = &mock{steps: []step{{events: []provider.Event{{Kind: provider.Usage, PromptTokens: 4, CompletionTokens: 1}, {Kind: provider.Done, Err: fatal}}}}}
	if _, tok, err := Summarize(context.Background(), Request{Provider: m, Model: "m", Messages: conv()}); err != fatal || tok != 5 {
		t.Errorf("%d, %v", tok, err)
	}
}

func TestSleepErrorIsReturned(t *testing.T) {
	retry := &provider.Error{Class: provider.Retryable, Msg: "HTTP 503", Status: 503}
	boom := errors.New("sleep broke")
	m := &mock{steps: []step{{err: retry}, say(goodSummary, 0, 0)}}
	_, _, err := Summarize(context.Background(), Request{Provider: m, Model: "m", Messages: conv(),
		Sleep: func(context.Context, time.Duration) error { return boom }})
	if err != boom {
		t.Errorf("got %v", err)
	}
}

func TestNudgeAlwaysFits(t *testing.T) {
	nudgeCost := estimate(prompts.CompactNudge())
	base := measure("s", nil, append(conv(), provider.Message{Role: provider.User, Content: prompts.Compact()}))
	huge := strings.Repeat("no template here ", 20000) // 320k characters
	budget := base + nudgeCost + 2100
	m := &mock{steps: []step{say(huge, 0, 0), say(goodSummary, 0, 0)}}
	sum, _, err := Summarize(context.Background(), Request{Provider: m, Model: "m", System: "s", Messages: conv(), Budget: budget})
	if err != nil || sum != goodSummary {
		t.Fatalf("%q, %v", sum, err)
	}
	for i, req := range m.reqs {
		if c := measure("", nil, req.Messages); c > budget {
			t.Errorf("request %d has %d tokens, budget %d", i, c, budget)
		}
	}
	b := m.reqs[1].Messages
	if r := b[len(b)-2]; r.Role != provider.Assistant || !strings.Contains(r.Content, "characters cut") {
		t.Errorf("the reply is repeated cut to 2000 characters: %.60q", r.Content)
	}
	if b[len(b)-1].Content != prompts.CompactNudge() {
		t.Error("the nudge must be sent")
	}
}

func TestNudgeWithoutRoom(t *testing.T) {
	// The request just fits; there is no room for the reply and the nudge.
	base := measure("", nil, append(conv(), provider.Message{Role: provider.User, Content: prompts.Compact()}))
	for name, first := range map[string]step{"text": say("no template", 0, 0), "tool call": {events: []provider.Event{{Kind: provider.ToolCallDone, Call: call("x", "{}")}, {Kind: provider.Done}}}} {
		t.Run(name, func(t *testing.T) {
			m := &mock{steps: []step{first, say(goodSummary, 0, 0)}}
			_, _, err := Summarize(context.Background(), Request{Provider: m, Model: "m", Messages: conv(), Budget: base})
			if !errors.Is(err, ErrNoSummary) || len(m.reqs) != 1 {
				t.Errorf("%v after %d requests: the first request must not be sent again without the nudge", err, len(m.reqs))
			}
		})
	}
}

func TestReserveIsNudgePlus500(t *testing.T) {
	// P25: the first request leaves room for the nudge and 500 tokens.
	nudgeCost := estimate(prompts.CompactNudge())
	base := measure("s", nil, append(conv(), provider.Message{Role: provider.User, Content: prompts.Compact()}))
	budget := base + nudgeCost + 500
	m := &mock{steps: []step{say("no template", 0, 0), say(goodSummary, 0, 0)}}
	_, _, err := Summarize(context.Background(), Request{Provider: m, Model: "m", System: "s", Messages: conv(), Budget: budget})
	if err != nil || len(m.reqs) != 2 {
		t.Fatalf("%v after %d requests", err, len(m.reqs))
	}
}

func TestReplyCutToRoomLeft(t *testing.T) {
	nudgeCost := estimate(prompts.CompactNudge())
	base := measure("s", nil, append(conv(), provider.Message{Role: provider.User, Content: prompts.Compact()}))
	budget := base + nudgeCost + 100 // room for a reply of 100 tokens
	huge := strings.Repeat("no template here ", 2000)
	m := &mock{steps: []step{say(huge, 0, 0), say(goodSummary, 0, 0)}}
	sum, _, err := Summarize(context.Background(), Request{Provider: m, Model: "m", System: "s", Messages: conv(), Budget: budget})
	if err != nil || sum != goodSummary {
		t.Fatalf("%q, %v", sum, err)
	}
	if c := measure("s", nil, m.reqs[1].Messages[1:]); c > budget {
		t.Errorf("the nudge request has %d tokens, budget %d", c, budget)
	}
	b := m.reqs[1].Messages
	if r := b[len(b)-2]; r.Role != provider.Assistant || estimate(r.Content) > 100 {
		t.Errorf("reply %d tokens: %.60q", estimate(r.Content), r.Content)
	}
}
