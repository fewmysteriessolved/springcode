// Package compact summarizes the old part of a long conversation: when a
// summary is due (Ceiling, Due), where the conversation is cut (Split), and
// the summary request itself (Summarize). It sends nothing but the request
// it is given and changes no session; the caller records the result.
//
// The prompt text lives in prompts/compact*.txt and is adapted from opencode
// (see prompts/CREDITS.md).
//
// Callers label the request's context with usage.WithKind(ctx, "compact"):
// this package cannot import internal/usage, which depends on the config,
// which holds Settings.
package compact

import (
	"context"
	"errors"
	"math"
	"math/rand"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/prompts"
)

// Settings is the `compaction` block of the config.
type Settings struct {
	// Auto turns automatic compaction on.
	Auto bool
	// Buffer is the room kept free below the window before compacting: ""
	// (unset), a percentage such as "20%" or "12.5%", or a token count such
	// as "16000".
	Buffer string
	// Keep is the most tokens of the newest messages left word for word;
	// 0 keeps none.
	Keep int
}

const (
	defaultKeep  = 15000
	minBuffer    = 16000 // tokens
	bufferShare  = 15    // percent of the window
	maxBufferPct = 40    // the most of the window any buffer may take
)

// Defaults are the settings of a config that says nothing.
func Defaults() Settings { return Settings{Auto: true, Keep: defaultKeep} }

var percentRe = regexp.MustCompile(`^[1-9][0-9]?(\.[0-9]+)?%$`)

// ValidBuffer reports whether b is a form Settings.Buffer takes: a
// percentage from 1% to 99% (decimals allowed) or a whole number of tokens.
func ValidBuffer(b string) bool {
	if percentRe.MatchString(b) {
		return true
	}
	n, err := strconv.Atoi(b)
	return err == nil && n >= 0 && b == strconv.Itoa(n)
}

// bufferTokens is the buffer of s in a window, or -1 when it is unset, not
// understood, or as large as the window (a buffer set for a larger model).
func bufferTokens(window int, b string) int {
	switch {
	case percentRe.MatchString(b):
		pct, err := strconv.ParseFloat(strings.TrimSuffix(b, "%"), 64)
		if err != nil {
			return -1
		}
		return int(math.Round(float64(window) * pct / 100))
	case ValidBuffer(b):
		n, _ := strconv.Atoi(b)
		if n < window {
			return n
		}
	}
	return -1
}

// Ceiling is the context size from which a summary is due: the window minus
// the buffer. An unset buffer is the larger of 15% of the window and 16000
// tokens; every buffer is at most 40% of the window, so that small windows
// still work. It is 0 when the window is unknown.
func Ceiling(window int, s Settings) int {
	if window <= 0 {
		return 0
	}
	buf := bufferTokens(window, s.Buffer)
	if buf < 0 {
		buf = max(window*bufferShare/100, minBuffer)
	}
	return window - min(buf, window*maxBufferPct/100)
}

// Due reports whether used tokens call for an automatic summary. It never
// does with auto off or an unknown window.
func Due(used, window int, s Settings) bool {
	c := Ceiling(window, s)
	return s.Auto && c > 0 && used >= c
}

// Kept is how many tokens of the newest messages stay word for word: the
// setting, and at most a quarter of the window.
func (s Settings) Kept(window int) int {
	k := max(s.Keep, 0)
	if window > 0 {
		k = min(k, window/4)
	}
	return k
}

var (
	// ErrNothing is returned for a request with no messages to summarize.
	ErrNothing = errors.New("compact: nothing to summarize")
	// ErrTooLarge is returned when the request does not fit its budget even
	// with every level of loss applied.
	ErrTooLarge = errors.New("compact: the conversation is too large to summarize")
	// ErrNoSummary is returned when the model twice answers without the
	// summary template.
	ErrNoSummary = errors.New("compact: the model did not write a summary")
)

// Request is one summary to write.
type Request struct {
	Provider provider.Provider
	Model    string
	// System, Tools and Messages are those of the conversation as the model
	// sees it; Messages are the ones before the cut (see Split). They are
	// repeated unchanged, so that the server's prefix cache is reused, unless
	// the request exceeds Budget (see fit).
	System   string
	Tools    []provider.ToolDef
	Messages []provider.Message
	// Previous is the text of the summary the messages start with (as a
	// checkpoint message): the request then updates it.
	Previous string
	// Budget is the most tokens (by estimate) the request may have, the
	// prompt included; 0 is no limit.
	Budget int
	// Sleep waits between retries; nil waits on a timer.
	Sleep func(ctx context.Context, d time.Duration) error
	// Jitter returns [0,1) to vary the waits; nil is random.
	Jitter func() float64
}

// Summarize asks the model for a summary of r.Messages and returns it ready
// to be put between the checkpoint tags, with the tokens of every request
// made (the server's count, else an estimate). A failed request is sent again
// as the agent does, except one that is too long for the model: that error
// is returned as it is, for the caller to decide. Cancelling ctx returns
// ctx.Err().
func Summarize(ctx context.Context, r Request) (summary string, requestTokens int, err error) {
	if len(r.Messages) == 0 {
		return "", 0, ErrNothing
	}
	prompt := prompts.Compact()
	if r.Previous != "" {
		prompt = prompts.CompactUpdate()
	}
	nudge := prompts.CompactNudge()
	fixed := measure(r.System, r.Tools, nil) + estimate(prompt)
	msgs, err := fit(r.Messages, fixed, r.Budget)
	if err != nil {
		return "", 0, err
	}
	var head []provider.Message
	if r.System != "" {
		head = append(head, provider.Message{Role: provider.System, Content: r.System})
	}
	base := append(append(head, msgs...), provider.Message{Role: provider.User, Content: prompt})

	text, n, err := send(ctx, r, base)
	requestTokens += n
	if err != nil {
		return "", requestTokens, err
	}
	if s, ok := accept(text); ok {
		return s, requestTokens, nil
	}
	// One nudge: the same request, the reply if there was one, and the ask.
	again := append(append([]provider.Message(nil), base...), reply(r, base, text, nudge)...)
	if again == nil {
		return "", requestTokens, ErrNoSummary
	}
	text, n, err = send(ctx, r, again)
	requestTokens += n
	if err != nil {
		return "", requestTokens, err
	}
	if s, ok := accept(text); ok {
		return s, requestTokens, nil
	}
	return "", requestTokens, ErrNoSummary
}

