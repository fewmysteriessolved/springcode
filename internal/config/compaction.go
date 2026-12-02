package config

import (
	"math"
	"strconv"

	"github.com/fewmysteriessolved/springcode/internal/compact"
)

// takeCompaction reads the file's `compaction` block into one normalized
// object, {auto, buffer (a string), keep: {tokens}}, so that merging the
// files lets the nearer one win per key, whichever spelling it used. The
// older keys `reserved` (buffer) and `preserve_recent_tokens` (keep.tokens)
// count when the new one is not given or not valid; `background`, `prune`
// and `tail_turns` mean nothing here and are dropped without a note. A bad
// value is left out with a note and the default stays.
func (d *doc) takeCompaction() {
	v, present := d.tree["compaction"]
	if !present {
		return
	}
	c, ok := v.(map[string]any)
	if !ok {
		d.skip(d.tree, notAn("an object", v), "compaction")
		return
	}
	out := map[string]any{}
	if v, ok := c["auto"]; ok {
		if b, isBool := v.(bool); isBool {
			out["auto"] = b
		} else {
			d.note("skipped compaction.auto: %s", notAn("true or false", v))
		}
	}
	// The older key first, so that a valid new one replaces it.
	for _, key := range []string{"reserved", "buffer"} {
		if v, ok := c[key]; ok {
			if s, valid := d.bufferValue(v, key); valid {
				out["buffer"] = s
			}
		}
	}
	var keep map[string]any
	if v, ok := c["keep"]; ok {
		if keep, ok = v.(map[string]any); !ok {
			d.note("skipped compaction.keep: %s", notAn("an object", v))
		}
	}
	if v, ok := c["preserve_recent_tokens"]; ok {
		if n, valid := d.tokenCount(v, "compaction.preserve_recent_tokens"); valid {
			out["keep"] = map[string]any{"tokens": float64(n)}
		}
	}
	if v, ok := keep["tokens"]; ok {
		if n, valid := d.tokenCount(v, "compaction.keep.tokens"); valid {
			out["keep"] = map[string]any{"tokens": float64(n)}
		}
	}
	d.tree["compaction"] = out
}

// bufferValue is a buffer as Settings.Buffer holds it: "20%" as it is, a
// whole number of tokens as its digits. A string of digits is not a number
// here, as in opencode.
func (d *doc) bufferValue(v any, key string) (string, bool) {
	switch t := v.(type) {
	case string:
		if percentOK(t) {
			return t, true
		}
		d.note("skipped compaction.%s: must be a percentage from 1%% to 99%% or a number of tokens", key)
	case float64:
		if n, ok := wholeTokens(t); ok {
			return strconv.Itoa(n), true
		}
		d.note("skipped compaction.%s: must be a whole number of at least 0", key)
	default:
		d.note("skipped compaction.%s: %s", key, notAn("a percentage or a number of tokens", v))
	}
	return "", false
}

func percentOK(s string) bool { return compact.ValidBuffer(s) && s[len(s)-1] == '%' }

func (d *doc) tokenCount(v any, path string) (int, bool) {
	f, ok := v.(float64)
	if !ok {
		d.note("skipped %s: %s", path, notAn("a whole number", v))
		return 0, false
	}
	n, ok := wholeTokens(f)
	if !ok {
		d.note("skipped %s: must be a whole number of at least 0", path)
	}
	return n, ok
}

func wholeTokens(f float64) (int, bool) {
	if f < 0 || f != math.Trunc(f) || f > 1e12 {
		return 0, false
	}
	return int(f), true
}

// compactionSettings reads the merged tree's normalized `compaction`.
func compactionSettings(tree map[string]any) compact.Settings {
	s := compact.Defaults()
	c, _ := tree["compaction"].(map[string]any)
	if b, ok := c["auto"].(bool); ok {
		s.Auto = b
	}
	if b, ok := c["buffer"].(string); ok {
		s.Buffer = b
	}
	if k, ok := c["keep"].(map[string]any); ok {
		if n, ok := k["tokens"].(float64); ok {
			s.Keep = int(n)
		}
	}
	return s
}
