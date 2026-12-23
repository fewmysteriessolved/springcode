package ui

import (
	"errors"
	"fmt"
	"github.com/fewmysteriessolved/springcode/internal/lsp"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/tailscale/hujson"

	"github.com/fewmysteriessolved/springcode/internal/config"
	"github.com/fewmysteriessolved/springcode/internal/mcp"
	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/skills"
	"github.com/fewmysteriessolved/springcode/internal/tokens"
	"github.com/fewmysteriessolved/springcode/internal/tool"
	"github.com/fewmysteriessolved/springcode/internal/ui/sections"
)

const sessionOnlyLine = "changes last this session (configSource: opencode)"

// sessionOnly reports whether settings changes stay in memory: with
// configSource opencode the springcode file is not written.
func (a *app) sessionOnly() bool { return a.deps.Spring.ConfigSource == config.SourceOpencode }

// saveSpring patches the global springcode file, unless changes are
// session-only or there is no file (tests without SpringPath).
func (a *app) saveSpring(patch func(v *hujson.Value) error) error {
	if a.sessionOnly() || a.deps.SpringPath == "" {
		return nil
	}
	return config.SaveSpring(a.deps.SpringPath, patch)
}

// saveErr turns a save error into the view's note line.
func saveErr(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, config.ErrUnsafeEdit) {
		return "✗ " + err.Error() // the change still applies for this session
	}
	return "✗ not saved: " + oneLine(err.Error())
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// ---- /mcp ----

// mcpView is the open /mcp box.
type mcpView struct {
	sel      int
	confirm  string           // server awaiting "remove? y/n"
	input    *textinput.Model // open key/header input for inputFor
	inputFor string
	msg      string // one-line note under the rows
}

const mcpEmpty = `no MCP servers configured — add them under "mcp" in springcode.jsonc`

func (a *app) openMCP() {
	a.cfgv, a.dlg, a.menu, a.skv, a.pmv = nil, nil, nil, nil, nil
	a.mcpv = &mcpView{}
}

func (a *app) mcpStatuses() []mcp.Status {
	if a.deps.MCP == nil {
		return nil
	}
	return a.deps.MCP.Statuses()
}

// mcpSelected is the selected server, clamped; false when there is none.
func (a *app) mcpSelected() (mcp.Status, bool) {
	sts := a.mcpStatuses()
	if len(sts) == 0 {
		return mcp.Status{}, false
	}
	a.mcpv.sel = max(min(a.mcpv.sel, len(sts)-1), 0)
	return sts[a.mcpv.sel], true
}

func (a *app) onMCPViewKey(m tea.KeyMsg) (tea.Model, tea.Cmd) {
	v := a.mcpv
	k := m.String()
	switch {
	case v.input != nil:
		switch k {
		case "enter":
			a.submitAuth()
		case "esc", "ctrl+c":
			v.input = nil
		default:
			in, cmd := v.input.Update(m)
			setEcho(&in)
			v.input = &in
			return a, cmd
		}
		return a, nil
	case v.confirm != "":
		switch k {
		case "y":
			a.removeMCP(v.confirm)
			v.confirm = ""
		case "n", "esc", "ctrl+c":
			v.confirm = ""
		}
		return a, nil
	}
	n := len(a.mcpStatuses())
	switch k {
	case "esc", "q", "ctrl+c":
		a.mcpv = nil
	case "up":
		if n > 0 {
			v.sel = (v.sel + n - 1) % n
		}
	case "down":
		if n > 0 {
			v.sel = (v.sel + 1) % n
		}
	case " ", "enter":
		if st, ok := a.mcpSelected(); ok {
			a.toggleMCP(st)
		}
	case "r":
		if st, ok := a.mcpSelected(); ok {
			a.restartMCP(st)
		}
	case "d":
		if st, ok := a.mcpSelected(); ok {
			if a.deps.MCP.Config(st.Name).FromOpencode {
				v.msg = "defined in opencode config — use space to turn it off"
			} else {
				v.msg, v.confirm = "", st.Name
			}
		}
	}
	return a, nil
}

