package skills

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/tokens"
	"github.com/fewmysteriessolved/springcode/internal/tool"
)

func mk(t *testing.T, root, dir, content string, extra ...string) {
	t.Helper()
	d := filepath.Join(root, dir)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "SKILL.md"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, e := range extra {
		p := filepath.Join(d, e)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte("x"), 0o644)
	}
}

func sk(name, desc string) string {
	return "---\nname: " + name + "\ndescription: " + desc + "\n---\nBody of " + name + "\n"
}

func find(l []Skill, n string) (Skill, bool) {
	for _, s := range l {
		if s.Name == n {
			return s, true
		}
	}
	return Skill{}, false
}

func TestDiscoverOrderAndOverride(t *testing.T) {
	oc, sp, proj, home, extra := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	mk(t, oc, "skills/a", sk("a", "from opencode"))
	mk(t, oc, "skills/z", sk("z", "only opencode"))
	mk(t, sp, "skills/a", sk("a", "from springcode"))
	mk(t, home, ".claude/skills/a", sk("a", "from home claude"))
	mk(t, proj, ".opencode/skills/a", sk("a", "from project"))
	mk(t, proj, ".claude/skills/b", sk("b", "project claude"))
	mk(t, extra, "x", sk("b", "from extra"))
	list, errs := Discover(DiscoverOptions{OpencodeGlobal: oc, SpringGlobal: filepath.Join(sp, "springcode.jsonc"),
		ProjectDir: proj, Home: home, ExtraPaths: []string{extra}, Claude: true})
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	if len(list) != 3 || list[0].Name != "a" || list[1].Name != "b" || list[2].Name != "z" {
		t.Fatalf("list = %+v", list)
	}
	if list[0].Description != "from project" || list[0].Source != "project" {
		t.Errorf("a = %+v", list[0])
	}
	if list[1].Description != "from extra" || list[1].Source != "config" {
		t.Errorf("b = %+v", list[1])
	}
	if list[0].Dir != filepath.Join(proj, ".opencode/skills/a") {
		t.Errorf("dir = %s", list[0].Dir)
	}
	// config source filters
	l2, _ := Discover(DiscoverOptions{OpencodeGlobal: oc, SpringGlobal: sp, Source: "springcode"})
	if len(l2) != 1 || l2[0].Description != "from springcode" {
		t.Errorf("springcode only = %+v", l2)
	}
	l3, _ := Discover(DiscoverOptions{OpencodeGlobal: oc, SpringGlobal: sp, Source: "opencode"})
	if s, _ := find(l3, "a"); s.Description != "from opencode" {
		t.Errorf("opencode only = %+v", l3)
	}
}

func TestClaudeDirsToggle(t *testing.T) {
	proj, home := t.TempDir(), t.TempDir()
	mk(t, home, ".claude/skills/h", sk("h", "home"))
	mk(t, proj, ".claude/skills/p", sk("p", "proj"))
	on, _ := Discover(DiscoverOptions{ProjectDir: proj, Home: home, Claude: true})
	if len(on) != 2 {
		t.Fatalf("on = %+v", on)
	}
	off, _ := Discover(DiscoverOptions{ProjectDir: proj, Home: home})
	if len(off) != 0 {
		t.Fatalf("off = %+v", off)
	}
}

func TestDisabledExcluded(t *testing.T) {
	oc := t.TempDir()
	mk(t, oc, "skills/a", sk("a", "A"))
	mk(t, oc, "skills/b", sk("b", "B"))
	list, _ := Discover(DiscoverOptions{OpencodeGlobal: oc, Disabled: []string{"a"}})
	if len(list) != 1 || list[0].Name != "b" {
		t.Fatalf("list = %+v", list)
	}
}

func TestBadSkillSkipped(t *testing.T) {
	oc := t.TempDir()
	mk(t, oc, "skills/good", sk("good", "ok"))
	mk(t, oc, "skills/nodesc", "---\nname: nodesc\n---\nbody")
	mk(t, oc, "skills/badyaml", "---\nname: [oops\n---\nbody")
	mk(t, oc, "skills/noname", "---\ndescription: d\n---\nbody")
	os.MkdirAll(filepath.Join(oc, "skills/empty"), 0o755)
	list, errs := Discover(DiscoverOptions{OpencodeGlobal: oc})
	if len(list) != 1 || list[0].Name != "good" {
		t.Fatalf("list = %+v", list)
	}
	if len(errs) != 3 {
		t.Fatalf("errs = %v", errs)
	}
	for _, e := range errs {
		if !strings.HasPrefix(e.Error(), "skipped skill ") {
			t.Errorf("err = %v", e)
		}
	}
}

