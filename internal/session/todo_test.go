package session

import (
	"reflect"
	"testing"
)

func todos(texts ...string) []Todo {
	var out []Todo
	for _, s := range texts {
		out = append(out, Todo{Content: s, Status: "pending"})
	}
	return out
}

func TestTodosEmptyByDefault(t *testing.T) {
	_, x := newSess(t)
	if got := x.Todos(); len(got) != 0 {
		t.Errorf("got %v", got)
	}
}

func TestTodosLastListWinsAndSurvivesReopen(t *testing.T) {
	st, x := newSess(t)
	turn(t, x, "one")
	must(t, x.SetTodos(todos("a", "b")))
	must(t, x.SetTodos(todos("c")))
	if got := x.Todos(); !reflect.DeepEqual(got, todos("c")) {
		t.Errorf("live %v", got)
	}
	y, err := st.Open(x.Metadata().ID)
	must(t, err)
	if got := y.Todos(); !reflect.DeepEqual(got, todos("c")) {
		t.Errorf("reopened %v", got)
	}
	// Clearing is a list too.
	must(t, y.SetTodos(nil))
	if got := y.Todos(); len(got) != 0 {
		t.Errorf("cleared %v", got)
	}
}

func TestTodosUndoRestoresPreviousList(t *testing.T) {
	st, x := newSess(t)
	s1 := turn(t, x, "one")
	must(t, x.SetTodos(todos("a")))
	s2 := turn(t, x, "two")
	must(t, x.SetTodos(todos("b", "c")))
	must(t, x.Undo(Undone{From: s2}))
	if got := x.Todos(); !reflect.DeepEqual(got, todos("a")) {
		t.Errorf("after undo %v", got)
	}
	y, err := st.Open(x.Metadata().ID)
	must(t, err)
	if got := y.Todos(); !reflect.DeepEqual(got, todos("a")) {
		t.Errorf("reopened after undo %v", got)
	}
	must(t, x.Undo(Undone{From: s1}))
	if got := x.Todos(); len(got) != 0 {
		t.Errorf("after undoing all %v", got)
	}
	x.Redo()
	x.Redo()
	if got := x.Todos(); !reflect.DeepEqual(got, todos("b", "c")) {
		t.Errorf("after redo %v", got)
	}
}

func TestTodosOfChildStayInChild(t *testing.T) {
	st, x := newSess(t)
	turn(t, x, "one")
	must(t, x.SetTodos(todos("main")))
	c, err := st.NewChild("/p", "m", x.Metadata().ID, "sub")
	must(t, err)
	must(t, c.SetTodos(todos("sub")))
	if got := x.Todos(); !reflect.DeepEqual(got, todos("main")) {
		t.Errorf("parent list %v", got)
	}
}
