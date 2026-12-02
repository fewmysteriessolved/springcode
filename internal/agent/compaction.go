package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/compact"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/session"
	"github.com/fewmysteriessolved/springcode/internal/tokens"
	"github.com/fewmysteriessolved/springcode/internal/usage"
)

// ErrNothingToCompact is what Compact returns when no part of the
// conversation can be summarized yet.
var ErrNothingToCompact = errors.New("nothing to compact yet")

// CompactEvent reports a summary of the conversation: Running while it is
// written, then once more, closing it, with the result or Err (a cancel
// included: context.Canceled). Before and After are the size of the
// conversation's prompt before and after, as the server counted it or, when
// Estimated, as springcode estimated; After is always an estimate. Quiet
// failures are reported by the end of the turn instead.
type CompactEvent struct {
	Running       bool
	Before, After int
	Estimated     bool
	Request       int // tokens the summary requests used
	Summary       string
	Err           error
	Auto          bool
	Quiet         bool
}

// overflowFactors are the shares of the rejected size the summaries of an
// overflow may use, one per step.
var overflowFactors = []float64{0.85, 0.7, 0.5, 0.35}

// serverCount is the last prompt the server counted.
type serverCount struct {
	fingerprint [sha256.Size]byte
	sess, model string
	nums        []int // numbers of the messages of that request
	tokens      int   // prompt plus completion
	valid       bool
}

// cstate is what the agent remembers about compaction. It is used from the
// goroutine of the running turn or command, one at a time; mu is for the
// race detector's sake and for the UI reading nothing of it.
type cstate struct {
	mu            sync.Mutex
	server        serverCount
	justCompacted bool // a compaction since the last request
	autoFailed    bool // an automatic one failed since the last message
	floor         int  // size at which the last automatic compaction of this turn was made; 0 none
}

func (a *Agent) window() int {
	if a.Window == nil {
		return 0
	}
	return max(a.Window(), 0)
}

// summarizer is the provider, model and window a summary is asked from.
func (a *Agent) summarizer() (provider.Provider, string, int) {
	if a.Summarizer != nil {
		if p, m := a.Summarizer(); p != nil {
			w := 0
			if a.SummarizerWindow != nil {
				w = a.SummarizerWindow(m)
			}
			if w <= 0 {
				w = a.window()
			}
			return p, m, w
		}
	}
	return a.Provider, a.Model, a.window()
}

// promptFingerprint identifies the content covered by the server count, including
// system instructions and tool schemas, independently of session message numbers.
func promptFingerprint(system string, defs []provider.ToolDef, view []provider.Message) ([sha256.Size]byte, bool) {
	h := sha256.New()
	e := json.NewEncoder(h).Encode(struct {
		System   string
		Tools    []provider.ToolDef
		Messages []provider.Message
	}{system, defs, view})
	var key [sha256.Size]byte
	copy(key[:], h.Sum(nil))
	return key, e == nil
}

// noteServer remembers the server's count for the request just made.
// A request being made also ends the "no two in a row" rule.
func (a *Agent) noteServer(system string, defs []provider.ToolDef, view []provider.Message, nums []int, total int) {
	a.cs.mu.Lock()
	defer a.cs.mu.Unlock()
	key, valid := promptFingerprint(system, defs, view)
	a.cs.server = serverCount{fingerprint: key, sess: a.Session.Metadata().ID, model: a.Model, nums: append([]int(nil), nums...), tokens: total, valid: valid && total > 0}
	a.cs.justCompacted = false
}

func (a *Agent) forgetServer() {
	a.cs.mu.Lock()
	a.cs.server.valid = false
	a.cs.mu.Unlock()
}