// toggleMCP stops a running or starting server and starts any other, and
// saves "enabled" for it. The agent reads MCP tools per request, so this is
// safe while a turn runs.
func (a *app) toggleMCP(st mcp.Status) {
	m := a.deps.MCP
	on := st.State != mcp.StateRunning && st.State != mcp.StateStarting
	cfg := m.Config(st.Name)
	cfg.Disabled = !on
	m.SetConfig(st.Name, cfg)
	a.setMCPConfig(st.Name, cfg)
	if on {
		m.Start(st.Name)
	} else {
		m.Stop(st.Name)
	}
	a.mcpv.msg = saveErr(a.saveSpring(func(v *hujson.Value) error {
		return config.SetPath(v, on, append(config.MCPPath(v, st.Name), "enabled")...)
	}))
	a.mcpChanged()
}

func (a *app) setMCPConfig(name string, cfg config.MCPServer) {
	if a.deps.Config == nil {
		return
	}
	if a.deps.Config.MCP == nil {
		a.deps.Config.MCP = map[string]config.MCPServer{}
	}
	a.deps.Config.MCP[name] = cfg
}

var envOnly = regexp.MustCompile(`^\{env:[^}]*\}$`)

// restartMCP restarts a local server; a remote one first asks for its key.
func (a *app) restartMCP(st mcp.Status) {
	if st.Kind != "remote" {
		if st.State == mcp.StateOff {
			a.enableMCP(st.Name)
		}
		a.deps.MCP.Restart(st.Name)
		a.mcpChanged()
		return
	}
	ti := textinput.New()
	ti.Prompt = "> "
	ti.CharLimit = 0
	ti.EchoCharacter = '•'
	ti.EchoMode = textinput.EchoPassword
	w, _ := a.dialogSize()
	ti.Width = max(w-4, 10)
	// Prefill only a reference: a literal secret is never shown back.
	if ref := strings.TrimPrefix(a.deps.MCP.Config(st.Name).AuthRef, "Bearer "); envOnly.MatchString(ref) {
		ti.SetValue(ref)
	}
	setEcho(&ti)
	ti.Focus()
	a.mcpv.input, a.mcpv.inputFor, a.mcpv.msg = &ti, st.Name, ""
}

// setEcho masks a literal key while it is typed and shows an {env:...}
// reference (or the start of one) in clear.
func setEcho(ti *textinput.Model) {
	v := ti.Value()
	if strings.HasPrefix(v, "{env:") || (v != "" && strings.HasPrefix("{env:", v)) {
		ti.EchoMode = textinput.EchoNormal
	} else {
		ti.EchoMode = textinput.EchoPassword
	}
}

// enableMCP saves "enabled": true for a server started from off, so it
// stays on at the next start.
func (a *app) enableMCP(name string) {
	m := a.deps.MCP
	cfg := m.Config(name)
	cfg.Disabled = false
	m.SetConfig(name, cfg)
	a.setMCPConfig(name, cfg)
	a.mcpv.msg = saveErr(a.saveSpring(func(v *hujson.Value) error {
		return config.SetPath(v, true, append(config.MCPPath(v, name), "enabled")...)
	}))
}

