package agents

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode"

	"github.com/fewmysteriessolved/springcode/internal/config"
	"github.com/fewmysteriessolved/springcode/internal/permission"
)

func write(t *testing.T, path, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func copyTestdata(t *testing.T, name, dst string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	write(t, dst, string(b))
}

type dirs struct{ oc, sp, proj string }

func newDirs(t *testing.T) dirs {
	d := t.TempDir()
	proj := filepath.Join(d, "proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	return dirs{oc: filepath.Join(d, "oc"), sp: filepath.Join(d, "sp"), proj: proj}
}

func (d dirs) opts(src string) LoadOptions {
	return LoadOptions{OpencodeGlobal: d.oc, SpringGlobal: d.sp, ProjectDirs: []string{d.proj}, Source: src}
}

// withConfig writes the opencode config file of the global folder, loads the
// config as main does and returns the options with its agent blocks.
func (d dirs) withConfig(t *testing.T, json string) LoadOptions {
	t.Helper()
	file := filepath.Join(d.oc, "opencode.json")
	write(t, file, json)
	cfg, _, err := config.LoadAll(config.LoadOptions{OpencodeGlobal: file, SpringGlobal: filepath.Join(d.sp, "springcode.json"), ProjectDir: d.proj})
	if err != nil {
		t.Fatal(err)
	}
	o := d.opts("")
	o.Blocks = cfg.AgentBlocks
	return o
}

func find(defs []Def, name string) *Def {
	for i := range defs {
		if defs[i].Name == name {
			return &defs[i]
		}
	}
	return nil
}

func rules(rs []permission.Rule) string {
	var out []string
	for _, r := range rs {
		out = append(out, r.Action+"|"+r.Resource+"|"+r.Effect)
	}
	return strings.Join(out, " ")
}

func ruleErr(errs []error) *permission.RuleError {
	for _, e := range errs {
		var re *permission.RuleError
		if errors.As(e, &re) {
			return re
		}
	}
	return nil
}

func TestLoadMarkdown(t *testing.T) {
	d := newDirs(t)
	copyTestdata(t, "muse.md", filepath.Join(d.oc, "agents", "muse.md"))
	defs, errs := Load(d.opts(""))
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	m := find(defs, "muse")
	if m == nil || len(defs) != 1 {
		t.Fatalf("defs = %+v", defs)
	}
	if m.Description != "Easy tasks only - simple edits, renames, small lookups." ||
		m.Mode != "all" || m.Model != "lmonster/muse-glimmer" ||
		m.Prompt != `You are the "muse" agent. Keep edits small.` || m.Steps != 25 {
		t.Fatalf("muse = %+v", m)
	}
	if !m.IsPrimary() || !m.IsSub() {
		t.Fatal("mode all is both primary and sub")
	}
	if !strings.HasSuffix(m.Source, filepath.Join("agents", "muse.md")) {
		t.Fatalf("source = %q", m.Source)
	}
}

func TestDefaultsAndFields(t *testing.T) {
	d := newDirs(t)
	write(t, filepath.Join(d.sp, "agents", "a.md"), `---
mode: subagent
description: d
steps: 7
temperature: 0.2
hidden: true
tools:
  edit: false
  grep: true
permission:
  bash: ask
  edit:
    "*": deny
---
body`)
	write(t, filepath.Join(d.sp, "agents", "b.md"), "no front matter at all\n")
	defs, errs := Load(d.opts(""))
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	a, b := find(defs, "a"), find(defs, "b")
	if a.Steps != 7 || a.Temperature == nil || *a.Temperature != 0.2 || !a.Hidden ||
		a.Tools["edit"] || !a.Tools["grep"] || rules(a.Rules) != "edit|*|deny grep|*|allow shell|*|ask edit|*|deny" {
		t.Fatalf("a = %+v", a)
	}
	if a.IsPrimary() || !a.IsSub() {
		t.Fatal("subagent mode is not primary")
	}
	if b.Mode != "all" || b.Steps != 25 || b.Prompt != "no front matter at all" {
		t.Fatalf("b = %+v", b)
	}
	if defs[0].Name != "a" || defs[1].Name != "b" {
		t.Fatal("not sorted by name")
	}
}

func TestPrecedence(t *testing.T) {
	d := newDirs(t)
	write(t, filepath.Join(d.oc, "agents", "x.md"), "---\ndescription: global oc\n---\nG")
	write(t, filepath.Join(d.sp, "agents", "x.md"), "---\ndescription: global sp\n---\nS")
	write(t, filepath.Join(d.proj, ".opencode", "agents", "x.md"), "---\ndescription: project\n---\nP")
	write(t, filepath.Join(d.oc, "agents", "y.md"), "---\ndescription: y global\n---\nG")
	write(t, filepath.Join(d.proj, ".opencode", "agents", "y.md"), "---\ndescription: y project\n---\nP")
	defs, _ := Load(d.opts(""))
	if x := find(defs, "x"); x.Description != "project" || x.Prompt != "P" {
		t.Fatalf("project file should beat globals: %+v", x)
	}
	opts := d.withConfig(t, `{"agent": {"x": {"description": "block one", "prompt": "B1"}},
		"agents": {"x": {"description": "block two", "prompt": "B2"}}}`)
	defs, errs := Load(opts)
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	x := find(defs, "x")
	if x.Description != "block two" || x.Prompt != "B2" || x.Source != filepath.Join(d.oc, "opencode.json") {
		t.Fatalf("config block should win, `agents` last: %+v", x)
	}
	if y := find(defs, "y"); y.Description != "y project" {
		t.Fatalf("y = %+v", y)
	}
}

// A field that is set replaces; the others stay.
func TestMergeFields(t *testing.T) {
	d := newDirs(t)
	write(t, filepath.Join(d.oc, "agents", "muse.md"), `---
description: global
mode: primary
model: p/m#high
steps: 9
temperature: 0.5
tools:
  edit: false
  grep: true
---
global prompt`)
	write(t, filepath.Join(d.proj, ".opencode", "agent", "muse.md"), "---\ntools:\n  grep: false\n  read: true\nhidden: true\n---\n")
	opts := d.withConfig(t, `{"agent": {"muse": {"steps": 3, "model": {"providerID": "q", "model": "n"}}}}`)
	defs, errs := Load(opts)
	m := find(defs, "muse")
	if m == nil {
		t.Fatal(errs)
	}
	if m.Description != "global" || m.Mode != "primary" || m.Prompt != "global prompt" || m.Steps != 3 ||
		m.Model != "q/n" || m.Variant != "" || *m.Temperature != 0.5 || !m.Hidden {
		t.Errorf("muse = %+v", m)
	}
	if len(m.Tools) != 3 || m.Tools["edit"] || m.Tools["grep"] || !m.Tools["read"] {
		t.Errorf("tools merge per key: %v", m.Tools)
	}
}

// A later file that sets only the model leaves the earlier deny.
func TestMergeKeepsDeny(t *testing.T) {
	d := newDirs(t)
	write(t, filepath.Join(d.oc, "agents", "muse.md"), "---\ndescription: d\npermission:\n  bash:\n    \"rm *\": deny\n---\n")
	write(t, filepath.Join(d.proj, ".opencode", "agents", "muse.md"), "---\nmodel: p/m\npermission:\n  bash: allow\n---\n")
	opts := d.withConfig(t, `{"agent": {"muse": {"model": "q/n"}}}`)
	defs, _ := Load(opts)
	m := find(defs, "muse")
	if m.Model != "q/n" || rules(m.Rules) != "shell|rm *|deny shell|*|allow" {
		t.Fatalf("muse = %+v", m)
	}
	if m.Rules[0].Source != filepath.Join(d.oc, "agents", "muse.md") {
		t.Errorf("source %q", m.Rules[0].Source)
	}
}

func TestDisabledThenRedefined(t *testing.T) {
	d := newDirs(t)
	write(t, filepath.Join(d.oc, "agents", "x.md"), "---\ndescription: old\nmodel: p/m\npermission:\n  bash: deny\n---\nold")
	write(t, filepath.Join(d.proj, ".opencode", "agents", "x.md"), "---\ndisabled: true\n---\n")
	defs, errs := Load(d.opts(""))
	if len(errs) != 0 || len(defs) != 0 {
		t.Fatalf("%v %+v", errs, defs)
	}
	opts := d.withConfig(t, `{"agents": {"x": {"description": "new"}}}`)
	defs, _ = Load(opts)
	x := find(defs, "x")
	if x == nil || x.Description != "new" || x.Model != "" || x.Prompt != "" || len(x.Rules) != 0 {
		t.Fatalf("a later file defines it afresh: %+v", x)
	}
	// disabled: false is a field like another.
	write(t, filepath.Join(d.proj, ".opencode", "agents", "x.md"), "---\ndisabled: false\n---\n")
	defs, _ = Load(d.opts(""))
	if x := find(defs, "x"); x == nil || x.Description != "old" || len(x.Rules) != 1 {
		t.Fatalf("x = %+v", x)
	}
}

func TestNestedAndSingularFolders(t *testing.T) {
	d := newDirs(t)
	write(t, filepath.Join(d.oc, "agent", "one.md"), "---\ndescription: one\n---\n")
	write(t, filepath.Join(d.oc, "agents", "team", "rev.md"), "---\ndescription: rev\n---\n")
	write(t, filepath.Join(d.oc, "agents", "team", "deep", "x.md"), "---\ndescription: x\n---\n")
	write(t, filepath.Join(d.oc, "agents", "named.md"), "---\nname: other/name\ndescription: n\n---\n")
	write(t, filepath.Join(d.oc, "agents", "spaced.md"), "---\nname: two words\ndescription: n\n---\n")
	write(t, filepath.Join(d.oc, "agents", "not-md.txt"), "x")
	defs, errs := Load(d.opts(""))
	var names []string
	for _, def := range defs {
		names = append(names, def.Name)
	}
	if got := strings.Join(names, ","); got != "one,other/name,team/deep/x,team/rev" {
		t.Errorf("names %s", got)
	}
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "spaced.md") || !strings.Contains(errs[0].Error(), "no spaces") {
		t.Errorf("errs %v", errs)
	}
}

// Spec case 9: permissions, system, disabled and a model object.
func TestV2Keys(t *testing.T) {
	d := newDirs(t)
	write(t, filepath.Join(d.oc, "agents", "v2.md"), `---
description: v2
model: {providerID: p, model: m, variant: high}
permissions:
  - {action: bash, resource: "rm *", effect: deny}
  - {action: read, resource: "~/x", effect: ask}
system: be v2
---
`)
	write(t, filepath.Join(d.oc, "agents", "gone.md"), "---\ndescription: d\n---\n")
	opts := d.withConfig(t, `{"agents": {
		"gone": {"disabled": true},
		"blk": {"description": "b", "system": "sys", "variant": "low", "model": "a/b",
			"permissions": [{"action": "write", "resource": "*", "effect": "deny"}]}}}`)
	defs, errs := Load(opts)
	v := find(defs, "v2")
	if v == nil || v.Model != "p/m" || v.Variant != "high" || v.Prompt != "be v2" ||
		rules(v.Rules) != "shell|rm *|deny read|"+os.Getenv("HOME")+"/x|ask" {
		t.Fatalf("v2 = %+v (%v)", v, errs)
	}
	b := find(defs, "blk")
	if b == nil || b.Prompt != "sys" || b.Variant != "low" || rules(b.Rules) != "edit|*|deny" || find(defs, "gone") != nil {
		t.Fatalf("blk = %+v", b)
	}
}

// The order of a map in front matter is the order of the rules.
func TestRuleOrderYAML(t *testing.T) {
	d := newDirs(t)
	write(t, filepath.Join(d.oc, "agents", "o.md"), "---\ndescription: d\npermission:\n  bash:\n    \"*\": ask\n    \"rm *\": deny\n    \"git *\": allow\n---\n")
	defs, errs := Load(d.opts(""))
	if len(errs) != 0 || rules(find(defs, "o").Rules) != "shell|*|ask shell|rm *|deny shell|git *|allow" {
		t.Fatalf("%v %v", errs, rules(find(defs, "o").Rules))
	}
}

func TestBadAgentRuleFatal(t *testing.T) {
	t.Setenv("EMPTY", "")
	t.Setenv("SPRINGCODE_UNSET", "")
	os.Unsetenv("SPRINGCODE_UNSET")
	for _, c := range []struct{ json, key, msg string }{
		{`{"agent": {"g": {"permission": {"{file:act}": "deny"}}}}`, "agent.g.permission.{file:act}", "cannot read act"},
		{`{"agent": {"g": {"tools": {"{env:SPRINGCODE_UNSET}": false}}}}`, "agent.g.tools.{env:SPRINGCODE_UNSET}", "SPRINGCODE_UNSET is not set"},
		{`{"agents": {"g": {"permission": {"bash": "{env:EMPTY}"}}}}`, "agents.g.permission.bash", `must be "allow", "ask" or "deny"`},
		{`{"agents": {"g": {"permission": {"bash": {"{env:EMPTY}": "deny"}}}}}`, "agents.g.permission.bash.{env:EMPTY}", "must not be empty"},
		{`{"agents": {"g": {"permission": {"bash": "maybe"}}}}`, "agents.g.permission.bash", `must be "allow", "ask" or "deny"`},
		{"{\n\"agents\": {\n\"g\": {\"permissions\": [{\"action\": \"x\", \"resource\": \"\", \"effect\": \"deny\"}]}}}", "agents.g.permissions[0].resource", "must not be empty"},
	} {
		d := newDirs(t)
		_, errs := Load(d.withConfig(t, c.json))
		re := ruleErr(errs)
		if re == nil || re.Key != c.key || re.Msg != c.msg || re.File != filepath.Join(d.oc, "opencode.json") {
			t.Errorf("%s: %v", c.json, errs)
		}
	}
	// A line in a multi-line block.
	d := newDirs(t)
	_, errs := Load(d.withConfig(t, "{\n\"agents\": {\n\"g\": {\"permissions\": [{\"action\": \"x\", \"resource\": \"\", \"effect\": \"deny\"}]}}}"))
	if re := ruleErr(errs); re == nil || re.Line != 3 {
		t.Errorf("%v", errs)
	}
	// Front matter: literal, but still a rule error when malformed.
	d = newDirs(t)
	write(t, filepath.Join(d.oc, "agents", "f.md"), "---\ndescription: d\npermission:\n  bash: maybe\n---\n")
	_, errs = Load(d.opts(""))
	if re := ruleErr(errs); re == nil || re.Key != "permission.bash" || re.Line != 4 {
		t.Errorf("%v", errs)
	}
	d = newDirs(t)
	write(t, filepath.Join(d.oc, "agents", "f.md"), "---\ndescription: d\npermission:\n  read:\n    \"{env:HOME}/x\": deny\n---\n")
	defs, errs := Load(d.opts(""))
	if len(errs) != 0 || find(defs, "f").Rules[0].Resource != "{env:HOME}/x" {
		t.Errorf("front matter stays literal: %v", errs)
	}
}

// A reference in a rule is expanded once, relative to its config file.
func TestRuleRefsExpandOnce(t *testing.T) {
	d := newDirs(t)
	write(t, filepath.Join(d.oc, "act"), "bash")
	write(t, filepath.Join(d.oc, "pat"), "{file:act}")
	defs, errs := Load(d.withConfig(t, `{"agent": {"g": {"permission": {"{file:act}": {"{file:pat}": "deny"}}}}}`))
	if len(errs) != 0 || rules(find(defs, "g").Rules) != "shell|{file:act}|deny" {
		t.Fatalf("%v %v", errs, find(defs, "g"))
	}
}

// A bad non-rule value drops its field with a note, not the agent.
func TestBadValueSkipsField(t *testing.T) {
	d := newDirs(t)
	opts := d.withConfig(t, `{"agent": {"g": {"description": "ok", "steps": "many", "temperature": "hot",
		"mode": "bogus", "model": 3, "hidden": "yes", "Description": "wrong case"}, "n": 5}}`)
	defs, errs := Load(opts)
	g := find(defs, "g")
	if g == nil || g.Description != "ok" || g.Steps != DefaultSteps || g.Temperature != nil || g.Mode != ModeAll || g.Model != "" || g.Hidden {
		t.Fatalf("g = %+v", g)
	}
	if find(defs, "n") != nil || len(errs) != 6 {
		t.Fatalf("%d errors: %v", len(errs), errs)
	}
	for _, e := range errs {
		if strings.Contains(e.Error(), "many") || strings.Contains(e.Error(), "hot") {
			t.Errorf("value in note: %v", e)
		}
	}
	want := map[string]bool{}
	for _, k := range []string{"steps: must be a positive whole number, not a string", "temperature: must be a number, not a string",
		"mode: must be primary, subagent or all", "model: must be a string or an object, not a number", "hidden: must be a boolean, not a string"} {
		want[filepath.Join(d.oc, "opencode.json")+": agent g: skipped "+k] = true
	}
	for _, e := range errs {
		if !want[e.Error()] && !strings.HasSuffix(e.Error(), "skipped agent n: must be an object, not a number") {
			t.Errorf("unexpected note %q", e)
		}
	}
}

func TestFilePrompt(t *testing.T) {
	d := newDirs(t)
	write(t, filepath.Join(d.oc, "agents", "p.txt"), "from file\n")
	write(t, filepath.Join(d.oc, "agents", "f.md"), "---\ndescription: d\nprompt: \"{file:./p.txt}\"\n---\n")
	write(t, filepath.Join(d.oc, "q.txt"), "from block\n")
	opts := d.withConfig(t, `{"agent": {"g": {"description": "d {file:q.txt}", "prompt": "says {file:./q.txt}"},
		"h": {"prompt": "{file:./nope.txt}", "description": "kept"}}}`)
	defs, errs := Load(opts)
	if p := find(defs, "f").Prompt; p != "from file" {
		t.Fatalf("f prompt = %q", p)
	}
	if g := find(defs, "g"); g.Prompt != "says from block" || g.Description != "d from block" {
		t.Fatalf("g = %+v", g)
	}
	if h := find(defs, "h"); h == nil || h.Prompt != "" || h.Description != "kept" || len(errs) != 1 || !strings.Contains(errs[0].Error(), "agent h: skipped prompt: cannot read ./nope.txt") {
		t.Fatalf("h = %+v %v", h, errs)
	}
	write(t, filepath.Join(d.oc, "agents", "m.md"), "---\ndescription: d\nprompt: \"{file:./nope.txt}\"\n---\n")
	defs, errs = Load(d.opts(""))
	if len(errs) != 1 || find(defs, "m") == nil || find(defs, "m").Prompt != "" {
		t.Fatalf("a missing prompt file keeps the agent: %v", errs)
	}
}

func TestConfigSourceFilters(t *testing.T) {
	d := newDirs(t)
	write(t, filepath.Join(d.oc, "agents", "oc.md"), "---\ndescription: oc\n---\n")
	write(t, filepath.Join(d.sp, "agents", "sp.md"), "---\ndescription: sp\n---\n")
	write(t, filepath.Join(d.proj, ".opencode", "agents", "proj.md"), "---\ndescription: proj\n---\n")
	names := func(src string) string {
		defs, _ := Load(d.opts(src))
		var n []string
		for _, def := range defs {
			n = append(n, def.Name)
		}
		return strings.Join(n, ",")
	}
	for src, want := range map[string]string{
		"":           "oc,proj,sp",
		"both":       "oc,proj,sp",
		"opencode":   "oc,proj",
		"springcode": "sp",
	} {
		if got := names(src); got != want {
			t.Errorf("source %q: got %q want %q", src, got, want)
		}
	}
}

func TestProjectDirsFarthestFirst(t *testing.T) {
	d := newDirs(t)
	far, near := filepath.Join(d.proj, "far"), filepath.Join(d.proj, "far", "near")
	write(t, filepath.Join(far, ".opencode", "agents", "x.md"), "---\ndescription: far\n---\n")
	write(t, filepath.Join(near, ".opencode", "agents", "x.md"), "---\ndescription: near\n---\n")
	o := d.opts("")
	o.ProjectDirs = []string{far, near}
	if x := find(mustLoad(t, o), "x"); x.Description != "near" {
		t.Errorf("%+v", x)
	}
}

func mustLoad(t *testing.T, o LoadOptions) []Def {
	t.Helper()
	defs, errs := Load(o)
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	return defs
}

func TestBadYAMLSkipped(t *testing.T) {
	d := newDirs(t)
	copyTestdata(t, "muse.md", filepath.Join(d.oc, "agents", "muse.md"))
	write(t, filepath.Join(d.oc, "agents", "bad.md"), "---\ndescription: [unclosed\nmode: : :\n---\nbody")
	defs, errs := Load(d.opts(""))
	if len(errs) != 1 || !strings.HasPrefix(errs[0].Error(), "skipped agents/bad.md: ") {
		t.Fatalf("errs = %v", errs)
	}
	if find(defs, "muse") == nil || find(defs, "bad") != nil {
		t.Fatalf("defs = %+v", defs)
	}
}

func TestMissingDescriptionSubagentSkipped(t *testing.T) {
	d := newDirs(t)
	write(t, filepath.Join(d.oc, "agents", "s.md"), "---\nmode: subagent\n---\nbody")
	write(t, filepath.Join(d.oc, "agents", "ok.md"), "---\nmode: primary\n---\nbody")
	defs, errs := Load(d.opts(""))
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "description") {
		t.Fatalf("errs = %v", errs)
	}
	if find(defs, "s") != nil || find(defs, "ok") == nil {
		t.Fatalf("defs = %+v", defs)
	}
	// Checked after merging: a later file may give the description.
	write(t, filepath.Join(d.proj, ".opencode", "agents", "s.md"), "---\ndescription: now\n---\n")
	defs, errs = Load(d.opts(""))
	if len(errs) != 0 || find(defs, "s") == nil {
		t.Fatalf("%v %+v", errs, defs)
	}
}

