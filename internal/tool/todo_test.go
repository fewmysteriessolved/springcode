package tool

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func runTodo(t *testing.T, args any, set func([]TodoItem) error) (Result, error) {
	t.Helper()
	b, _ := json.Marshal(args)
	return NewTodo().Run(Context{Ctx: context.Background(), SetTodos: set}, b)
}

func items(pairs ...string) []m {
	var out []m
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, m{"content": pairs[i], "status": pairs[i+1]})
	}
	return out
}

func TestTodoSummary(t *testing.T) {
	for _, c := range []struct {
		name  string
		todos []m
		want  string
	}{
		{"empty", nil, "Todos cleared"},
		{"all pending", items("a", "pending", "b", "pending"), "Todos updated: 0/2 completed, 2 pending"},
		{"mixed", items("a", "completed", "b", "in_progress", "c", "in_progress", "d", "pending", "e", "cancelled"),
			`Todos updated: 1/5 completed, 2 in progress, 1 pending, 1 cancelled. In progress: "b", "c"`},
	} {
		res, err := runTodo(t, m{"todos": c.todos}, nil)
		if err != nil || res.Output != c.want {
			t.Errorf("%s: %q, %v; want %q", c.name, res.Output, err, c.want)
		}
	}
}

func TestTodoInvalid(t *testing.T) {
	_, err := runTodo(t, m{"todos": items("a", "pending", "b", "bogus")}, nil)
	if err == nil || !strings.Contains(err.Error(), "todos[1]") || !strings.Contains(err.Error(), "bogus") {
		t.Errorf("status: %v", err)
	}
	_, err = runTodo(t, m{"todos": items("a", "pending", "  ", "pending")}, nil)
	if err == nil || !strings.Contains(err.Error(), "todos[1]") {
		t.Errorf("content: %v", err)
	}
	var many []m
	for i := 0; i < 101; i++ {
		many = append(many, m{"content": "x", "status": "pending"})
	}
	if _, err = runTodo(t, m{"todos": many}, nil); err == nil || !strings.Contains(err.Error(), "100") {
		t.Errorf("limit: %v", err)
	}
	called := false
	runTodo(t, m{"todos": items("a", "nope")}, func([]TodoItem) error { called = true; return nil })
	if called {
		t.Error("an invalid list was stored")
	}
}

func TestTodoReplaces(t *testing.T) {
	var got [][]TodoItem
	set := func(l []TodoItem) error { got = append(got, l); return nil }
	runTodo(t, m{"todos": items("a", "pending", "b", "pending")}, set)
	runTodo(t, m{"todos": items("c", "completed")}, set)
	runTodo(t, m{"todos": []m{}}, set)
	if len(got) != 3 || len(got[0]) != 2 || len(got[1]) != 1 || got[1][0] != (TodoItem{"c", "completed"}) || len(got[2]) != 0 {
		t.Errorf("stored %v", got)
	}
}

func TestTodoRequests(t *testing.T) {
	reqs, err := NewTodo().Requests(Context{}, json.RawMessage(`{"todos":[]}`))
	if err != nil || len(reqs) != 1 || reqs[0].Action != "todowrite" || len(reqs[0].Resources) != 1 || reqs[0].Resources[0] != "*" {
		t.Errorf("%v, %v", reqs, err)
	}
	if def := NewTodo().Def(); def.Name != "todowrite" || def.Description == "" || len(def.Schema) == 0 {
		t.Errorf("def %+v", def)
	}
}

func TestDefaultOff(t *testing.T) {
	if !IsDefaultOff("todowrite") || !IsDefaultOff("todo") || IsDefaultOff("read") {
		t.Error("default-off set wrong")
	}
}
