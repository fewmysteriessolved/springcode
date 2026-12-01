package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/permission"
)

// put writes a file and the folders it is in.
func put(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, text)
}

func load(t *testing.T, o LoadOptions) (*Config, Spring) {
	t.Helper()
	cfg, sp, err := LoadAll(o)
	if err != nil {
		t.Fatal(err)
	}
	return cfg, sp
}

// nested is srcEnv with the working directory two folders below the project:
// root/a/b.
func nested(t *testing.T, oc, sp string) (o LoadOptions, root string) {
	t.Helper()
	o, _ = srcEnv(t, oc, sp)
	root = o.ProjectDir
	o.ProjectDir = filepath.Join(root, "a", "b")
	if err := os.MkdirAll(o.ProjectDir, 0o755); err != nil {
		t.Fatal(err)
	}
	return o, root
}

func wantNotes(t *testing.T, got []string, want ...string) {
	t.Helper()
	if len(got) != len(want) || len(want) > 0 && !reflect.DeepEqual(got, want) {
		t.Errorf("notes %q\nwant  %q", got, want)
	}
}

// Spec case 4: a list of skills used to stop startup.
func TestSkillsArray(t *testing.T) {
	o, d := srcEnv(t, `{"skills": ["sk/a", "https://x.example/tok", "/abs", "~/h", 4, "HTTP://y"]}`,
		`{"skills": {"paths": ["own"], "disabled": ["n"]}}`)
	writeFile(t, filepath.Join(o.ProjectDir, "opencode.json"), `{"skills": ["p"]}`)
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfg, sp := load(t, o)
	want := []string{filepath.Join(d, "sk/a"), "/abs", filepath.Join(home, "h"), filepath.Join(d, "own"), filepath.Join(o.ProjectDir, "p")}
	if !reflect.DeepEqual(sp.SkillPaths, want) || !reflect.DeepEqual(sp.SkillsDisabled, []string{"n"}) {
		t.Errorf("paths %q\nwant  %q, %v", sp.SkillPaths, want, sp.SkillsDisabled)
	}
	oc := o.OpencodeGlobal
	wantNotes(t, cfg.Notes, oc+": skipped skills[1]: URLs are not supported",
		oc+": skipped skills[4]: must be a string, not a number",
		oc+": skipped skills[5]: URLs are not supported")

	// The object form means the same: paths add up and URLs are skipped.
	o, d = srcEnv(t, `{"skills": {"paths": ["one", "https://x.example/tok", 4]}}`, `{"skills": {"paths": ["two"]}}`)
	cfg, sp = load(t, o)
	if !reflect.DeepEqual(sp.SkillPaths, []string{filepath.Join(d, "one"), filepath.Join(d, "two")}) {
		t.Errorf("paths = %q", sp.SkillPaths)
	}
	wantNotes(t, cfg.Notes, o.OpencodeGlobal+": skipped skills.paths[1]: URLs are not supported",
		o.OpencodeGlobal+": skipped skills.paths[2]: must be a string, not a number")
}

// Spec case 5: the object form used to stop startup.
func TestModelObject(t *testing.T) {
	o, _ := srcEnv(t, `{"model": {"providerID": "a", "model": "b/c", "variant": "old"}}`, "")
	cfg, _ := load(t, o)
	if cfg.Model != "a/b/c" || cfg.Variant != "old" {
		t.Errorf("%q %q", cfg.Model, cfg.Variant)
	}
	wantNotes(t, cfg.Notes, `model variant "old" is not applied yet`)
	// Nothing of it is left once another file names a model.
	writeFile(t, o.SpringGlobal, `{"model": {"providerID": "x", "model": "y"}}`)
	if cfg, _ = load(t, o); cfg.Model != "x/y" || cfg.Variant != "" || len(cfg.Notes) != 0 {
		t.Errorf("%q %q %q", cfg.Model, cfg.Variant, cfg.Notes)
	}
	for _, bad := range []string{`{}`, `{"providerID": "a"}`, `{"providerID": "a/b", "model": "c"}`, `{"providerID": 1, "model": "c"}`,
		`{"providerID": "a", "model": "c", "variant": 1}`, `"noslash"`, `"/x"`, `"x/"`, `""`, `null`, `["a/b"]`, `true`} {
		writeFile(t, o.SpringGlobal, `{"model": `+bad+`}`)
		cfg, _ := load(t, o)
		if cfg.Model != "a/b/c" || len(cfg.Notes) != 2 || !strings.HasPrefix(cfg.Notes[0], o.SpringGlobal+": skipped model: ") {
			t.Errorf("%s: %q %q", bad, cfg.Model, cfg.Notes)
		}
	}
}