func TestV1AgentBlock(t *testing.T) {
	// opencode's older block: maxSteps, tools and a bare-string permission.
	d := newDirs(t)
	defs, errs := Load(d.withConfig(t, `{"agent": {
	  "review": {"description": "reviews", "mode": "subagent", "model": "p/m",
	    "prompt": "Review.", "maxSteps": 4, "tools": {"write": false},
	    "permission": {"edit": "deny"}, "temperature": 0}}}`))
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	r := find(defs, "review")
	if r == nil || r.Steps != 4 || r.Tools["write"] || rules(r.Rules) != "edit|*|deny edit|*|deny" ||
		r.Temperature == nil || *r.Temperature != 0 || r.Model != "p/m" || r.IsPrimary() {
		t.Fatalf("review = %+v", r)
	}
}

func TestNoDescriptionNotSub(t *testing.T) {
	d := newDirs(t)
	write(t, filepath.Join(d.oc, "agents", "n.md"), "---\nmode: all\n---\nbody")
	n := find(mustLoad(t, d.opts("")), "n")
	if n == nil || n.IsSub() || !n.IsPrimary() {
		t.Fatalf("n = %+v", n)
	}
}

// build and plan: settings apply to the modes, never offered, no step limit.
func TestBuiltinAgents(t *testing.T) {
	d := newDirs(t)
	write(t, filepath.Join(d.oc, "agents", "Build.md"), "---\nmode: subagent\nhidden: true\ndisabled: true\nmodel: p/m\npermission:\n  bash: ask\n---\nbuild prompt")
	opts := d.withConfig(t, `{"agent": {"PLAN": {"steps": 4, "temperature": 0.1}, "build": {"steps": 6}}}`)
	defs, errs := Load(opts)
	b, p := find(defs, "build"), find(defs, "plan")
	if b == nil || p == nil || len(defs) != 2 {
		t.Fatalf("%+v", defs)
	}
	if b.Model != "p/m" || b.Prompt != "build prompt" || b.Steps != 6 || rules(b.Rules) != "shell|*|ask" || b.Hidden {
		t.Errorf("build = %+v", b)
	}
	if p.Steps != 4 || *p.Temperature != 0.1 || b.IsPrimary() || b.IsSub() || p.IsSub() || !b.IsBuiltin() {
		t.Errorf("plan = %+v", p)
	}
	notes := 0
	for _, e := range errs {
		if strings.Contains(e.Error(), "ignored for BUILD and PLAN") {
			notes++
		}
	}
	if notes != 3 {
		t.Errorf("%d notes: %v", notes, errs)
	}
	write(t, filepath.Join(d.oc, "agents", "plain.md"), "---\ndescription: d\n---\n")
	defs, _ = Load(d.opts(""))
	if x := find(defs, "plain"); x.Steps != DefaultSteps {
		t.Errorf("%+v", x)
	}
	if b := find(defs, "build"); b.Steps != 0 {
		t.Errorf("no limit unless set: %+v", b)
	}
}

