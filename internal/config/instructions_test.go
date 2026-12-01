package config

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/instructions"
)

func TestInstructionsSetting(t *testing.T) {
	o, d := srcEnv(t, `{"instructions": ["RULES.md", "https://x.example/r?token=1", 4, "docs/**/*.md", "RULES.md"]}`,
		`{"instructions": ["~/own.md"]}`)
	writeFile(t, filepath.Join(o.ProjectDir, "opencode.json"), `{"instructions": ["proj.md"]}`)
	cfg, _ := load(t, o)
	proj := o.ProjectDir
	want := []instructions.Source{
		{Pattern: "RULES.md", Dir: d}, {Pattern: "https://x.example/r?token=1", Dir: d}, {Pattern: "docs/**/*.md", Dir: d},
		{Pattern: "~/own.md", Dir: d}, {Pattern: "proj.md", Dir: proj},
	}
	if !reflect.DeepEqual(cfg.Instructions, want) {
		t.Fatalf("got  %+v\nwant %+v", cfg.Instructions, want)
	}
	wantNotes(t, cfg.Notes, o.OpencodeGlobal+": skipped instructions[2]: must be a string, not a number")

	// Not a list: skipped with a note, the rest stays.
	o, _ = srcEnv(t, `{"instructions": "RULES.md"}`, "")
	cfg, _ = load(t, o)
	if len(cfg.Instructions) != 0 {
		t.Fatal(cfg.Instructions)
	}
	wantNotes(t, cfg.Notes, o.OpencodeGlobal+": skipped instructions: must be an array, not a string")
}

func TestInstructionsExpanded(t *testing.T) {
	t.Setenv("RULES_DIR", "/secret/rules")
	o, d := srcEnv(t, `{"instructions": ["{env:RULES_DIR}/a.md", "{file:url.txt}", "plain.md"]}`, "")
	writeFile(t, filepath.Join(d, "url.txt"), "https://x.example/r\n")
	cfg, _ := load(t, o)
	want := []instructions.Source{
		{Pattern: "/secret/rules/a.md", Dir: d, Written: "{env:RULES_DIR}/a.md"},
		{Pattern: "https://x.example/r", Dir: d, Written: "{file:url.txt}"},
		{Pattern: "plain.md", Dir: d},
	}
	if !reflect.DeepEqual(cfg.Instructions, want) {
		t.Fatalf("got  %+v\nwant %+v", cfg.Instructions, want)
	}
}

func TestInstructionsConfigSource(t *testing.T) {
	o, d := srcEnv(t, `{"instructions": ["oc.md"]}`, `{"instructions": ["sp.md"]}`)
	for src, want := range map[string][]string{"both": {"oc.md", "sp.md"}, "opencode": {"oc.md"}, "springcode": {"sp.md"}} {
		o.Source = src
		cfg, _ := load(t, o)
		var got []string
		for _, s := range cfg.Instructions {
			got = append(got, s.Pattern)
			if s.Dir != d {
				t.Errorf("%s: dir %q", src, s.Dir)
			}
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %v want %v", src, got, want)
		}
	}
}