// Spec case 6: a variant used to make the model unknown.
func TestModelVariant(t *testing.T) {
	for in, want := range map[string][2]string{"a/b#high": {"a/b", "high"}, "a/b": {"a/b", ""}, "a/b#": {"a/b#", ""},
		"a/b/c#x": {"a/b/c", "x"}, "a#x/b": {"a#x/b", ""}, "a#x": {"a#x", ""}, "a/b#c#d": {"a/b#c", "d"}, "a/#x": {"a/#x", ""}, "": {}} {
		if ref, v := ParseModelRef(in); ref != want[0] || v != want[1] {
			t.Errorf("%q: %q %q", in, ref, v)
		}
	}
	const providers = `"providers": {"a": {"models": {"b": {}, "k#1": {}}}}`
	o, _ := srcEnv(t, `{"model": "a/b#high", `+providers+`}`, "")
	cfg, _ := load(t, o)
	if cfg.Model != "a/b" || cfg.Variant != "high" {
		t.Errorf("%q %q", cfg.Model, cfg.Variant)
	}
	wantNotes(t, cfg.Notes, `model variant "high" is not applied yet`)
	if _, m, err := cfg.Resolve("a/b#low"); err != nil || m.ModelID != "b" {
		t.Errorf("%+v %v", m, err)
	}
	// The flag replaces the model and its variant.
	o.Model = "a/b"
	if cfg, _ = load(t, o); cfg.Model != "a/b" || cfg.Variant != "" || len(cfg.Notes) != 0 {
		t.Errorf("%q %q %q", cfg.Model, cfg.Variant, cfg.Notes)
	}
	// A key with # in it.
	for in, want := range map[string][2]string{"a/k#1": {"a/k#1", ""}, "a/k#1#max": {"a/k#1", "max"}} {
		o.Model = in
		cfg, _ := load(t, o)
		if cfg.Model != want[0] || cfg.Variant != want[1] {
			t.Errorf("%s: %q %q", in, cfg.Model, cfg.Variant)
		}
		if _, m, err := cfg.Resolve(in); err != nil || m.ModelID != "k#1" {
			t.Errorf("%s: %+v %v", in, m, err)
		}
	}
	o.Model = ""
	writeFile(t, o.OpencodeGlobal, `{"model": {"providerID": "a", "model": "k#1"}, `+providers+`}`)
	if cfg, _ = load(t, o); cfg.Model != "a/k#1" || cfg.Variant != "" {
		t.Errorf("%q %q", cfg.Model, cfg.Variant)
	}
}

// Spec case 7: {file:} used to be literal text.
func TestFileRef(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("KEYDIR", "keys")
	t.Setenv("TRICK", "{file:k}")
	o, d := srcEnv(t, `{"providers": {
		"rel": {"settings": {"apiKey": "x-{file:k}-y"}},
		"home": {"settings": {"apiKey": "{file:~/k}"}},
		"abs": {"settings": {"apiKey": "{file:`+filepath.Join(home, "k")+`}"}},
		"env": {"settings": {"apiKey": "{file:{env:KEYDIR}/k}"}},
		"twice": {"settings": {"apiKey": "{file:nested}{env:TRICK}"}},
		"gone": {"settings": {"apiKey": "{file:~/nope}", "baseURL": "http://h"}}},
		"mcp": {"m": {"url": "http://m", "headers": {"Authorization": "Bearer {file:k}"}}},
		"agent": {"g": {"prompt": "{file:k}"}}}`, "")
	writeFile(t, filepath.Join(d, "k"), "\n s3cret\n\n")
	writeFile(t, filepath.Join(d, "nested"), "{env:KEYDIR}{file:k}")
	writeFile(t, filepath.Join(home, "k"), "homekey\r\n")
	put(t, filepath.Join(d, "keys", "k"), "envkey")
	writeFile(t, filepath.Join(o.ProjectDir, "opencode.json"), `{"providers": {"proj": {"settings": {"apiKey": "{file:k}"}}}}`)
	writeFile(t, filepath.Join(o.ProjectDir, "k"), "projkey")
	cfg, _ := load(t, o)
	for id, want := range map[string]string{"rel": "x-s3cret-y", "home": "homekey", "abs": "homekey", "env": "envkey",
		"twice": "{env:KEYDIR}{file:k}{file:k}", "gone": "", "proj": "projkey"} {
		if got := cfg.Providers[id].APIKey; got != want {
			t.Errorf("%s: %q want %q", id, got, want)
		}
	}
	if m := cfg.MCP["m"]; m.Headers["Authorization"] != "Bearer s3cret" || m.AuthRef != "Bearer {file:k}" {
		t.Errorf("mcp %+v", m)
	}
	if got := string(cfg.AgentBlocks[0].Agents[0].Raw); got != `{"prompt": "{file:k}"}` {
		t.Errorf("agent %s (internal/agents expands it)", got)
	}
	wantNotes(t, cfg.Notes, o.OpencodeGlobal+": cannot read ~/nope")

	if s, err := Expand(o.OpencodeGlobal, "Bearer {file:k}"); err != nil || s != "Bearer s3cret" {
		t.Errorf("Expand: %q %v", s, err)
	}
	if _, err := Expand(o.OpencodeGlobal, "{file:nope}"); err == nil || err.Error() != "cannot read nope" {
		t.Errorf("Expand: %v", err)
	}
}

