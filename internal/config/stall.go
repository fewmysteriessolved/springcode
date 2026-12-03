package config

import (
	"math"
	"strings"
)

// Limits of stall_check.max_retries.
const (
	DefaultStallRetries = 1
	MaxStallRetries     = 3
)

// StallCheck is the `stall_check` block: after a turn that ended with text
// and no tool call, a model is asked whether the agent stalled. Off by
// default, because it costs one more request per turn.
type StallCheck struct {
	Enabled    bool
	Model      string // provider/model; "" means the session model
	MaxRetries int    // extra turns per user prompt, 0 to MaxStallRetries
}

// takeStall checks the file's `stall_check` block. A bad value is left out
// with a note (also kept for /config) and the default stays.
func (d *doc) takeStall() {
	v, present := d.tree["stall_check"]
	if !present {
		return
	}
	s, ok := v.(map[string]any)
	if !ok {
		d.tuiNote("skipped stall_check: %s; the stall check stays off", notAn("an object", v))
		delete(d.tree, "stall_check")
		return
	}
	if v, ok := s["enabled"]; ok {
		if _, isBool := v.(bool); !isBool {
			d.tuiNote("skipped stall_check.enabled: %s; the stall check stays off", notAn("true or false", v))
			delete(s, "enabled")
		}
	}
	if v, ok := s["model"]; ok {
		str, isStr := v.(string)
		if pid, name, found := strings.Cut(str, "/"); !isStr || !found || pid == "" || name == "" {
			d.tuiNote("skipped stall_check.model: must be provider/model; using the session model")
			delete(s, "model")
		}
	}
	if v, ok := s["max_retries"]; ok {
		n, isNum := v.(float64)
		if !isNum || n != math.Trunc(n) || n < 0 || n > MaxStallRetries {
			d.tuiNote("skipped stall_check.max_retries: must be a whole number from 0 to %d; using %d", MaxStallRetries, DefaultStallRetries)
			delete(s, "max_retries")
		}
	}
}

// stallSettings reads the merged tree, whose values were checked.
func stallSettings(tree map[string]any) StallCheck {
	out := StallCheck{MaxRetries: DefaultStallRetries}
	s, _ := tree["stall_check"].(map[string]any)
	if b, ok := s["enabled"].(bool); ok {
		out.Enabled = b
	}
	if m, ok := s["model"].(string); ok {
		out.Model = m
	}
	if n, ok := s["max_retries"].(float64); ok && n >= 0 && n <= MaxStallRetries {
		out.MaxRetries = int(n)
	}
	return out
}