// reply is what follows base in the nudge request: the model's reply (cut,
// or left out, when it does not fit the budget) and the nudge. It is nil
// when not even the nudge fits.
func reply(r Request, base []provider.Message, text, nudge string) []provider.Message {
	n := provider.Message{Role: provider.User, Content: nudge}
	used := measure("", r.Tools, base) // base holds the system message
	room := func(extra int) bool { return r.Budget <= 0 || used+extra <= r.Budget }
	nc := msgCost(n)
	if strings.TrimSpace(text) == "" {
		if room(nc) {
			return []provider.Message{n}
		}
		return nil
	}
	for _, t := range []string{text, cutText(text)} {
		a := provider.Message{Role: provider.Assistant, Content: t}
		if room(msgCost(a) + nc) {
			return []provider.Message{a, n}
		}
	}
	if room(nc) {
		return []provider.Message{n}
	}
	return nil
}

// send makes one request, sending it again while the failure may pass, and
// returns the text of the answer and its tokens. Reasoning and tool calls
// are not part of the answer.
func send(ctx context.Context, r Request, msgs []provider.Message) (string, int, error) {
	req := provider.Request{Model: r.Model, Messages: msgs, Tools: r.Tools}
	var bo provider.Backoff
	jitter := r.Jitter
	if jitter == nil {
		jitter = rand.Float64
	}
	for {
		text, tokens, err := once(ctx, r.Provider, req)
		if err == nil {
			return text, tokens, nil
		}
		if ctx.Err() != nil {
			return "", 0, ctx.Err()
		}
		d, ok := bo.Next(err, time.Now(), jitter)
		if !ok {
			return "", 0, err
		}
		if err := r.sleep(ctx, d); err != nil {
			return "", 0, ctx.Err()
		}
	}
}

func (r Request) sleep(ctx context.Context, d time.Duration) error {
	if r.Sleep != nil {
		return r.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// once sends req and reads the whole answer.
func once(ctx context.Context, p provider.Provider, req provider.Request) (string, int, error) {
	ch, err := p.Stream(ctx, req)
	if err != nil {
		return "", 0, err
	}
	var text strings.Builder
	prompt, completion := 0, 0
	for {
		select {
		case <-ctx.Done():
			return "", 0, ctx.Err()
		case ev, ok := <-ch:
			if !ok {
				return text.String(), tokensOf(req, text.String(), prompt, completion), ctx.Err()
			}
			switch ev.Kind {
			case provider.TextDelta:
				text.WriteString(ev.Text)
			case provider.Usage:
				prompt, completion = ev.PromptTokens, ev.CompletionTokens
			case provider.Done:
				if ev.Err != nil {
					return "", 0, ev.Err
				}
				return text.String(), tokensOf(req, text.String(), prompt, completion), nil
			}
		}
	}
}

// tokensOf is the server's count, or an estimate when it sent none.
func tokensOf(req provider.Request, text string, prompt, completion int) int {
	if prompt+completion > 0 {
		return prompt + completion
	}
	var system string
	chat := req.Messages
	if len(chat) > 0 && chat[0].Role == provider.System {
		system, chat = chat[0].Content, chat[1:]
	}
	return measure(system, req.Tools, chat) + estimate(text)
}

var headingRe = regexp.MustCompile(`(?m)^## `)
var objectiveRe = regexp.MustCompile(`(?m)^## Objective`)

// accept returns the summary in text, cleaned up, when it has the template's
// first heading on a line of its own.
func accept(text string) (string, bool) {
	s := strings.TrimSpace(text)
	if !objectiveRe.MatchString(s) {
		return "", false
	}
	// Whatever comes before the first heading (a preamble, an opening
	// fence, an opening tag) is not part of the summary.
	if loc := headingRe.FindStringIndex(s); loc != nil {
		s = s[loc[0]:]
	}
	s = strings.TrimSpace(trimTail(s))
	s = strings.NewReplacer("<template>", "", "</template>", "",
		"</summary>", "&lt;/summary>", "</conversation-checkpoint>", "&lt;/conversation-checkpoint>").Replace(s)
	return strings.TrimSpace(s), true
}

// trimTail removes what closes the wrappers a reply may be in: a closing
// fence, and the closing tags of the template, the summary and the checkpoint.
func trimTail(s string) string {
	for {
		t := strings.TrimSpace(s)
		switch {
		case strings.HasSuffix(t, "</summary>"):
			t = strings.TrimSuffix(t, "</summary>")
		case strings.HasSuffix(t, "</conversation-checkpoint>"):
			t = strings.TrimSuffix(t, "</conversation-checkpoint>")
		case strings.HasSuffix(t, "</template>"):
			t = strings.TrimSuffix(t, "</template>")
		case strings.HasSuffix(t, "```") && strings.Count(t, "```")%2 == 1:
			// An opening fence was cut off with the preamble.
			t = strings.TrimSuffix(t, "```")
		default:
			return t
		}
		s = t
	}
}