// A directory is not a file that can be read.
func TestFileRefUnreadable(t *testing.T) {
	o, d := srcEnv(t, `{"providers": {"p": {"name": "a{file:dir}b"}}}`, "")
	if err := os.Mkdir(filepath.Join(d, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg, _ := load(t, o)
	if got := cfg.Providers["p"].Name; got != "ab" {
		t.Errorf("%q", got)
	}
	wantNotes(t, cfg.Notes, o.OpencodeGlobal+": cannot read dir")
}

func TestFileRefInRules(t *testing.T) {
	t.Setenv("EMPTY", "")
	o, d := srcEnv(t, `{"permission": {"read": {"{file:pat}": "{file:eff}"}, "{file:act}": "ask"},
		"permissions": [{"action": "{file:act}", "resource": "x/{file:pat}", "effect": "{file:eff}"}]}`, `{"approval": "{file:app}"}`)
	for name, text := range map[string]string{"pat": "secret/*\n", "eff": "deny\n", "act": "bash", "app": "manual\n", "empty": " \n"} {
		writeFile(t, filepath.Join(d, name), text)
	}
	cfg, sp := load(t, o)
	wantLines(t, lines(cfg.Permissions.Global), "read | secret/* | deny", "shell | * | ask", "shell | x/secret/* | deny")
	if len(cfg.Notes) != 0 || sp.Approval != ApprovalManual {
		t.Errorf("%q %q", cfg.Notes, sp.Approval)
	}

	for _, c := range []struct{ obj, key, msg string }{
		{`{"permission": {"read": {"{file:no}": "deny"}}}`, "permission.read.{file:no}", "cannot read no"},
		{`{"permission": {"read": {"a{file:no}": "deny"}}}`, "permission.read.a{file:no}", "cannot read no"},
		{`{"permission": {"{file:no}": "deny"}}`, "permission.{file:no}", "cannot read no"},
		{`{"permission": {"read": "{file:no}"}}`, "permission.read", "cannot read no"},
		{`{"permission": "{file:no}"}`, "permission", "cannot read no"},
		{`{"permission": {"read": {"a{env:SPRINGCODE_UNSET}": "deny"}}}`, "permission.read.a{env:SPRINGCODE_UNSET}", "SPRINGCODE_UNSET is not set"},
		{`{"permission": {"read": {"{env:EMPTY}": "deny"}}}`, "permission.read.{env:EMPTY}", "must not be empty"},
		{`{"permission": {"read": {"": "deny"}}}`, "permission.read.", "must not be empty"},
		{`{"permission": {"{file:empty}": "deny"}}`, "permission.{file:empty}", "must not be empty"},
		{`{"permission": {"": {"a": "deny"}}}`, "permission.", "must not be empty"},
		{`{"permission": {"read": "{file:pat}"}}`, "permission.read", `must be "allow", "ask" or "deny"`},
		{`{"tools": {"{file:no}": false}}`, "tools.{file:no}", "cannot read no"},
		{`{"tools": {"{file:pat}": 1}}`, "tools.{file:pat}", "must be true or false"},
		{`{"permissions": [{"action": "{file:no}", "resource": "x", "effect": "deny"}]}`, "permissions[0].action", "cannot read no"},
		{`{"permissions": [{"action": "a", "resource": "{env:EMPTY}", "effect": "deny"}]}`, "permissions[0].resource", "must not be empty"},
		{`{"permissions": [{"action": "a", "resource": "x", "effect": "{env:EMPTY}"}]}`, "permissions[0].effect", `must be "allow", "ask" or "deny"`},
	} {
		o, d := srcEnv(t, "\n"+c.obj, "")
		writeFile(t, filepath.Join(d, "pat"), "secret/*")
		writeFile(t, filepath.Join(d, "empty"), "")
		_, _, err := LoadAll(o)
		var re *permission.RuleError
		if !errors.As(err, &re) || re.Key != c.key || re.Msg != c.msg || re.Line != 2 || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: %v", c.obj, err)
		}
	}
	o, _ = srcEnv(t, "", "{\n\"approval\": \"{file:no}\"}")
	_, _, err := LoadAll(o)
	var re *permission.RuleError
	if !errors.As(err, &re) || re.Key != "approval" || re.Line != 2 || re.Msg != "cannot read no" {
		t.Errorf("approval: %v", err)
	}
}

// A model from a file is never named in a message.
func TestFileValueNotInMessages(t *testing.T) {
	o, d := srcEnv(t, `{"model": "{file:m}", "skills": {"source": "{file:m}"}, "mcp": {"x": {"command": "{file:m}"}}}`, "")
	for _, text := range []string{"s3cret/s3cret", "s3cret", "s3cret/a#s3cret"} {
		writeFile(t, filepath.Join(d, "m"), text)
		cfg, _ := load(t, o)
		if _, _, err := cfg.Resolve(cfg.Model); err == nil || strings.Contains(fmt.Sprint(err, cfg.Notes), "s3cret") {
			t.Errorf("%v %q", err, cfg.Notes)
		}
	}
}

// Spec case 8: config in a parent folder used not to be found.
func TestParentConfig(t *testing.T) {
	o, root := nested(t, "", "")
	put(t, filepath.Join(root, "opencode.json"), `{"model": "a/b", "permission": {"bash": "deny"},
		"providers": {"a": {"models": {"b": {}}}},
		"mcp": {"m": {"command": ["./srv"]}, "c": {"command": ["./srv"], "cwd": "w"}, "p": {"command": ["srv"]}}}`)
	put(t, filepath.Join(root, "a", "springcode.jsonc"), `{"approval": "manual", "sidebar": {"minWidth": 70}, "skills": ["sk"]}`)
	cfg, sp := load(t, o)
	if cfg.Model != "a/b" || sp.Approval != ApprovalManual || sp.SidebarMinWidth != 70 {
		t.Errorf("%+v %+v", cfg, sp)
	}
	if !reflect.DeepEqual(sp.SkillPaths, []string{filepath.Join(root, "a", "sk")}) {
		t.Errorf("skills %q", sp.SkillPaths)
	}
	set := cfg.Permissions
	if len(set.Global) != 0 || len(set.Project) != 1 || set.Project[0].Source != filepath.Join(root, "opencode.json") {
		t.Errorf("%+v", set)
	}
	if c := cfg.MCP["m"]; c.Command[0] != "./srv" || c.Cwd != "" {
		t.Errorf("%+v", c)
	}
	if c := cfg.MCP["c"]; c.Command[0] != "./srv" || c.Cwd != filepath.Join(root, "w") {
		t.Errorf("%+v", c)
	}
	if c := cfg.MCP["p"].Command[0]; c != "srv" {
		t.Errorf("command %q", c)
	}
	if !cfg.MCP["m"].FromOpencode {
		t.Error("not from opencode")
	}
}

// A command runs in the working directory, or its cwd: its path stays as
// written in every file.
func TestMCPRelativeCommand(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	const servers = `{"mcp": {"bare": {"command": ["./bin/srv", "./arg"]}, "cwd": {"command": ["../srv"], "cwd": "w"}, "tilde": {"command": ["~/srv"]}}}`
	for _, place := range []string{"opencode global", "springcode global", "parent", "project"} {
		o, root := nested(t, "", "")
		file := map[string]string{"opencode global": o.OpencodeGlobal, "springcode global": o.SpringGlobal,
			"parent": filepath.Join(root, "opencode.json"), "project": filepath.Join(o.ProjectDir, "springcode.json")}[place]
		put(t, file, servers)
		cfg, _ := load(t, o)
		for name, want := range map[string]MCPServer{
			"bare":  {Command: []string{"./bin/srv", "./arg"}},
			"cwd":   {Command: []string{"../srv"}, Cwd: filepath.Join(filepath.Dir(file), "w")},
			"tilde": {Command: []string{filepath.Join(home, "srv")}},
		} {
			if got := cfg.MCP[name]; !reflect.DeepEqual(got.Command, want.Command) || got.Cwd != want.Cwd {
				t.Errorf("%s, %s: %+v", place, name, got)
			}
		}
	}
}

func TestNearestWins(t *testing.T) {
	o, root := nested(t, `{"model": "g/oc"}`, `{"model": "g/sp"}`)
	dirs := []string{root, filepath.Join(root, "a"), filepath.Join(root, "a", "b")}
	for i, dir := range dirs {
		for _, name := range []string{"opencode.json", "opencode.jsonc", ".opencode/opencode.json", ".opencode/opencode.jsonc", "springcode.json", "springcode.jsonc"} {
			put(t, filepath.Join(dir, name), fmt.Sprintf(`{"model": "p/%d-%s", "permission": {"bash": "ask"}}`, i, strings.ReplaceAll(name, "/", "-")))
		}
	}
	cfg, _ := load(t, o)
	var got []string
	for _, r := range cfg.Permissions.Project {
		rel, _ := filepath.Rel(root, r.Source)
		got = append(got, rel)
	}
	var want []string
	for _, class := range []string{"opencode.json", ".opencode/opencode.json", "springcode.json"} {
		for _, dir := range []string{"", "a/", "a/b/"} {
			want = append(want, dir+class, dir+class+"c")
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("order %q\nwant  %q", got, want)
	}
	// Remove the last file again and again: the one before it decides.
	for i := len(want) - 1; i >= 0; i-- {
		cfg, _ := load(t, o)
		dir := strings.Count(strings.ReplaceAll(want[i], ".opencode/", ""), "/")
		name := strings.TrimPrefix(strings.TrimPrefix(want[i], "a/"), "b/")
		if w := fmt.Sprintf("p/%d-%s", dir, strings.ReplaceAll(name, "/", "-")); cfg.Model != w {
			t.Errorf("model %q want %q", cfg.Model, w)
		}
		os.Remove(filepath.Join(root, want[i]))
	}
	if cfg, _ := load(t, o); cfg.Model != "g/sp" {
		t.Errorf("model %q", cfg.Model)
	}
}

func TestDotOpencodeDir(t *testing.T) {
	o, root := nested(t, "", "")
	put(t, filepath.Join(root, ".opencode", "opencode.jsonc"), `{"model": "dot/m", "mcp": {"m": {"command": ["x"], "cwd": "w"}}}`)
	put(t, filepath.Join(o.ProjectDir, "opencode.json"), `{"model": "direct/m"}`)
	cfg, _ := load(t, o)
	if cfg.Model != "dot/m" || cfg.MCP["m"].Cwd != filepath.Join(root, ".opencode", "w") {
		t.Errorf("%q %+v", cfg.Model, cfg.MCP["m"])
	}
	// A file of that name is no folder.
	o, _ = nested(t, "", "")
	writeFile(t, filepath.Join(o.ProjectDir, ".opencode"), "")
	if cfg, _ = load(t, o); len(cfg.Notes) != 0 {
		t.Errorf("%q", cfg.Notes)
	}
}

// A global file on the way up counts once, as the global one, whatever path
// leads to it.
func TestGlobalOnce(t *testing.T) {
	o, root := nested(t, "", "")
	direct := filepath.Join(root, "opencode.json")
	put(t, direct, `{"skills": ["s"], "permission": {"bash": "deny"}}`)
	spring := filepath.Join(root, "a", "springcode.jsonc")
	put(t, spring, `{"permission": {"edit": "ask"}}`)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "opencode.json")
	if err := os.Symlink(direct, file); err != nil {
		t.Fatal(err)
	}
	for _, global := range []string{direct, filepath.Join(link, "opencode.json"), file} {
		for _, dir := range []string{o.ProjectDir, filepath.Join(link, "a", "b")} {
			cfg, sp := load(t, LoadOptions{OpencodeGlobal: global, SpringGlobal: spring, ProjectDir: dir})
			set := cfg.Permissions
			if len(set.Project) != 0 || len(set.Global) != 1 || set.Global[0].Source != global || len(sp.SkillPaths) != 1 {
				t.Errorf("%s from %s: %+v %q", global, dir, set, sp.SkillPaths)
			}
			if set.Switches["edit"].Effect != permission.Ask {
				t.Errorf("switches %+v", set.Switches)
			}
		}
	}
	// Not the global one: an unrelated copy counts beside it.
	cfg, _ := load(t, LoadOptions{OpencodeGlobal: filepath.Join(root, "none.json"), SpringGlobal: spring, ProjectDir: o.ProjectDir})
	if len(cfg.Permissions.Project) != 1 {
		t.Errorf("%+v", cfg.Permissions)
	}
}

// The example of the brief.
func TestBadValueSkipped(t *testing.T) {
	o, _ := srcEnv(t, `{"model":3,"providers":{"x":5,"ok":{"models":{"m":{}}}},"mcp":{"m":7}}`, "")
	cfg, _ := load(t, o)
	if _, ok := cfg.Providers["ok"]; !ok || len(cfg.Providers) != 1 || len(cfg.MCP) != 0 || cfg.Model != "" {
		t.Errorf("%+v", cfg)
	}
	g := o.OpencodeGlobal
	wantNotes(t, cfg.Notes, g+": skipped providers.x: must be an object, not a number",
		g+": skipped mcp.m: must be an object, not a number",
		g+": skipped model: must be a string or an object, not a number")
}

func TestBadValuesEach(t *testing.T) {
	for _, c := range []struct{ obj, key, reason string }{
		{`{"provider": []}`, "provider", "must be an object, not an array"},
		{`{"providers": "s3cret"}`, "providers", "must be an object, not a string"},
		{`{"mcp": true}`, "mcp", "must be an object, not a boolean"},
		{`{"agent": 1}`, "agent", "must be an object, not a number"},
		{`{"agents": null}`, "agents", "must be an object, not null"},
		{`{"keybinds": 1}`, "keybinds", "must be an object, not a number"},
		{`{"skills": "s3cret"}`, "skills", "must be an array or an object, not a string"},
		{`{"skills": {"paths": "s3cret"}}`, "skills.paths", "must be an array, not a string"},
		{`{"skills": {"source": "s3cret"}}`, "skills.source", "must be both, opencode or springcode"},
		{`{"skills": {"source": 73310}}`, "skills.source", "must be a string, not a number"},
		{`{"skills": {"disabled": {"a": 1}}}`, "skills.disabled", "must be an array, not an object"},
		{`{"sidebar": []}`, "sidebar", "must be an object, not an array"},
		{`{"sidebar": {"minWidth": "73310"}}`, "sidebar.minWidth", "must be a whole number, not a string"},
		{`{"sidebar": {"minWidth": 73310.5}}`, "sidebar.minWidth", "must be a whole number"},
		{`{"sidebar": {"sections": "a"}}`, "sidebar.sections", "must be an array, not a string"},
		{`{"sidebar": {"logo": "a"}}`, "sidebar.logo", "must be a boolean, not a string"},
		{`{"statusbar": {"hidden": 1}}`, "statusbar.hidden", "must be a boolean, not a number"},
		{`{"statusbar": {"items": 1}}`, "statusbar.items", "must be an array, not a number"},
		{`{"subagents": {"maxParallel": "x"}}`, "subagents.maxParallel", "must be a whole number, not a string"},
		{`{"providers": {"p": {"settings": {"apiKey": 73310}}}}`, "providers.p", "settings.apiKey must be a string, not a number"},
		{`{"providers": {"p": null}}`, "providers.p", "must be an object, not null"},
		{`{"providers": {"p": {"models": ["s3cret"]}}}`, "providers.p", "models must be an object, not an array"},
		{`{"providers": {"p": {"models": {"m": "s3cret"}}}}`, "providers.p.models.m", "must be an object, not a string"},
		{`{"providers": {"p": {"models": {"m": {"limit": {"context": "73310"}}}}}}`, "providers.p.models.m", "limit.context must be a whole number, not a string"},
		{`{"provider": {"p": {"models": {"m": {"limit": {"context": 1.5}}}}}}`, "provider.p.models.m", "limit.context must be a whole number"},
		{`{"mcp": {"m": {"command": "s3cret"}}}`, "mcp.m", "command must be an array, not a string"},
		{`{"mcp": {"m": {"command": ["x"], "enabled": "s3cret"}}}`, "mcp.m", "enabled must be a boolean, not a string"},
		{`{"mcp": {"servers": {"m": 73310}}}`, "mcp.servers.m", "must be an object, not a number"},
		{`{"mcp": {"servers": 73310}}`, "mcp.servers", "must be an object, not a number"},
	} {
		o, _ := srcEnv(t, "", c.obj)
		cfg, sp, err := LoadAll(o)
		if err != nil {
			t.Errorf("%s: %v", c.obj, err)
			continue
		}
		wantNotes(t, cfg.Notes, o.SpringGlobal+": skipped "+c.key+": "+c.reason)
		def := defaultSpring()
		def.ConfigSource = SourceBoth
		if !reflect.DeepEqual(sp, def) {
			t.Errorf("%s: %+v", c.obj, sp)
		}
	}
	// opencode's own settings beside the servers are no servers.
	for _, obj := range []string{`{"mcp": {"timeout": 5000}}`, `{"mcp": {"timeout": {"catalog": 5}}}`, `{"theme": 3, "$schema": null}`} {
		o, _ := srcEnv(t, obj, "")
		if cfg, _ := load(t, o); len(cfg.Notes) != 0 || len(cfg.MCP) != 0 {
			t.Errorf("%s: %q", obj, cfg.Notes)
		}
	}
	// Names can't change the terminal.
	o, _ := srcEnv(t, `{"mcp": {"a\u001b[2J\nb": 7}}`, "")
	if cfg, _ := load(t, o); len(cfg.Notes) != 1 || strings.ContainsAny(cfg.Notes[0], "\x1b\n") {
		t.Errorf("%q", cfg.Notes)
	}
}

// A bad value takes nothing else with it: not the rest of its file, and not
// what other files say.
func TestBadValueKeepsOthers(t *testing.T) {
	o, _ := srcEnv(t, `{"providers": {"p": {"settings": {"apiKey": "k"}, "models": {"good": {}, "bad": 4}}},
		"mcp": {"m": {"url": "http://m", "headers": {"Authorization": "Bearer one"}}}, "skills": {"source": "opencode"}}`,
		`{"providers": {"p": 5}, "mcp": {"m": {"enabled": "no", "headers": {"Authorization": "Bearer two"}}},
		"skills": {"source": "claude", "disabled": ["d"]}, "sidebar": {"minWidth": "x", "logo": false}}`)
	writeFile(t, filepath.Join(o.ProjectDir, "opencode.json"), `{"providers": {"p": {"models": {"bad": {"name": "Repaired"}}}}}`)
	cfg, sp := load(t, o)
	p := cfg.Providers["p"]
	if p.APIKey != "k" || len(p.Models) != 2 || p.Models["bad"].Name != "Repaired" {
		t.Errorf("%+v", p)
	}
	if m := cfg.MCP["m"]; m.Disabled || m.AuthRef != "Bearer one" || m.Headers["Authorization"] != "Bearer one" {
		t.Errorf("%+v", m)
	}
	if sp.SkillsSource != "opencode" || len(sp.SkillsDisabled) != 1 || sp.SidebarLogo || sp.SidebarMinWidth != 100 {
		t.Errorf("%+v", sp)
	}
	if len(cfg.Notes) != 5 || !strings.HasPrefix(cfg.Notes[0], o.OpencodeGlobal+": skipped providers.p.models.bad: ") {
		t.Errorf("%q", cfg.Notes)
	}
}

func TestExactKeys(t *testing.T) {
	o, _ := srcEnv(t, `{"Model": "a/b", "MCP": 3, "Providers": {"p": {}}}`, "")
	if cfg, _ := load(t, o); cfg.Model != "" || len(cfg.Providers) != 0 || len(cfg.Notes) != 0 {
		t.Errorf("%+v", cfg)
	}
}

func TestSourceFiltersParents(t *testing.T) {
	o, root := nested(t, "", "")
	put(t, filepath.Join(root, "opencode.json"), `{"mcp": {"oc": {"command": ["x"]}}, "sidebar": {"minWidth": 60}}`)
	put(t, filepath.Join(root, ".opencode", "opencode.json"), `{"mcp": {"dot": {"command": ["x"]}}}`)
	put(t, filepath.Join(root, "springcode.json"), `{"mcp": {"sp": {"command": ["x"]}, "bad": 1}, "approval": "manual", "statusbar": {"hidden": true}}`)
	for src, want := range map[string]struct {
		servers []string
		width   int
		notes   int
	}{
		SourceBoth:       {[]string{"oc", "dot", "sp"}, 60, 1},
		SourceOpencode:   {[]string{"oc", "dot"}, 60, 0}, // springcode files: UI keys only
		SourceSpringcode: {[]string{"sp"}, 100, 1},
	} {
		o.Source = src
		cfg, sp := load(t, o)
		if len(cfg.MCP) != len(want.servers) || len(cfg.Notes) != want.notes {
			t.Errorf("%s: %v %q", src, cfg.MCP, cfg.Notes)
		}
		for _, s := range want.servers {
			if _, ok := cfg.MCP[s]; !ok {
				t.Errorf("%s: no %s", src, s)
			}
		}
		if sp.SidebarMinWidth != want.width || sp.Approval != ApprovalManual || !sp.StatusbarHidden {
			t.Errorf("%s: %+v", src, sp)
		}
	}
	// Files the source leaves out are not read, broken or not.
	put(t, filepath.Join(root, "opencode.json"), `{`)
	o.Source = SourceSpringcode
	load(t, o)
}

func TestParentErrors(t *testing.T) {
	// Syntax errors and bad rules stay fatal in a parent.
	for _, text := range []string{`{`, `{"permission": "alow"}`, `[]`} {
		o, root := nested(t, "", "")
		put(t, filepath.Join(root, "opencode.json"), text)
		if _, _, err := LoadAll(o); err == nil || !strings.HasPrefix(err.Error(), filepath.Join(root, "opencode.json")) {
			t.Errorf("%s: %v", text, err)
		}
	}
	// What can't be read above the project is noted, inside it is fatal.
	o, root := nested(t, "", "")
	bad := filepath.Join(root, "opencode.json")
	if err := os.Mkdir(bad, 0o755); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(root, "springcode.json"), `{"sidebar": {"minWidth": 70}}`)
	cfg, sp := load(t, o)
	if len(cfg.Notes) != 1 || !strings.HasPrefix(cfg.Notes[0], "cannot read "+bad+": ") || sp.SidebarMinWidth != 70 {
		t.Errorf("%q %+v", cfg.Notes, sp)
	}
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadAll(o); err == nil || !strings.Contains(err.Error(), bad) {
		t.Errorf("inside the project: %v", err)
	}
	if os.Getuid() == 0 {
		return
	}
	o, root = nested(t, "", "")
	dir := filepath.Join(root, ".opencode")
	put(t, filepath.Join(dir, "opencode.json"), `{}`)
	file := filepath.Join(root, "a", "opencode.json")
	put(t, file, `{}`)
	os.Chmod(dir, 0)
	os.Chmod(file, 0)
	t.Cleanup(func() { os.Chmod(dir, 0o755) })
	cfg, _ = load(t, o)
	if len(cfg.Notes) != 2 || !strings.HasPrefix(cfg.Notes[0], "cannot read "+file+": ") || !strings.HasPrefix(cfg.Notes[1], "cannot read "+dir+": ") {
		t.Errorf("%q", cfg.Notes)
	}
}