func TestSkillToolRun(t *testing.T) {
	oc := t.TempDir()
	mk(t, oc, "skills/a", sk("a", "A"), "ref.md", "scripts/run.sh")
	list, _ := Discover(DiscoverOptions{OpencodeGlobal: oc})
	tl := NewTool(list)
	if tl.Name() != "skill" {
		t.Fatal(tl.Name())
	}
	res, err := tl.Run(tool.Context{}, json.RawMessage(`{"name":"a"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(res.Output, "Body of a") || strings.Contains(res.Output, "description:") {
		t.Errorf("output = %q", res.Output)
	}
	if !strings.Contains(res.Output, "files") || !strings.Contains(res.Output, "ref.md\nscripts/run.sh") || strings.Contains(res.Output, "SKILL.md") {
		t.Errorf("output = %q", res.Output)
	}
	if act, res2 := tl.Permission(json.RawMessage(`{"name":"a"}`)); act != "skill" || res2 != "a" {
		t.Errorf("permission = %s %s", act, res2)
	}
}

func TestSkillToolUnknown(t *testing.T) {
	tl := NewTool([]Skill{{Name: "b", Description: "B"}, {Name: "a", Description: "A"}})
	_, err := tl.Run(tool.Context{}, json.RawMessage(`{"name":"x"}`))
	if err == nil || err.Error() != `unknown skill "x"; available: a, b` {
		t.Fatalf("err = %v", err)
	}
}

func TestSkillDescriptionListsSkills(t *testing.T) {
	a := NewTool([]Skill{{Name: "b", Description: "B desc"}, {Name: "a", Description: "A desc"}}).Def().Description
	b := NewTool([]Skill{{Name: "a", Description: "A desc"}, {Name: "b", Description: "B desc"}}).Def().Description
	if a != b {
		t.Error("description depends on input order")
	}
	if !strings.HasSuffix(a, "\n- a: A desc\n- b: B desc") {
		t.Errorf("description = %q", a)
	}
}

func TestSkillCountedUnderSkills(t *testing.T) {
	tl := NewTool([]Skill{{Name: "a", Description: "A"}})
	reg := tool.NewRegistry(append(tool.Builtins(), tl)...)
	b := tokens.Measure("sys", reg.Defs(), reg.Source, nil, 0)
	if b.ToolsBy["skills"] == 0 || b.ToolsBy["builtin"] == 0 {
		t.Fatalf("ToolsBy = %v", b.ToolsBy)
	}
}

func TestDescriptionOneLineCapped(t *testing.T) {
	long := "line one\nline two  " + strings.Repeat("é", 300)
	d := NewTool([]Skill{{Name: "a", Description: long}}).Def().Description
	i := strings.Index(d, "\n- a: ")
	line := d[i+len("\n- a: "):]
	if strings.Contains(line, "\n") || !strings.HasPrefix(line, "line one line two ") {
		t.Fatalf("line = %q", line)
	}
	if r := []rune(line); len(r) != 200 || r[199] != '…' {
		t.Fatalf("len = %d", len(r))
	}
}

func TestFilesListSurvivesLongBody(t *testing.T) {
	oc := t.TempDir()
	body := strings.Repeat("line\n", 3000)
	mk(t, oc, "skills/a", "---\nname: a\ndescription: A\n---\n"+body, "ref.md")
	for i := 0; i < 60; i++ {
		os.WriteFile(filepath.Join(oc, "skills/a", "f"+string(rune('a'+i%26))+string(rune('a'+i/26))+".txt"), nil, 0o644)
	}
	list, _ := Discover(DiscoverOptions{OpencodeGlobal: oc})
	res, err := NewTool(list).Run(tool.Context{}, json.RawMessage(`{"name":"a"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Output, "[output truncated") || !strings.Contains(res.Output, "\nfiles (relative to") {
		t.Fatal("body not capped or files missing")
	}
	if !strings.Contains(res.Output, "… 11 more") || !strings.HasSuffix(res.Output, "… 11 more") {
		t.Errorf("tail = %q", res.Output[len(res.Output)-60:])
	}
}

func TestSkillTooLargeAndBadNames(t *testing.T) {
	oc := t.TempDir()
	mk(t, oc, "skills/big", "---\nname: big\ndescription: d\n---\n"+strings.Repeat("x", 300*1024))
	mk(t, oc, "skills/dot", sk(".", "d"))
	mk(t, oc, "skills/dotdot", sk("..", "d"))
	mk(t, oc, "skills/slash", sk("a/b", "d"))
	mk(t, oc, "skills/ok", sk("ok", "d"))
	list, errs := Discover(DiscoverOptions{OpencodeGlobal: oc})
	if len(list) != 1 || list[0].Name != "ok" || len(errs) != 4 {
		t.Fatalf("list=%+v errs=%v", list, errs)
	}
	found := false
	for _, e := range errs {
		if strings.HasSuffix(e.Error(), "skill too large") {
			found = true
		}
	}
	if !found {
		t.Errorf("errs = %v", errs)
	}
}
