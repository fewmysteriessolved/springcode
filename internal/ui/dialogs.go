package ui

import (
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/config"
	"github.com/fewmysteriessolved/springcode/internal/mcp"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/session"
	"github.com/fewmysteriessolved/springcode/internal/tokens"
	"github.com/fewmysteriessolved/springcode/internal/tool"
	"github.com/fewmysteriessolved/springcode/internal/ui/sections"
)

// permDialog is the open permission request.
type permDialog struct{ ev agent.PermissionEvent }

// dialogKind says which list a listDialog shows.
type dialogKind int

const (
	dlgModels dialogKind = iota
	dlgSessions
	dlgMCP
)

// listDialog is the model picker or the session list.
type listDialog struct {
	kind dialogKind
	list list.Model
}

// pickItem is one provider/model entry in the picker.
type pickItem struct {
	ref       string // provider/model
	provider  string // provider display name
	supported bool
}

func (p pickItem) FilterValue() string { return p.ref }

// sessionItem is one stored session.
type sessionItem struct{ meta session.Meta }

func (s sessionItem) FilterValue() string { return s.meta.Title }

// mcpItem is one configured MCP server in the /mcp dialog.
type mcpItem struct {
	name string
	st   mcp.Status
}

func (i mcpItem) FilterValue() string { return i.name }

// windowMsg carries a context-window lookup result.
type windowMsg struct {
	ref string
	n   int
}

// listDelegate renders one single-line row per entry.
type listDelegate struct{}

func (listDelegate) Height() int                         { return 1 }
func (listDelegate) Spacing() int                        { return 0 }
func (listDelegate) Update(tea.Msg, *list.Model) tea.Cmd { return nil }
func (listDelegate) Render(w io.Writer, m list.Model, index int, it list.Item) {
	var row string
	switch v := it.(type) {
	case pickItem:
		if v.supported {
			row = v.ref + "  " + styleDim.Render(v.provider)
		} else {
			row = styleDim.Render(v.ref + "  not supported yet")
		}
	case sessionItem:
		title := v.meta.Title
		if title == "" {
			title = "(untitled)"
		}
		row = title + "  " + styleDim.Render(v.meta.Updated.Format("2006-01-02 15:04"))
	case mcpItem:
		icon, style := sections.MCPIcon(string(v.st.State))
		detail := string(v.st.State)
		switch v.st.State {
		case mcp.StateRunning:
			detail = fmt.Sprintf("%s · %d tools", v.st.Kind, v.st.Tools)
		case mcp.StateFailed:
			detail = v.st.Reason
		}
		row = style.Render(icon+" ") + v.name + "  " + styleDim.Render(detail)
	}
	cursor := "  "
	if index == m.Index() {
		cursor = lipgloss.NewStyle().Foreground(colAccent).Render("> ")
	}
	fmt.Fprint(w, cursor+row)
}

func newListDialog(kind dialogKind, title string, items []list.Item, w, h int) *listDialog {
	l := list.New(items, listDelegate{}, w, h)
	l.Title = title
	l.SetShowStatusBar(false)
	l.SetShowHelp(false)
	l.SetFilteringEnabled(true)
	l.Styles.Title = lipgloss.NewStyle().Foreground(colHighlight).Bold(true)
	return &listDialog{kind: kind, list: l}
}

var styleDialog = lipgloss.NewStyle().
	Border(lipgloss.RoundedBorder()).
	BorderForeground(colBorder).
	Padding(1, 2)

func (a *app) dialogSize() (w, h int) {
	return max(min(a.width-8, 70), 20), max(min(a.height-8, 20), 5)
}

// note adds a one-line notice to the transcript.
func (a *app) note(text string) {
	a.chat.items = append(a.chat.items, &item{kind: itemNote, text: text})
	a.follow = true
	a.refresh()
}

