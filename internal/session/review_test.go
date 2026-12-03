package session

import (
	"os"
	"reflect"
	"testing"
	"time"
)

func TestForkIndependentAfterReopen(t *testing.T) {
	store, original := newSess(t)
	turn(t, original, "shared")
	shared := original.History()[:2]
	turn(t, original, "original suffix")
	selected := original.History()[2]
	fork, err := store.Fork(original, selected.N)
	must(t, err)
	if fork.Meta.ID == original.Meta.ID {
		t.Fatal("fork reused the original ID")
	}
	fork = reopen(t, store, fork)
	if got := fork.View(); len(got) != 2 || !reflect.DeepEqual(got[0], shared[0].Message) || !reflect.DeepEqual(got[1], shared[1].Message) {
		t.Fatalf("unexpected fork prefix: %+v", got)
	}
	turn(t, fork, "fork only")
	wantFork := fork.View()
	original = reopen(t, store, original)
	if got := original.View(); len(got) != 4 || got[2].Content != "original suffix" {
		t.Fatalf("fork write changed original: %+v", got)
	}
	turn(t, original, "original only")
	if got := reopen(t, store, fork).View(); !reflect.DeepEqual(got, wantFork) {
		t.Fatalf("original write changed fork: %+v", got)
	}
}

func TestReviewCommitPreservesPendingOperation(t *testing.T) {
	st, x := newSess(t)
	turn(t, x, "one")
	stale := reopen(t, st, x)
	must(t, x.Undo(Undone{From: 1, Saved: "recovery-tree", Files: []string{"a"}}))
	y := reopen(t, st, x)
	kind, recovery, _ := y.PendingOp()
	before, e := os.ReadFile(x.path)
	must(t, e)
	for _, handle := range []*Session{x, stale, y} {
		if e := handle.Commit(); e == nil {
			t.Fatal("commit accepted unfinished restoration")
		}
		if _, e := handle.BeginStep("blocked", ""); e == nil {
			t.Fatal("new step accepted unfinished restoration")
		}
		k, u, ok := handle.PendingOp()
		if !ok || k != kind || !reflect.DeepEqual(u, recovery) {
			t.Fatalf("recovery changed: %s %+v %v", k, u, ok)
		}
	}
	after, e := os.ReadFile(x.path)
	must(t, e)
	if string(before) != string(after) {
		t.Fatal("rejected commit changed the journal")
	}
	must(t, y.FinishUndo())
	must(t, y.Commit())
	if _, _, ok := reopen(t, st, y).PendingOp(); ok {
		t.Fatal("commit retained pending operation")
	}
}

func TestSubmitCommitReturnsWhileJournalLocked(t *testing.T) {
	_, x := newSess(t)
	f, err := lockSession(x.path)
	must(t, err)
	defer f.Close()
	done := make(chan error, 1)
	go func() { done <- x.Commit() }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("submit commit bypassed the journal lock")
		}
	case <-time.After(time.Second):
		t.Fatal("submit commit waited for the competing journal transaction")
	}
}

func TestReviewMutationContentionReturns(t *testing.T) {
	_, x := newSess(t)
	f, e := lockSession(x.path)
	must(t, e)
	defer f.Close()
	done := make(chan error, 1)
	go func() { _, e := x.BeginStep("blocked", ""); done <- e }()
	select {
	case e := <-done:
		if e == nil {
			t.Fatal("accepted while locked")
		}
	case <-time.After(time.Second):
		t.Fatal("mutation blocked on another handle")
	}
}

func TestReviewSuffixRepairAndTitleRename(t *testing.T) {
	st, x := newSess(t)
	turn(t, x, "one")
	y := reopen(t, st, x)
	turn(t, y, "two")
	f, e := os.OpenFile(x.path, os.O_APPEND|os.O_WRONLY, 0)
	must(t, e)
	_, e = f.WriteString(`{"msg":`)
	must(t, e)
	must(t, f.Close())
	turn(t, x, "three")
	must(t, y.SetTitle("renamed"))
	turn(t, x, "four")
	z := reopen(t, st, x)
	if z.Meta.Title != "renamed" || len(z.View()) != 8 {
		t.Fatalf("lost cross-handle data: %+v %v", z.Meta, z.View())
	}
}
