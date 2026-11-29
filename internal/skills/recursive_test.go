package skills

import (
	"os"
	"path/filepath"
	"testing"
)

// The Claude app syncs skills two folders deep:
// ~/.claude/skills/synced/<bucket>/<name>/SKILL.md.
func TestDiscoverNested(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".claude", "skills")
	mk(t, root, "synced/b2e1_41bb/pdf", sk("pdf", "PDF tools"), "scripts/x.py")
	mk(t, root, "synced/b2e1_41bb/docx", sk("docx", "Word files"))
	mk(t, root, "plain", sk("plain", "one level"))
	list, errs := Discover(DiscoverOptions{Home: home, Claude: true})
	if len(errs) > 0 {
		t.Fatalf("errors: %v", errs)
	}
	for _, n := range []string{"pdf", "docx", "plain"} {
		s, ok := find(list, n)
		if !ok {
			t.Fatalf("%s not found in %v", n, list)
		}
		if s.Source != "claude" {
			t.Errorf("%s source = %q", n, s.Source)
		}
	}
	if s, _ := find(list, "pdf"); filepath.Base(s.Dir) != "pdf" {
		t.Errorf("pdf dir = %q", s.Dir)
	}
}

// A skill's own subfolders are resources, not more skills.
func TestDiscoverDoesNotDescendIntoSkill(t *testing.T) {
	root := t.TempDir()
	mk(t, root, "outer", sk("outer", "outer skill"))
	mk(t, root, "outer/examples/inner", sk("inner", "should be a resource"))
	list, _ := Discover(DiscoverOptions{ExtraPaths: []string{root}})
	if _, ok := find(list, "inner"); ok {
		t.Fatal("descended into a skill folder")
	}
	if _, ok := find(list, "outer"); !ok {
		t.Fatal("outer missing")
	}
}

func TestDiscoverDepthLimit(t *testing.T) {
	root := t.TempDir()
	mk(t, root, "a/b/c/d", sk("deep4", "at depth 4"))
	mk(t, root, "a/b/c/d/e", sk("deep5", "at depth 5"))
	os.Remove(filepath.Join(root, "a/b/c/d/SKILL.md")) // let the scan try depth 5
	mk(t, root, "x/y/z/w", sk("ok4", "at depth 4"))
	list, _ := Discover(DiscoverOptions{ExtraPaths: []string{root}})
	if _, ok := find(list, "ok4"); !ok {
		t.Fatal("depth-4 skill not found")
	}
	if _, ok := find(list, "deep5"); ok {
		t.Fatal("found a skill below the depth limit")
	}
}

func TestDiscoverSkipsHiddenAndNodeModules(t *testing.T) {
	root := t.TempDir()
	mk(t, root, ".git/hooks", sk("hidden", "x"))
	mk(t, root, "node_modules/pkg", sk("nm", "x"))
	mk(t, root, "real", sk("real", "x"))
	list, _ := Discover(DiscoverOptions{ExtraPaths: []string{root}})
	if len(list) != 1 || list[0].Name != "real" {
		t.Fatalf("got %v", list)
	}
}

func TestDiscoverSymlinkLoop(t *testing.T) {
	root := t.TempDir()
	mk(t, root, "a/skill1", sk("skill1", "x"))
	if err := os.Symlink(root, filepath.Join(root, "a", "loop")); err != nil {
		t.Skip("symlinks unsupported")
	}
	list, _ := Discover(DiscoverOptions{ExtraPaths: []string{root}})
	if _, ok := find(list, "skill1"); !ok || len(list) != 1 {
		t.Fatalf("got %v", list)
	}
}
