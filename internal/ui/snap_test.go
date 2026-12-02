package ui

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/project"
	"github.com/fewmysteriessolved/springcode/internal/snapshot"
)

// tempTracker starts a tracker on a temp project: root with sub/ as the
// working folder. Nothing outside the temp dirs is touched.
func tempTracker(t *testing.T) (*snapshot.Tracker, string, string) {
	t.Helper()
	base := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	root := filepath.Join(base, "repo")
	sub := filepath.Join(root, "sub")
	for _, d := range []string{sub, filepath.Join(root, "other")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	tr, err := snapshot.Start(project.Project{Dir: sub, Root: root}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return tr, root, sub
}

// The sidebar lists modified files from the working folder, not the root.
func TestFilesRelativeToWorkingDir(t *testing.T) {
	tr, root, sub := tempTracker(t)
	os.WriteFile(filepath.Join(sub, "in.txt"), []byte("a\n"), 0o644)
	os.WriteFile(filepath.Join(root, "other", "x.txt"), []byte("b\n"), 0o644)
	os.WriteFile(filepath.Join(root, "top.txt"), []byte("c\n"), 0o644)
	a := sized(t, Deps{Spring: spring()}, 140, 30)
	a.tracker = tr
	msg := a.refreshFiles()().(filesMsg)
	if msg.err != nil {
		t.Fatal(msg.err)
	}
	var got []string
	for _, f := range msg.stats {
		got = append(got, f.Path)
	}
	want := []string{"../other/x.txt", "../top.txt", "in.txt"}
	if len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("paths %q, want %q", got, want)
	}
}

// Once the tracker is up the agent snapshots through it.
func TestTrackerGivesAgentSnap(t *testing.T) {
	tr, _, _ := tempTracker(t)
	ag := &agent.Agent{}
	a := sized(t, Deps{Spring: spring(), Agent: ag}, 140, 30)
	a.Update(trackerMsg{tracker: tr})
	if ag.Snap == nil {
		t.Fatal("Agent.Snap not set")
	}
	if tree, err := ag.Snap(context.Background()); err != nil || tree == "" {
		t.Fatalf("%q %v", tree, err)
	}
	ag2 := &agent.Agent{}
	b := sized(t, Deps{Spring: spring(), Agent: ag2}, 140, 30)
	b.Update(trackerMsg{err: snapshot.ErrTooLarge})
	if ag2.Snap != nil {
		t.Fatal("no tracker, no Snap")
	}
}