// dialogView renders the open dialog centred on screen, or "" when none.
func (a *app) dialogView() string {
	var box string
	switch {
	case a.dlg != nil:
		box = styleDialog.Render(a.dlg.list.View())
	case a.menu != nil:
		box = a.menuView()
	default:
		return ""
	}
	return lipgloss.Place(a.width, a.height, lipgloss.Center, lipgloss.Center, box)
}

const previewMaxLines = 20

// permView renders the permission request as a box that sits above the input,
// so the conversation stays visible. It shows the action, the resource and,
// when the tool supplied one, a preview of the change capped at 20 lines.
func (a *app) permView() string {
	if a.perm == nil {
		return ""
	}
	e := a.perm.ev
	inner := max(a.chatWidth()-stylePermBox.GetHorizontalFrameSize(), 10)
	rows := []string{truncate(fmt.Sprintf("Allow %s: %s?", e.Action, e.Resource), inner)}
	if e.Preview != "" {
		lines := splitLines(strings.TrimRight(e.Preview, "\n"))
		// At most 20 lines, fewer on a short terminal so the box fits and a
		// few rows of chat stay visible.
		limit := min(previewMaxLines, max(a.height-inputHeight-styleInputBox.GetVerticalFrameSize()-a.statusHeight()-4-6, 3))
		hidden := 0
		if len(lines) > limit {
			hidden = len(lines) - limit
			lines = lines[:limit]
		}
		rows = append(rows, "")
		for _, l := range lines {
			rows = append(rows, styleDiffLine(truncate(l, inner)))
		}
		if hidden > 0 {
			rows = append(rows, styleDim.Render(fmt.Sprintf("… %d more lines", hidden)))
		}
	}
	rows = append(rows, "", "[y] yes  [a] always this session  [n] no")
	return stylePermBox.Width(a.chatWidth() - stylePermBox.GetHorizontalBorderSize()).Render(strings.Join(rows, "\n"))
}

// truncate cuts s to width columns.
func truncate(s string, width int) string { return ansi.Truncate(s, width, "…") }

var stylePermBox = lipgloss.NewStyle().
	Border(lipgloss.RoundedBorder()).
	BorderForeground(colBorder).
	Padding(0, 1)

// openPermission shows the permission box for ev and makes room for it.
func (a *app) openPermission(ev agent.PermissionEvent) {
	// The agent is waiting: close anything else that would hide the box.
	a.menu = nil
	a.slashOff = a.input.Value()
	a.exitArmed = false
	a.perm = &permDialog{ev: ev}
	a.layout()
}

// answerPermission replies to the open request and resumes the turn.
func (a *app) answerPermission(allow, always bool) tea.Cmd {
	e := a.perm.ev
	a.perm = nil
	if always && a.deps.Agent != nil {
		a.deps.Agent.Rules.Allow(e.Action)
	}
	e.Reply <- allow
	a.layout()
	return a.wait(a.events)
}

func (a *app) onPermissionKey(m tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch m.String() {
	case "y":
		return a, a.answerPermission(true, false)
	case "a":
		return a, a.answerPermission(true, true)
	case "n", "esc":
		return a, a.answerPermission(false, false)
	case "ctrl+c":
		a.cancelled = true
		if a.cancel != nil {
			a.cancel()
		}
		return a, a.answerPermission(false, false)
	}
	return a, nil
}

// openPicker shows the model picker, or a notice when a turn is running.
func (a *app) openPicker() {
	if a.running {
		a.note("busy: wait for the turn to finish before switching models")
		return
	}
	if a.deps.Config == nil {
		return
	}
	var items []list.Item
	pids := make([]string, 0, len(a.deps.Config.Providers))
	for id := range a.deps.Config.Providers {
		pids = append(pids, id)
	}
	sort.Strings(pids)
	for _, pid := range pids {
		p := a.deps.Config.Providers[pid]
		names := make([]string, 0, len(p.Models))
		for n := range p.Models {
			names = append(names, n)
		}
		sort.Strings(names)
		pname := p.Name
		if pname == "" {
			pname = pid
		}
		for _, n := range names {
			items = append(items, pickItem{ref: pid + "/" + n, provider: pname, supported: p.Supported})
		}
	}
	w, h := a.dialogSize()
	a.dlg = newListDialog(dlgModels, "Select model", items, w, h)
}

