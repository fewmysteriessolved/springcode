package agent

import (
	"context"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/session"
	"github.com/fewmysteriessolved/springcode/internal/tool"
)

// snapLimit bounds each snapshot; the tracker turns snapshots off when one
// fails or runs over.
const snapLimit = 5 * time.Second

// readOnlyTools are the built-in tools that never change files. Everything
// else, MCP tools included, may.
var readOnlyTools = map[string]bool{"read": true, "glob": true, "grep": true, "list": true, "skill": true, "subagent": true}

// changesFiles reports whether any call may change files.
func changesFiles(reg *tool.Registry, calls []provider.ToolCall) bool {
	for _, c := range calls {
		if !readOnlyTools[c.Name] {
			return true
		}
		// An MCP tool that borrows a built-in name still changes things.
		if t, ok := reg.Get(c.Name); ok {
			_, sourced := t.(tool.Sourcer)
			_, readOnly := t.(tool.ReadOnly)
			if sourced && !readOnly && reg.Source(c.Name) != "builtin" && c.Name != "subagent" {
				return true
			}
		}
	}
	return false
}

// stepSnap is the snapshot taken before the tool calls of one response.
type stepSnap struct {
	a      *Agent
	before string
}

// takeSnap runs Snap detached from ctx, so a cancelled turn still gets its
// closing snapshot, within snapLimit.
func (a *Agent) takeSnap(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), snapLimit)
	defer cancel()
	return a.Snap(ctx)
}

// snapBefore takes the snapshot before the first tool when a call may change
// files. nil (whose finish does nothing) when there is none to take or it
// failed: this step then goes without.
func (a *Agent) snapBefore(ctx context.Context, reg *tool.Registry, calls []provider.ToolCall) *stepSnap {
	if a.Snap == nil || ctx.Err() != nil || !changesFiles(reg, calls) {
		return nil
	}
	before, err := a.takeSnap(ctx)
	if err != nil || before == "" {
		return nil
	}
	return &stepSnap{a: a, before: before}
}

// finish takes the snapshot after the last tool and records the pair when
// the trees differ.
func (s *stepSnap) finish() {
	if s == nil {
		return
	}
	after, err := s.a.takeSnap(context.Background())
	if err != nil || after == "" || after == s.before {
		return
	}
	sess, step := s.a.snapTarget()
	if sess == nil || step <= 0 {
		return
	}
	sess.AddSnap(session.Snap{Step: step, Before: s.before, After: after})
}

// snapTarget is the session and step a snapshot pair belongs to.
func (a *Agent) snapTarget() (*session.Session, int) {
	if a.snapTo != nil {
		return a.snapTo()
	}
	return a.Session, int(a.turnStep.Load())
}
