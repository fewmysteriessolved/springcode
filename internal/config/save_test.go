package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tailscale/hujson"
)

func TestSavePreservesComments(t *testing.T) {
	path := filepath.Join(t.TempDir(), "springcode.jsonc")
	src := `{
  // my settings
  "model": "a/b", // trailing note
  "sidebar": {
    "sections": ["logo", "files"]
  }
}
`
	writeFile(t, path, src)
	err := SaveSpring(path, func(v *hujson.Value) error {
		if err := SetPath(v, false, "sidebar", "logo"); err != nil {
			return err
		}
		return SetPath(v, false, "mcp", "github", "enabled")
	})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	got := string(b)
	for _, want := range []string{"// my settings", `"model": "a/b", // trailing note`, `"sections": ["logo", "files"]`,
		"\n    \"logo\": false", "\n  \"mcp\": {\n    \"github\": {\n      \"enabled\": false\n    }\n  }\n}"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	sp, err := LoadSpring(path)
	if err != nil || sp.SidebarLogo || strings.Join(sp.SidebarSections, ",") != "logo,files" {
		t.Fatalf("reload: %+v, %v", sp, err)
	}

	// Replacing and deleting keep the rest intact.
	err = SaveSpring(path, func(v *hujson.Value) error {
		if err := SetPath(v, []string{"files"}, "sidebar", "sections"); err != nil {
			return err
		}
		DeletePath(v, "mcp", "github")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(path)
	if got := string(b); !strings.Contains(got, "// my settings") || strings.Contains(got, "github") ||
		!strings.Contains(got, `"sections": ["files"]`) {
		t.Errorf("after replace/delete:\n%s", got)
	}
}

func TestSaveCreatesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new", "dir", "springcode.jsonc")
	if err := SaveSpring(path, func(v *hujson.Value) error { return SetPath(v, true, "statusbar", "hidden") }); err != nil {
		t.Fatal(err)
	}
	sp, err := LoadSpring(path)
	if err != nil || !sp.StatusbarHidden {
		t.Fatalf("reload: %+v, %v", sp, err)
	}
	b, _ := os.ReadFile(path)
	if string(b) != "{\n  \"statusbar\": {\n    \"hidden\": true\n  }\n}\n" {
		t.Errorf("new file = %q", b)
	}
}

func TestSaveMode0600(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "springcode.jsonc")
	writeFile(t, path, "{}\n") // 0644
	if err := SaveSpring(path, func(v *hujson.Value) error { return SetPath(v, 100, "sidebar", "minWidth") }); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", fi.Mode().Perm())
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 {
		t.Errorf("temp file left behind: %v", ents)
	}
	// A failing patch leaves the file untouched.
	if err := SaveSpring(path, func(*hujson.Value) error { return os.ErrInvalid }); err == nil {
		t.Fatal("patch error not returned")
	}
	if sp, _ := LoadSpring(path); sp.SidebarMinWidth != 100 {
		t.Error("file changed by a failed patch")
	}
}

// A bare-string permission becomes an object keeping its value for the
// other keys.
func TestSetPermissionBareString(t *testing.T) {
	path := filepath.Join(t.TempDir(), "springcode.jsonc")
	writeFile(t, path, `{"permission": "allow"}`)
	if err := SaveSpring(path, func(v *hujson.Value) error { return SetPermission(v, "bash", "deny") }); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Permission["bash"] != "deny" || cfg.Permission["edit"] != "allow" || cfg.Permission["write"] != "allow" {
		t.Fatalf("permission = %v", cfg.Permission)
	}
}

func TestSidebarLogo(t *testing.T) {
	path := filepath.Join(t.TempDir(), "springcode.jsonc")
	if s, _ := LoadSpring(path); !s.SidebarLogo {
		t.Error("logo should default to on")
	}
	writeFile(t, path, `{"sidebar": {"logo": false}}`)
	if s, _ := LoadSpring(path); s.SidebarLogo {
		t.Error("sidebar.logo false not read")
	}
}

// A springcode entry {"enabled": false} overrides a server defined in the
// opencode config, whatever shape either file uses.
func TestMCPOverrideMerge(t *testing.T) {
	t.Setenv("GH_TOKEN", "secret")
	oc := `{"mcp": {"servers": {"github": {"command": ["gh-mcp"]}},
		"remote": {"url": "https://r.x/mcp", "headers": {"Authorization": "Bearer {env:GH_TOKEN}"}}}}`
	sp := `{"mcp": {"github": {"enabled": false}, "mine": {"command": ["m"]}, "ghost": {"enabled": false}}}`
	o, _ := srcEnv(t, oc, sp)
	cfg, _, err := LoadAll(o)
	if err != nil {
		t.Fatal(err)
	}
	gh := cfg.MCP["github"]
	if !gh.Disabled || len(gh.Command) != 1 || !gh.FromOpencode {
		t.Errorf("github = %+v", gh)
	}
	if m := cfg.MCP["mine"]; m.FromOpencode || m.Disabled {
		t.Errorf("mine = %+v", m)
	}
	if _, ok := cfg.MCP["ghost"]; ok {
		t.Error("an override with nothing to override became a server")
	}
	r := cfg.MCP["remote"]
	if r.Headers["Authorization"] != "Bearer secret" || r.AuthRef != "Bearer {env:GH_TOKEN}" {
		t.Errorf("remote headers %v, ref %q", r.Headers, r.AuthRef)
	}

	// enabled wins over an older disabled.
	o2, _ := srcEnv(t, `{"mcp": {"x": {"command": ["x"], "disabled": true}}}`, `{"mcp": {"x": {"enabled": true}}}`)
	cfg, _, _ = LoadAll(o2)
	if cfg.MCP["x"].Disabled {
		t.Error("enabled: true did not override disabled: true")
	}
}

func TestMCPPath(t *testing.T) {
	v, _ := hujson.Parse([]byte(`{"mcp": {"servers": {"a": {}}}}`))
	if got := strings.Join(MCPPath(&v, "a"), "/"); got != "mcp/servers/a" {
		t.Errorf("nested: %s", got)
	}
	if got := strings.Join(MCPPath(&v, "b"), "/"); got != "mcp/servers/b" {
		t.Errorf("new entry beside nested ones: %s", got)
	}
	f, _ := hujson.Parse([]byte(`{"mcp": {"a": {}}}`))
	if got := strings.Join(MCPPath(&f, "b"), "/"); got != "mcp/b" {
		t.Errorf("flat: %s", got)
	}
}