// openSessions shows this directory's sessions, or a notice when busy.
func (a *app) openSessions() {
	if a.running {
		a.note("busy: wait for the turn to finish before resuming a session")
		return
	}
	if a.deps.Agent == nil {
		return
	}
	metas, err := a.deps.Store.List(a.deps.Agent.Dir)
	if err != nil {
		a.note("✗ " + err.Error())
		return
	}
	items := make([]list.Item, 0, len(metas))
	for _, m := range metas {
		items = append(items, sessionItem{meta: m})
	}
	w, h := a.dialogSize()
	a.dlg = newListDialog(dlgSessions, "Sessions", items, w, h)
}

// openMCP lists the configured MCP servers; enter on one toggles it.
func (a *app) openMCP() {
	if a.deps.MCP == nil || a.deps.MCP.Len() == 0 {
		a.note("no MCP servers configured")
		return
	}
	w, h := a.dialogSize()
	a.dlg = newListDialog(dlgMCP, "MCP servers", mcpItems(a.deps.MCP), w, h)
}

func mcpItems(m *mcp.Manager) []list.Item {
	sts := m.Statuses()
	items := make([]list.Item, len(sts))
	for i, st := range sts {
		items[i] = mcpItem{name: st.Name, st: st}
	}
	return items
}

// toggleMCP stops a running or starting server and starts any other. The
// agent reads MCP tools per request, so this is safe while a turn runs.
func (a *app) toggleMCP(name string) {
	m := a.deps.MCP
	for _, s := range m.Statuses() {
		if s.Name != name {
			continue
		}
		if s.State == mcp.StateRunning || s.State == mcp.StateStarting {
			m.Stop(name)
		} else {
			m.Start(name)
		}
	}
	a.mcpChanged()
}

// mcpChanged follows a change of MCP servers: the dialog and, between turns,
// the context estimate.
func (a *app) mcpChanged() {
	if !a.running {
		a.usage = a.estimateUsage()
	}
	if a.dlg != nil && a.dlg.kind == dlgMCP {
		a.dlg.list.SetItems(mcpItems(a.deps.MCP)) // stay open, showing the new state
	}
	a.layout()
}

// waitMCP reads the next MCP server change; nil when there is no manager or
// it has closed.
func (a *app) waitMCP() tea.Cmd {
	m := a.deps.MCP
	if m == nil {
		return nil
	}
	return func() tea.Msg {
		st, ok := m.Next()
		if !ok {
			return nil
		}
		return mcpMsg{st: st}
	}
}

// mcpMsg reports one MCP server's new state.
type mcpMsg struct{ st mcp.Status }

// onMCP handles a server change. A server that just started may bring tool
// names another tool already has; those are noted once.
func (a *app) onMCP(m mcpMsg) tea.Cmd {
	if m.st.State == mcp.StateRunning {
		if ag := a.deps.Agent; ag != nil && ag.Tools != nil {
			_, dropped := tool.Combine(ag.Tools.List(), a.deps.MCP.Tools())
			for _, d := range dropped {
				if !a.collisions[d] {
					if a.collisions == nil {
						a.collisions = map[string]bool{}
					}
					a.collisions[d] = true
					a.note("MCP tool " + d + " skipped: another tool has that name")
				}
			}
		}
	}
	a.mcpChanged()
	return a.waitMCP()
}

func (a *app) onListKey(m tea.KeyMsg) (tea.Model, tea.Cmd) {
	l := &a.dlg.list
	filtering := l.FilterState() == list.Filtering
	switch m.String() {
	case "ctrl+c":
		a.dlg = nil
		return a, nil
	case "esc":
		if !filtering {
			a.dlg = nil
			return a, nil
		}
	case "enter":
		if !filtering {
			return a.chooseListItem()
		}
	}
	var cmd tea.Cmd
	*l, cmd = l.Update(m)
	return a, cmd
}

