package ui

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/config"
	"github.com/fewmysteriessolved/springcode/internal/mcp"
	"github.com/fewmysteriessolved/springcode/internal/tool"
)

// uiSession is a connected-but-inert Session for UI tests. drop ends it as if
// the server went away.
type uiSession struct {
	tools []mcp.ToolInfo
	once  sync.Once
	done  chan struct{}
}

func newUISession(tools ...mcp.ToolInfo) *uiSession {
	return &uiSession{tools: tools, done: make(chan struct{})}
}

func (s *uiSession) ListTools(context.Context) ([]mcp.ToolInfo, error) { return s.tools, nil }
func (s *uiSession) CallTool(context.Context, string, map[string]any) (string, bool, error) {
	return "", false, nil
}
func (s *uiSession) Close() error { s.drop(); return nil }
func (s *uiSession) Wait() error  { <-s.done; return nil }
func (s *uiSession) drop()        { s.once.Do(func() { close(s.done) }) }

// fakeMCP is a manager whose dials hand out uiSessions. gates holds servers
// whose dial waits until the channel is closed.
type fakeMCP struct {
	mu       sync.Mutex
	sessions map[string]*uiSession
	gates    map[string]chan struct{}
	cfgs     map[string]config.MCPServer // config each dial saw, by server
}

func (f *fakeMCP) dial(ctx context.Context, name string, cfg config.MCPServer, _ io.Writer) (mcp.Session, error) {
	f.mu.Lock()
	gate := f.gates[name]
	f.cfgs[name] = cfg
	f.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.sessions[name]
	if s == nil {
		return nil, errors.New("no fake for " + name)
	}
	// A fresh session per dial, with the same tools.
	ns := newUISession(s.tools...)
	f.sessions[name] = ns
	return ns, nil
}

func (f *fakeMCP) session(name string) *uiSession {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sessions[name]
}

func newFakeMCP() *fakeMCP {
	return &fakeMCP{sessions: map[string]*uiSession{}, gates: map[string]chan struct{}{}, cfgs: map[string]config.MCPServer{}}
}

// mcpManager builds a manager with a stdio server "github" (enabled, two
// tools) and a remote "context7" (disabled), not yet started.
func mcpManager(t *testing.T) (*mcp.Manager, *fakeMCP) {
	t.Helper()
	f := newFakeMCP()
	f.sessions["github"] = newUISession(mcp.ToolInfo{Name: "search"}, mcp.ToolInfo{Name: "create_issue"})
	f.sessions["context7"] = newUISession(mcp.ToolInfo{Name: "query"})
	m := mcp.New(map[string]config.MCPServer{
		"github":   {Command: []string{"gh-mcp"}},
		"context7": {URL: "https://mcp.context7.com/mcp", Disabled: true},
	}, mcp.Options{Dial: f.dial})
	t.Cleanup(m.Close)
	return m, f
}

// mcpApp is an app with an agent whose extra tools come from m.
func mcpApp(t *testing.T, m *mcp.Manager) (*app, *agent.Agent) {
	t.Helper()
	ag := &agent.Agent{Dir: "/tmp", Tools: tool.NewRegistry(tool.Builtins()...), Extra: m.Tools}
	a := sized(t, Deps{Spring: spring(), Agent: ag, MCP: m}, 140, 40)
	return a, ag
}

// pumpMCP feeds manager changes into the app until it has handled the one
// that puts server name in state.
func pumpMCP(t *testing.T, a *app, name, state string) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		ch := make(chan tea.Msg, 1)
		go func() { ch <- a.waitMCP()() }()
		select {
		case msg := <-ch:
			a.Update(msg)
			if m, ok := msg.(mcpMsg); ok && m.st.Name == name && string(m.st.State) == state {
				return
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %s to be %s", name, state)
		}
	}
}

func hasTool(ag *agent.Agent, name string) bool {
	for _, d := range ag.ToolDefs() {
		if d.Name == name {
			return true
		}
	}
	return false
}

func mcpState(a *app, name string) string {
	for _, s := range a.state().MCPs {
		if s.Name == name {
			return s.State
		}
	}
	return ""
}

func TestMCPCommandListed(t *testing.T) {
	cmds := matchCommands("mcp")
	if len(cmds) != 1 || cmds[0].Name != "mcp" {
		t.Fatalf("matchCommands(mcp) = %+v", cmds)
	}
}