// used is the size of the next request: the server's last count (prompt and
// completion) plus the estimate of what was added since, or when that is not
// known (first request, other model or session, after an undo or a
// compaction) the estimate; never less than system and tools alone. server
// tells which of the two it is.
func (a *Agent) used(system string, defs []provider.ToolDef, view []provider.Message, nums []int) (n int, server bool) {
	floor := tokens.Measure(system, "", defs, nil, nil, 0).Total
	n = tokens.Measure(system, "", defs, nil, view, 0).Total
	a.cs.mu.Lock()
	s := a.cs.server
	a.cs.mu.Unlock()
	if s.valid && s.sess == a.Session.Metadata().ID && s.model == a.Model && len(nums) >= len(s.nums) && equalInts(nums[:len(s.nums)], s.nums) {
		if len(view) < len(s.nums) {
			return max(n, floor), false
		}
		key, valid := promptFingerprint(system, defs, view[:len(s.nums)])
		if !valid || key != s.fingerprint {
			return max(n, floor), false
		}
		rest := view[len(s.nums):]
		if len(rest) > 0 && rest[0].Role == provider.Assistant {
			rest = rest[1:] // the reply: the server counted it
		}
		n, server = s.tokens+tokens.Measure("", "", nil, nil, rest, 0).Total, true
	}
	return max(n, floor), server
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

type compactParams struct {
	system  string
	defs    []provider.ToolDef
	auto    bool
	quiet   bool
	budget  int // 0: the summarizer's window
	keepCap int // 0: none
	step    int
}

type compactResult struct {
	before, after int // as in CompactEvent
	measured      int // estimate of the prompt before, to compare with after
	estimated     bool
}

// emitFinal sends the event that closes a row; it is also sent after a
// cancel, to a consumer that is still reading.
func emitFinal(out chan<- Event, e CompactEvent) {
	select {
	case out <- e:
	case <-time.After(time.Second):
	}
}

// compactNow summarizes the old part of the session's view and records it.
// It returns ErrNothingToCompact, with no event, when there is nothing to
// summarize. A cancelled ctx returns ctx.Err() and writes nothing.
func (a *Agent) compactNow(ctx context.Context, out chan<- Event, p compactParams) (compactResult, error) {
	var res compactResult
	view, nums := a.Session.ViewWithNumbers()
	window := a.window()
	keep := a.Compaction.Kept(window)
	if p.keepCap > 0 {
		keep = min(keep, p.keepCap)
	}
	cut, ok := compact.Split(view, keep)
	if !ok {
		return res, ErrNothingToCompact
	}
	keepNum, ok := compact.KeepNumber(nums, cut)
	if !ok {
		return res, ErrNothingToCompact
	}
	prov, model, swin := a.summarizer()
	budget := p.budget
	if budget == 0 {
		budget = swin
	} else if swin > 0 {
		budget = min(budget, swin)
	}
	previous := ""
	if compact.IsCheckpoint(view[0]) {
		previous = checkpointSummary(view[0].Content)
	}
	used, server := a.used(p.system, p.defs, view, nums)
	res.before, res.estimated = used, !server
	res.measured = tokens.Measure(p.system, "", p.defs, nil, view, 0).Total

	if !a.emit(ctx, out, CompactEvent{Running: true, Auto: p.auto}) {
		emitFinal(out, CompactEvent{Err: context.Canceled, Auto: p.auto, Quiet: p.quiet})
		return res, context.Canceled
	}
	fail := func(err error) (compactResult, error) {
		if ctx.Err() != nil {
			err = context.Canceled
		}
		emitFinal(out, CompactEvent{Err: err, Auto: p.auto, Quiet: p.quiet})
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		return res, err
	}
	summary, request, err := compact.Summarize(usage.WithKind(ctx, "compact"), compact.Request{
		Provider: prov, Model: model, System: p.system, Tools: p.defs,
		Messages: view[:cut], Previous: previous, Budget: budget,
		Sleep: a.Sleep, Jitter: a.Jitter,
	})
	if err != nil {
		return fail(err)
	}
	if ctx.Err() != nil {
		return fail(ctx.Err())
	}
	// What the view will be: the checkpoint and the messages from the cut.
	ckpt := provider.Message{Role: provider.User, Content: "<conversation-checkpoint>\n<summary>\n" + summary + "\n</summary>\n</conversation-checkpoint>"}
	after := tokens.Measure(p.system, "", p.defs, nil, append([]provider.Message{ckpt}, view[cut:]...), 0).Total
	res.after = after
	c := session.Compaction{Summary: summary, Keep: keepNum, Before: res.before, After: after, Request: request, Auto: p.auto, Step: p.step, Estimated: res.estimated}
	if err := a.Session.Compact(c); err != nil {
		return fail(err)
	}
	a.forgetServer()
	emitFinal(out, CompactEvent{Before: res.before, After: after, Estimated: res.estimated, Request: request, Summary: summary, Auto: p.auto, Quiet: p.quiet})
	return res, nil
}

// checkpointSummary is the text between the summary tags of a checkpoint
// message.
func checkpointSummary(content string) string {
	s := strings.TrimPrefix(content, "<conversation-checkpoint>\n<summary>\n")
	return strings.TrimSuffix(s, "\n</summary>\n</conversation-checkpoint>")
}

// Compact summarizes the conversation now, by hand. It works with
// compaction.auto off. It returns ErrNothingToCompact when there is nothing
// to summarize and ctx's error, writing nothing, when cancelled.
func (a *Agent) Compact(ctx context.Context, out chan<- Event) error {
	_, err := a.compactNow(ctx, out, compactParams{
		system: a.SystemText(a.LastInstructions()), defs: a.ToolDefs(),
	})
	return err
}

// autoCompact is the check before a request (and after a turn's last one):
// a summary when the conversation has reached the ceiling. A failure is
// shown once and not tried again until the next message. It reports whether
// ctx ended.
func (a *Agent) autoCompact(ctx context.Context, out chan<- Event, system string, defs []provider.ToolDef) (cancelled bool) {
	w := a.window()
	if !a.Compaction.Auto || w <= 0 {
		return false
	}
	a.cs.mu.Lock()
	skip := a.cs.justCompacted || a.cs.autoFailed
	a.cs.mu.Unlock()
	if skip {
		return false
	}
	view, nums := a.Session.ViewWithNumbers()
	used, _ := a.used(system, defs, view, nums)
	if !compact.Due(used, w, a.Compaction) {
		return false
	}
	a.cs.mu.Lock()
	floor := a.cs.floor
	a.cs.mu.Unlock()
	if floor > 0 && used < floor+w/4 {
		return false // wait until it has outgrown the size the last one was made at by a quarter of the window
	}
	res, err := a.compactNow(ctx, out, compactParams{system: system, defs: defs, auto: true, step: int(a.turnStep.Load())})
	a.cs.mu.Lock()
	defer a.cs.mu.Unlock()
	switch {
	case err == nil:
		a.cs.justCompacted = true // none until a request has been made
		a.cs.floor = res.before
	case errors.Is(err, ErrNothingToCompact):
		a.cs.justCompacted = true
	case ctx.Err() != nil:
		return true
	default:
		a.cs.autoFailed = true
	}
	return false
}

// textErr is an error with its own text that still wraps the one it
// continues.
type textErr struct {
	msg string
	err error
}

func (e *textErr) Error() string { return e.msg }
func (e *textErr) Unwrap() error { return e.err }

// FailReason is a compaction failure as one short clause, for the row that
// reports it.
func FailReason(err error) string { return failReason(err) }

func failReason(err error) string {
	var pe *provider.Error
	if errors.As(err, &pe) {
		return provider.Reason(err)
	}
	return strings.TrimPrefix(strings.Join(strings.Fields(err.Error()), " "), "compact: ")
}

// overflowState is how far one request has come in shrinking itself.
type overflowState struct{ step int }

// onOverflow makes a request that does not fit the model's context
// smaller: a summary with 0.85 of its size, then 0.7, 0.5 and 0.35, the
// request sent again after each (the caller asks again for the next one
// when it still does not fit). It reports whether to send it again, the
// error that ends the turn, or that ctx ended.
func (a *Agent) onOverflow(ctx context.Context, out chan<- Event, ov *overflowState, req provider.Request, system string, cause error) (retry bool, err error, cancelled bool) {
	if !a.Compaction.Auto {
		return false, &textErr{"context full: run /compact", cause}, false
	}
	view, nums := a.Session.ViewWithNumbers()
	used, _ := a.used(system, req.Tools, view, nums)
	rejected := max(used, tokens.Measure("", "", req.Tools, nil, req.Messages, 0).Total)
	for ov.step < len(overflowFactors) {
		budget := int(float64(rejected) * overflowFactors[ov.step])
		ov.step++
		res, err := a.compactNow(ctx, out, compactParams{
			system: system, defs: req.Tools, auto: true, quiet: true,
			budget: budget, keepCap: budget / 4, step: int(a.turnStep.Load()),
		})
		switch {
		case err == nil:
			if res.after >= res.measured {
				continue // no progress
			}
			return true, nil, false
		case ctx.Err() != nil:
			return false, nil, true
		case errors.Is(err, ErrNothingToCompact), provider.Classify(err) == provider.Overflow:
			continue // a smaller one may work
		default:
			return false, &textErr{cause.Error() + " (compaction failed: " + failReason(err) + ")", cause}, false
		}
	}
	return false, errors.New("the conversation doesn't fit the model's context, even after compaction"), false
}