func (a *app) chooseListItem() (tea.Model, tea.Cmd) {
	switch v := a.dlg.list.SelectedItem().(type) {
	case pickItem:
		if !v.supported {
			return a, nil
		}
		a.dlg = nil
		return a, a.switchModel(v.ref)
	case sessionItem:
		a.dlg = nil
		a.resume(v.meta.ID)
	case mcpItem:
		a.toggleMCP(v.name) // the dialog stays open to show the new state
	}
	return a, nil
}

// switchModel points the agent at ref and looks its window up off the loop.
func (a *app) switchModel(ref string) tea.Cmd {
	p, m, err := a.deps.Config.Resolve(ref)
	if err != nil {
		a.note("✗ " + err.Error())
		return nil
	}
	if ag := a.deps.Agent; ag != nil {
		ag.Provider = provider.NewOpenAI(p.BaseURL, p.APIKey, nil)
		ag.Model = m.ModelID
	}
	a.modelRef = ref
	a.deps.Window = m.Context
	return windowCmd(ref, m, p)
}

// windowCmd looks the window up over HTTP, unless the config already has it.
func windowCmd(ref string, m config.Model, p config.Provider) tea.Cmd {
	if m.Context > 0 {
		return nil
	}
	return func() tea.Msg { return windowMsg{ref: ref, n: tokens.Window(m, p.BaseURL, p.APIKey, nil)} }
}

// resume loads a stored session into the agent and rebuilds the chat.
func (a *app) resume(id string) {
	sess, err := a.deps.Store.Open(id)
	if err != nil {
		a.note("✗ " + err.Error())
		return
	}
	a.deps.Agent.Session = sess
	a.showSession()
	a.refresh()
}

// syncTitle copies the session title for the sidebar.
func (a *app) syncTitle() {
	if ag := a.deps.Agent; ag != nil && ag.Session != nil {
		a.sessionTitle = ag.Session.Meta.Title
	}
}

// showSession rebuilds the chat from the agent's session and replaces the
// context meter with a local estimate. It serves startup (-c, -s) and resume
// alike; the server's usage replaces the estimate after the next request.
func (a *app) showSession() {
	ag := a.deps.Agent
	if ag == nil || ag.Session == nil {
		return
	}
	a.syncTitle()
	a.chat = chat{items: itemsFromMessages(ag.Session.Messages)}
	a.usage = a.estimateUsage()
	a.follow = true
}

// estimateUsage measures the system prompt, tool definitions and history
// locally, so the meter shows the fixed cost before any request is made.
func (a *app) estimateUsage() tokens.Breakdown {
	ag := a.deps.Agent
	if ag == nil || ag.Tools == nil {
		return tokens.Breakdown{}
	}
	var msgs []provider.Message
	if ag.Session != nil {
		msgs = ag.Session.Messages
	}
	reg := ag.Registry()
	return tokens.Measure(ag.SystemText(), ag.ToolDefs(), reg.Source, msgs, 0)
}

// itemsFromMessages rebuilds transcript items. Tool results become collapsed
// rows titled with the tool name; diffs are not stored, so none are shown.
func itemsFromMessages(msgs []provider.Message) []*item {
	names := map[string]string{}
	var out []*item
	for _, m := range msgs {
		switch m.Role {
		case provider.User:
			out = append(out, &item{kind: itemUser, text: m.Content})
		case provider.Assistant:
			for _, c := range m.ToolCalls {
				names[c.ID] = c.Name
			}
			if strings.TrimSpace(m.Content) != "" {
				out = append(out, &item{kind: itemAssistant, text: m.Content, final: true})
			}
		case provider.ToolRole:
			name := names[m.ToolCallID]
			if name == "" {
				name = "tool"
			}
			out = append(out, &item{kind: itemTool, id: m.ToolCallID, name: name})
		}
	}
	return out
}
