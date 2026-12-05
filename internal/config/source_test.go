package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

const ocFile = `{
  "model": "oc/a",
  "provider": {"oc": {"npm": "@ai-sdk/openai-compatible", "options": {"baseURL": "http://oc"},
    "models": {"a": {}}}}
}`

const spFile = `{
  // springcode file
  "model": "sp/b",
  "providers": {"sp": {"package": "@ai-sdk/openai-compatible", "settings": {"baseURL": "http://sp"},
    "models": {"b": {}}}},
  "sidebar": {"sections": ["logo", "files"], "minWidth": 80},
  "statusbar": {"hidden": true}
}`

// srcEnv writes global files into a temp dir and returns options.
func srcEnv(t *testing.T, oc, sp string) (LoadOptions, string) {
	t.Helper()
	d := t.TempDir()
	o := LoadOptions{
		OpencodeGlobal: filepath.Join(d, "opencode.jsonc"),
		SpringGlobal:   filepath.Join(d, "springcode.jsonc"),
		ProjectDir:     filepath.Join(d, "proj"),
	}
	if err := os.Mkdir(o.ProjectDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if oc != "" {
		writeFile(t, o.OpencodeGlobal, oc)
	}
	if sp != "" {
		writeFile(t, o.SpringGlobal, sp)
	}
	return o, d
}

func TestSourceBothMerge(t *testing.T) {
	o, _ := srcEnv(t, ocFile, spFile)
	cfg, sp, err := LoadAll(o)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Model != "sp/b" {
		t.Errorf("model = %q, want springcode's", cfg.Model)
	}
	if _, ok := cfg.Providers["oc"]; !ok {
		t.Error("opencode provider missing")
	}
	if _, ok := cfg.Providers["sp"]; !ok {
		t.Error("springcode provider missing")
	}
	if sp.ConfigSource != SourceBoth || sp.SidebarMinWidth != 80 || !sp.StatusbarHidden {
		t.Errorf("spring = %+v", sp)
	}
}

func TestSourceOpencodeIgnoresSpringProviders(t *testing.T) {
	o, _ := srcEnv(t, ocFile, spFile)
	o.Source = SourceOpencode
	cfg, sp, err := LoadAll(o)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.Providers["sp"]; ok {
		t.Error("springcode provider present")
	}
	if cfg.Model != "oc/a" {
		t.Errorf("model = %q", cfg.Model)
	}
	if !reflect.DeepEqual(sp.SidebarSections, []string{"logo", "files"}) || sp.SidebarMinWidth != 80 {
		t.Errorf("sidebar keys not applied: %+v", sp)
	}
}

func TestSourceSpringcodeIgnoresOpencode(t *testing.T) {
	o, _ := srcEnv(t, ocFile, spFile)
	writeFile(t, filepath.Join(o.ProjectDir, "opencode.json"), `{"provider":{"poc":{"models":{}}}}`)
	o.Source = SourceSpringcode
	cfg, _, err := LoadAll(o)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.Providers["oc"]; ok {
		t.Error("opencode global provider present")
	}
	if _, ok := cfg.Providers["poc"]; ok {
		t.Error("opencode project provider present")
	}
	if _, ok := cfg.Providers["sp"]; !ok {
		t.Error("springcode provider missing")
	}
}

func TestSameSyntax(t *testing.T) {
	t.Setenv("LMONSTER_API_KEY", "k1")
	text, err := os.ReadFile("testdata/v2.jsonc")
	if err != nil {
		t.Fatal(err)
	}
	a, _ := srcEnv(t, string(text), "")
	a.Source = SourceOpencode
	b, _ := srcEnv(t, "", string(text))
	b.Source = SourceSpringcode
	ca, _, err := LoadAll(a)
	if err != nil {
		t.Fatal(err)
	}
	cb, _, err := LoadAll(b)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(ca, cb) {
		t.Errorf("configs differ:\n%+v\n%+v", ca, cb)
	}
}

func TestBadConfigSource(t *testing.T) {
	o, _ := srcEnv(t, ocFile, "{\n  // c\n  \"configSource\":\n    \"bogus\"\n}")
	_, _, err := LoadAll(o)
	var se *SyntaxError
	if !errors.As(err, &se) {
		t.Fatalf("err = %v, want SyntaxError", err)
	}
	if filepath.Base(se.File) != "springcode.jsonc" || se.Line != 4 ||
		se.Msg != "configSource must be both, opencode or springcode" {
		t.Errorf("got %v", se)
	}
}

func TestFlagOverridesSource(t *testing.T) {
	o, _ := srcEnv(t, ocFile, `{"configSource": "springcode", "providers": {"sp": {"models": {}}}}`)
	cfg, sp, err := LoadAll(o)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.Providers["oc"]; ok || sp.ConfigSource != SourceSpringcode {
		t.Fatalf("file value not honoured: %v %q", cfg.Providers, sp.ConfigSource)
	}
	o.Source = SourceOpencode
	cfg, sp, err = LoadAll(o)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.Providers["oc"]; !ok || sp.ConfigSource != SourceOpencode {
		t.Fatalf("flag not honoured: %v %q", cfg.Providers, sp.ConfigSource)
	}
	o.Source = "nope"
	if _, _, err = LoadAll(o); err == nil {
		t.Fatal("bad flag value accepted")
	}
}

func TestProjectSpringcodeWins(t *testing.T) {
	o, _ := srcEnv(t, ocFile, spFile)
	writeFile(t, filepath.Join(o.ProjectDir, "opencode.json"), `{"model": "proj/oc"}`)
	writeFile(t, filepath.Join(o.ProjectDir, "springcode.jsonc"), `{"model": "proj/sp", "sidebar": {"minWidth": 60}}`)
	cfg, sp, err := LoadAll(o)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Model != "proj/sp" || sp.SidebarMinWidth != 60 {
		t.Errorf("model %q minWidth %d", cfg.Model, sp.SidebarMinWidth)
	}
	if _, ok := cfg.Providers["oc"]; !ok {
		t.Error("global providers lost in merge")
	}
}

func TestAgentBlocksAndMaxParallel(t *testing.T) {
	dir := t.TempDir()
	proj := t.TempDir()
	g := filepath.Join(dir, "opencode.jsonc")
	sp := filepath.Join(dir, "springcode.jsonc")
	writeFile(t, g, `{"agent": {"a": {"description": "old"}}}`)
	writeFile(t, sp, `{"agents": {"b": {"description": "new"}}, "subagents": {"maxParallel": 5}}`)
	cfg, spring, err := LoadAll(LoadOptions{OpencodeGlobal: g, SpringGlobal: sp, ProjectDir: proj})
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.AgentBlocks) != 2 || cfg.AgentBlocks[0].Agents[0].Name != "a" || cfg.AgentBlocks[1].Agents[0].Name != "b" {
		t.Fatalf("blocks = %v", cfg.AgentBlocks)
	}
	if spring.MaxParallel != 5 {
		t.Fatalf("maxParallel = %d", spring.MaxParallel)
	}
	_, def, err := LoadAll(LoadOptions{OpencodeGlobal: g, ProjectDir: proj, Source: "opencode"})
	if err != nil || def.MaxParallel != 3 {
		t.Fatalf("default maxParallel = %d, %v", def.MaxParallel, err)
	}
}

