package config

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func costOf(t *testing.T, models string) (map[string]*Cost, []string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "springcode.jsonc")
	writeFile(t, path, `{"provider": {"p": {"npm": "@ai-sdk/openai-compatible", "options": {"baseURL": "http://x/v1"}, "models": `+models+`}}}`)
	cfg, err := Load(path, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]*Cost{}
	for k, m := range cfg.Providers["p"].Models {
		out[k] = m.Cost
	}
	return out, cfg.Notes
}

func TestCostForms(t *testing.T) {
	got, notes := costOf(t, `{
	  "obj":   {"cost": {"input": 1.5, "output": 6, "cache_read": 0.15, "cache_write": 2}},
	  "nest":  {"cost": {"input": 1, "output": 2, "cache": {"read": 0.1, "write": 0.2}}},
	  "list":  {"cost": [{"tier": {"type": "context", "size": 200000}, "input": 9, "output": 9}, {"input": 3, "output": 4}, {"input": 7, "output": 7}]},
	  "tiers": {"cost": [{"tier": {"size": 1}, "input": 9, "output": 9}]},
	  "nocache": {"cost": {"input": 1, "output": 2}},
	  "zero":  {"cost": {"input": 0, "output": 0, "cache_read": 0}},
	  "none":  {},
	  "neg":   {"cost": {"input": -1, "output": 2}},
	  "str":   {"cost": {"input": "1", "output": 2}},
	  "bad":   {"cost": "free"},
	  "empty": {"cost": []},
	  "noout": {"cost": {"input": 1}}
	}`)
	want := map[string]*Cost{
		"obj":     {Input: 1.5, Output: 6, CacheRead: 0.15, HasCacheRead: true},
		"nest":    {Input: 1, Output: 2, CacheRead: 0.1, HasCacheRead: true},
		"list":    {Input: 3, Output: 4},
		"tiers":   nil,
		"nocache": {Input: 1, Output: 2},
		"zero":    {HasCacheRead: true},
		"none":    nil,
		"neg":     nil,
		"str":     nil,
		"bad":     nil,
		"empty":   nil,
		"noout":   nil,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	joined := strings.Join(notes, "\n")
	for _, w := range []string{"models.neg.cost.input", "models.str.cost.input", "models.bad.cost", "models.tiers.cost", "models.empty.cost"} {
		if !strings.Contains(joined, w) {
			t.Errorf("no note for %s in:\n%s", w, joined)
		}
	}
	if len(notes) != 5 {
		t.Errorf("notes: %q", notes)
	}
}
