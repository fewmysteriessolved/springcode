package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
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

// Comments inside an empty object, and after the last member, survive a
// toggle (first insert) and a remove (object emptied).
func TestSavePreservesCommentsInObjects(t *testing.T) {
	path := filepath.Join(t.TempDir(), "springcode.jsonc")
	writeFile(t, path, "{\n  \"mcp\": {\n    // \"github\": {\"command\": [\"gh\"]},\n  }\n}\n")
	set := func(v *hujson.Value) error {
		return SetPath(v, false, append(MCPPath(v, "oc"), "enabled")...)
	}
	if err := SaveSpring(path, set); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), `// "github": {"command": ["gh"]},`) {
		t.Fatalf("commented-out server lost on insert:\n%s", b)
	}
	if sp, err := LoadSpring(path); err != nil {
		t.Fatalf("not valid after insert: %v\n%s", err, b)
	} else {
		_ = sp
	}
	if err := SaveSpring(path, func(v *hujson.Value) error { DeletePath(v, "mcp", "oc"); return nil }); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(path)
	if !strings.Contains(string(b), `// "github"`) || strings.Contains(string(b), `"oc"`) {
		t.Fatalf("after remove:\n%s", b)
	}

	// A comment in an otherwise empty file, and a trailing note after the
	// last member.
	writeFile(t, path, "{\n  // add settings here\n}\n")
	if err := SaveSpring(path, func(v *hujson.Value) error { return SetPath(v, true, "statusbar", "hidden") }); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); !strings.Contains(string(b), "// add settings here") {
		t.Fatalf("top comment lost:\n%s", b)
	}
	writeFile(t, path, "{\"mcp\": {\"a\": {\"command\": [\"x\"]}\n  // trailing note\n}}\n")
	if err := SaveSpring(path, func(v *hujson.Value) error { DeletePath(v, "mcp", "a"); return nil }); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); !strings.Contains(string(b), "// trailing note") {
		t.Fatalf("trailing note lost:\n%s", b)
	}
	// A same-line comment after the last member stays on that member's line.
	writeFile(t, path, "{\n  \"a\": 1, // keep\n}\n")
	if err := SaveSpring(path, func(v *hujson.Value) error { return SetPath(v, 2, "b") }); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); !strings.Contains(string(b), "\"a\": 1, // keep\n") {
		t.Fatalf("same-line comment moved:\n%s", b)
	}
}

// An override saved into the "servers" shape still wins on reload over an
// opencode flat entry with an explicit enabled: only file order decides.
func TestOverrideSurvivesReload(t *testing.T) {
	oc := `{"mcp": {"gh": {"type": "local", "command": ["x"], "enabled": true,
		"headers": {"Authorization": "Bearer old"}}}}`
	sp := `{"mcp": {"servers": {"other": {"command": ["o"]}}}}`
	o, _ := srcEnv(t, oc, sp)
	err := SaveSpring(o.SpringGlobal, func(v *hujson.Value) error {
		p := MCPPath(v, "gh")
		if err := SetPath(v, false, append(p, "enabled")...); err != nil {
			return err
		}
		return SetPath(v, "Bearer {env:NEW}", append(p, "headers", "Authorization")...)
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg, _, err := LoadAll(o)
	if err != nil {
		t.Fatal(err)
	}
	gh := cfg.MCP["gh"]
	if !gh.Disabled || gh.AuthRef != "Bearer {env:NEW}" || !gh.FromOpencode {
		t.Fatalf("gh = %+v", gh)
	}
	if _, ok := cfg.MCP["other"]; !ok {
		t.Error("nested server lost")
	}
}

// Saving through a symlink writes the target and keeps the link.
func TestSaveFollowsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "dotfiles", "springcode.jsonc")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, target, "{}\n")
	link := filepath.Join(dir, "springcode.jsonc")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := SaveSpring(link, func(v *hujson.Value) error { return SetPath(v, false, "sidebar", "logo") }); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(link)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("symlink replaced: %v %v", fi.Mode(), err)
	}
	if b, _ := os.ReadFile(target); !strings.Contains(string(b), `"logo": false`) {
		t.Fatalf("target not written:\n%s", b)
	}
}

// A kept or moved // comment never swallows the tokens after it: each case
// gives valid output with every member present.
func TestSaveLineCommentsNeverSwallow(t *testing.T) {
	cases := []struct {
		name, src string
		patch     func(v *hujson.Value) error
		want      map[string]any // the mcp (or root) object after the patch
		at        []string
	}{
		{"delete only member after comment", "{\"mcp\": {\n // c\n \"a\": 1 }}",
			func(v *hujson.Value) error { DeletePath(v, "mcp", "a"); return nil }, map[string]any{}, []string{"mcp"}},
		{"delete first member after comment", "{\"mcp\": {\n // c\n \"a\": 1, \"b\": 2}}",
			func(v *hujson.Value) error { DeletePath(v, "mcp", "a"); return nil }, map[string]any{"b": float64(2)}, []string{"mcp"}},
		{"insert after same-line comment", "{\"mcp\": {\"a\": {}, // c\n}}",
			func(v *hujson.Value) error { return SetPath(v, 2, "mcp", "b") },
			map[string]any{"a": map[string]any{}, "b": float64(2)}, []string{"mcp"}},
		{"insert into one-line object with trailing comment", "{\"a\": 1 // c\n}",
			func(v *hujson.Value) error { return SetPath(v, 2, "b") },
			map[string]any{"a": float64(1), "b": float64(2)}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "springcode.jsonc")
			writeFile(t, path, c.src)
			if err := SaveSpring(path, c.patch); err != nil {
				t.Fatalf("save: %v", err)
			}
			b, _ := os.ReadFile(path)
			std, err := hujson.Standardize(append([]byte(nil), b...)) // Standardize works in place
			if err != nil {
				t.Fatalf("invalid output %v:\n%s", err, b)
			}
			var got map[string]any
			if err := json.Unmarshal(std, &got); err != nil {
				t.Fatal(err)
			}
			obj := any(got)
			for _, k := range c.at {
				obj = obj.(map[string]any)[k]
			}
			if !reflect.DeepEqual(obj, c.want) {
				t.Fatalf("got %v, want %v:\n%s", obj, c.want, b)
			}
			if !strings.Contains(string(b), "// c") {
				t.Errorf("comment lost:\n%s", b)
			}
		})
	}
}

// The safety net refuses an edit whose result differs from the same patch
// applied to the comment-free file, and writes nothing.
func TestSaveSafetyNetRefuses(t *testing.T) {
	path := filepath.Join(t.TempDir(), "springcode.jsonc")
	src := "{\n  // c\n  \"a\": 1\n}\n"
	writeFile(t, path, src)
	// Adds "b", then (like the old bug) glues a line comment to the next
	// token, but only where the file has a comment.
	corrupt := func(v *hujson.Value) error {
		if err := SetPath(v, 2, "b"); err != nil {
			return err
		}
		obj := v.Value.(*hujson.Object)
		for i := range obj.Members {
			if e := obj.Members[i].Name.BeforeExtra; hasComment(e) {
				obj.Members[i].Name.BeforeExtra = hujson.Extra(" // c ")
			}
		}
		return nil
	}
	err := SaveSpring(path, corrupt)
	if !errors.Is(err, ErrUnsafeEdit) {
		t.Fatalf("err = %v, want ErrUnsafeEdit", err)
	}
	if b, _ := os.ReadFile(path); string(b) != src {
		t.Fatalf("file changed:\n%s", b)
	}
}
