package ui

import (
	tea "github.com/charmbracelet/bubbletea"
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
func TestSessionPickerDeleteTree(t *testing.T) {
	e := newUndoEnv(t, false)
	root, err := e.store.New(e.sub, "m")
	if err != nil {
		t.Fatal(err)
	}
	child, err := e.store.NewChildOf(e.sub, "m", root.Meta.ID, "child", 1)
	if err != nil {
		t.Fatal(err)
	}
	e.a.openSessions()
	for i, item := range e.a.dlg.list.Items() {
		if item.(sessionItem).meta.ID == root.Meta.ID {
			e.a.dlg.list.Select(i)
			break
		}
	}
	prompt := func() {
		t.Helper()
		e.a.onListKey(tea.KeyMsg{Type: tea.KeyCtrlD})
		if target := e.a.dlg.deleteTarget; target == nil || target.ID != root.Meta.ID {
			t.Fatal("wrong deletion target")
		}
	}
	check := func(wantTree bool) {
		t.Helper()
		rows, err := e.store.List(e.sub)
		if err != nil {
			t.Fatal(err)
		}
		found := map[string]bool{}
		for _, row := range rows {
			found[row.ID] = true
		}
		_, childErr := e.store.Open(child.Meta.ID)
		if found[root.Meta.ID] != wantTree || (childErr == nil) != wantTree || !found[e.sess.Meta.ID] {
			t.Fatalf("unexpected sessions: %v", found)
		}
	}
	prompt()
	e.a.onListKey(tea.KeyMsg{Type: tea.KeyEsc})
	if e.a.dlg.deleteTarget != nil {
		t.Fatal("confirmation remained open")
	}
	check(true)
	prompt()
	e.a.onListKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	check(false)
}

func TestSessionPickerDeleteCancelKeys(t *testing.T) {
	for _, key := range []tea.KeyMsg{{Type: tea.KeyRunes, Runes: []rune{'n'}}, {Type: tea.KeyCtrlC}} {
		e := newUndoEnv(t, false)
		root, err := e.store.New(e.sub, "m")
		if err != nil {
			t.Fatal(err)
		}
		e.a.openSessions()
		for i, item := range e.a.dlg.list.Items() {
			if item.(sessionItem).meta.ID == root.Meta.ID {
				e.a.dlg.list.Select(i)
				break
			}
		}
		e.a.onListKey(tea.KeyMsg{Type: tea.KeyCtrlD})
		if e.a.dlg.deleteTarget == nil {
			t.Fatal("no confirmation")
		}
		e.a.onListKey(key)
		if e.a.dlg == nil || e.a.dlg.deleteTarget != nil {
			t.Fatalf("%v did not just cancel", key)
		}
		if _, err := e.store.Open(root.Meta.ID); err != nil {
			t.Fatalf("%v deleted session: %v", key, err)
		}
	}
}
