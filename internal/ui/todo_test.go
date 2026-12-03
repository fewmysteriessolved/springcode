package ui

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/session"
	"github.com/fewmysteriessolved/springcode/internal/tool"
)

func todoSidebarApp(t *testing.T) (*app, session.Store, *session.Session) {
	t.Helper()
	store := session.Store{Root: filepath.Join(t.TempDir(), "s")}
	sess, err := store.New("/p", "m")
	if err != nil {
		t.Fatal(err)
	}
	sp := spring()
	sp.SidebarSections = []string{"session", "todo", "files"}
	a := sized(t, Deps{Spring: sp, Agent: &agent.Agent{Dir: "/tmp/x", Session: sess}}, 140, 40)
	return a, store, sess
}

func TestSidebarTodoSection(t *testing.T) {
	a, store, sess := todoSidebarApp(t)
	if got := plain(a.View()); strings.Contains(got, "Todo") {
		t.Errorf("empty list shows a section:\n%s", got)
	}
	if err := sess.SetTodos([]session.Todo{{Content: "write tests", Status: "completed"}, {Content: "write code", Status: "in_progress"}, {Content: "ship", Status: "pending"}, {Content: "never", Status: "cancelled"}}); err != nil {
		t.Fatal(err)
	}
	got := plain(a.View())
	for _, want := range []string{"Todo", "[x] write tests", "[•] write code", "[ ] ship", "[-] never"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	// A sub-agent's list lives in its own session and does not show.
	child, err := store.NewChild("/p", "m", sess.Metadata().ID, "sub")
	if err != nil {
		t.Fatal(err)
	}
	if err := child.SetTodos([]session.Todo{{Content: "secret sub task", Status: "pending"}}); err != nil {
		t.Fatal(err)
	}
	if got := plain(a.View()); strings.Contains(got, "secret sub task") {
		t.Errorf("sub-agent list shown:\n%s", got)
	}
	// Undone steps take their list back.
	if err := sess.SetTodos(nil); err != nil {
		t.Fatal(err)
	}
	if got := plain(a.View()); strings.Contains(got, "write code") || strings.Contains(got, "Todo\n") {
		t.Errorf("cleared list still shown:\n%s", got)
	}
}

func TestTodoToolRowShowsTheList(t *testing.T) {
	c := &chat{}
	args := `{"todos":[{"content":"one","status":"completed"},{"content":"two","status":"in_progress"},{"content":"three","status":"pending"},{"content":"four","status":"cancelled"}]}`
	c.Apply(agent.ToolStartEvent{ID: "c1", Name: "todowrite", Args: args})
	c.Apply(agent.ToolEndEvent{ID: "c1", Result: tool.Result{Title: "4 todos", Output: "Todos updated: 1/4 completed, 1 in progress"}})
	var it *item
	c.tools(func(x *item) bool { it = x; return true })
	got := plain(c.renderTool(it, 80, ""))
	for _, want := range []string{"Todowrite", "[x] one", "[•] two", "[ ] three", "[-] four"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Todos updated") {
		t.Errorf("shows the summary text:\n%s", got)
	}
	// A cleared list says so.
	c2 := &chat{}
	c2.Apply(agent.ToolStartEvent{ID: "c1", Name: "todowrite", Args: `{"todos":[]}`})
	c2.Apply(agent.ToolEndEvent{ID: "c1", Result: tool.Result{Output: "Todos cleared"}})
	c2.tools(func(x *item) bool { it = x; return true })
	if got := plain(c2.renderTool(it, 80, "")); !strings.Contains(got, "Todos cleared") {
		t.Errorf("cleared:\n%s", got)
	}
}

func TestConfigListsTodowriteState(t *testing.T) {
	a, _, ag := settingsApp(t, spring(), nil)
	a.openConfig()
	out := plain(a.configViewBox())
	if !strings.Contains(out, "Tool todowrite") || !strings.Contains(out, "off") {
		t.Errorf("default state missing:\n%s", out)
	}
	ag.Tools = tool.NewRegistry(append(tool.Builtins(), tool.NewTodo())...)
	out = plain(a.configViewBox())
	line := ""
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "Tool todowrite") {
			line = l
		}
	}
	if !strings.Contains(line, "on") || strings.Contains(line, "off") {
		t.Errorf("on state: %q", line)
	}
}

func TestConfigTodoSectionToggleKeepsPosition(t *testing.T) {
	springFile(t, `{}`)
	sp := spring()
	sp.SidebarSections = []string{"logo", "files", "todo", "agents", "mcp"}
	a, _, _ := settingsApp(t, sp, nil)
	a.openConfig()
	selectConfig(t, a, "Section: todo")
	a.Update(kp("enter"))
	if got := strings.Join(a.deps.Spring.SidebarSections, ","); got != "logo,files,agents,mcp" {
		t.Fatalf("off: %s", got)
	}
	a.Update(kp("enter"))
	if got := strings.Join(a.deps.Spring.SidebarSections, ","); got != "logo,files,todo,agents,mcp" {
		t.Errorf("on: %s", got)
	}
}