// The first frame renders while a dial is still blocked; the server shows as
// starting and its tools arrive with the mcpMsg that reports it running.
func TestFirstViewWhileDialBlocked(t *testing.T) {
	m, f := mcpManager(t)
	gate := make(chan struct{})
	f.gates["github"] = gate
	a, ag := mcpApp(t, m)

	done := make(chan string, 1)
	go func() {
		a.Init()
		done <- plain(a.View())
	}()
	var first string
	select {
	case first = <-done:
	case <-time.After(time.Second):
		t.Fatal("Init/View blocked on the MCP dial")
	}
	if !strings.Contains(first, "starting") {
		t.Errorf("first frame does not show the server starting:\n%s", first)
	}
	if hasTool(ag, "github_search") {
		t.Fatal("tools offered before the server runs")
	}

	close(gate)
	pumpMCP(t, a, "github", "running")
	if !hasTool(ag, "github_search") || !hasTool(ag, "github_create_issue") {
		t.Fatal("tools missing once running")
	}
	if a.usage.ToolsBy["github"] == 0 || a.usage.ToolsBy["builtin"] == 0 {
		t.Errorf("usage not re-estimated per source: %+v", a.usage.ToolsBy)
	}
	sb := plain(a.sidebarView(40))
	if !strings.Contains(sb, "  github") || !strings.Contains(sb, "  builtin") {
		t.Errorf("context section lacks per-source rows:\n%s", sb)
	}
}

func TestMCPSidebarSection(t *testing.T) {
	m, _ := mcpManager(t)
	a, _ := mcpApp(t, m)
	a.Init()
	pumpMCP(t, a, "github", "running")
	got := plain(a.sidebarView(40))
	for _, want := range []string{"MCPs", "github", "running", "context7", "off"} {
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

// A server that goes away mid-session turns failed and its tools go.
func TestMCPConnectionLostShown(t *testing.T) {
	m, f := mcpManager(t)
	a, ag := mcpApp(t, m)
	a.Init()
	pumpMCP(t, a, "github", "running")
	f.session("github").drop()
	pumpMCP(t, a, "github", "failed")
	if hasTool(ag, "github_search") {
		t.Fatal("lost server's tools still offered")
	}
	if a.usage.ToolsBy["github"] != 0 {
		t.Errorf("lost server still counted: %+v", a.usage.ToolsBy)
	}
	if got := strings.Join(strings.Fields(plain(a.sidebarView(40))), " "); !strings.Contains(got, "connection lost") {
		t.Errorf("reason not shown:\n%s", got)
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

// Enter in /mcp stops a running server and starts a stopped one, also
// while a turn runs: the agent reads tools per request.
func TestMCPDialogToggle(t *testing.T) {
	m, _ := mcpManager(t)
	a, ag := mcpApp(t, m)
	a.Init()
	pumpMCP(t, a, "github", "running")

	a.openMCP()
	if a.dlg == nil || a.dlg.kind != dlgMCP {
		t.Fatal("dialog did not open")
	}
	a.dlg.list.Select(1) // rows are sorted: context7, github
	a.running = true
	a.onListKey(tea.KeyMsg{Type: tea.KeyEnter}) // github: running → off
	if a.dlg == nil {
		t.Fatal("dialog closed after toggle")
	}
	if hasTool(ag, "github_search") || mcpState(a, "github") != "off" {
		t.Fatal("tools still present after stop")
	}
	if got := plain(renderStatusbar(a.state(), 200)); !strings.Contains(got, "mcp 0/2") {
		t.Errorf("status bar = %q", got)
	}
	a.onListKey(tea.KeyMsg{Type: tea.KeyEnter}) // off → starting
	pumpMCP(t, a, "github", "running")
	if !hasTool(ag, "github_search") {
		t.Fatal("tools not back after start")
	}
	if got := plain(renderStatusbar(a.state(), 200)); !strings.Contains(got, "mcp 1/2") {
		t.Errorf("status bar = %q", got)
	}
	a.onListKey(tea.KeyMsg{Type: tea.KeyEsc})
	if a.dlg != nil {
		t.Fatal("dialog still open after esc")
	}
}
