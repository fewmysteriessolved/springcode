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
	"unicode/utf8"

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

// Request is one summary to write. The caller passes the conversation as the
// agent sends it: System is the full system text (instructions included),
// Tools are the ones of the turn, and ctx carries usage.WithKind(ctx,
// "compact"), so that the request is counted. Split decides Messages; when
// it says ok is false there is nothing to summarize and the caller stops.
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
	// The nudge request must fit too: room is kept for the nudge and for the
	// reply it repeats. When even that cannot be had, the first request is
	// made to fit alone and a failed answer ends in ErrNoSummary.
	var msgs []provider.Message
	if r.Budget > 0 {
		reserve := msgCost(provider.Message{Role: provider.User, Content: nudge}) + replyReserve
		msgs, err = fit(r.Messages, fixed, max(r.Budget-reserve, 1))
		if err == ErrTooLarge {
			msgs, err = fit(r.Messages, fixed, r.Budget)
		}
	} else {
		msgs, err = fit(r.Messages, fixed, 0)
	}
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
	extra := reply(r, base, text, nudge)
	if extra == nil {
		return "", requestTokens, ErrNoSummary
	}
	again := append(append([]provider.Message(nil), base...), extra...)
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

// replyReserve is the room kept, besides the nudge, for the reply the nudge
// request repeats: it is cut to what is left (see reply).
const replyReserve = 500

// reply is what follows base in the nudge request: the model's reply, cut
// to 2000 characters and to the room the budget leaves, and the nudge. It is
// nil when the nudge does not fit the budget.
func reply(r Request, base []provider.Message, text, nudge string) []provider.Message {
	out := []provider.Message{{Role: provider.User, Content: nudge}}
	if strings.TrimSpace(text) != "" {
		cut := cutText(text)
		if r.Budget > 0 {
			room := r.Budget - measure("", r.Tools, base) - groupCost(out)
			cut = cutBytes(cut, max(room, 0)*4)
		}
		if cut != "" {
			out = append([]provider.Message{{Role: provider.Assistant, Content: cut}}, out...)
		}
	}
	if r.Budget > 0 && measure("", r.Tools, base)+groupCost(out) > r.Budget {
		return nil
	}
	return out
}

// send makes one request, sending it again while the failure may pass, and
// returns the text of the answer and the tokens of every attempt, the failed
// ones that reported usage or streamed text included. Reasoning and tool
// calls are not part of the answer.
func send(ctx context.Context, r Request, msgs []provider.Message) (string, int, error) {
	req := provider.Request{Model: r.Model, Messages: msgs, Tools: r.Tools}
	var bo provider.Backoff
	jitter := r.Jitter
	if jitter == nil {
		jitter = rand.Float64
	}
	spent := 0
	for {
		text, tokens, err := once(ctx, r.Provider, req)
		spent += tokens
		if err == nil {
			return text, spent, nil
		}
		if ctx.Err() != nil {
			return "", spent, ctx.Err()
		}
		d, ok := bo.Next(err, time.Now(), jitter)
		if !ok {
			return "", spent, err
		}
		if err := r.sleep(ctx, d); err != nil {
			if ctx.Err() != nil {
				return "", spent, ctx.Err()
			}
			return "", spent, err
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

// once sends req and reads the whole answer. The tokens are returned with an
// error too: what the server reported, or an estimate when text came.
func once(ctx context.Context, p provider.Provider, req provider.Request) (string, int, error) {
	if err := ctx.Err(); err != nil {
		return "", 0, err
	}
	ch, err := p.Stream(ctx, req)
	if err != nil {
		return "", 0, err
	}
	var text strings.Builder
	prompt, completion := 0, 0
	failed := func(err error) (string, int, error) {
		if prompt+completion == 0 && text.Len() == 0 {
			return "", 0, err
		}
		return "", tokensOf(req, text.String(), prompt, completion), err
	}
	for {
		select {
		case <-ctx.Done():
			return failed(ctx.Err())
		case ev, ok := <-ch:
			if !ok {
				if ctx.Err() != nil {
					return failed(ctx.Err())
				}
				return text.String(), tokensOf(req, text.String(), prompt, completion), nil
			}
			switch ev.Kind {
			case provider.TextDelta:
				text.WriteString(ev.Text)
			case provider.Usage:
				prompt, completion = ev.PromptTokens, ev.CompletionTokens
			case provider.Done:
				if ev.Err != nil {
					return failed(ev.Err)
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

var (
	objectiveRe = regexp.MustCompile(`(?m)^## Objective`)
	thinkRe     = regexp.MustCompile(`(?is)<think>.*?</think>`)
	openThinkRe = regexp.MustCompile(`(?i)<think>`)
	tagRe       = regexp.MustCompile(`(?i)<(\s*/?\s*(?:summary|conversation-checkpoint)\b)`)
)

// accept returns the summary in text, cleaned up, when it has the template's
// first heading on a line of its own. The summary starts at the last such
// line (an earlier one may be the template quoted); thinking blocks, an
// unclosed one included, are not part of it; a wrapper tag or a fence alone
// on the last line is dropped; every summary or checkpoint tag left in it is
// escaped, so that it cannot end the checkpoint it is put in. Nothing else
// is changed.
func accept(text string) (string, bool) {
	s := thinkRe.ReplaceAllString(strings.TrimSpace(text), "")
	if loc := openThinkRe.FindStringIndex(s); loc != nil {
		cut := len(s)
		for _, h := range objectiveRe.FindAllStringIndex(s, -1) {
			if h[0] >= loc[1] {
				cut = h[0]
				break
			}
		}
		s = s[:loc[0]] + s[cut:]
	}
	heads := objectiveRe.FindAllStringIndex(s, -1)
	if len(heads) == 0 {
		return "", false
	}
	s = trimTail(s[heads[len(heads)-1][0]:])
	return strings.TrimSpace(escapeTags(s)), true
}

// escapeTags turns the "<" of every summary or checkpoint tag, opening or
// closing, in any case and with spaces or attributes, into "&lt;".
func escapeTags(s string) string { return tagRe.ReplaceAllString(s, "&lt;$1") }

// trimTail removes closing wrapper tags and an unbalanced closing fence
// that stand alone on the last line.
func trimTail(s string) string {
	for {
		s = strings.TrimSpace(s)
		i := strings.LastIndex(s, "\n")
		if i < 0 {
			return s
		}
		last := strings.TrimSpace(s[i+1:])
		switch {
		case strings.EqualFold(last, "</summary>"), strings.EqualFold(last, "</conversation-checkpoint>"), strings.EqualFold(last, "</template>"):
		case last == "```" && fenceLines(s)%2 == 1:
		default:
			return s
		}
		s = s[:i]
	}
}

func fenceLines(s string) int {
	n := 0
	for _, l := range strings.Split(s, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			n++
		}
	}
	return n
}

// cutBytes shortens s to at most n bytes, on a character boundary.
func cutBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