// A markdown file expands {file:} only; {env:} stays as written.
func TestMarkdownNeverExpandsEnv(t *testing.T) {
	t.Setenv("SPRINGCODE_SECRET", "s3cret")
	d := newDirs(t)
	write(t, filepath.Join(d.oc, "agents", "p.txt"), "from file\n")
	write(t, filepath.Join(d.oc, "agents", "a.md"),
		"---\ndescription: \"d {env:SPRINGCODE_SECRET}\"\nmodel: \"p/{env:SPRINGCODE_SECRET}\"\nprompt: \"fm {env:SPRINGCODE_SECRET} {file:./p.txt}\"\n---\nbody {env:SPRINGCODE_SECRET} {file:./p.txt}")
	write(t, filepath.Join(d.oc, "agents", "b.md"), "---\ndescription: d\nprompt: \"fm {env:SPRINGCODE_SECRET}\"\n---\n")
	defs, errs := Load(d.opts(""))
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	a := find(defs, "a")
	if a.Prompt != "body {env:SPRINGCODE_SECRET} from file" || a.Description != "d {env:SPRINGCODE_SECRET}" || a.Model != "p/{env:SPRINGCODE_SECRET}" {
		t.Errorf("a = %+v", a)
	}
	if b := find(defs, "b"); b.Prompt != "fm {env:SPRINGCODE_SECRET}" {
		t.Errorf("b = %+v", b)
	}
}