// Agent blocks of every file are kept in file order.
func TestParentAgentBlocks(t *testing.T) {
	o, root := nested(t, "", "")
	put(t, filepath.Join(root, "opencode.json"), `{"agent": {"x": {"description": "far"}}}`)
	put(t, filepath.Join(o.ProjectDir, "opencode.json"), `{"agent": {"x": {"description": "near"}}}`)
	cfg, _ := load(t, o)
	want := []AgentBlock{
		{File: filepath.Join(root, "opencode.json"), Key: "agent", Agents: []AgentEntry{{Name: "x", Raw: []byte(`{"description": "far"}`), Line: 1}}},
		{File: filepath.Join(o.ProjectDir, "opencode.json"), Key: "agent", Agents: []AgentEntry{{Name: "x", Raw: []byte(`{"description": "near"}`), Line: 1}}},
	}
	if !reflect.DeepEqual(cfg.AgentBlocks, want) {
		t.Errorf("%+v", cfg.AgentBlocks)
	}
}

// A global file counts again where it is found as another kind of file, or
// for other keys: no rule is lost.
func TestGlobalOfAnotherClass(t *testing.T) {
	link := func(target string) string {
		t.Helper()
		l := filepath.Join(t.TempDir(), "global.jsonc")
		if err := os.Symlink(target, l); err != nil {
			t.Fatal(err)
		}
		return l
	}
	for _, src := range []string{SourceOpencode, SourceBoth} {
		o, _ := srcEnv(t, "", "")
		o.Source = src
		oc := filepath.Join(o.ProjectDir, "opencode.json")
		writeFile(t, oc, `{"permission": {"bash": "deny"}, "mcp": {"m": {"command": ["x"]}, "bad": 1}}`)
		for _, global := range []string{oc, link(oc)} {
			o.SpringGlobal = global
			cfg, _ := load(t, o)
			wantEffect(t, cfg.Permissions, "shell", "ls", permission.Deny)
			if m := cfg.MCP["m"]; len(m.Command) != 1 || !m.FromOpencode {
				t.Errorf("%s, %s: %+v", src, global, cfg.MCP)
			}
		}
	}
	for _, src := range []string{SourceBoth, SourceOpencode, SourceSpringcode} {
		o, _ := srcEnv(t, "", "")
		o.Source = src
		sp := filepath.Join(o.ProjectDir, "springcode.json")
		writeFile(t, sp, `{"approval": "manual"}`)
		for _, global := range []string{sp, link(sp)} {
			o.OpencodeGlobal = global
			if _, spring := load(t, o); spring.Approval != ApprovalManual {
				t.Errorf("%s, %s: %s", src, global, spring.Approval)
			}
		}
	}
}

