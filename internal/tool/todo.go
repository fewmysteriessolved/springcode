package tool

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/provider"
)

// TodoItem is one entry of the todo list. Status is pending, in_progress,
// completed or cancelled.
type TodoItem struct {
	Content string `json:"content"`
	Status  string `json:"status"`
}

// MaxTodos is the most items one list may have.
const MaxTodos = 100

// TodoStatuses are the statuses an item may have.
var TodoStatuses = []string{"pending", "in_progress", "completed", "cancelled"}

// DefaultOff names the tools that are left out unless the config or an
// agent's tools map turns them on by name.
var DefaultOff = []string{"todowrite"}

// IsDefaultOff reports whether name (or another spelling of it) is a tool
// that is off by default.
func IsDefaultOff(name string) bool {
	name = permission.NormalizeAction(name)
	for _, n := range DefaultOff {
		if n == name {
			return true
		}
	}
	return false
}

type todoTool struct{}

// NewTodo returns the todowrite tool. It is not part of Builtins: it is off
// unless the config turns it on.
func NewTodo() Tool { return todoTool{} }

func (todoTool) Name() string { return "todowrite" }

func (todoTool) Def() provider.ToolDef { return def("todowrite") }

// Requests: the list is session state, not a file, so it needs no more than
// a request of its own, which every mode allows.
func (todoTool) Requests(Context, json.RawMessage) ([]permission.Request, error) {
	return []permission.Request{{Action: "todowrite", Resources: []string{"*"}}}, nil
}

func (todoTool) Run(c Context, args json.RawMessage) (Result, error) {
	var in struct {
		Todos []TodoItem `json:"todos"`
	}
	if err := parse(args, &in); err != nil {
		return Result{}, err
	}
	if len(in.Todos) > MaxTodos {
		return Result{}, fmt.Errorf("too many todos: %d (at most %d)", len(in.Todos), MaxTodos)
	}
	for i, it := range in.Todos {
		if strings.TrimSpace(it.Content) == "" {
			return Result{}, fmt.Errorf("todos[%d]: content is empty", i)
		}
		ok := false
		for _, s := range TodoStatuses {
			ok = ok || it.Status == s
		}
		if !ok {
			return Result{}, fmt.Errorf("todos[%d] (%q): unknown status %q; use pending, in_progress, completed or cancelled", i, it.Content, it.Status)
		}
	}
	if c.SetTodos != nil {
		if err := c.SetTodos(in.Todos); err != nil {
			return Result{}, fmt.Errorf("unable to update todos: %w", err)
		}
	}
	title := fmt.Sprintf("%d todos", len(in.Todos))
	if len(in.Todos) == 0 {
		title = "cleared"
	}
	return Result{Output: SummarizeTodos(in.Todos), Title: title}, nil
}

// SummarizeTodos is the result text of a call, as opencode words it.
func SummarizeTodos(todos []TodoItem) string {
	if len(todos) == 0 {
		return "Todos cleared"
	}
	count := map[string]int{}
	var active []string
	for _, t := range todos {
		count[t.Status]++
		if t.Status == "in_progress" {
			b, _ := json.Marshal(t.Content)
			active = append(active, string(b))
		}
	}
	parts := []string{fmt.Sprintf("%d/%d completed", count["completed"], len(todos))}
	for _, s := range []string{"in_progress", "pending", "cancelled"} {
		if count[s] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", count[s], strings.ReplaceAll(s, "_", " ")))
		}
	}
	out := "Todos updated: " + strings.Join(parts, ", ")
	if len(active) > 0 {
		out += ". In progress: " + strings.Join(active, ", ")
	}
	return out
}