// submitAuth saves the entered key as the Authorization header and restarts
// the server with it.
func (a *app) submitAuth() {
	v := a.mcpv
	name, val := v.inputFor, strings.TrimSpace(v.input.Value())
	v.input = nil
	if val == "" {
		return
	}
	header := val
	if !strings.Contains(val, " ") {
		header = "Bearer " + val
	}
	value, err := config.Expand(a.deps.SpringPath, header)
	if err != nil {
		v.msg = err.Error()
		return
	}
	m := a.deps.MCP
	for _, st := range m.Statuses() {
		if st.Name == name && st.State == mcp.StateOff {
			a.enableMCP(name)
		}
	}
	cfg := m.Config(name)
	headers := map[string]string{}
	for k, x := range cfg.Headers {
		if !strings.EqualFold(k, "Authorization") { // one header, whatever its case was
			headers[k] = x
		}
	}
	headers["Authorization"] = value
	cfg.Headers, cfg.AuthRef = headers, header
	m.SetConfig(name, cfg)
	a.setMCPConfig(name, cfg)
	if msg := saveErr(a.saveSpring(func(hv *hujson.Value) error {
		hp := append(config.MCPPath(hv, name), "headers")
		config.DeleteFold(hv, "Authorization", hp...)
		return config.SetPath(hv, header, append(hp, "Authorization")...)
	})); msg != "" {
		v.msg = msg
	}
	m.Restart(name)
	a.mcpChanged()
}

// removeMCP stops a server and deletes its springcode entry.
func (a *app) removeMCP(name string) {
	a.deps.MCP.Remove(name)
	if a.deps.Config != nil {
		delete(a.deps.Config.MCP, name)
	}
	a.mcpv.msg = saveErr(a.saveSpring(func(v *hujson.Value) error {
		config.DeletePath(v, "mcp", "servers", name)
		config.DeletePath(v, "mcp", name)
		return nil
	}))
	a.mcpChanged()
}

func (a *app) mcpViewBox() string {
	v := a.mcpv
	w, _ := a.dialogSize()
	rows := []string{lipgloss.NewStyle().Foreground(colHighlight).Bold(true).Render("MCP servers"), ""}
	sts := a.mcpStatuses()
	if len(sts) == 0 {
		rows = append(rows, styleDim.Render(mcpEmpty))
	}
	nameW := 4
	for _, st := range sts {
		nameW = max(nameW, min(lipgloss.Width(st.Name), 20))
	}
	sel := max(min(v.sel, len(sts)-1), 0)
	for i, st := range sts {
		icon, style := sections.MCPIcon(string(st.State))
		kind := "local"
		if st.Kind == "remote" {
			kind = "remote"
		}
		toks := "-"
		if st.State == mcp.StateRunning {
			toks = tokens.Fmt(a.usage.ToolsBy[st.Name])
		}
		state := string(st.State)
		if st.State == mcp.StateFailed && st.Reason != "" {
			state += ": " + st.Reason
		}
		left := fmt.Sprintf("%-*s  %-6s  %8s  %5s  ", nameW, truncate(st.Name, nameW), kind, fmt.Sprintf("%d tools", st.Tools), toks)
		stateW := max(w-2-2-lipgloss.Width(left), 4)
		cursor := "  "
		if i == sel {
			cursor = lipgloss.NewStyle().Foreground(colAccent).Render("> ")
			left = lipgloss.NewStyle().Foreground(colAccent).Bold(true).Render(left)
		}
		stateText := truncate(state, stateW)
		if st.State == mcp.StateFailed {
			stateText = styleErr.Render(stateText)
		} else {
			stateText = styleDim.Render(stateText)
		}
		rows = append(rows, cursor+style.Render(icon)+" "+left+stateText)
	}
	rows = append(rows, "")
	switch {
	case v.input != nil:
		rows = append(rows, truncate(fmt.Sprintf("API key or header for %s (value or {env:NAME}):", v.inputFor), w),
			v.input.View(), styleDim.Render("tip: {env:NAME} keeps keys out of the file"))
	case v.confirm != "":
		rows = append(rows, lipgloss.NewStyle().Foreground(colAccent).Render(fmt.Sprintf("remove %s? y/n", v.confirm)))
	case v.msg != "":
		rows = append(rows, truncate(v.msg, w))
	}
	if a.sessionOnly() {
		rows = append(rows, styleDim.Render(sessionOnlyLine))
	}
	rows = append(rows, styleDim.Render("space on/off · r restart · d remove · esc close"))
	return styleDialog.Width(w + 6).Render(strings.Join(rows, "\n"))
}

// ---- /config ----