func TestExactNestedKeys(t *testing.T) {
	o, _ := srcEnv(t, "", `{"sidebar": {"minwidth": "x", "Sections": ["a"], "LOGO": false}, "statusbar": {"Hidden": true, "Items": ["a"]},
		"subagents": {"MAXPARALLEL": 9}, "skills": {"Source": "bogus", "Paths": ["p"], "Disabled": ["d"]}}`)
	cfg, sp := load(t, o)
	want := defaultSpring()
	want.ConfigSource = SourceBoth
	if !reflect.DeepEqual(sp, want) || len(cfg.Notes) != 0 {
		t.Errorf("%+v %q", sp, cfg.Notes)
	}

	o, _ = srcEnv(t, `{"model": {"ProviderID": "a", "model": "b"},
		"providers": {"p": {"MODELS": {"m": 5}, "Name": 5, "settings": {"ApiKey": 5, "BaseURL": "u"}, "Options": {"apiKey": "k"},
			"models": {"ok": {"ID": 5, "Name": "N", "limit": {"Context": "x"}, "Limit": {"context": 9}}}}},
		"mcp": {"m": {"command": ["x"], "Disabled": "x", "ENABLED": false, "Command": "y", "environment": {"Path": "v"}},
			"n": {"Command": ["x"]}}}`, "")
	cfg, _ = load(t, o)
	p := cfg.Providers["p"]
	if p.ID != "p" || p.Name != "" || p.BaseURL != "" || p.APIKey != "" || len(p.Models) != 1 ||
		p.Models["ok"] != (Model{Name: "ok", ModelID: "ok"}) {
		t.Errorf("%+v", p)
	}
	m := cfg.MCP["m"]
	if m.Disabled || len(m.Command) != 1 || m.Environment["Path"] != "v" || len(cfg.MCP) != 1 {
		t.Errorf("%+v", cfg.MCP)
	}
	if cfg.Model != "" {
		t.Errorf("model %q", cfg.Model)
	}
	wantNotes(t, cfg.Notes, o.OpencodeGlobal+": skipped model: must have a providerID and a model")
}