// ---- review round 1 ----

func loadFront(t *testing.T, front string) ([]Def, []error) {
	t.Helper()
	d := newDirs(t)
	write(t, filepath.Join(d.proj, ".opencode", "agents", "x.md"), "---\n"+front+"\n---\nbody")
	return Load(d.opts(""))
}

// C1: an alias that refers to itself must not crash or hang; the file is
// skipped with a note.
func TestYAMLSelfReference(t *testing.T) {
	for name, front := range map[string]string{
		"value":    "description: d\na: &a [*a]",
		"map":      "description: d\na: &a {b: *a}",
		"key":      "description: d\n? &k [*k]\n: v",
		"mutual":   "description: d\na: &a {x: *b}\nb: &b {y: *a}",
		"in rules": "description: d\npermission: &p {bash: *p}",
	} {
		done := make(chan struct{})
		var defs []Def
		var errs []error
		go func() { defs, errs = loadFront(t, front); close(done) }()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatalf("%s: did not finish", name)
		}
		if name == "mutual" {
			// An alias to a later anchor is a YAML error; the colon retry
			// (as opencode's) reads the two lines as text. It must not hang.
			continue
		}
		if find(defs, "x") != nil || len(errs) != 1 {
			t.Errorf("%s: %v %+v", name, errs, defs)
		}
	}
}

func TestYAMLBillionLaughs(t *testing.T) {
	var b strings.Builder
	b.WriteString("description: d\nl0: &l0 [x, x, x, x, x, x, x, x, x, x]\n")
	for i := 1; i < 12; i++ {
		fmt.Fprintf(&b, "l%d: &l%d [", i, i)
		for j := 0; j < 10; j++ {
			if j > 0 {
				b.WriteString(", ")
			}
			fmt.Fprintf(&b, "*l%d", i-1)
		}
		b.WriteString("]\n")
	}
	start := time.Now()
	defs, errs := loadFront(t, b.String())
	if time.Since(start) > 2*time.Second || find(defs, "x") != nil || len(errs) != 1 {
		t.Errorf("%v %v %v", time.Since(start), errs, defs)
	}
}