// configView is the open /config box.
type configView struct {
	sel    int
	source string // configSource saved this session, pending a restart
	skills string // skills.source saved this session, pending a restart
	msg    string
}

// cfgRow is one setting: its label, current value, and what enter does.
type cfgRow struct {
	label, value string
	act          func(a *app) tea.Cmd
}

func (a *app) openConfig() {
	a.mcpv, a.dlg, a.menu, a.skv, a.pmv = nil, nil, nil, nil, nil
	a.cfgv = &configView{}
}

var (
	sectionToggles = []string{"session", "model", "context", "files", "todo", "agents", "mcp"}
	sectionOrder   = []string{"logo", "session", "model", "context", "files", "todo", "agents", "mcp"}
	minWidths      = []int{80, 100, 120, 140}
	sourceCycle    = []string{config.SourceBoth, config.SourceOpencode, config.SourceSpringcode}
	ruleCycle      = []string{permission.Allow, permission.Ask, permission.Deny}
)

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func (a *app) configRows() []cfgRow {
	model := a.modelRef
	if a.deps.Config != nil && a.deps.Config.Model != "" {
		model = a.deps.Config.Model
	}
	source := a.deps.Spring.ConfigSource
	if source == "" {
		source = config.SourceBoth
	}
	if a.cfgv != nil && a.cfgv.source != "" {
		source = a.cfgv.source
	}
	rows := []cfgRow{
		{"Default model", model, (*app).pickDefaultModel},
		{"Config source", source, (*app).cycleSource},
		{"Skills source", a.skillsSource(), (*app).cycleSkillsSource},
		{"Show logo", onOff(a.deps.Spring.SidebarLogo), (*app).toggleLogo},
	}
	for _, id := range sectionToggles {
		id := id
		rows = append(rows, cfgRow{"Section: " + id, onOff(contains(a.deps.Spring.SidebarSections, id)),
			func(a *app) tea.Cmd { return a.toggleSection(id) }})
	}
	bar := "shown"
	if a.statusbarOff {
		bar = "hidden"
	}
	rows = append(rows,
		cfgRow{"Sidebar min width", fmt.Sprint(a.deps.Spring.SidebarMinWidth), (*app).cycleMinWidth},
		cfgRow{"Bottom bar", bar, (*app).toggleBar},
		cfgRow{"Check for updates", onOff(a.deps.Spring.UpdateCheck), (*app).toggleUpdateCheck},
	)
	rows = append(rows, cfgRow{"Tool todowrite", a.todoState(), (*app).todoHelp})
	for _, action := range config.SwitchActions {
		value, file := a.rule(action)
		if file != "" {
			value += " (set by " + file + ")"
		}
		rows = append(rows, cfgRow{"Approve " + action, value, func(a *app) tea.Cmd { return a.cycleRule(action) }})
	}
	rows = append(rows,
		cfgRow{"Tool output", a.chat.toolOut.mode(), (*app).tuiHelp},
		cfgRow{"Tool output lines", strconv.Itoa(a.chat.toolOut.capLines()), (*app).tuiHelp},
	)
	rows = append(rows, cfgRow{"Stall check", a.stallState(), (*app).stallHelp})
	rows = append(rows, a.lspRows()...)
	rows = append(rows, cfgRow{"MCP servers", fmt.Sprintf("%d configured", len(a.mcpStatuses())),
		func(a *app) tea.Cmd { a.openMCP(); return nil }})
	return rows
}

// todoState is whether the todowrite tool is offered to the main agent. It
// is off unless a tools map names it true.
func (a *app) todoState() string {
	if ag := a.deps.Agent; ag != nil && ag.Tools != nil {
		if _, ok := ag.Tools.Get("todowrite"); ok {
			return "on"
		}
	}
	return "off"
}

func (a *app) todoHelp() tea.Cmd {
	a.cfgv.msg = `todowrite is off by default: set "tools": {"todowrite": true} in the config file, or in an agent's tools`
	return nil
}

