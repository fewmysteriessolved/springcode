package config

import (
	"os"
	"path/filepath"
	"testing"
)

// tools: {apply_patch: ...} chooses the file tools of every model. It is a
// switch of its own, not edit's: it adds no rule, so false does not deny edit.
func TestToolsApplyPatchSwitch(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, c := range []struct {
		tools string
		want  map[string]bool
		rules int
	}{
		{`{"apply_patch": true}`, map[string]bool{"apply_patch": true}, 0},
		{`{"apply_patch": false}`, map[string]bool{"apply_patch": false}, 0},
		{`{"patch": false}`, nil, 1}, // the older spelling is edit's rule, as before
		{`{"apply_patch": true, "edit": true, "write": false}`, map[string]bool{"apply_patch": true, "edit": true, "write": false}, 2},
		{`{"bash": false}`, nil, 1},
	} {
		dir := t.TempDir()
		file := filepath.Join(dir, "c.jsonc")
		if err := os.WriteFile(file, []byte(`{"tools": `+c.tools+`}`), 0o644); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(file, dir)
		if err != nil {
			t.Fatal(err)
		}
		got := cfg.Permissions.ToolSwitches
		if len(got) != len(c.want) {
			t.Errorf("%s: switches %v, want %v", c.tools, got, c.want)
		}
		for k, v := range c.want {
			if on, ok := got[k]; !ok || on != v {
				t.Errorf("%s: switches %v, want %v", c.tools, got, c.want)
			}
		}
		if n := len(cfg.Permissions.Global); n != c.rules {
			t.Errorf("%s: %d rules, want %d: %+v", c.tools, n, c.rules, cfg.Permissions.Global)
		}
	}
}