// I2: merge keys and alias keys give the rules they name.
func TestYAMLMergeAndAliasKeys(t *testing.T) {
	front := `description: d
base: &base
  "rm *": deny
  "ls *": allow
permission:
  bash:
    "*": ask
    <<: *base
    "ls *": ask
`
	defs, errs := loadFront(t, front)
	if len(errs) != 0 || rulesOf(defs, "x") != "shell|*|ask shell|rm *|deny shell|ls *|ask" {
		t.Fatalf("%v %v", errs, rulesOf(defs, "x"))
	}
	// A list of maps: the earlier wins; an alias used as a key.
	defs, errs = loadFront(t, `description: d
a: &a {"rm *": deny}
b: &b {"rm *": allow, "cat *": allow}
k: &k bash
permission:
  *k :
    <<: [*a, *b]
`)
	if len(errs) != 0 || rulesOf(defs, "x") != "shell|rm *|deny shell|cat *|allow" {
		t.Fatalf("%v %v", errs, find(defs, "x"))
	}
	// A merge that can't be expanded: a note outside the rules, a RuleError inside.
	_, errs = loadFront(t, "description: d\nx:\n  <<: 5")
	if len(errs) != 1 || ruleErr(errs) != nil {
		t.Errorf("%v", errs)
	}
	_, errs = loadFront(t, "description: d\npermission:\n  bash:\n    <<: 5")
	if re := ruleErr(errs); re == nil || re.Key != "permission" {
		t.Errorf("%v", errs)
	}
}

// I3: a symlinked folder, sub-folder or file is followed, once, with no loop.
func TestSymlinkedAgentFolders(t *testing.T) {
	d := newDirs(t)
	real := t.TempDir()
	write(t, filepath.Join(real, "a.md"), "---\ndescription: a\n---\n")
	write(t, filepath.Join(real, "sub", "b.md"), "---\ndescription: b\n---\n")
	if err := os.MkdirAll(d.oc, 0o755); err != nil {
		t.Fatal(err)
	}
	link := func(target, name string) {
		t.Helper()
		if err := os.Symlink(target, name); err != nil {
			t.Fatal(err)
		}
	}
	link(real, filepath.Join(d.oc, "agents"))
	ext := t.TempDir()
	write(t, filepath.Join(ext, "c.md"), "---\ndescription: c\n---\n")
	link(ext, filepath.Join(real, "zext"))         // a sub-folder
	link(real, filepath.Join(real, "sub", "loop")) // a loop
	other := t.TempDir()
	write(t, filepath.Join(other, "f.md"), "---\ndescription: f\n---\n")
	link(filepath.Join(other, "f.md"), filepath.Join(real, "filelink.md")) // a file
	link(real, filepath.Join(d.oc, "agent"))                               // the same folder again
	done := make(chan struct{})
	var defs []Def
	var errs []error
	go func() { defs, errs = Load(d.opts("")); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("loop")
	}
	var names []string
	for _, def := range defs {
		names = append(names, def.Name)
	}
	if got := strings.Join(names, ","); got != "a,filelink,sub/b,zext/c" || len(errs) != 0 {
		t.Errorf("%s %v", got, errs)
	}
}

// I5: a wrong type under tools drops that field or entry with a note.
func TestWrongTypedTools(t *testing.T) {
	for _, front := range []string{
		"tools: Read, Grep", "tools: [read]", "tools:", "tools: {write: no}", "permission:", "permissions:",
	} {
		defs, errs := loadFront(t, "description: d\n"+front)
		if x := find(defs, "x"); x == nil || ruleErr(errs) != nil || len(x.Rules) != 0 {
			t.Errorf("%q: %v %+v", front, errs, x)
		}
	}
	defs, errs := loadFront(t, "description: d\ntools:\n  write: no\n  grep: false")
	x := find(defs, "x")
	if len(errs) != 1 || x == nil || len(x.Tools) != 1 || x.Tools["grep"] {
		t.Errorf("%v %+v", errs, x)
	}
	if want := "agent x: skipped tools.write: must be true or false"; !strings.Contains(errs[0].Error(), want) {
		t.Errorf("%v", errs[0])
	}
	// Other wrong types under permission stay fatal.
	_, errs = loadFront(t, "description: d\npermission: [a]")
	if ruleErr(errs) == nil {
		t.Errorf("%v", errs)
	}
	// Blocks: null is unset too.
	d := newDirs(t)
	_, errs = Load(d.withConfig(t, `{"agent": {"g": {"tools": null, "permission": null, "permissions": null}, "h": {"tools": "x"}}}`))
	if len(errs) != 1 || ruleErr(errs) != nil || !strings.Contains(errs[0].Error(), "agent h: skipped tools: must be an object") {
		t.Errorf("%v", errs)
	}
}

func TestDisabledStillChecksRules(t *testing.T) {
	d := newDirs(t)
	_, errs := Load(d.withConfig(t, `{"agent": {"g": {"disabled": true, "permission": {"bash": "maybe"}}}}`))
	if ruleErr(errs) == nil {
		t.Errorf("%v", errs)
	}
}

func TestNonStringName(t *testing.T) {
	defs, errs := loadFront(t, "description: d\nname: 5")
	if find(defs, "x") == nil || len(errs) != 1 || !strings.Contains(errs[0].Error(), "skipped name: must be a string, not a number") {
		t.Errorf("%v %v", errs, defs)
	}
}

// Notes never carry a control character from a file.
func TestNotesHaveNoControlCharacters(t *testing.T) {
	d := newDirs(t)
	write(t, filepath.Join(d.oc, "agents", "x.md"), "---\ndescription: d\nprompt: \"{file:./a\\x1b[31mb}\"\n---\n")
	_, errs := Load(d.opts(""))
	if len(errs) != 1 || strings.ContainsAny(errs[0].Error(), "\x1b") {
		t.Errorf("%q", errs)
	}
}

// I4: a model made by a reference is named as written, never by its value.
func TestModelErrorNamesWrittenForm(t *testing.T) {
	t.Setenv("SPRINGCODE_M", "secret/model")
	d := newDirs(t)
	defs, errs := Load(d.withConfig(t, `{"agent": {"g": {"model": "{env:SPRINGCODE_M}", "description": "d"}, "h": {"model": "p/m"}}}`))
	g, h := find(defs, "g"), find(defs, "h")
	if len(errs) != 0 || g.Model != "secret/model" || g.ModelWritten != "{env:SPRINGCODE_M}" || h.ModelWritten != "" {
		t.Fatalf("%v %+v", errs, g)
	}
	err := g.ModelError(errors.New(`unknown model "model" for provider "secret"`))
	if err == nil || strings.Contains(err.Error(), "secret") || !strings.Contains(err.Error(), "{env:SPRINGCODE_M}") || !strings.Contains(err.Error(), "g") {
		t.Errorf("%v", err)
	}
	orig := errors.New("unknown provider \"p\"")
	if h.ModelError(orig) != orig {
		t.Error("a model written out keeps its error")
	}
}

func rulesOf(defs []Def, name string) string {
	if d := find(defs, name); d != nil {
		return rules(d.Rules)
	}
	return "<missing>"
}

// C1: each definition's tools map also adds rules, before its own
// permission rules; opencode's tool names are kept in the map for the filter.
func TestToolsMapAddsRules(t *testing.T) {
	defs, errs := loadFront(t, "description: d\ntools:\n  bash: false\n  write: false\n  edit: false\n  patch: false\n  task: false\n  webfetch: false\n  gh_*: false\n  read: true\npermission:\n  bash: allow")
	x := find(defs, "x")
	if x == nil || len(errs) != 0 {
		t.Fatal(errs)
	}
	want := "shell|*|deny edit|*|deny edit|*|deny edit|*|deny subagent|*|deny webfetch|*|deny gh_*|*|deny read|*|allow shell|*|allow"
	if got := rules(x.Rules); got != want {
		t.Errorf("rules\ngot  %s\nwant %s", got, want)
	}
	for _, k := range []string{"bash", "write", "edit", "patch", "task", "webfetch", "gh_*"} {
		if on, ok := x.Tools[k]; !ok || on {
			t.Errorf("tools[%s] = %v %v", k, on, ok)
		}
	}
}

