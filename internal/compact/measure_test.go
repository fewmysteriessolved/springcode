package compact_test

import (
	"math/rand"
	"strings"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/compact"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/tokens"
)

// compact cannot import internal/tokens (tokens imports config, config
// imports compact), so it counts as tokens.Measure does; this keeps the two
// the same.
func TestMeasureAgreesWithTokens(t *testing.T) {
	r := rand.New(rand.NewSource(3))
	word := func() string { return strings.Repeat("é日a", r.Intn(300)) }
	for i := 0; i < 200; i++ {
		var chat []provider.Message
		for k := r.Intn(8); k >= 0; k-- {
			m := provider.Message{Role: provider.Role([]string{"user", "assistant", "tool"}[r.Intn(3)]), Content: word(), ToolCallID: strings.Repeat("i", r.Intn(7))}
			for c := r.Intn(3); c > 0; c-- {
				m.ToolCalls = append(m.ToolCalls, provider.ToolCall{ID: word(), Name: word(), Args: word()})
			}
			chat = append(chat, m)
		}
		var defs []provider.ToolDef
		for k := r.Intn(4); k > 0; k-- {
			defs = append(defs, provider.ToolDef{Name: word(), Description: word(), Schema: []byte(`{"type":"object"}`)})
		}
		if r.Intn(3) == 0 && len(defs) > 0 {
			defs[0].Schema = nil
		}
		sys := word()
		if got, want := compact.Measure(sys, defs, chat), tokens.Measure(sys, "", defs, nil, chat, 0).Total; got != want {
			t.Fatalf("case %d: %d, tokens.Measure %d", i, got, want)
		}
	}
}
