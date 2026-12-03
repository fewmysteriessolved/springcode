package usage

import (
	"context"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/tokens"
)

// Meta is what an entry says about where the request came from. Kind is the
// default; WithKind in the request's context overrides it.
type Meta struct{ Project, Session, Kind string }

type kindKey struct{}

// WithKind marks the requests made with ctx as kind (main, sub, print or
// compact).
func WithKind(ctx context.Context, kind string) context.Context {
	return context.WithValue(ctx, kindKey{}, kind)
}

type metaKey struct{}

// WithMeta fixes where the requests made with ctx come from, in place of what
// the wrapper's own meta function says: for a request made from a goroutine
// that must not read the agent's state.
func WithMeta(ctx context.Context, m Meta) context.Context {
	return context.WithValue(ctx, metaKey{}, m)
}

type wrapped struct {
	l     *Log
	p     provider.Provider
	model string
	meta  func() Meta
}

// Wrap returns p recording each request the server accepted. model is the
// provider/key ref. meta is called when a request starts. The wrapper
// forwards the same events in the same order and returns the same errors;
// cancelling the context ends the reader's channel at once, and the entry
// is still written when the inner stream ends.
func (l *Log) Wrap(p provider.Provider, model string, meta func() Meta) provider.Provider {
	if l == nil {
		return p
	}
	return &wrapped{l: l, p: p, model: model, meta: meta}
}

func (w *wrapped) Stream(ctx context.Context, req provider.Request) (<-chan provider.Event, error) {
	var m Meta
	if fixed, ok := ctx.Value(metaKey{}).(Meta); ok {
		m = fixed
	} else if w.meta != nil {
		m = w.meta()
	}
	if k, ok := ctx.Value(kindKey{}).(string); ok && k != "" {
		m.Kind = k
	}
	e := Entry{Time: time.Now(), Model: w.model, Project: m.Project, Session: m.Session, Kind: m.Kind}
	var system string
	chat := req.Messages
	if len(chat) > 0 && chat[0].Role == provider.System {
		system, chat = chat[0].Content, chat[1:]
	}
	estimate := tokens.Measure(system, "", req.Tools, nil, chat, 0).Total

	w.l.start()
	in, err := w.p.Stream(ctx, req)
	if err != nil {
		w.l.finish()
		return nil, err
	}
	out := make(chan provider.Event, 16)
	go func() {
		defer w.l.finish()
		var hasInput, hasOutput bool
		streamed := 0
		see := func(ev provider.Event) {
			switch ev.Kind {
			case provider.TextDelta, provider.ReasoningDelta, provider.ToolCallDelta:
				streamed += len(ev.Text)
			case provider.Usage:
				if ev.PromptTokens > 0 || (ev.HasPromptTokens && ev.PromptTokens == 0) {
					e.Input, hasInput = ev.PromptTokens, true
				}
				if ev.CompletionTokens > 0 || (ev.HasCompletionTokens && ev.CompletionTokens == 0) {
					e.Output, hasOutput = ev.CompletionTokens, true
				}
				e.Cached, e.Reasoning = max(ev.CachedTokens, 0), max(ev.ReasoningTokens, 0)
			}
		}
		closed := false
	forward:
		for {
			select {
			case <-ctx.Done():
				close(out)
				closed = true
				break forward
			case ev, ok := <-in:
				if !ok {
					break forward
				}
				see(ev)
				select {
				case out <- ev:
				case <-ctx.Done():
					close(out)
					closed = true
					break forward
				}
			}
		}
		if closed {
			for ev := range in {
				see(ev)
			}
		}
		// Each count the server sent is used; the missing ones are estimated.
		if !hasInput {
			e.Input, e.Estimated = estimate, true
		}
		if !hasOutput && streamed > 0 {
			e.Output, e.Estimated = max(streamed/4, 1), true
		}
		if err := w.l.Append(e); err != nil {
			w.l.fail(err)
		}
		if !closed {
			close(out)
		}
	}()
	return out, nil
}