// Blocks, BUILD, PLAN and merged definitions keep the tools rules too.
func TestToolsMapRulesInBlocksAndMerge(t *testing.T) {
	d := newDirs(t)
	write(t, filepath.Join(d.oc, "agents", "m.md"), "---\ndescription: d\ntools:\n  bash: false\n---\n")
	opts := d.withConfig(t, `{"agent": {"m": {"tools": {"bash": true, "write": false}},
	  "build": {"tools": {"bash": false, "write": false}}, "plan": {"tools": {"task": false}}}}`)
	defs, errs := Load(opts)
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	if got := rules(find(defs, "m").Rules); got != "shell|*|deny shell|*|allow edit|*|deny" {
		t.Errorf("m: %s", got)
	}
	if m := find(defs, "m"); m.Tools["bash"] != true || m.Tools["write"] {
		t.Errorf("m tools %v", m.Tools)
	}
	if b := find(defs, "build"); rules(b.Rules) != "shell|*|deny edit|*|deny" || b.Tools["bash"] || b.Tools["write"] {
		t.Errorf("build %+v", b)
	}
	if p := find(defs, "plan"); rules(p.Rules) != "subagent|*|deny" || p.Tools["task"] {
		t.Errorf("plan %+v", p)
	}
}

// A later definition's spelling replaces the earlier one's: bash then shell.
func TestToolsMergeSpellings(t *testing.T) {
	d := newDirs(t)
	write(t, filepath.Join(d.oc, "agents", "m.md"), "---\ndescription: d\ntools:\n  bash: false\n  write: false\n---\n")
	write(t, filepath.Join(d.proj, ".opencode", "agents", "m.md"), "---\ntools:\n  shell: true\n  edit: true\n---\n")
	defs, errs := Load(d.opts(""))
	m := find(defs, "m")
	if m == nil || len(errs) != 0 {
		t.Fatal(errs)
	}
	for k, on := range m.Tools {
		if !on {
			t.Errorf("%s still off: %v", k, m.Tools)
		}
	}
}

// opencode converts tools to permission rules in order, so a lone
// `tools: {write: true}` allows edit for that agent after a global deny: the
// later rule wins, for that agent only.
func TestToolsTrueAllowsAfterGlobalDeny(t *testing.T) {
	defs, errs := loadFront(t, "description: d\ntools:\n  write: true")
	x := find(defs, "x")
	if x == nil || len(errs) != 0 {
		t.Fatal(errs)
	}
	global := permission.NewRules(nil, permission.Set{Global: []permission.Rule{{Action: "edit", Resource: "*", Effect: permission.Deny}}}, nil)
	req := permission.Request{Action: "edit", Resources: []string{"a.go"}}
	if got := global.Decide(req).Effect; got != permission.Deny {
		t.Fatalf("global: %s", got)
	}
	if got := global.With(x.Rules).Decide(req).Effect; got != permission.Allow {
		t.Errorf("agent with tools write true: %s", got)
	}
}

// I1: fences with trailing spaces or tabs still open and close the front
// matter; an unclosed one is a rule error when it has rules, else a note.
func TestFrontFencesTrailingSpace(t *testing.T) {
	d := newDirs(t)
	write(t, filepath.Join(d.sp, "agents", "a.md"), "---  \ndescription: d\npermission:\n  edit: deny\n--- \t\nbody")
	defs, errs := Load(d.opts(""))
	a := find(defs, "a")
	if a == nil || len(errs) != 0 || rules(a.Rules) != "edit|*|deny" || a.Prompt != "body" {
		t.Fatalf("%+v %v", a, errs)
	}
}

func TestFrontUnclosed(t *testing.T) {
	d := newDirs(t)
	write(t, filepath.Join(d.sp, "agents", "u.md"), "---\ndescription: d\npermission:\n  edit: deny\nbody")
	_, errs := Load(d.opts(""))
	re := ruleErr(errs)
	if re == nil || re.Key != "permission" || re.Line != 3 || !strings.HasSuffix(re.File, "u.md") {
		t.Fatalf("%v", errs)
	}
	d = newDirs(t)
	write(t, filepath.Join(d.sp, "agents", "v.md"), "---\ndescription: d\nbody")
	defs, errs := Load(d.opts(""))
	if find(defs, "v") != nil || len(errs) != 1 || ruleErr(errs) != nil || !strings.Contains(errs[0].Error(), "v.md") {
		t.Fatalf("%v %v", defs, errs)
	}
}

// I2: a colon in a value is retried as opencode does.
func TestFrontColonValue(t *testing.T) {
	defs, errs := loadFront(t, "description: Use when: building\nmode: subagent\npermission:\n  edit: deny")
	x := find(defs, "x")
	if x == nil || len(errs) != 0 || x.Description != "Use when: building" || rules(x.Rules) != "edit|*|deny" {
		t.Fatalf("%+v %v", x, errs)
	}
	// Still broken, with rules: exit 2; without: skipped with a note.
	_, errs = loadFront(t, "description: [oops\npermission:\n  edit: deny")
	if re := ruleErr(errs); re == nil || re.Key != "permission" {
		t.Fatalf("%v", errs)
	}
	defs, errs = loadFront(t, "description: [oops\nmode: all")
	if find(defs, "x") != nil || len(errs) != 1 || ruleErr(errs) != nil {
		t.Fatalf("%v %v", defs, errs)
	}
}

// A markdown body's unreadable {file:} drops only that part, with a note.
func TestUnreadableFileKeepsAgent(t *testing.T) {
	d := newDirs(t)
	write(t, filepath.Join(d.sp, "agents", "m.md"), "---\ndescription: d\npermission:\n  edit: deny\n---\nBefore {file:./nope.txt} after")
	write(t, filepath.Join(d.sp, "agents", "n.md"), "---\ndescription: d\nprompt: \"{file:./nope.txt}\"\n---\n")
	defs, errs := Load(d.opts(""))
	m, n := find(defs, "m"), find(defs, "n")
	if m == nil || n == nil || rules(m.Rules) != "edit|*|deny" || m.Prompt != "Before  after" || n.Prompt != "" || len(errs) != 2 {
		t.Fatalf("%+v %+v %v", m, n, errs)
	}
	for _, e := range errs {
		if !strings.Contains(e.Error(), "cannot read ./nope.txt") {
			t.Errorf("%v", e)
		}
	}
}

