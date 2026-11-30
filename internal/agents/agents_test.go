package agents

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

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
	return dirs{oc: filepath.Join(d, "oc"), sp: filepath.Join(d, "sp"), proj: filepath.Join(d, "proj")}
}

func (d dirs) opts(src string) LoadOptions {
	return LoadOptions{OpencodeGlobal: d.oc, SpringGlobal: d.sp, ProjectDir: d.proj, Source: src}
}

func find(defs []Def, name string) *Def {
	for i := range defs {
		if defs[i].Name == name {
			return &defs[i]
		}
	}
	return nil
}

func block(t *testing.T, s string) map[string]json.RawMessage {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatal(err)
	}
	return m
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
		a.Tools["edit"] || !a.Tools["grep"] || a.Permission["bash"] != "ask" {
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
	opts := d.opts("")
	defs, _ := Load(opts)
	if x := find(defs, "x"); x.Description != "project" {
		t.Fatalf("project file should beat globals: %+v", x)
	}
	opts.Blocks = []map[string]json.RawMessage{
		block(t, `{"x": {"description": "block one", "prompt": "B1"}}`),
		block(t, `{"x": {"description": "block two", "prompt": "B2"}}`),
	}
	defs, errs := Load(opts)
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	x := find(defs, "x")
	if x.Description != "block two" || x.Prompt != "B2" || x.Source != "config" {
		t.Fatalf("config block should win, later block last: %+v", x)
	}
	if y := find(defs, "y"); y.Description != "y project" {
		t.Fatalf("y = %+v", y)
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

func TestFilePrompt(t *testing.T) {
	d := newDirs(t)
	write(t, filepath.Join(d.oc, "agents", "p.txt"), "from file\n")
	write(t, filepath.Join(d.oc, "agents", "f.md"),
		"---\ndescription: d\nprompt: \"{file:./p.txt}\"\n---\n")
	write(t, filepath.Join(d.proj, "q.txt"), "block file\n")
	opts := d.opts("")
	opts.Blocks = []map[string]json.RawMessage{
		block(t, `{"g": {"description": "d", "prompt": "{file:./q.txt}"}}`)}
	defs, errs := Load(opts)
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	if p := find(defs, "f").Prompt; p != "from file" {
		t.Fatalf("f prompt = %q", p)
	}
	if p := find(defs, "g").Prompt; p != "block file" {
		t.Fatalf("g prompt = %q (blocks resolve against the project dir)", p)
	}
	write(t, filepath.Join(d.oc, "agents", "m.md"), "---\ndescription: d\nprompt: \"{file:./nope.txt}\"\n---\n")
	defs, errs = Load(d.opts(""))
	if len(errs) != 1 || find(defs, "m") != nil {
		t.Fatalf("missing prompt file should skip: %v", errs)
	}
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
}

func TestDisableDrops(t *testing.T) {
	d := newDirs(t)
	write(t, filepath.Join(d.oc, "agents", "x.md"), "---\ndescription: d\n---\n")
	write(t, filepath.Join(d.oc, "agents", "z.md"), "---\ndescription: d\n---\n")
	write(t, filepath.Join(d.proj, ".opencode", "agents", "z.md"), "---\ndescription: d\ndisable: true\n---\n")
	opts := d.opts("")
	opts.Blocks = []map[string]json.RawMessage{block(t, `{"x": {"disable": true}}`)}
	defs, errs := Load(opts)
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	if len(defs) != 0 {
		t.Fatalf("defs = %+v", defs)
	}
}

func TestV1AgentBlock(t *testing.T) {
	// opencode's older block: maxSteps, tools and a bare-string permission.
	d := newDirs(t)
	opts := d.opts("")
	opts.Blocks = []map[string]json.RawMessage{block(t, `{
	  "review": {"description": "reviews", "mode": "subagent", "model": "p/m",
	    "prompt": "Review.", "maxSteps": 4, "tools": {"write": false},
	    "permission": {"edit": "deny"}, "temperature": 0}}`)}
	defs, errs := Load(opts)
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	r := find(defs, "review")
	if r == nil || r.Steps != 4 || r.Tools["write"] || r.Permission["edit"] != "deny" ||
		r.Temperature == nil || *r.Temperature != 0 || r.Model != "p/m" || r.IsPrimary() {
		t.Fatalf("review = %+v", r)
	}
}

func TestNoDescriptionNotSub(t *testing.T) {
	d := newDirs(t)
	write(t, filepath.Join(d.oc, "agents", "n.md"), "---\nmode: all\n---\nbody")
	defs, errs := Load(d.opts(""))
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	n := find(defs, "n")
	if n == nil || n.IsSub() || !n.IsPrimary() {
		t.Fatalf("n = %+v", n)
	}
}

func TestPermissionRules(t *testing.T) {
	got := Def{Permission: map[string]string{"read": "bogus", "bash": "deny", "*": "allow", "edit": "deny", "write": "allow"}}.PermissionRules()
	want := []permission.Rule{{Action: "*", Resource: "*", Effect: "allow"},
		{Action: "shell", Resource: "*", Effect: "deny"}, {Action: "edit", Resource: "*", Effect: "deny"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
}
