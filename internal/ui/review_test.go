package ui

import (
	"github.com/fewmysteriessolved/springcode/internal/session"
	"testing"
)

func TestCloseoutMissingTrackerKeepsRecovery(t *testing.T) {
	e := newUndoEnv(t, false)
	if _, err := e.sess.BeginStep("one", ""); err != nil {
		t.Fatal(err)
	}
	if err := e.sess.Undo(session.Undone{From: 1, Saved: "saved-tree", Files: []string{"a"}}); err != nil {
		t.Fatal(err)
	}
	result := runRedo(e.sess, nil)
	if !e.sess.UndoPending() || len(result.failed) != 1 || len(result.files) != 0 {
		t.Fatalf("recovery falsely completed: %+v", result)
	}
}

func TestReviewRestorationPreventsSwitch(t *testing.T) {
	e := newUndoEnv(t, false)
	other, err := e.store.New(e.sub, "m")
	if err != nil {
		t.Fatal(err)
	}
	e.a.restoring = true
	e.a.newSession()
	e.a.openSessions()
	e.a.resume(other.Meta.ID)
	if e.ag.Session != e.sess {
		t.Fatal("switched during restoration")
	}
	e.ag.Session = other
	e.a.input.SetValue("draft")
	e.a.onOpDone(opDoneMsg{session: e.sess, kind: opUndo, text: "stale"})
	if e.a.input.Value() != "draft" || !e.a.restoring {
		t.Fatal("stale completion changed current session")
	}
}
