package tokens

import (
	"sync"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/config"
)

// failedFor is how long a failed lookup is remembered before the next one.
const failedFor = 60 * time.Second

// Windows caches context windows by model ref: the configured limit, else
// one LM Studio lookup per ref. Its methods are safe for concurrent use.
// The zero value works.
type Windows struct {
	// Fetch looks a window up; nil means Window with the default client.
	Fetch func(m config.Model, baseURL, apiKey string) int
	// Now is the clock; nil means time.Now.
	Now func() time.Time

	mu sync.Mutex
	m  map[string]*winEntry
}

type winEntry struct {
	n      int
	failed time.Time     // when the last lookup found nothing
	done   chan struct{} // non-nil while a lookup runs
}

func (w *Windows) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

func (w *Windows) fetch(m config.Model, baseURL, apiKey string) int {
	if w.Fetch != nil {
		return w.Fetch(m, baseURL, apiKey)
	}
	return Window(m, baseURL, apiKey, nil)
}

// begin returns the cached window, or starts a lookup (the caller then must
// run finish) unless one runs or failed less than 60 s ago.
func (w *Windows) begin(ref string) (n int, e *winEntry, start bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.m == nil {
		w.m = map[string]*winEntry{}
	}
	e = w.m[ref]
	if e == nil {
		e = &winEntry{}
		w.m[ref] = e
	}
	switch {
	case e.n > 0:
		return e.n, e, false
	case e.done != nil:
		return 0, e, false
	case !e.failed.IsZero() && w.now().Sub(e.failed) < failedFor:
		return 0, e, false
	}
	e.done = make(chan struct{})
	return 0, e, true
}

func (w *Windows) finish(e *winEntry, n int) {
	w.mu.Lock()
	e.n = n
	if n <= 0 {
		e.failed = w.now()
	}
	done := e.done
	e.done = nil
	w.mu.Unlock()
	close(done)
}

// Get is the window of model m now, without waiting: its configured
// Context, else the cached lookup, else 0 (unknown). An unknown one starts
// a lookup in the background (never twice at once, and after a failure not
// within 60 s).
func (w *Windows) Get(ref string, m config.Model, baseURL, apiKey string) int {
	if m.Context > 0 {
		return m.Context
	}
	n, e, start := w.begin(ref)
	if start {
		go func() { w.finish(e, w.fetch(m, baseURL, apiKey)) }()
	}
	return n
}

// Lookup is Get that waits for the answer: the lookup in flight or a new
// one. It is for commands off the UI loop.
func (w *Windows) Lookup(ref string, m config.Model, baseURL, apiKey string) int {
	if m.Context > 0 {
		return m.Context
	}
	n, e, start := w.begin(ref)
	if start {
		w.finish(e, w.fetch(m, baseURL, apiKey))
	} else if n == 0 {
		w.mu.Lock()
		done := e.done
		w.mu.Unlock()
		if done != nil {
			<-done
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return e.n
}

// For returns the window of model ref as a function that never waits (see
// Get); it is 0 for a ref cfg does not know.
func (w *Windows) For(cfg *config.Config, ref string) func() int {
	p, m, err := cfg.Resolve(ref)
	if err != nil {
		return func() int { return 0 }
	}
	return func() int { return w.Get(ref, m, p.BaseURL, p.APIKey) }
}
