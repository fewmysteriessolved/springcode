package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadV2(t *testing.T) {
	t.Setenv("LMONSTER_API_KEY", "k1")
	cfg, err := Load("testdata/v2.jsonc", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := cfg.Providers["lmonster"]
	if p.APIKey != "k1" || p.BaseURL != "https://lmonster.iawiki.org/v1" || !p.Supported {
		t.Fatalf("bad provider: %+v", p)
	}
	if got := p.Models["unsloth-qwen3.8-27b"].Context; got != 32768 {
		t.Fatalf("context = %d", got)
	}
	if cfg.Model != "lmonster/unsloth-qwen3.8-27b" {
		t.Fatalf("model = %q", cfg.Model)
	}
}

func TestLoadV1(t *testing.T) {
	cfg, err := Load("testdata/v1.json", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Providers["openrouter"].Supported {
		t.Error("openrouter should be supported")
	}
	if cfg.Providers["claude"].Supported {
		t.Error("claude should not be supported")
	}
	m := cfg.Providers["openrouter"].Models["qwen/qwen3-coder"]
	if m.ModelID != "qwen/qwen3-coder" || m.Context != 262144 {
		t.Errorf("bad model: %+v", m)
	}
	if got := cfg.Providers["claude"].Models["sonnet"].ModelID; got != "claude-sonnet-4" {
		t.Errorf("v1 id = %q", got)
	}
}

func TestProjectOverrides(t *testing.T) {
	dir := t.TempDir()
	copyFile(t, "testdata/project.json", filepath.Join(dir, "opencode.json"))
	cfg, err := Load("testdata/v2.jsonc", dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Model != "openrouter/qwen/qwen3-coder" {
		t.Fatalf("model = %q", cfg.Model)
	}
	if !cfg.MCP["hexstrike-ai"].Disabled {
		t.Fatal("mcp not disabled")
	}
	if _, ok := cfg.Providers["lmonster"]; !ok {
		t.Fatal("global provider lost in merge")
	}
}

func TestResolve(t *testing.T) {
	t.Setenv("LMONSTER_API_KEY", "k")
	cfg, err := Load("testdata/v2.jsonc", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_, m, err := cfg.Resolve("lmonster/muse-glimmer")
	if err != nil || m.ModelID != "meta/muse-glimmer" {
		t.Fatalf("got %+v, %v", m, err)
	}
	cfg2, err := Load("testdata/v1.json", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p, m, err := cfg2.Resolve("openrouter/qwen/qwen3-coder")
	if err != nil || p.ID != "openrouter" || m.ModelID != "qwen/qwen3-coder" {
		t.Fatalf("got %+v %+v, %v", p, m, err)
	}
	_, _, err = cfg.Resolve("nope/x")
	if err == nil || !strings.Contains(err.Error(), `unknown provider "nope"`) {
		t.Fatalf("err = %v", err)
	}
	if _, _, err = cfg.Resolve("lmonster/zzz"); err == nil {
		t.Fatal("expected unknown model error")
	}
	if _, _, err = cfg.Resolve("noslash"); err == nil {
		t.Fatal("expected format error")
	}
}

func TestEnvMissing(t *testing.T) {
	t.Setenv("LMONSTER_API_KEY", "")
	cfg, err := Load("testdata/v2.jsonc", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Providers["lmonster"].APIKey != "" {
		t.Fatal("expected empty key")
	}
}

func TestConfigSyntaxError(t *testing.T) {
	_, err := Load("testdata/bad.jsonc", t.TempDir())
	var se *SyntaxError
	if !errors.As(err, &se) {
		t.Fatalf("err = %v (%T)", err, err)
	}
	if se.Line != 4 || !strings.HasSuffix(se.File, "bad.jsonc") {
		t.Fatalf("got %+v", se)
	}
	if !strings.HasPrefix(se.Error(), se.File+":4: ") {
		t.Fatalf("message = %q", se.Error())
	}
}

func TestMissingGlobalIsOK(t *testing.T) {
	cfg, err := Load(filepath.Join(t.TempDir(), "none.json"), t.TempDir())
	if err != nil || cfg == nil {
		t.Fatalf("got %v, %v", cfg, err)
	}
}

func TestDefaultGlobalPathEnv(t *testing.T) {
	t.Setenv("OPENCODE_CONFIG", "/x/y.json")
	if got := DefaultGlobalPath(); got != "/x/y.json" {
		t.Fatalf("got %q", got)
	}
}

func TestLoadSpringDefaults(t *testing.T) {
	s, err := LoadSpring(filepath.Join(t.TempDir(), "missing.jsonc"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(s.SidebarSections, ",") != "logo,session,model,context,files,agents,mcp" || s.SidebarMinWidth != 100 || s.StatusbarHidden || !s.SidebarLogo {
		t.Fatalf("got %+v", s)
	}
	if got := strings.Join(s.StatusbarItems, ","); got != "mode,model,ctx,speed,files,agents,mcp" {
		t.Errorf("default statusbar.items = %q", got)
	}
}

func TestLoadSpringOverrides(t *testing.T) {
	path := filepath.Join(t.TempDir(), "springcode.jsonc")
	writeFile(t, path, `{"sidebar":{"sections":["files"],"minWidth":80},"statusbar":{"hidden":true,"items":["mode","path"]}, // c
}`)
	s, err := LoadSpring(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(s.SidebarSections, ",") != "files" || s.SidebarMinWidth != 80 || !s.StatusbarHidden {
		t.Fatalf("got %+v", s)
	}
	if got := strings.Join(s.StatusbarItems, ","); got != "mode,path" {
		t.Errorf("statusbar.items = %q", got)
	}
}

func TestMCPFlatShape(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "opencode.json"), `{"mcp":{
		"hexstrike-ai":{"type":"local","command":["hexstrike","--x"],"disabled":true,"cwd":"/tmp","environment":{"KEY":"v"}},
		"remote":{"type":"remote","url":"https://e.x/mcp","enabled":false,"headers":{"Authorization":"Bearer x"}},
		"on":{"type":"local","command":["a"]}}}`)
	cfg, err := Load(filepath.Join(dir, "none.json"), dir)
	if err != nil {
		t.Fatal(err)
	}
	h := cfg.MCP["hexstrike-ai"]
	if !h.Disabled || h.Type != "local" || len(h.Command) != 2 || h.Cwd != "/tmp" || h.Environment["KEY"] != "v" {
		t.Fatalf("hexstrike: %+v", h)
	}
	if r := cfg.MCP["remote"]; !r.Disabled || r.URL != "https://e.x/mcp" || r.Headers["Authorization"] != "Bearer x" {
		t.Fatalf("remote: %+v", r)
	}
	if cfg.MCP["on"].Disabled {
		t.Fatal("on should be enabled")
	}
}

func TestPermissionBareString(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "opencode.json"), `{"permission":"allow"}`)
	cfg, err := Load(filepath.Join(dir, "none.json"), dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Permission["bash"] != "allow" || cfg.Permission["edit"] != "allow" || cfg.Permission["write"] != "allow" {
		t.Fatalf("got %v", cfg.Permission)
	}
}

// cwd: a leading ~ is the home directory; a relative path is resolved
// against the directory of the file that set it. command[0] expands ~ too.
func TestMCPCwdAndCommand(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := t.TempDir()
	proj := filepath.Join(dir, "proj")
	if err := os.Mkdir(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	global := filepath.Join(dir, "cfg", "opencode.jsonc")
	if err := os.Mkdir(filepath.Dir(global), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, global, `{"mcp":{
		"tilde":{"command":["~/bin/srv","~/arg"],"cwd":"~/work"},
		"rel":{"command":["srv"],"cwd":"tools/x"},
		"abs":{"command":["/usr/bin/srv"],"cwd":"/opt/x"}}}`)
	writeFile(t, filepath.Join(proj, "opencode.json"), `{"mcp":{"servers":{"proj":{"command":["srv"],"cwd":"sub"}}}}`)
	cfg, err := Load(global, proj)
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string][2]string{
		"tilde": {filepath.Join(home, "work"), filepath.Join(home, "bin/srv")},
		"rel":   {filepath.Join(dir, "cfg", "tools/x"), "srv"},
		"abs":   {"/opt/x", "/usr/bin/srv"},
		"proj":  {filepath.Join(proj, "sub"), "srv"},
	}
	for name, want := range cases {
		s := cfg.MCP[name]
		if s.Cwd != want[0] || len(s.Command) == 0 || s.Command[0] != want[1] {
			t.Errorf("%s: cwd %q command %v, want %q %q", name, s.Cwd, s.Command, want[0], want[1])
		}
	}
	if got := cfg.MCP["tilde"].Command[1]; got != "~/arg" {
		t.Errorf("only command[0] expands: %q", got)
	}
}