func TestSkillsSettings(t *testing.T) {
	dir := t.TempDir()
	sp := filepath.Join(dir, "springcode.jsonc")
	writeFile(t, sp, `{"skills": {"paths": ["/x"], "source": "opencode", "disabled": ["a"]}}`)
	_, s, err := LoadAll(LoadOptions{SpringGlobal: sp, ProjectDir: t.TempDir()})
	if err != nil || len(s.SkillPaths) != 1 || s.SkillsSource != "opencode" || len(s.SkillsDisabled) != 1 {
		t.Fatalf("%+v %v", s, err)
	}
	_, d, _ := LoadAll(LoadOptions{ProjectDir: t.TempDir()})
	if d.SkillsSource != "both" {
		t.Fatalf("skills.source should default to both, got %q", d.SkillsSource)
	}
}

func TestSkillPathsRelativeToConfigFile(t *testing.T) {
	dir := t.TempDir()
	sp := filepath.Join(dir, "springcode.jsonc")
	writeFile(t, sp, `{"skills": {"paths": ["my/skills", "/abs/s"]}}`)
	_, s, err := LoadAll(LoadOptions{SpringGlobal: sp, ProjectDir: t.TempDir()})
	if err != nil || len(s.SkillPaths) != 2 || s.SkillPaths[0] != filepath.Join(dir, "my/skills") || s.SkillPaths[1] != "/abs/s" {
		t.Fatalf("%v %v", s.SkillPaths, err)
	}
}

func TestSpringTheme(t *testing.T) {
	for _, c := range []struct{ sp, want string }{
		{`{"theme": "Crush"}`, "crush"},
		{`{"theme": 3}`, ""},
		{`{"sidebar": {"minWidth": 80}}`, ""},
	} {
		o, _ := srcEnv(t, "", c.sp)
		_, sp, err := LoadAll(o)
		if err != nil {
			t.Fatal(err)
		}
		if sp.Theme != c.want {
			t.Errorf("%s: Theme = %q, want %q", c.sp, sp.Theme, c.want)
		}
	}
}

func TestOpencodeThemeIgnored(t *testing.T) {
	for _, src := range []string{"", SourceBoth, SourceOpencode, SourceSpringcode} {
		o, _ := srcEnv(t, `{"theme":"tokyonight"}`, `{"sidebar": {"minWidth": 80}}`)
		o.Source = src
		_, sp, err := LoadAll(o)
		if err != nil {
			t.Fatal(err)
		}
		if sp.Theme != "" {
			t.Errorf("source %q: Theme = %q, want empty", src, sp.Theme)
		}
	}
	o, _ := srcEnv(t, `{"theme":"tokyonight"}`, `{"theme":"meta"}`)
	o.Source = SourceOpencode
	if _, sp, err := LoadAll(o); err != nil || sp.Theme != "meta" {
		t.Errorf("opencode source: Theme = %q, err %v", sp.Theme, err)
	}
}
