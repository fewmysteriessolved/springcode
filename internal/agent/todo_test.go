package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/agents"
	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/session"
	"github.com/fewmysteriessolved/springcode/internal/testutil"
	"github.com/fewmysteriessolved/springcode/internal/tool"
)

func hasTodo(tools map[string]bool) bool {
	ts := FilterTools([]tool.Tool{mcpStub{name: "read"}, tool.NewTodo()}, tools)
	for _, t := range ts {
		if t.Name() == "todowrite" {
			return true
		}
	}
	return false
}

func TestTodowriteIsOffByDefault(t *testing.T) {
	for _, c := range []struct {
		name  string
		tools map[string]bool
		want  bool
	}{
		{"no map", nil, false},
		{"unrelated", map[string]bool{"write": false}, false},
		{"on", map[string]bool{"todowrite": true}, true},
		{"short name", map[string]bool{"todo": true}, true},
		{"star does not turn it on", map[string]bool{"*": true}, false},
		{"glob does not turn it on", map[string]bool{"todo*": true}, false},
		{"off", map[string]bool{"todowrite": false}, false},
		{"one spelling off", map[string]bool{"todowrite": true, "todo": false}, false},
	} {
		if got := hasTodo(c.tools); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	if !toolFilter(map[string]bool{"todowrite": true})("todowrite") || toolFilter(nil)("todowrite") {
		t.Error("sub-agent filter ignores default-off")
	}
}

func TestGlobalToolsTurnTodowriteOn(t *testing.T) {
	rulesOf := func(rs ...permission.Rule) permission.Rules {
		return permission.NewRules(new(permission.Mode), permission.Set{Global: rs}, nil)
	}
	on := rulesOf(permission.Rule{Action: "todowrite", Resource: "*", Effect: permission.Allow, Source: "g.json"})
	defs := []agents.Def{
		{Name: "build"},
		{Name: "off", Tools: map[string]bool{"todowrite": false}},
		{Name: "all-off", Tools: map[string]bool{"*": false}},
		{Name: "other", Tools: map[string]bool{"write": false}},
	}
	EnableGlobalDefaultOff(defs, on)
	want := map[string]bool{"build": true, "off": false, "all-off": false, "other": true}
	for _, d := range defs {
		if got := hasTodo(d.Tools); got != want[d.Name] {
			t.Errorf("%s: %v, want %v", d.Name, got, want[d.Name])
		}
	}
	// Nothing is turned on by a catch-all rule or by none.
	for _, rs := range [][]permission.Rule{
		nil,
		{{Action: "*", Resource: "*", Effect: permission.Allow, Source: "g.json"}},
		{{Action: "todowrite", Resource: "*", Effect: permission.Deny, Source: "g.json"}},
	} {
		d := []agents.Def{{Name: "build"}}
		EnableGlobalDefaultOff(d, rulesOf(rs...))
		if hasTodo(d[0].Tools) {
			t.Errorf("rules %v turned it on", rs)
		}
	}
}

func TestTodowriteRunsWithoutAskingAndIsStored(t *testing.T) {
	m := testutil.NewMock(t,
		[]string{toolCall("c1", "todowrite", `{"todos":[{"content":"a","status":"in_progress"},{"content":"b","status":"pending"}]}`), finish, usageChunk(50), "[DONE]"},
		[]string{delta("ok"), finish, usageChunk(80), "[DONE]"},
	)
	a, _ := newAgent(t, m, nil) // manual mode: asks for anything not allowed by default
	a.Tools = tool.NewRegistry(append(tool.Builtins(), tool.NewTodo())...)
	var names []string
	for _, e := range drain(t, run(context.Background(), a, "plan it")) {
		switch e := e.(type) {
		case PermissionEvent:
			t.Errorf("asked for %s", e.Action)
		case ToolEndEvent:
			names = append(names, e.Result.Output)
		}
	}
	if len(names) != 1 || !strings.HasPrefix(names[0], "Todos updated: 0/2 completed") {
		t.Errorf("results %v", names)
	}
	got := a.Session.Todos()
	if len(got) != 2 || got[0] != (session.Todo{Content: "a", Status: "in_progress"}) {
		t.Errorf("stored %v", got)
	}
}

func TestTodowriteDoesNotTriggerSnapshot(t *testing.T) {
	reg := tool.NewRegistry(append(tool.Builtins(), tool.NewTodo())...)
	if changesFiles(reg, []provider.ToolCall{{Name: "todowrite"}}) {
		t.Error("todowrite counts as changing files")
	}
	if !changesFiles(reg, []provider.ToolCall{{Name: "todowrite"}, {Name: "write"}}) {
		t.Error("write alongside todowrite lost")
	}
}