// tuiHelp is the action of the tool output rows: they are set in the config
// file, under "tui".
func (a *app) tuiHelp() tea.Cmd {
	a.cfgv.msg = `set "tui": {"tool_output": collapsed|expanded|errors, "tool_output_lines": N} in the config file`
	return nil
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

func (a *app) onConfigKey(m tea.KeyMsg) (tea.Model, tea.Cmd) {
	rows := a.configRows()
	v := a.cfgv
	switch m.String() {
	case "esc", "q", "ctrl+c":
		a.cfgv = nil
	case "up":
		v.sel = (v.sel + len(rows) - 1) % len(rows)
	case "down":
		v.sel = (v.sel + 1) % len(rows)
	case " ", "enter":
		v.msg = ""
		cmd := rows[max(min(v.sel, len(rows)-1), 0)].act(a)
		a.layout()
		return a, cmd
	}
	return a, nil
}

// pickDefaultModel opens the model picker; the choice becomes the default
// model and the session's model, and /config comes back.
func (a *app) pickDefaultModel() tea.Cmd {
	cv := a.cfgv
	a.cfgv = nil
	a.openPicker()
	if a.dlg == nil {
		a.cfgv = cv // busy or no config: openPicker left a note
		return nil
	}
	a.pickDefault = true
	return nil
}

// chooseDefault saves ref as the default model.
func (a *app) chooseDefault(ref string) {
	a.pickDefault = false
	if a.deps.Config != nil {
		a.deps.Config.Model, a.deps.Config.Variant = ref, ""
	}
	a.openConfig()
	a.cfgv.msg = saveErr(a.saveSpring(func(v *hujson.Value) error { return config.SetPath(v, ref, "model") }))
}

// cycleSource saves the next configSource. It is springcode's own key, so
// it is written even while the session runs with configSource opencode,
// and it takes effect at the next start.
func (a *app) cycleSource() tea.Cmd {
	cur := a.configRows()[1].value
	next := sourceCycle[0]
	for i, s := range sourceCycle {
		if s == cur {
			next = sourceCycle[(i+1)%len(sourceCycle)]
		}
	}
	a.cfgv.source = next
	if a.deps.SpringPath != "" {
		a.cfgv.msg = saveErr(config.SaveSpring(a.deps.SpringPath, func(v *hujson.Value) error {
			return config.SetPath(v, next, "configSource")
		}))
	}
	return nil
}

// skillsSource is skills.source as saved this session, else as loaded.
func (a *app) skillsSource() string {
	if a.cfgv != nil && a.cfgv.skills != "" {
		return a.cfgv.skills
	}
	if a.deps.Spring.SkillsSource == "" {
		return config.SourceBoth
	}
	return a.deps.Spring.SkillsSource
}

// cycleSkillsSource saves the next skills.source (both → opencode →
// springcode). Skills are discovered at start, so it applies after a
// restart.
func (a *app) cycleSkillsSource() tea.Cmd {
	cur := a.skillsSource()
	next := sourceCycle[0]
	for i, s := range sourceCycle {
		if s == cur {
			next = sourceCycle[(i+1)%len(sourceCycle)]
		}
	}
	a.cfgv.skills = next
	a.cfgv.msg = saveErr(a.saveSpring(func(v *hujson.Value) error { return config.SetSkills(v, next, "source") }))
	return nil
}

func (a *app) toggleLogo() tea.Cmd {
	a.deps.Spring.SidebarLogo = !a.deps.Spring.SidebarLogo
	on := a.deps.Spring.SidebarLogo
	a.cfgv.msg = saveErr(a.saveSpring(func(v *hujson.Value) error { return config.SetPath(v, on, "sidebar", "logo") }))
	return nil
}

// toggleSection removes id from sidebar.sections, or puts it back after the
// nearest section that comes before it in the default order. Other entries
// keep their order.
func (a *app) toggleSection(id string) tea.Cmd {
	cur := a.deps.Spring.SidebarSections
	var next []string
	if contains(cur, id) {
		for _, s := range cur {
			if s != id {
				next = append(next, s)
			}
		}
	} else {
		at := 0
		for _, before := range sectionOrder {
			if before == id {
				break
			}
			for i, s := range cur {
				if s == before {
					at = i + 1
				}
			}
		}
		next = append(append(append([]string{}, cur[:at]...), id), cur[at:]...)
	}
	a.deps.Spring.SidebarSections = next
	saved := append([]string{}, next...)
	a.cfgv.msg = saveErr(a.saveSpring(func(v *hujson.Value) error { return config.SetPath(v, saved, "sidebar", "sections") }))
	return nil
}

func (a *app) cycleMinWidth() tea.Cmd {
	next := minWidths[0]
	for _, w := range minWidths {
		if w > a.deps.Spring.SidebarMinWidth {
			next = w
			break
		}
	}
	a.deps.Spring.SidebarMinWidth = next
	a.cfgv.msg = saveErr(a.saveSpring(func(v *hujson.Value) error { return config.SetPath(v, next, "sidebar", "minWidth") }))
	return nil
}

func (a *app) toggleBar() tea.Cmd {
	a.statusbarOff = !a.statusbarOff
	a.deps.Spring.StatusbarHidden = a.statusbarOff
	hidden := a.statusbarOff
	a.cfgv.msg = saveErr(a.saveSpring(func(v *hujson.Value) error { return config.SetPath(v, hidden, "statusbar", "hidden") }))
	return nil
}

// rule is an action's effect: a change waiting for the turn to end, else the
// main agent's rules, those of the agent whose settings are applied included.
// file says what keeps the switch from deciding it, if anything does: the
// agent's own rule ("agent NAME"), a project file, or the file whose rule
// stops the springcode file's switch from working.
func (a *app) rule(action string) (effect, file string) {
	if d, ok := a.pendingRules[action]; ok {
		return d, ""
	}
	rules := permission.NewRules(new(permission.Mode), permission.Set{}, nil)
	if a.deps.Agent != nil {
		rules = a.deps.Agent.Rules
	}
	by := rules.Deciding(action)
	effect, source := by.Effect, by.Source
	if d := a.curDef(); d != nil && slices.Contains(d.Rules, by) {
		return effect, "agent " + d.Name
	}
	if a.deps.Config == nil {
		return effect, ""
	}
	set := a.deps.Config.Permissions
	for _, r := range set.Project {
		if source != "" && r.Source == source {
			return effect, filepath.Base(source)
		}
	}
	if r, ok := set.Locked[action]; ok {
		return effect, filepath.Base(r.Source)
	}
	return effect, ""
}

// cycleRule moves an action's switch to the next of allow, ask, deny. The
// agent reads its rules while a turn runs, so then the change waits for the
// turn to end. A rule that the switch could not change stays.
func (a *app) cycleRule(action string) tea.Cmd {
	next := ruleCycle[0]
	cur, file := a.rule(action)
	if file != "" {
		a.cfgv.msg = "set by " + file + "; not changed"
		return nil
	}
	for i, d := range ruleCycle {
		if d == cur {
			next = ruleCycle[(i+1)%len(ruleCycle)]
		}
	}
	if a.running {
		if a.pendingRules == nil {
			a.pendingRules = map[string]string{}
		}
		a.pendingRules[action] = next
	} else {
		a.setRule(action, next)
	}
	a.cfgv.msg = saveErr(a.saveSpring(func(v *hujson.Value) error { return config.SetSwitch(v, action, next) }))
	return nil
}

// applyPendingRules hands rule changes made during a turn to the agent.
func (a *app) applyPendingRules() {
	for action, d := range a.pendingRules {
		a.setRule(action, d)
	}
	a.pendingRules = nil
}

func (a *app) configViewBox() string {
	w, _ := a.dialogSize()
	rows := a.configRows()
	labelW := 0
	for _, r := range rows {
		labelW = max(labelW, lipgloss.Width(r.label))
	}
	sel := max(min(a.cfgv.sel, len(rows)-1), 0)
	out := []string{lipgloss.NewStyle().Foreground(colHighlight).Bold(true).Render("Settings"), ""}
	for i, r := range rows {
		label := fmt.Sprintf("%-*s  ", labelW, r.label)
		cursor := "  "
		value := r.value
		if i == sel {
			cursor = lipgloss.NewStyle().Foreground(colAccent).Render("> ")
			label = lipgloss.NewStyle().Foreground(colAccent).Bold(true).Render(label)
		}
		line := cursor + label + value
		if (r.label == "Config source" && a.cfgv.source != "") || (r.label == "Skills source" && a.cfgv.skills != "") {
			line += "  " + styleDim.Render("restart to apply")
		}
		out = append(out, truncate(line, w))
	}
	out = append(out, "")
	for _, n := range a.deps.Spring.TUINotes {
		out = append(out, styleDim.Render(truncate("note: "+n, w)))
	}
	if a.cfgv.msg != "" {
		out = append(out, truncate(a.cfgv.msg, w))
	}
	if a.sessionOnly() {
		out = append(out, styleDim.Render(sessionOnlyLine))
	}
	out = append(out, styleDim.Render("enter change · esc close"))
	return styleDialog.Width(w + 6).Render(strings.Join(out, "\n"))
}

// ---- /skills ----

// skillsView is the open /skills box.
type skillsView struct {
	sel int
	msg string
}

const skillsEmpty = "no skills found — add a folder with a SKILL.md under .opencode/skills"

func (a *app) openSkills() {
	a.mcpv, a.cfgv, a.dlg, a.menu, a.pmv = nil, nil, nil, nil, nil
	a.skv = &skillsView{}
}

func (a *app) skillOff(name string) bool { return contains(a.deps.Spring.SkillsDisabled, name) }

func (a *app) onSkillsKey(m tea.KeyMsg) (tea.Model, tea.Cmd) {
	v := a.skv
	n := len(a.deps.Skills)
	switch m.String() {
	case "esc", "q", "ctrl+c":
		a.skv = nil
	case "up":
		if n > 0 {
			v.sel = (v.sel + n - 1) % n
		}
	case "down":
		if n > 0 {
			v.sel = (v.sel + 1) % n
		}
	case " ", "enter":
		if n > 0 {
			a.toggleSkill(a.deps.Skills[max(min(v.sel, n-1), 0)].Name)
		}
	}
	return a, nil
}

// toggleSkill turns a skill off or on and saves skills.disabled. The skill
// tool changes from the next turn.
func (a *app) toggleSkill(name string) {
	var next []string
	off := !a.skillOff(name)
	for _, s := range a.deps.Spring.SkillsDisabled {
		if s != name {
			next = append(next, s)
		}
	}
	if off {
		next = append(next, name)
	}
	sort.Strings(next)
	a.deps.Spring.SkillsDisabled = next
	saved := append([]string{}, next...)
	a.skv.msg = saveErr(a.saveSpring(func(v *hujson.Value) error { return config.SetSkills(v, saved, "disabled") }))
	if a.running {
		a.skillsDirty = true
		return
	}
	a.applySkills()
}

// applySkills rebuilds the skill tool from the enabled skills, between
// turns. With none enabled the tool is left out.
func (a *app) applySkills() {
	a.skillsDirty = false
	ag := a.deps.Agent
	if ag == nil {
		return
	}
	var on []skills.Skill
	for _, s := range a.deps.Skills {
		if !a.skillOff(s.Name) {
			on = append(on, s)
		}
	}
	replace := func(r *tool.Registry) *tool.Registry {
		if r == nil {
			return nil
		}
		var ts []tool.Tool
		placed := false
		for _, t := range r.List() {
			if t.Name() != "skill" {
				ts = append(ts, t)
			} else if len(on) > 0 {
				ts, placed = append(ts, skills.NewTool(on)), true
			}
		}
		if !placed && len(on) > 0 {
			ts = append(ts, skills.NewTool(on))
		}
		return tool.NewRegistry(ts...)
	}
	if !a.pinned && !a.entered { // the main agent is the plain setup
		ag.Tools = replace(ag.Tools)
	} else {
		a.plain.tools = replace(a.plain.tools)
		ag.Tools, ag.Extra = a.toolsOf(a.curDef())
		if a.entered {
			a.saved.tools, a.saved.extra = a.toolsOf(a.buildDef())
		}
		a.syncRunnerBase()
	}
	a.usage = a.estimateUsage()
}

func (a *app) skillsViewBox() string {
	v := a.skv
	w, _ := a.dialogSize()
	rows := []string{lipgloss.NewStyle().Foreground(colHighlight).Bold(true).Render("Skills"), ""}
	list := a.deps.Skills
	if len(list) == 0 {
		rows = append(rows, styleDim.Render(skillsEmpty))
	}
	nameW := 4
	for _, s := range list {
		nameW = max(nameW, min(lipgloss.Width(s.Name), 20))
	}
	sel := max(min(v.sel, len(list)-1), 0)
	for i, s := range list {
		box := "[x]"
		if a.skillOff(s.Name) {
			box = "[ ]"
		}
		left := fmt.Sprintf("%s %-*s  %-14s  ", box, nameW, truncate(s.Name, nameW), truncate(s.Source, 14))
		cursor := "  "
		if i == sel {
			cursor = lipgloss.NewStyle().Foreground(colAccent).Render("> ")
			left = lipgloss.NewStyle().Foreground(colAccent).Bold(true).Render(left)
		}
		descW := max(w-2-lipgloss.Width(left), 4)
		rows = append(rows, cursor+left+styleDim.Render(truncate(oneLine(s.Description), descW)))
	}
	rows = append(rows, "")
	if v.msg != "" {
		rows = append(rows, truncate(v.msg, w))
	}
	if a.sessionOnly() {
		rows = append(rows, styleDim.Render(sessionOnlyLine))
	}
	rows = append(rows, styleDim.Render("space on/off · esc close"))
	return styleDialog.Width(w + 6).Render(strings.Join(rows, "\n"))
}

// stallState is the effective stall_check: off, or on with its model and
// retries.
func (a *app) stallState() string {
	ag := a.deps.Agent
	if ag == nil || !ag.Stall.Enabled {
		return "off"
	}
	model := "session model"
	if a.deps.Config != nil && a.deps.Config.Stall.Model != "" {
		model = a.deps.Config.Stall.Model
	}
	return fmt.Sprintf("on (%s, %s)", model, plural(ag.Stall.MaxRetries, "retry", "retries"))
}

// stallHelp is the action of the stall check row: it is set in the config
// file, under "stall_check".
func (a *app) stallHelp() tea.Cmd {
	a.cfgv.msg = `set "stall_check": {"enabled": true, "model": "provider/model", "max_retries": 0 to 3} in the config file`
	return nil
}

// lspRows is one row per language server with its state, or one row saying
// they are off.
func (a *app) lspRows() []cfgRow {
	var st []lsp.Status
	if ag := a.deps.Agent; ag != nil {
		st = ag.LSP.Status()
	}
	if len(st) == 0 {
		return []cfgRow{{"LSP", "off", (*app).lspHelp}}
	}
	rows := make([]cfgRow, 0, len(st))
	for _, s := range st {
		rows = append(rows, cfgRow{"LSP " + s.Name, s.State, (*app).lspHelp})
	}
	return rows
}

// lspHelp is the action of the LSP rows: servers are set in the config file,
// under "lsp".
func (a *app) lspHelp() tea.Cmd {
	a.cfgv.msg = `set "lsp": false, or {"name": {"command": [...], "extensions": [".ext"]}} (add "disabled": true to remove one) in the config file`
	return nil
}
