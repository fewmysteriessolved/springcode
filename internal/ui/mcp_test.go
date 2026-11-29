package ui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/mcp"
	"github.com/fewmysteriessolved/springcode/internal/tool"
)

// nilSession is a connected-but-inert Session for UI tests.
type nilSession struct{}

func (nilSession) ListTools(context.Context) ([]mcp.ToolInfo, error) { return nil, nil }
func (nilSession) CallTool(context.Context, string, map[string]any) (string, bool, error) {
	return "", false, nil
}
func (nilSession) Close() error { return nil }

// mcpManager builds a manager with one connected stdio server and one
// switched-off remote server.
func mcpManager(t *testing.T) *mcp.Manager {
	t.Helper()
	m := mcp.New()
	m.Add("github", "stdio", true, nilSession{}, []mcp.ToolInfo{{Name: "search"}, {Name: "create_issue"}}, nil)
	m.Add("context7", "remote", false, nilSession{}, []mcp.ToolInfo{{Name: "query"}}, nil)
	return m
}

func TestMCPCommandListed(t *testing.T) {
	cmds := matchCommands("mcp")
	if len(cmds) != 1 || cmds[0].Name != "mcp" {
		t.Fatalf("matchCommands(mcp) = %+v", cmds)
	}
}

func TestMCPSidebarSection(t *testing.T) {
	a := sized(t, Deps{Spring: spring(), MCP: mcpManager(t)}, 140, 40)
	got := plain(a.sidebarView(40))
	for _, want := range []string{"MCPs", "github", "context7", "2 tools", "off"} {
		if !strings.Contains(got, want) {
			t.Errorf("sidebar missing %q:\n%s", want, got)
		}
	}
}

func TestMCPSidebarNone(t *testing.T) {
	a := sized(t, Deps{Spring: spring()}, 140, 40)
	if !strings.Contains(plain(a.sidebarView(40)), "MCPs") {
		t.Error("MCPs section missing with no manager")
	}
}

func TestOpenMCPNone(t *testing.T) {
	a := sized(t, Deps{Spring: spring()}, 140, 30)
	a.openMCP()
	if a.dlg != nil {
		t.Fatal("dialog opened with no servers")
	}
	last := a.chat.items[len(a.chat.items)-1]
	if last.kind != itemNote || !strings.Contains(last.text, "no MCP servers configured") {
		t.Fatalf("last item = %+v", last)
	}
}

func TestMCPDialogToggle(t *testing.T) {
	m := mcpManager(t)
	start, _ := tool.Combine(tool.Builtins(), m.Tools()) // as main.go does at startup
	ag := &agent.Agent{Dir: "/tmp", Tools: start}
	a := sized(t, Deps{Spring: spring(), Agent: ag, MCP: m}, 140, 30)

	has := func(name string) bool { _, ok := ag.Tools.Get(name); return ok }
	if !has("github_search") || has("context7_query") {
		t.Fatal("startup registry wrong: github on, context7 off expected")
	}

	a.openMCP()
	if a.dlg == nil || a.dlg.kind != dlgMCP {
		t.Fatal("dialog did not open")
	}
	got := plain(a.dialogView())
	for _, want := range []string{"github", "context7", "2 tools"} {
		if !strings.Contains(got, want) {
			t.Errorf("dialog missing %q:\n%s", want, got)
		}
	}

	// Enter on the first row (github, started enabled) toggles it off; the
	// dialog stays open to show the new state.
	a.onListKey(tea.KeyMsg{Type: tea.KeyEnter})
	if a.dlg == nil {
		t.Fatal("dialog closed after toggle")
	}
	if has("github_search") {
		t.Fatal("tools still present after disable")
	}
	if got := plain(renderStatusbar(a.state(), 200)); !strings.Contains(got, "mcp 0/2") {
		t.Errorf("status bar = %q", got)
	}

	// Enter again toggles it back on; the agent's registry picks up its tools.
	a.onListKey(tea.KeyMsg{Type: tea.KeyEnter})
	if !has("github_search") || !has("github_create_issue") {
		t.Fatalf("tools not merged after enable: %v", ag.Tools.Defs())
	}
	if got := plain(renderStatusbar(a.state(), 200)); !strings.Contains(got, "mcp 1/2") {
		t.Errorf("status bar = %q", got)
	}

	// Esc closes the dialog.
	a.onListKey(tea.KeyMsg{Type: tea.KeyEsc})
	if a.dlg != nil {
		t.Fatal("dialog still open after esc")
	}
}

func TestMCPToggleBusy(t *testing.T) {
	m := mcpManager(t)
	ag := &agent.Agent{Dir: "/tmp", Tools: tool.NewRegistry(tool.Builtins()...)}
	a := sized(t, Deps{Spring: spring(), Agent: ag, MCP: m}, 140, 30)
	a.running = true

	a.toggleMCP("github")
	if _, ok := ag.Tools.Get("github_search"); ok {
		t.Fatal("toggled while a turn is running")
	}
	last := a.chat.items[len(a.chat.items)-1]
	if last.kind != itemNote || !strings.Contains(last.text, "busy") {
		t.Fatalf("last item = %+v", last)
	}
}