// {file:} has no path to read.
func TestFileRefEmptyPath(t *testing.T) {
	o, _ := srcEnv(t, `{"providers": {"p": {"name": "a{file:}b"}}}`, "")
	cfg, _ := load(t, o)
	if got := cfg.Providers["p"].Name; got != "ab" {
		t.Errorf("%q", got)
	}
	wantNotes(t, cfg.Notes, o.OpencodeGlobal+": cannot read {file:}")
	var re *permission.RuleError
	for obj, key := range map[string]string{
		`{"permission": {"read": {"a{file:}": "deny"}}}`: "permission.read.a{file:}",
		`{"permission": {"read": "{file:}"}}`:            "permission.read",
		`{"approval": "{file:}"}`:                        "approval",
	} {
		o, _ := srcEnv(t, "", obj)
		if _, _, err := LoadAll(o); !errors.As(err, &re) || re.Key != key || re.Msg != "cannot read {file:}" {
			t.Errorf("%s: %v", obj, err)
		}
	}
	o, _ = srcEnv(t, `{"permission": {"read": {"a{env:}": "deny"}}}`, "")
	if _, _, err := LoadAll(o); !errors.As(err, &re) || re.Msg != "{env:} is not set" {
		t.Errorf("{env:}: %v", err)
	}
}

// I3: with both global opencode.json and opencode.jsonc, both are read,
// .json first; $OPENCODE_CONFIG names one file only.
func TestGlobalJSONAndJSONC(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("OPENCODE_CONFIG", "")
	js, jc := filepath.Join(dir, "opencode.json"), filepath.Join(dir, "opencode.jsonc")
	put(t, js, `{"permission": {"bash": {"rm *": "deny"}}, "model": "a/b"}`)
	put(t, jc, `{"permission": {"edit": "deny"}, "model": "c/d"}`)
	o := LoadOptions{OpencodeGlobal: jc, ProjectDir: t.TempDir()}
	set := loadSet(t, o)
	wantLines(t, lines(append(append([]permission.Rule{}, set.Global...), set.Project...)), "shell | rm * | deny", "edit | * | deny")
	cfg, _ := load(t, o)
	if cfg.Model != "c/d" {
		t.Errorf("later file wins: %q", cfg.Model)
	}
	// The one that the variable names is the only one.
	t.Setenv("OPENCODE_CONFIG", jc)
	o.OpencodeGlobal = DefaultGlobalPath()
	wantLines(t, lines(loadSet(t, o).Global), "edit | * | deny")
}