// I4: mode/modes folders (not nested) and the `mode` key are primary agents;
// a mode inside is ignored; the config order is agent, mode, agents.
func TestModeFoldersAndKey(t *testing.T) {
	d := newDirs(t)
	write(t, filepath.Join(d.oc, "mode", "m1.md"), "---\ndescription: one\nmode: subagent\n---\nmode one")
	write(t, filepath.Join(d.oc, "modes", "m2.md"), "---\ndescription: two\n---\nmode two")
	write(t, filepath.Join(d.oc, "modes", "nested", "m3.md"), "---\ndescription: three\n---\nx")
	write(t, filepath.Join(d.oc, "mode", "build.md"), "---\npermission:\n  edit: deny\n---\nbuild prompt")
	opts := d.withConfig(t, `{"mode": {"m4": {"description": "four", "mode": "subagent", "prompt": "p4"},
	  "plan": {"permission": {"bash": "deny"}}},
	  "agent": {"m4": {"description": "old", "steps": 3, "prompt": "old"}},
	  "agents": {"m4": {"steps": 9}}}`)
	defs, errs := Load(opts)
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	for _, n := range []string{"m1", "m2", "m4"} {
		m := find(defs, n)
		if m == nil || m.Mode != ModePrimary || !m.IsPrimary() {
			t.Errorf("%s: %+v", n, m)
		}
	}
	if find(defs, "nested/m3") != nil || find(defs, "m3") != nil {
		t.Error("a nested mode file counts")
	}
	if m := find(defs, "m4"); m.Description != "four" || m.Prompt != "p4" || m.Steps != 9 {
		t.Errorf("m4 order: %+v", m)
	}
	if b := find(defs, "build"); b == nil || rules(b.Rules) != "edit|*|deny" || b.Prompt != "build prompt" {
		t.Errorf("build: %+v", b)
	}
	if p := find(defs, "plan"); p == nil || rules(p.Rules) != "shell|*|deny" {
		t.Errorf("plan: %+v", p)
	}
}

// M6: a later agent key that is not an object keeps the rules of the earlier.
func TestDuplicateAgentKeyKeepsRules(t *testing.T) {
	d := newDirs(t)
	opts := d.withConfig(t, `{"agent": {"g": {"description": "d", "permission": {"edit": "deny"}}}, "agent": 5,
	  "agents": {"h": {"description": "d", "permission": {"bash": "deny"}}, "h": 7}}`)
	defs, _ := Load(opts)
	g, h := find(defs, "g"), find(defs, "h")
	if g == nil || rules(g.Rules) != "edit|*|deny" || h == nil || rules(h.Rules) != "shell|*|deny" {
		t.Fatalf("%+v %+v", g, h)
	}
}

// M2: a FIFO as {file:} in a prompt is unreadable and does not hang.
func TestFilePromptFifo(t *testing.T) {
	d := newDirs(t)
	fifo := filepath.Join(d.sp, "agents", "ff")
	write(t, filepath.Join(d.sp, "agents", "keep"), "")
	os.Remove(filepath.Join(d.sp, "agents", "keep"))
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skip(err)
	}
	write(t, filepath.Join(d.sp, "agents", "f.md"), "---\ndescription: d\n---\nbefore {file:"+fifo+"} after")
	done := make(chan struct{})
	var defs []Def
	var errs []error
	go func() { defs, errs = Load(d.opts("")); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("hangs on a FIFO")
	}
	if f := find(defs, "f"); f == nil || f.Prompt != "before  after" || len(errs) != 1 {
		t.Errorf("%+v %v", f, errs)
	}
}

