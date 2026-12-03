package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/compact"
)

func loadCompaction(t *testing.T, files ...string) *Config {
	t.Helper()
	dir := t.TempDir()
	// Several files: each folder above the project adds one, the nearest wins.
	proj := dir
	for i, f := range files {
		if i > 0 {
			proj = filepath.Join(proj, "sub")
			if err := os.Mkdir(proj, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		writeFile(t, filepath.Join(proj, "opencode.json"), f)
	}
	cfg, err := Load(filepath.Join(t.TempDir(), "none.json"), proj)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func hasNote(cfg *Config, parts ...string) bool {
	for _, n := range cfg.Notes {
		ok := true
		for _, p := range parts {
			ok = ok && strings.Contains(n, p)
		}
		if ok {
			return true
		}
	}
	return false
}

func TestConfigForms(t *testing.T) {
	def := compact.Settings{Auto: true, Keep: 15000}
	cases := []struct {
		name, json string
		want       compact.Settings
		notes      []string // each must appear in some note
	}{
		{"none", `{}`, def, nil},
		{"new keys", `{"compaction": {"auto": false, "buffer": "20%", "keep": {"tokens": 9000}}}`,
			compact.Settings{Auto: false, Buffer: "20%", Keep: 9000}, nil},
		{"tokens buffer", `{"compaction": {"buffer": 12000}}`, compact.Settings{Auto: true, Buffer: "12000", Keep: 15000}, nil},
		{"decimal percent", `{"compaction": {"buffer": "12.5%"}}`, compact.Settings{Auto: true, Buffer: "12.5%", Keep: 15000}, nil},
		{"older keys", `{"compaction": {"reserved": 8000, "preserve_recent_tokens": 5000}}`,
			compact.Settings{Auto: true, Buffer: "8000", Keep: 5000}, nil},
		{"both: the new one wins", `{"compaction": {"reserved": 8000, "buffer": "30%", "preserve_recent_tokens": 5000, "keep": {"tokens": 7000}}}`,
			compact.Settings{Auto: true, Buffer: "30%", Keep: 7000}, nil},
		{"ignored without a note", `{"compaction": {"background": true, "prune": true, "tail_turns": 2}}`, def, nil},
		{"keep nothing", `{"compaction": {"keep": {"tokens": 0}}}`, compact.Settings{Auto: true, Keep: 0}, nil},
		{"negative keep", `{"compaction": {"keep": {"tokens": -5}}}`, def, []string{"compaction.keep.tokens"}},
		{"fractional keep", `{"compaction": {"keep": {"tokens": 1.5}}}`, def, []string{"compaction.keep.tokens"}},
		{"keep not a number", `{"compaction": {"keep": {"tokens": "lots"}}}`, def, []string{"compaction.keep.tokens"}},
		{"keep not an object", `{"compaction": {"keep": 5}}`, def, []string{"compaction.keep"}},
		{"bad percent", `{"compaction": {"buffer": "100%"}}`, def, []string{"compaction.buffer"}},
		{"zero percent", `{"compaction": {"buffer": "0%"}}`, def, []string{"compaction.buffer"}},
		{"word", `{"compaction": {"buffer": "big"}}`, def, []string{"compaction.buffer"}},
		{"numeric string", `{"compaction": {"buffer": "16000"}}`, def, []string{"compaction.buffer"}},
		{"negative buffer", `{"compaction": {"buffer": -1}}`, def, []string{"compaction.buffer"}},
		{"bad auto", `{"compaction": {"auto": "yes"}}`, def, []string{"compaction.auto"}},
		{"bad older key", `{"compaction": {"reserved": "x", "preserve_recent_tokens": -1}}`, def,
			[]string{"compaction.reserved", "compaction.preserve_recent_tokens"}},
		{"bad new, good older", `{"compaction": {"buffer": "x", "reserved": 8000}}`,
			compact.Settings{Auto: true, Buffer: "8000", Keep: 15000}, []string{"compaction.buffer"}},
		{"not an object", `{"compaction": 3}`, def, []string{"compaction"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg := loadCompaction(t, c.json)
			if cfg.Compaction != c.want {
				t.Errorf("got %+v, want %+v", cfg.Compaction, c.want)
			}
			for _, n := range c.notes {
				if !hasNote(cfg, n) {
					t.Errorf("no note about %s in %q", n, cfg.Notes)
				}
			}
			if len(c.notes) == 0 && len(cfg.Notes) > 0 {
				t.Errorf("unexpected notes %q", cfg.Notes)
			}
		})
	}
}

func TestConfigFormsLayers(t *testing.T) {
	// The nearer file wins per key, whichever spelling each file uses.
	cfg := loadCompaction(t,
		`{"compaction": {"buffer": "30%", "keep": {"tokens": 7000}}}`,
		`{"compaction": {"reserved": 9000}}`)
	if want := (compact.Settings{Auto: true, Buffer: "9000", Keep: 7000}); cfg.Compaction != want {
		t.Errorf("got %+v, want %+v", cfg.Compaction, want)
	}
}

func TestTitlesAndSmallModel(t *testing.T) {
	cfg := loadCompaction(t, `{}`)
	if !cfg.Titles || cfg.SmallModel != "" {
		t.Fatalf("defaults: %v %q", cfg.Titles, cfg.SmallModel)
	}
	cfg = loadCompaction(t, `{"titles": false, "small_model": "lms/tiny#high"}`)
	if cfg.Titles || cfg.SmallModel != "lms/tiny" {
		t.Fatalf("%v %q", cfg.Titles, cfg.SmallModel)
	}
	// The nearer file wins per key.
	cfg = loadCompaction(t, `{"titles": false, "small_model": "a/b"}`, `{"titles": true}`)
	if !cfg.Titles || cfg.SmallModel != "a/b" {
		t.Fatalf("%v %q", cfg.Titles, cfg.SmallModel)
	}
	cfg = loadCompaction(t, `{"titles": "no", "small_model": 3}`)
	if !cfg.Titles || cfg.SmallModel != "" || !hasNote(cfg, "titles") || !hasNote(cfg, "small_model") {
		t.Fatalf("%v %q %v", cfg.Titles, cfg.SmallModel, cfg.Notes)
	}
	cfg = loadCompaction(t, `{"small_model": "nonsense"}`)
	if cfg.SmallModel != "" || !hasNote(cfg, "small_model") {
		t.Fatalf("%q %v", cfg.SmallModel, cfg.Notes)
	}
}
