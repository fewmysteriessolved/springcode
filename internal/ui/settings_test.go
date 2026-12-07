package ui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/tailscale/hujson"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/config"
	"github.com/fewmysteriessolved/springcode/internal/mcp"
	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/tool"
)

// springFile points SPRINGCODE_CONFIG at a temp file holding content ("" for
// none) and returns its path.
func springFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "springcode.jsonc")
	t.Setenv("SPRINGCODE_CONFIG", path)
	if content != "" {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

// readJSON parses the springcode file as plain JSON.
func readJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	std, err := hujson.Standardize(b)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(std, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// at walks object keys.
func at(m map[string]any, keys ...string) any {
	var cur any = m
	for _, k := range keys {
		obj, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = obj[k]
	}
	return cur
}

func kp(s string) tea.KeyMsg {
	switch s {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "space":
		return tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

// settingsApp builds an app over a fake MCP manager with these servers and
// the springcode file at SPRINGCODE_CONFIG.
func settingsApp(t *testing.T, sp config.Spring, cfgs map[string]config.MCPServer) (*app, *fakeMCP, *agent.Agent) {
	t.Helper()
	f := newFakeMCP()
	for name := range cfgs {
		f.sessions[name] = newUISession(mcp.ToolInfo{Name: "t1"}, mcp.ToolInfo{Name: "t2"})
	}
	m := mcp.New(cfgs, mcp.Options{Dial: f.dial})
	t.Cleanup(m.Close)
	cfg := testConfig()
	cfg.MCP = cfgs
	ag := &agent.Agent{Dir: "/tmp", Tools: tool.NewRegistry(tool.Builtins()...), Extra: m.Tools, Rules: manualRules(nil)}
	a := sized(t, Deps{Spring: sp, Agent: ag, MCP: m, Config: cfg, SpringPath: config.DefaultSpringPath()}, 140, 40)
	a.Init()
	want := map[string]bool{}
	for name, c := range cfgs {
		if !c.Disabled {
			want[name] = true
		}
	}
	for len(want) > 0 {
		msg := a.waitMCP()()
		a.Update(msg)
		if mm, ok := msg.(mcpMsg); ok && mm.st.State == mcp.StateRunning {
			delete(want, mm.st.Name)
		}
	}
	return a, f, ag
}

// selectMCP moves the /mcp selection to server name.
func selectMCP(t *testing.T, a *app, name string) {
	t.Helper()
	for i, st := range a.deps.MCP.Statuses() {
		if st.Name == name {
			a.mcpv.sel = i
			return
		}
	}
	t.Fatalf("no server %q", name)
}

func TestMcpCommandAndMenu(t *testing.T) {
	cmds := matchCommands("mcp")
	if len(cmds) != 1 || cmds[0].Desc != "MCP servers" {
		t.Fatalf("mcp = %+v", cmds)
	}
	cmds = matchCommands("config")
	if len(cmds) != 1 || cmds[0].Desc != "settings" {
		t.Fatalf("config = %+v", cmds)
	}
}

func TestMcpViewEmpty(t *testing.T) {
	springFile(t, "")
	a, _, _ := settingsApp(t, spring(), nil)
	a.openMCP()
	if got := plain(a.View()); !strings.Contains(got, `no MCP servers configured — add them under "mcp" in springcode.jsonc`) {
		t.Errorf("empty view:\n%s", got)
	}
	a.Update(kp("q"))
	if a.mcpv != nil {
		t.Error("q did not close")
	}
}

func TestMcpViewRows(t *testing.T) {
	springFile(t, "")
	a, _, _ := settingsApp(t, spring(), map[string]config.MCPServer{
		"github":   {Command: []string{"gh"}},
		"context7": {URL: "https://c7/mcp", Disabled: true},
	})
	a.openMCP()
	got := plain(a.View())
	for _, want := range []string{"● github", "local", "2 tools", "running", "○ context7", "remote", "off"} {
		if !strings.Contains(got, want) {
			t.Errorf("view missing %q:\n%s", want, got)
		}
	}
}

func TestMcpViewToggleSaves(t *testing.T) {
	path := springFile(t, "{\n  // mine\n  \"model\": \"lmonster/other\"\n}\n")
	a, _, ag := settingsApp(t, spring(), map[string]config.MCPServer{"github": {Command: []string{"gh"}}})
	a.openMCP()
	selectMCP(t, a, "github")

	a.Update(kp("space"))
	if mcpState(a, "github") != "off" || hasTool(ag, "github_t1") {
		t.Fatalf("not stopped: %s", mcpState(a, "github"))
	}
	if got := at(readJSON(t, path), "mcp", "github", "enabled"); got != false {
		t.Fatalf("enabled = %v", got)
	}
	if b, _ := os.ReadFile(path); !strings.Contains(string(b), "// mine") {
		t.Error("comment lost")
	}

	a.Update(kp("enter"))
	pumpMCP(t, a, "github", "running")
	if !hasTool(ag, "github_t1") {
		t.Fatal("tools not back")
	}
	if got := at(readJSON(t, path), "mcp", "github", "enabled"); got != true {
		t.Fatalf("enabled = %v", got)
	}
	a.Update(kp("esc"))
	if a.mcpv != nil {
		t.Error("esc did not close")
	}
}

// A server from the opencode config gets an override entry; loading the
// merged config applies it.
func TestMcpToggleOpencodeServerOverride(t *testing.T) {
	path := springFile(t, "")
	a, _, _ := settingsApp(t, spring(), map[string]config.MCPServer{"oc": {Command: []string{"x"}, FromOpencode: true}})
	a.openMCP()
	selectMCP(t, a, "oc")
	a.Update(kp("space"))
	if got := at(readJSON(t, path), "mcp", "oc"); len(got.(map[string]any)) != 1 || at(readJSON(t, path), "mcp", "oc", "enabled") != false {
		t.Fatalf("override = %v", got)
	}
}

func TestMcpRemoveConfirm(t *testing.T) {
	path := springFile(t, `{"mcp": {"mine": {"command": ["m"]}, "other": {"command": ["o"]}}}`)
	a, _, _ := settingsApp(t, spring(), map[string]config.MCPServer{
		"mine": {Command: []string{"m"}}, "other": {Command: []string{"o"}}})
	a.openMCP()
	selectMCP(t, a, "mine")
	a.Update(kp("d"))
	if got := plain(a.View()); !strings.Contains(got, "remove mine? y/n") {
		t.Fatalf("no confirm:\n%s", got)
	}
	a.Update(kp("n"))
	if a.deps.MCP.Len() != 2 || at(readJSON(t, path), "mcp", "mine") == nil {
		t.Fatal("n removed the server")
	}
	if strings.Contains(plain(a.View()), "remove mine?") {
		t.Error("confirm still shown after n")
	}
	a.Update(kp("d"))
	a.Update(kp("y"))
	if a.deps.MCP.Len() != 1 || a.deps.MCP.Statuses()[0].Name != "other" {
		t.Fatalf("not removed: %+v", a.deps.MCP.Statuses())
	}
	if at(readJSON(t, path), "mcp", "mine") != nil || at(readJSON(t, path), "mcp", "other") == nil {
		t.Fatalf("file = %v", readJSON(t, path))
	}
	if _, ok := a.deps.Config.MCP["mine"]; ok {
		t.Error("still in the in-memory config")
	}
}

func TestMcpRemoveOpencodeDefinedRefused(t *testing.T) {
	path := springFile(t, "")
	a, _, _ := settingsApp(t, spring(), map[string]config.MCPServer{"oc": {Command: []string{"x"}, FromOpencode: true}})
	a.openMCP()
	selectMCP(t, a, "oc")
	a.Update(kp("d"))
	got := plain(a.View())
	if !strings.Contains(got, "defined in opencode config — use space to turn it off") || strings.Contains(got, "remove oc?") {
		t.Fatalf("view:\n%s", got)
	}
	a.Update(kp("y"))
	if a.deps.MCP.Len() != 1 || mcpState(a, "oc") != "running" {
		t.Fatal("opencode-defined server removed")
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("file written")
	}
}

// {file:path} is relative to the springcode file it is saved in.
func TestMcpReauthFileRef(t *testing.T) {
	path := springFile(t, "{}")
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), "tok"), []byte("s3cret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a, f, _ := settingsApp(t, spring(), map[string]config.MCPServer{"remote": {URL: "https://r/mcp"}})
	a.openMCP()
	selectMCP(t, a, "remote")
	a.Update(kp("r"))
	a.mcpv.input.SetValue("{file:none}")
	a.Update(kp("enter"))
	if a.mcpv.msg != "cannot read none" || at(readJSON(t, path), "mcp") != nil {
		t.Errorf("msg %q, file %v", a.mcpv.msg, readJSON(t, path))
	}
	a.Update(kp("r"))
	a.mcpv.input.SetValue("{file:tok}")
	a.Update(kp("enter"))
	if got := at(readJSON(t, path), "mcp", "remote", "headers", "Authorization"); got != "Bearer {file:tok}" {
		t.Fatalf("saved header = %v", got)
	}
	pumpMCP(t, a, "remote", "running")
	f.mu.Lock()
	h := f.cfgs["remote"].Headers["Authorization"]
	f.mu.Unlock()
	if h != "Bearer s3cret" {
		t.Errorf("restart dialled with header %q", h)
	}
}

func TestMcpReauthWritesHeader(t *testing.T) {
	t.Setenv("TOK", "s3cret")
	path := springFile(t, "")
	a, f, _ := settingsApp(t, spring(), map[string]config.MCPServer{
		"remote": {URL: "https://r/mcp", AuthRef: "Bearer {env:OLD}", Headers: map[string]string{"Authorization": "Bearer old"}},
	})
	a.openMCP()
	selectMCP(t, a, "remote")
	a.Update(kp("r"))
	got := plain(a.View())
	for _, want := range []string{"API key or header for remote (value or {env:NAME}):", "tip: {env:NAME} keeps keys out of the file"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q:\n%s", want, got)
		}
	}
	if v := a.mcpv.input.Value(); v != "{env:OLD}" {
		t.Errorf("prefill = %q, want the env reference", v)
	}
	a.mcpv.input.SetValue("")
	for _, r := range "{env:TOK}" {
		a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	a.Update(kp("enter"))
	if got := at(readJSON(t, path), "mcp", "remote", "headers", "Authorization"); got != "Bearer {env:TOK}" {
		t.Fatalf("saved header = %v", got)
	}
	pumpMCP(t, a, "remote", "running")
	f.mu.Lock()
	h := f.cfgs["remote"].Headers["Authorization"]
	f.mu.Unlock()
	if h != "Bearer s3cret" {
		t.Errorf("restart dialled with header %q", h)
	}

	// A value with a space is used as given; esc cancels.
	a.Update(kp("r"))
	a.mcpv.input.SetValue("Token abc")
	a.Update(kp("enter"))
	if got := at(readJSON(t, path), "mcp", "remote", "headers", "Authorization"); got != "Token abc" {
		t.Fatalf("saved header = %v", got)
	}
	a.Update(kp("r"))
	if v := a.mcpv.input.Value(); v != "" {
		t.Errorf("literal secret prefilled: %q", v)
	}
	a.Update(kp("esc"))
	if a.mcpv == nil || a.mcpv.input != nil {
		t.Fatal("esc should close the input only")
	}
}

// r restarts a local server without asking for a key.
func TestMcpRestartLocal(t *testing.T) {
	springFile(t, "")
	a, f, _ := settingsApp(t, spring(), map[string]config.MCPServer{"github": {Command: []string{"gh"}}})
	first := f.session("github")
	a.openMCP()
	a.Update(kp("r"))
	if a.mcpv.input != nil {
		t.Fatal("local restart asked for a key")
	}
	pumpMCP(t, a, "github", "running")
	if f.session("github") == first {
		t.Fatal("not redialled")
	}
}

func TestMcpOpencodeSourceSessionOnly(t *testing.T) {
	path := springFile(t, "")
	sp := spring()
	sp.ConfigSource = config.SourceOpencode
	a, _, _ := settingsApp(t, sp, map[string]config.MCPServer{"github": {Command: []string{"gh"}}})
	a.openMCP()
	if got := plain(a.View()); !strings.Contains(got, "changes last this session (configSource: opencode)") {
		t.Errorf("no session-only line:\n%s", got)
	}
	a.Update(kp("space"))
	if mcpState(a, "github") != "off" {
		t.Fatal("change not applied in memory")
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("file written with configSource opencode")
	}
}

// configApp is an app for /config tests.
func configApp(t *testing.T) (*app, *agent.Agent) {
	t.Helper()
	a, _, ag := settingsApp(t, spring(), nil)
	return a, ag
}

func selectConfig(t *testing.T, a *app, label string) {
	t.Helper()
	for i, r := range a.configRows() {
		if r.label == label {
			a.cfgv.sel = i
			return
		}
	}
	t.Fatalf("no row %q", label)
}

func TestConfigToggleLogo(t *testing.T) {
	path := springFile(t, "")
	a, _ := configApp(t)
	if first := strings.Split(plain(a.sidebarView(40)), "\n")[0]; !strings.Contains(first, "code") {
		t.Fatalf("setup: no logo: %q", first)
	}
	a.openConfig()
	selectConfig(t, a, "Show logo")
	a.Update(kp("enter"))
	if first := strings.Split(plain(a.sidebarView(40)), "\n")[0]; strings.Contains(first, "code") {
		t.Errorf("logo still shown: %q", first)
	}
	if got := at(readJSON(t, path), "sidebar", "logo"); got != false {
		t.Errorf(`file has logo = %v, want false`, got)
	}
	if b, _ := os.ReadFile(path); !strings.Contains(string(b), `"logo": false`) {
		t.Errorf("file:\n%s", b)
	}
}

func TestConfigCyclePermission(t *testing.T) {
	path := springFile(t, "")
	a, ag := configApp(t)
	a.openConfig()
	selectConfig(t, a, "Approve shell")
	if decide(ag.Rules, "shell", "") != permission.Ask {
		t.Fatal("setup: shell should ask")
	}
	a.Update(kp("enter"))
	if got := decide(ag.Rules, "shell", ""); got != permission.Deny {
		t.Errorf("shell = %s, want deny", got)
	}
	if got := at(readJSON(t, path), "permission", "bash"); got != "deny" {
		t.Errorf("file bash = %v", got)
	}
	a.Update(kp("enter"))
	if got := decide(ag.Rules, "shell", ""); got != permission.Allow {
		t.Errorf("shell = %s, want allow", got)
	}
	selectConfig(t, a, "Approve edit")
	a.Update(kp("space")) // ask → deny
	if got := decide(ag.Rules, "write", ""); got != permission.Deny {
		t.Errorf("write = %s", got)
	}
	if got := at(readJSON(t, path), "permission"); !reflect.DeepEqual(got, map[string]any{"bash": "allow", "edit": "deny"}) {
		t.Errorf("file permission = %v", got)
	}
	for _, r := range a.configRows() {
		if strings.HasPrefix(r.label, "Approve ") && r.label != "Approve edit" && r.label != "Approve shell" {
			t.Errorf("row %q", r.label)
		}
	}
}

// The same for one of several files, of a folder above.
func TestConfigRowSetByParent(t *testing.T) {
	path := springFile(t, "")
	dir := t.TempDir()
	near := filepath.Join(dir, "a", "b")
	if err := os.MkdirAll(near, 0o755); err != nil {
		t.Fatal(err)
	}
	for file, text := range map[string]string{
		filepath.Join(dir, "springcode.json"):  `{"permission": {"bash": "ask"}}`,
		filepath.Join(near, "opencode.json"):   `{"permission": {"bash": "allow"}}`,
		filepath.Join(near, "springcode.json"): `{"permission": {"read": "ask"}}`,
	} {
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	a, ag := configApp(t)
	cfg, _, err := config.LoadAll(config.LoadOptions{SpringGlobal: path, ProjectDir: near})
	if err != nil {
		t.Fatal(err)
	}
	a.deps.Config.Permissions = cfg.Permissions
	ag.Rules = permission.NewRules(nil, cfg.Permissions, nil)
	if effect, file := a.rule("shell"); effect != permission.Ask || file != "springcode.json" {
		t.Errorf("%s, %s", effect, file)
	}
	if _, file := a.rule("edit"); file != "" {
		t.Errorf("edit set by %s", file)
	}
}

// A row that a project file decides says so and does not change.
func TestConfigRowSetByProject(t *testing.T) {
	path := springFile(t, "")
	a, ag := configApp(t)
	set := permission.Set{
		Global:  []permission.Rule{{Action: "edit", Resource: "*", Effect: permission.Ask, Source: "/g/opencode.jsonc"}},
		Project: []permission.Rule{{Action: "shell", Resource: "*", Effect: permission.Ask, Source: "/proj/opencode.json"}},
	}
	a.deps.Config.Permissions = set
	ag.Rules = permission.NewRules(nil, set, nil)
	a.openConfig()
	if got := plain(a.View()); !strings.Contains(got, "ask (set by opencode.json)") {
		t.Errorf("view:\n%s", got)
	}
	for _, running := range []bool{false, true} {
		a.running = running
		selectConfig(t, a, "Approve shell")
		a.Update(kp("enter"))
		if a.cfgv.msg != "set by opencode.json; not changed" {
			t.Errorf("msg = %q", a.cfgv.msg)
		}
		if e, _ := ag.Rules.Switch("shell"); e != permission.Ask || len(a.pendingRules) != 0 {
			t.Errorf("shell = %s, pending %v", e, a.pendingRules)
		}
		if _, err := os.Stat(path); err == nil {
			t.Error("file written")
		}
	}
	a.running = false
	// A global file's rule does not stop the row.
	selectConfig(t, a, "Approve edit")
	a.Update(kp("enter"))
	if got := decide(ag.Rules, "edit", "a"); got != permission.Deny {
		t.Errorf("edit = %s", got)
	}
}

func TestConfigSectionToggle(t *testing.T) {
	path := springFile(t, `{"sidebar": {"sections": ["logo", "model", "files", "clock"]}}`)
	sp := spring()
	sp.SidebarSections = []string{"logo", "model", "files", "clock"}
	a, _, _ := settingsApp(t, sp, nil)
	a.openConfig()
	selectConfig(t, a, "Section: files")
	a.Update(kp("enter"))
	if got := strings.Join(a.deps.Spring.SidebarSections, ","); got != "logo,model,clock" {
		t.Errorf("sections = %s", got)
	}
	if strings.Contains(plain(a.sidebarView(40)), "Modified files") {
		t.Error("files section still shown")
	}
	a.Update(kp("enter"))
	if got := strings.Join(a.deps.Spring.SidebarSections, ","); got != "logo,model,files,clock" {
		t.Errorf("sections after re-enable = %s", got)
	}
	selectConfig(t, a, "Section: session")
	a.Update(kp("enter"))
	if got := strings.Join(a.deps.Spring.SidebarSections, ","); got != "logo,session,model,files,clock" {
		t.Errorf("session inserted at %s", got)
	}
	sp2, err := config.LoadSpring(path)
	if err != nil || strings.Join(sp2.SidebarSections, ",") != "logo,session,model,files,clock" {
		t.Errorf("file sections = %v, %v", sp2.SidebarSections, err)
	}
}

func TestConfigSourceNeedsRestart(t *testing.T) {
	path := springFile(t, "")
	a, _ := configApp(t)
	a.openConfig()
	selectConfig(t, a, "Config source")
	a.Update(kp("enter"))
	got := plain(a.View())
	if !strings.Contains(got, "restart to apply") || !strings.Contains(got, "opencode") {
		t.Errorf("view:\n%s", got)
	}
	if v := at(readJSON(t, path), "configSource"); v != "opencode" {
		t.Errorf("file configSource = %v", v)
	}
	if a.deps.Spring.ConfigSource == config.SourceOpencode {
		t.Error("config source applied before restart")
	}
}

func TestConfigMinWidthAndBar(t *testing.T) {
	path := springFile(t, "")
	a, _ := configApp(t)
	a.openConfig()
	selectConfig(t, a, "Sidebar min width")
	a.Update(kp("enter"))
	if a.deps.Spring.SidebarMinWidth != 120 || at(readJSON(t, path), "sidebar", "minWidth") != float64(120) {
		t.Errorf("min width = %d", a.deps.Spring.SidebarMinWidth)
	}
	selectConfig(t, a, "Bottom bar")
	a.Update(kp("enter"))
	if a.statusbarVisible() || at(readJSON(t, path), "statusbar", "hidden") != true {
		t.Error("bottom bar not hidden")
	}
}

func TestConfigDefaultModel(t *testing.T) {
	path := springFile(t, "")
	a, ag := configApp(t)
	a.deps.Config.Variant = "high"
	a.openConfig()
	selectConfig(t, a, "Default model")
	a.Update(kp("enter"))
	if a.dlg == nil || a.dlg.kind != dlgModels {
		t.Fatal("picker not open")
	}
	for i, it := range a.dlg.list.Items() {
		if p, ok := it.(pickItem); ok && p.ref == "lmonster/muse-glimmer" {
			a.dlg.list.Select(i)
		}
	}
	a.Update(kp("enter"))
	if ag.Model != "meta/muse-glimmer" || a.deps.Config.Model != "lmonster/muse-glimmer" || a.deps.Config.Variant != "" {
		t.Errorf("model = %q, config %q", ag.Model, a.deps.Config.Model)
	}
	if got := at(readJSON(t, path), "model"); got != "lmonster/muse-glimmer" {
		t.Errorf("file model = %v", got)
	}
	if a.cfgv == nil {
		t.Error("/config not shown again after picking")
	}
}

func TestConfigOpensMCP(t *testing.T) {
	springFile(t, "")
	a, _ := configApp(t)
	a.openConfig()
	selectConfig(t, a, "MCP servers")
	a.Update(kp("enter"))
	if a.mcpv == nil || a.cfgv != nil {
		t.Fatal("enter on MCP servers did not open /mcp")
	}
}

// A row that the global springcode file decides after the switch's place is
// locked, whether or not the file has a value for it.
func TestConfigRowLocked(t *testing.T) {
	for _, c := range []struct {
		file, effect string
		locked       bool
	}{
		{`{"permission": {"bash": "allow"}, "permissions": [{"action": "shell", "resource": "*", "effect": "deny"}]}`, "deny", true},
		{`{"permissions": [{"action": "*", "resource": "*", "effect": "deny"}]}`, "deny", true},
		{`{"permission": {"bash": "allow", "*": "deny"}}`, "deny", true},
		{`{"permission": {"bash": "deny", "*": "allow"}}`, "allow", true},
		{`{"permission": {"bash": {"*": "allow", "**": "deny"}}}`, "deny", true},
		{`{"permission": {"bash": "deny"}, "permissions": [{"action": "shell", "resource": "rm *", "effect": "deny"}]}`, "deny", false},
		{`{"permission": {"bash": {"git *": "allow", "*": "deny"}}}`, "deny", true},
		{`{"permission": {"bash": {"git *": "allow", "*": "ask"}}}`, "ask", true},
		{`{"permission": {"bash": {"git *": "allow"}, "shell": "ask"}}`, "ask", true},
		{`{"permission": {"bash": {"git *": "allow"}, "shell": "deny"}}`, "deny", true},
		{`{"permission": {"edit": {"a": "allow"}, "write": "deny"}}`, "deny", true},
		{`{"permission": {"bash": {"*": "ask", "git *": "allow"}}}`, "ask", false},
		{`{"permission": {"*": {"rm *": "deny"}, "bash": "ask"}}`, "ask", true},
		{`{"permission": {"*": {"rm *": "deny"}}}`, "allow", true},
		{`{"permission": {"shell": "allow", "*": "deny"}}`, "deny", false},
		{`{"permission": {"bash": "ask", "*": {"rm *": "deny"}}}`, "ask", false},
	} {
		path := springFile(t, c.file)
		action := "shell"
		if strings.Contains(c.file, `"edit"`) {
			action = "edit"
		}
		a, ag := configApp(t)
		cfg, _, err := config.LoadAll(config.LoadOptions{SpringGlobal: path, ProjectDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		a.deps.Config.Permissions = cfg.Permissions
		ag.Rules = permission.NewRules(nil, cfg.Permissions, nil)
		a.openConfig()
		want := c.effect
		if c.locked {
			want += " (set by springcode.jsonc)"
		}
		for _, r := range a.configRows() {
			if r.label == "Approve "+action && r.value != want {
				t.Errorf("%s: row %q, want %q", c.file, r.value, want)
			}
		}
		selectConfig(t, a, "Approve "+action)
		a.Update(kp("enter"))
		b, _ := os.ReadFile(path)
		if got := a.cfgv.msg == "set by springcode.jsonc; not changed"; got != c.locked {
			t.Errorf("%s: msg %q", c.file, a.cfgv.msg)
		}
		if same := string(b) == c.file; same != c.locked {
			t.Errorf("%s: file is now %s", c.file, b)
		}
		if e := decide(ag.Rules, action, "ls"); (e == c.effect) != c.locked {
			t.Errorf("%s: %s = %s", c.file, action, e)
		}
		// Rules on top, as a primary agent's, do not unlock the row.
		ag.Rules = ag.Rules.With([]permission.Rule{{Action: action, Resource: "*", Effect: permission.Ask}})
		if _, file := a.rule(action); (file == "springcode.jsonc") != c.locked {
			t.Errorf("%s: under an agent: %q", c.file, file)
		}
	}
}

// A deny in the file is an ordinary rule the row can still change; each
// step decides the same after a restart.
func TestConfigCycleSavedDeny(t *testing.T) {
	for _, file := range []string{`{"permission": {"bash": "deny"}}`, `{"permission": {"bash": {"*": "deny"}}}`, `{"permission": {"*": "ask", "shell": "deny"}}`} {
		path := springFile(t, file)
		reload := func() permission.Set {
			t.Helper()
			cfg, _, err := config.LoadAll(config.LoadOptions{SpringGlobal: path, ProjectDir: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			return cfg.Permissions
		}
		a, ag := configApp(t)
		a.deps.Config.Permissions = reload()
		ag.Rules = permission.NewRules(nil, reload(), nil)
		a.openConfig()
		selectConfig(t, a, "Approve shell")
		for i, want := range []string{"deny", "allow", "ask", "deny", "allow"} {
			if i > 0 {
				a.Update(kp("enter"))
			}
			got, by := a.rule("shell")
			if got != want || by != "" || decide(ag.Rules, "shell", "ls") != want {
				t.Errorf("%s step %d: row %s (%s), shell %s, want %s", file, i, got, by, decide(ag.Rules, "shell", "ls"), want)
			}
			if got := decide(permission.NewRules(nil, reload(), nil), "shell", "ls"); got != want {
				t.Errorf("%s step %d: after a restart %s, want %s", file, i, got, want)
			}
		}
	}
}

// edit and write are one action: the row changes both, and a restart keeps
// that.
func TestConfigEditCoversWrite(t *testing.T) {
	path := springFile(t, `{"permission": {"write": "deny", "edit": {"a": "ask"}}}`)
	a, ag := configApp(t)
	a.openConfig()
	selectConfig(t, a, "Approve edit")
	for _, want := range []string{permission.Deny, permission.Allow, permission.Ask} {
		a.Update(kp("enter"))
		if decide(ag.Rules, "edit", "") != want || decide(ag.Rules, "write", "") != want {
			t.Fatalf("edit %s write %s, want %s", decide(ag.Rules, "edit", ""), decide(ag.Rules, "write", ""), want)
		}
		cfg, _, err := config.LoadAll(config.LoadOptions{SpringGlobal: path, ProjectDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		if got := decide(permission.NewRules(nil, cfg.Permissions, nil), "edit", ""); got != want {
			t.Fatalf("after reload %s, want %s", got, want)
		}
	}
	// During a turn the change waits, and the row shows it.
	a.running = true
	a.Update(kp("enter"))
	if got, _ := a.rule("edit"); got != permission.Deny || decide(ag.Rules, "edit", "") != permission.Ask {
		t.Fatalf("pending: row %s, rules %s", got, decide(ag.Rules, "edit", ""))
	}
	a.running = false
	a.applyPendingRules()
	if decide(ag.Rules, "write", "") != permission.Deny {
		t.Fatal("pending change not applied")
	}
}

// r on an off server starts it and saves enabled: true.
func TestMcpRestartOffSavesEnabled(t *testing.T) {
	path := springFile(t, "")
	a, _, _ := settingsApp(t, spring(), map[string]config.MCPServer{"gh": {Command: []string{"gh"}, Disabled: true}})
	a.openMCP()
	a.Update(kp("r"))
	pumpMCP(t, a, "gh", "running")
	if got := at(readJSON(t, path), "mcp", "gh", "enabled"); got != true {
		t.Fatalf("enabled = %v", got)
	}
	if a.deps.MCP.Config("gh").Disabled {
		t.Error("in-memory config still disabled")
	}
}

// A literal key is masked while typed; an {env:...} reference is shown.
func TestMcpKeyInputMasked(t *testing.T) {
	springFile(t, "")
	a, _, _ := settingsApp(t, spring(), map[string]config.MCPServer{"remote": {URL: "https://r/mcp"}})
	a.openMCP()
	a.Update(kp("r"))
	for _, r := range "sk-secret" {
		a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	got := plain(a.View())
	if strings.Contains(got, "sk-secret") || !strings.Contains(got, "•••") {
		t.Errorf("literal key not masked:\n%s", got)
	}
	a.mcpv.input.SetValue("")
	for _, r := range "{env:TOK}" {
		a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	if got := plain(a.View()); !strings.Contains(got, "{env:TOK}") {
		t.Errorf("env reference masked:\n%s", got)
	}
}

// An existing header in another case is replaced, not duplicated.
func TestMcpReauthReplacesHeaderCaseInsensitive(t *testing.T) {
	path := springFile(t, `{"mcp": {"remote": {"url": "https://r/mcp", "headers": {"authorization": "Bearer old", "X-Other": "1"}}}}`)
	a, f, _ := settingsApp(t, spring(), map[string]config.MCPServer{
		"remote": {URL: "https://r/mcp", Headers: map[string]string{"authorization": "Bearer old", "X-Other": "1"}}})
	a.openMCP()
	a.Update(kp("r"))
	a.mcpv.input.SetValue("newkey")
	a.Update(kp("enter"))
	pumpMCP(t, a, "remote", "running")
	h, _ := at(readJSON(t, path), "mcp", "remote", "headers").(map[string]any)
	if len(h) != 2 || h["Authorization"] != "Bearer newkey" || h["X-Other"] != "1" {
		t.Fatalf("file headers = %v", h)
	}
	f.mu.Lock()
	got := f.cfgs["remote"].Headers
	f.mu.Unlock()
	if len(got) != 2 || got["Authorization"] != "Bearer newkey" {
		t.Fatalf("dial headers = %v", got)
	}
}

func TestSaveErrUnsafeEditNote(t *testing.T) {
	got := saveErr(config.ErrUnsafeEdit)
	if got != "✗ couldn't save without changing other settings — edit springcode.jsonc by hand" {
		t.Errorf("note = %q", got)
	}
}

func TestConfigSkillsSourceCycles(t *testing.T) {
	path := springFile(t, "")
	a, _ := configApp(t)
	a.openConfig()
	selectConfig(t, a, "Skills source")
	a.Update(kp("enter"))
	if v := at(readJSON(t, path), "skills", "source"); v != "opencode" {
		t.Fatalf("file skills.source = %v", v)
	}
	if got := plain(a.View()); !strings.Contains(got, "restart to apply") {
		t.Errorf("view:\n%s", got)
	}
	a.Update(kp("enter"))
	if v := at(readJSON(t, path), "skills", "source"); v != "springcode" {
		t.Fatalf("second press: skills.source = %v", v)
	}
	a.Update(kp("enter"))
	if v := at(readJSON(t, path), "skills", "source"); v != "both" {
		t.Fatalf("third press: skills.source = %v", v)
	}
}

// Saving a skills setting keeps the folders of a list of skills.
func TestSkillsListSurvivesSave(t *testing.T) {
	for _, list := range []string{
		`["my/a", "~/b", "https://x.example/s", "{env:SKDIR}/c", ""]`,
		"[\n    // first\n    \"my/a\", // own\n    /* second */ \"~/b\",\n    \"https://x.example/s\", \"{env:SKDIR}/c\",\n    // last\n  ]",
		`[]`,
	} {
		for name, save := range map[string]func(*app) string{
			"source":   func(a *app) string { a.cfgv = &configView{}; a.cycleSkillsSource(); return a.cfgv.msg },
			"disabled": func(a *app) string { a.skv = &skillsView{}; a.toggleSkill("x"); return a.skv.msg },
		} {
			t.Setenv("SKDIR", "/sk")
			t.Setenv("HOME", "/home/me")
			path := springFile(t, "{\n  // skills\n  \"skills\": "+list+", // after\n  \"model\": \"a/b\"\n}\n")
			oc := filepath.Join(t.TempDir(), "opencode.json")
			if err := os.WriteFile(oc, []byte(`{"skills": {"paths": ["other"]}}`), 0o600); err != nil {
				t.Fatal(err)
			}
			opts := config.LoadOptions{OpencodeGlobal: oc, SpringGlobal: path, ProjectDir: t.TempDir()}
			_, before, err := config.LoadAll(opts)
			if err != nil {
				t.Fatal(err)
			}
			a, _ := configApp(t)
			if msg := save(a); msg != "" {
				t.Errorf("%s: %s", name, msg)
			}
			_, after, err := config.LoadAll(opts)
			b, _ := os.ReadFile(path)
			if err != nil || !reflect.DeepEqual(after.SkillPaths, before.SkillPaths) {
				t.Errorf("%s: paths %q, want %q, %v\n%s", name, after.SkillPaths, before.SkillPaths, err, b)
			}
			if name == "source" && after.SkillsSource != config.SourceOpencode || name == "disabled" && !reflect.DeepEqual(after.SkillsDisabled, []string{"x"}) {
				t.Errorf("%s: %+v", name, after)
			}
			for _, c := range []string{"// skills", "// after", "// first", "// own", "/* second */", "// last"} {
				if (strings.Contains(list, c) || c == "// skills" || c == "// after") && !strings.Contains(string(b), c) {
					t.Errorf("%s: %s is missing:\n%s", name, c, b)
				}
			}
		}
	}
}