// M3: in a project folder a link is followed only to a target inside the
// project root; elsewhere, and in global folders, anywhere.
func TestProjectLinksStayInside(t *testing.T) {
	d := newDirs(t)
	outside := t.TempDir()
	write(t, filepath.Join(outside, "o.md"), "---\ndescription: o\n---\n")
	write(t, filepath.Join(outside, "dir", "od.md"), "---\ndescription: od\n---\n")
	inside := filepath.Join(d.proj, "shared")
	write(t, filepath.Join(inside, "i.md"), "---\ndescription: i\n---\n")
	ag := filepath.Join(d.proj, ".opencode", "agents")
	write(t, filepath.Join(ag, "plain.md"), "---\ndescription: p\n---\n")
	for name, target := range map[string]string{
		"outfile.md": filepath.Join(outside, "o.md"), "outdir": filepath.Join(outside, "dir"),
		"infile.md": filepath.Join(inside, "i.md"), "indir": inside,
	} {
		if err := os.Symlink(target, filepath.Join(ag, name)); err != nil {
			t.Fatal(err)
		}
	}
	// The same links in a global folder are followed.
	if err := os.MkdirAll(filepath.Join(d.sp, "agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "o.md"), filepath.Join(d.sp, "agents", "gl.md")); err != nil {
		t.Fatal(err)
	}
	o := d.opts("")
	o.ProjectRoot = d.proj
	defs, errs := Load(o)
	var names []string
	for _, def := range defs {
		names = append(names, def.Name)
	}
	if got := strings.Join(names, ","); got != "gl,indir/i,infile,plain" {
		t.Errorf("agents %s", got)
	}
	notes := 0
	for _, e := range errs {
		if strings.Contains(e.Error(), "a link to outside ") {
			notes++
		}
	}
	if notes != 2 {
		t.Errorf("notes %v", errs)
	}
}

// M3: at most depth 8 and 2000 entries per root, with a note.
func TestAgentWalkCaps(t *testing.T) {
	d := newDirs(t)
	deep := filepath.Join(d.sp, "agents")
	for i := 0; i < 8; i++ {
		deep = filepath.Join(deep, fmt.Sprintf("d%d", i))
	}
	write(t, filepath.Join(deep, "ok.md"), "---\ndescription: d\n---\n")
	write(t, filepath.Join(deep, "d8", "toodeep.md"), "---\ndescription: d\n---\n")
	defs, errs := Load(d.opts(""))
	if len(defs) != 1 || !strings.HasSuffix(defs[0].Name, "d7/ok") || len(errs) != 1 || !strings.Contains(errs[0].Error(), "deeper than 8") {
		t.Errorf("%v %v", defs, errs)
	}
	d = newDirs(t)
	for i := 0; i < 2100; i++ {
		write(t, filepath.Join(d.sp, "agents", fmt.Sprintf("a%04d.md", i)), "---\ndescription: d\n---\n")
	}
	defs, errs = Load(d.opts(""))
	if len(defs) != 2000 || len(errs) != 1 || !strings.Contains(errs[0].Error(), "2000 entries") {
		t.Errorf("%d %v", len(defs), errs)
	}
}

// Residual 1: the retry never touches permission, permissions or tools, so a
// malformed one is exit 2 or denies what it denied, never more tools.
func TestRetryNeverLoosensRules(t *testing.T) {
	malformed := []string{
		"tools: {bash: false},",
		"tools: bash: false",
		"tools: &p {bash: *b}",
		"tools: [bash",
		"'tools': bash: false",
		"permission: {bash: deny},",
		"permission: bash: deny",
		"permissions: {bash: deny} x",
		"\"permission\": {bash: deny},",
		"'permissions': bash: deny",
	}
	for _, v := range malformed {
		for _, extra := range []string{"", "\ndescription: a: b"} {
			defs, errs := loadFront(t, "mode: all"+extra+"\n"+v)
			if ruleErr(errs) != nil {
				continue
			}
			x := find(defs, "x")
			if x == nil || !(x.Tools["bash"] == false && len(x.Tools) > 0 || strings.Contains(rules(x.Rules), "shell|*|deny")) {
				t.Errorf("%q%q: loaded without the deny: %+v %v", v, extra, x, errs)
			}
		}
	}
}

func TestUnclosedQuotedRuleKey(t *testing.T) {
	for _, k := range []string{`"permission":`, `'tools':`, `"permissions" :`} {
		d := newDirs(t)
		write(t, filepath.Join(d.sp, "agents", "u.md"), "---\ndescription: d\n"+k+"\n  bash: deny\nbody")
		_, errs := Load(d.opts(""))
		if re := ruleErr(errs); re == nil || re.Line != 3 {
			t.Errorf("%s: %v", k, errs)
		}
	}
}

// A colon value with an indented continuation line is a block scalar, as
// opencode's retry makes it.
func TestColonValueContinuation(t *testing.T) {
	defs, errs := loadFront(t, "description: Use when: building\n  and testing\n    deeper\nmode: subagent")
	x := find(defs, "x")
	if x == nil || len(errs) != 0 || x.Description != "Use when: building\nand testing\n  deeper" {
		t.Fatalf("%+v %v", x, errs)
	}
}

// The YAML guards still hold when the retry runs: a colon value makes the
// first parse fail, and the retried text is checked the same way.
func TestGuardsHoldAfterRetry(t *testing.T) {
	var b strings.Builder
	b.WriteString("description: Use when: x\nl0: &l0 [x, x, x, x, x, x, x, x, x, x]\n")
	for i := 1; i < 12; i++ {
		fmt.Fprintf(&b, "l%d: &l%d [", i, i)
		for j := 0; j < 10; j++ {
			if j > 0 {
				b.WriteString(", ")
			}
			fmt.Fprintf(&b, "*l%d", i-1)
		}
		b.WriteString("]\n")
	}
	start := time.Now()
	defs, errs := loadFront(t, b.String()+"mode: all: x")
	if time.Since(start) > 2*time.Second || find(defs, "x") != nil || len(errs) != 1 {
		t.Errorf("bomb: %v %v %v", time.Since(start), errs, defs)
	}
	defs, errs = loadFront(t, "description: Use when: x\npermission: &p {bash: *p}")
	if ruleErr(errs) == nil || find(defs, "x") != nil {
		t.Errorf("self reference: %v %v", errs, defs)
	}
}

func TestModelErrorCleansControlCharacters(t *testing.T) {
	d := Def{Name: "a\x1b[2Jb", ModelWritten: "{env:X\x1b[31m}"}
	err := d.ModelError(errors.New("x"))
	if err == nil || strings.ContainsFunc(err.Error(), unicode.IsControl) {
		t.Errorf("%q", err)
	}
}

func TestNameWithControlCharacterSkipped(t *testing.T) {
	d := newDirs(t)
	write(t, filepath.Join(d.sp, "agents", "ok.md"), "---\nname: \"a\\e[2Jb\"\ndescription: d\n---\n")
	defs, errs := Load(d.opts(""))
	if len(defs) != 0 || len(errs) != 1 || strings.ContainsFunc(errs[0].Error(), unicode.IsControl) {
		t.Errorf("%+v %q", defs, errs)
	}
}

// Residual 3: a project's .opencode that is a link out of the project is not
// followed; above the project, links are judged against the folder that holds
// the .opencode; the note names that folder.
func TestLinksJudgedPerFolder(t *testing.T) {
	d := newDirs(t)
	real := func(p string) string {
		r, err := filepath.EvalSymlinks(p)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	outside := t.TempDir()
	write(t, filepath.Join(outside, "oc", "agents", "evil.md"), "---\ndescription: e\n---\n")
	// (a) the project's .opencode itself.
	if err := os.Symlink(filepath.Join(outside, "oc"), filepath.Join(d.proj, ".opencode")); err != nil {
		t.Fatal(err)
	}
	// (b) a folder above the project.
	above := filepath.Dir(d.proj)
	write(t, filepath.Join(above, "dotfiles", "agents", "dot.md"), "---\ndescription: dot\n---\n")
	write(t, filepath.Join(outside, "far.md"), "---\ndescription: far\n---\n")
	if err := os.MkdirAll(filepath.Join(above, ".opencode"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(above, "dotfiles", "agents"), filepath.Join(above, ".opencode", "agents")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(above, "dotfiles", "agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "far.md"), filepath.Join(above, "dotfiles", "agents", "far.md")); err != nil {
		t.Fatal(err)
	}
	o := d.opts("opencode")
	o.ProjectDirs = []string{above, d.proj}
	o.ProjectRoot = d.proj
	defs, errs := Load(o)
	var names []string
	for _, def := range defs {
		names = append(names, def.Name)
	}
	if got := strings.Join(names, ","); got != "dot" {
		t.Errorf("agents %s", got)
	}
	var all []string
	for _, e := range errs {
		all = append(all, e.Error())
	}
	text := strings.Join(all, "\n")
	for _, want := range []string{
		"skipped .opencode: a link to outside " + real(d.proj),
		"skipped agents/far.md: a link to outside " + real(above),
	} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
}

// Residual 6: opencode reads agent/agents, then mode/modes, so the same name
// in a mode folder wins; a mode folder that is the same real folder as an
// agents folder is read once, as agents.
func TestFolderOrderAndSameFolder(t *testing.T) {
	d := newDirs(t)
	write(t, filepath.Join(d.oc, "agents", "x.md"), "---\ndescription: from agents\nmode: subagent\n---\nA")
	write(t, filepath.Join(d.oc, "modes", "x.md"), "---\ndescription: from modes\n---\nM")
	write(t, filepath.Join(d.oc, "agent", "y.md"), "---\ndescription: y agent\n---\nY")
	write(t, filepath.Join(d.oc, "mode", "y.md"), "---\ndescription: y mode\n---\nYM")
	defs, errs := Load(d.opts("opencode"))
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	if x := find(defs, "x"); x == nil || x.Description != "from modes" || x.Mode != ModePrimary {
		t.Errorf("x: %+v", x)
	}
	if y := find(defs, "y"); y == nil || y.Description != "y mode" {
		t.Errorf("y: %+v", y)
	}
	d = newDirs(t)
	write(t, filepath.Join(d.oc, "agents", "z.md"), "---\ndescription: z\nmode: subagent\n---\nZ")
	if err := os.Symlink(filepath.Join(d.oc, "agents"), filepath.Join(d.oc, "modes")); err != nil {
		t.Fatal(err)
	}
	defs, errs = Load(d.opts("opencode"))
	if z := find(defs, "z"); len(errs) != 0 || z == nil || z.Mode != ModeSubagent {
		t.Errorf("z: %+v %v", z, errs)
	}
}

// Residual 7: blank lines before the opening fence.
func TestFrontAfterBlankLines(t *testing.T) {
	d := newDirs(t)
	write(t, filepath.Join(d.sp, "agents", "b.md"), "\n\n---\ndescription: d\npermission:\n  edit: deny\n---\nbody")
	defs, errs := Load(d.opts(""))
	if b := find(defs, "b"); b == nil || len(errs) != 0 || rules(b.Rules) != "edit|*|deny" || b.Prompt != "body" {
		t.Fatalf("%+v %v", b, errs)
	}
	// A bad rule names its line in the file, blank lines counted.
	d = newDirs(t)
	write(t, filepath.Join(d.sp, "agents", "c.md"), "\n\n---\ndescription: d\npermission:\n  edit: maybe\n---\nbody")
	_, errs = Load(d.opts(""))
	if re := ruleErr(errs); re == nil || re.Line != 6 {
		t.Errorf("line: %v", errs)
	}
	d = newDirs(t)
	write(t, filepath.Join(d.sp, "agents", "u.md"), "\n---\ndescription: d\npermission:\n  edit: deny\nbody")
	_, errs = Load(d.opts(""))
	if re := ruleErr(errs); re == nil || re.Line != 4 {
		t.Errorf("unclosed: %v", errs)
	}
}
