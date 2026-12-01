package ui

import (
	"fmt"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/ui/panel"
)

// minGen is the shortest generation time that still gives a tok/s figure.
const minGen = 100 * time.Millisecond

// speed times model requests from the events the UI receives. One request
// starts at a user submit or when the last tool of a round ends, and ends at
// its UsageEvent.
type speed struct {
	active  bool
	start   time.Time
	first   time.Time // first streamed token of any kind
	visible time.Time // first answer text or tool call
	bytes   int       // streamed text and reasoning, for the live estimate

	live int // tok/s for the status bar
	last panel.Speed
}

func (s *speed) begin(now time.Time) {
	s.active, s.start = true, now
	s.first, s.visible, s.bytes = time.Time{}, time.Time{}, 0
}

// delta records streamed text or reasoning.
func (s *speed) delta(now time.Time, n int, visible bool) {
	if !s.active {
		return
	}
	if s.first.IsZero() {
		s.first = now
	}
	if visible && s.visible.IsZero() {
		s.visible = now
	}
	s.bytes += n
	if gen := now.Sub(s.first); gen >= minGen {
		s.live = int(float64(s.bytes) / 4 / gen.Seconds())
	}
}

func (s *speed) toolStart(now time.Time) {
	if s.active && s.visible.IsZero() {
		if s.first.IsZero() {
			s.first = now
		}
		s.visible = now
	}
}

// end finishes (no footer on cancelled/errored requests: they get no UsageEvent) the request and returns the footer text ("" when none).
func (s *speed) end(now time.Time, e agent.UsageEvent) string {
	if !s.active {
		return ""
	}
	s.active = false
	first, visible := s.first, s.visible
	if first.IsZero() {
		first = now
	}
	if visible.IsZero() {
		visible = now // only reasoning, or tool args not seen streaming
	}
	r := panel.Speed{Has: true, Think: max(visible.Sub(s.start), 0), Estimated: e.Estimated}
	if gen := now.Sub(first); e.CompletionTokens > 0 && gen >= minGen {
		r.TokPerSec = float64(e.CompletionTokens) / gen.Seconds()
		s.live = int(r.TokPerSec)
	}
	s.last = r
	return footerText(r, e.CompletionTokens)
}

func (s *speed) panel() panel.Speed {
	p := s.last
	p.Live = s.live
	return p
}

func fmtThought(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	return fmt.Sprintf("%dm%ds", int(d.Minutes()), int(d.Seconds())%60)
}

// footerText is "thought 3.2s · 412 tok · 41.3 tok/s", with ~ when estimated.
func footerText(r panel.Speed, tok int) string {
	out := "thought " + fmtThought(r.Think)
	mark := ""
	if r.Estimated {
		mark = "~"
	}
	if tok > 0 {
		out += fmt.Sprintf(" · %s%d tok", mark, tok)
	}
	if r.TokPerSec > 0 {
		out += fmt.Sprintf(" · %s%.1f tok/s", mark, r.TokPerSec)
	}
	return out
}
