package ui

import (
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/compact"
	"github.com/fewmysteriessolved/springcode/internal/config"
	"github.com/fewmysteriessolved/springcode/internal/mcp"
	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/session"
	"github.com/fewmysteriessolved/springcode/internal/tokens"
	"github.com/fewmysteriessolved/springcode/internal/tool"
)

// permDialog is one permission request or load prompt. Requests from the
// main agent, sub-agents and model loads share one queue and show one at a
// time, oldest first.
type permDialog struct {
	ev         agent.PermissionEvent
	sub, agent string          // sub-agent ID and name; "" for the main agent
	load       *LoadAsk        // set for a load prompt
	q          *questionDialog // set for the question tool's dialog
	// armed is false while the user is still typing: keys go to the input
	// until it is empty and armDelay has passed since the last key.
	armed bool
}

// armDelay is how long the input must rest before a prompt takes keys.
const armDelay = 500 * time.Millisecond

// armMsg re-checks whether the open prompt can be armed.
type armMsg struct{ seq int }

// typingIdle reports whether the user is not typing: the input is empty
// and armDelay has passed since the last key.
func (a *app) typingIdle() bool {
	return a.input.Value() == "" && (a.lastKey.IsZero() || a.now().Sub(a.lastKey) >= armDelay)
}

// armTimer starts the arming check for an unarmed prompt, unless one is
// pending.
func (a *app) armTimer() tea.Cmd {
	if a.perm == nil || a.perm.armed || a.armTicking {
		return nil
	}
	a.armTicking = true
	a.armSeq++
	seq := a.armSeq
	return tea.Tick(armDelay, func(time.Time) tea.Msg { return armMsg{seq: seq} })
}

// onArm arms the open prompt once the user has stopped typing; otherwise
// Update schedules the next check.
func (a *app) onArm(m armMsg) {
	if m.seq != a.armSeq {
		return
	}
	a.armTicking = false
	if a.perm != nil && !a.perm.armed && a.typingIdle() {
		a.perm.armed = true
		a.layout()
	}
}

// stale reports whether nobody waits for the answer any more: its
// sub-agent stopped, or the load prompt's sub-agent ended.
func (a *app) stale(p *permDialog) bool {
	if p.load != nil {
		return p.load.Ctx != nil && p.load.Ctx.Err() != nil
	}
	if p.sub == "" {
		return false
	}
	it, ok := a.subs[p.sub]
	return ok && it.sub.finished()
}

// deny answers p with no, unless it is the main agent's (its answer
// resumes the event loop, see answerPermission).
func (p *permDialog) deny() {
	if p.load != nil {
		p.load.Reply <- false
	} else if p.q != nil {
		p.q.ev.Reply <- agent.QuestionReply{Dismissed: true}
	} else {
		p.ev.Reply <- false
	}
}

// dialogKind says which list a listDialog shows.
type dialogKind int

const (
	dlgModels dialogKind = iota
	dlgSessions
	dlgMessages
	dlgFork
	dlgShells
	dlgThemes
)

// listDialog is the model picker or the session list.
type listDialog struct {
	kind         dialogKind
	list         list.Model // shows only the rows that match filter
	title        string
	all          []list.Item // every row, unfiltered
	filter       string
	deleteTarget *session.Meta
	stopTarget   *tool.JobInfo // /shells: the running job the user may stop
	origTheme    string        // /themes: the theme to restore on cancel
}

// pickItem is one provider/model entry in the picker.
type pickItem struct {
	ref       string // provider/model
	provider  string // provider display name
	modelID   string // the model's id at the provider
	supported bool
}

// FilterValue is what typing in the picker matches: the ref (provider id and
// model name), the model id and the provider's display name.
func (p pickItem) FilterValue() string { return p.ref + " " + p.modelID + " " + p.provider }

// shellItem is one background shell job in /shells.
type shellItem struct {
	info    tool.JobInfo
	current bool // the job belongs to the open session
}

func (s shellItem) FilterValue() string { return s.info.ID + " " + s.info.State + " " + s.info.Command }

// sessionItem is one stored session.
type sessionItem struct{ meta session.Meta }

type messageItem struct {
	index int
	label string
}

func (m messageItem) FilterValue() string { return m.label }

func (a *app) openFork() tea.Cmd {
	ag := a.deps.Agent
	if ag == nil || ag.Session == nil || a.running || a.restorationBusy() || a.subsBusy() {
		return nil
	}
	var items []list.Item
	for _, row := range ag.Session.History() {
		if row.Compaction == nil && row.Message.Role == provider.User && !isHarnessMessage(row.Message.Content) {
			items = append(items, messageItem{row.N, strings.Join(strings.Fields(row.Message.Content), " ")})
		}
	}
	w, h := a.dialogSize()
	a.dlg = newListDialog(dlgFork, "Fork from message", items, w, h)
	return nil
}

func (a *app) openMessages(query string) tea.Cmd {
	query = strings.ToLower(strings.TrimSpace(query))
	var items []list.Item
	for i, it := range a.chat.items {
		if it.kind != itemUser && it.kind != itemAssistant {
			continue
		}
		if !strings.Contains(strings.ToLower(it.text), query) {
			continue
		}
		role := "assistant"
		if it.kind == itemUser {
			role = "user"
		}
		items = append(items, messageItem{i, role + ": " + strings.Join(strings.Fields(it.text), " ")})
	}
	w, h := a.dialogSize()
	a.dlg = newListDialog(dlgMessages, "Messages", items, w, h)
	return nil
}

func (s sessionItem) FilterValue() string { return s.meta.Title }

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
	case themeItem:
		row = v.name
		if v.current {
			row += "  " + styleDim.Render("current")
		}
	case messageItem:
		row = ansi.Truncate(v.label, max(1, m.Width()-2), "…")
	case pickItem:
		if v.supported {
			row = v.ref + "  " + styleDim.Render(v.provider)
		} else {
			row = styleDim.Render(v.ref + "  not supported yet")
		}
	case shellItem:
		state := v.info.State
		if v.info.Running {
			state = styleSpin.Render(state)
		} else {
			state = styleDim.Render(state)
		}
		other := ""
		if !v.current {
			other = "  " + styleDim.Render("session "+shortID(v.info.Session))
		}
		row = v.info.ID + other + "  " + state + "  " + styleDim.Render(fmtElapsed(v.info.Elapsed)) + "  " + truncate(oneLine(v.info.Command), 60)
	case sessionItem:
		title := v.meta.Title
		if title == "" {
			title = "(untitled)"
		}
		row = title + "  " + styleDim.Render(v.meta.Updated.Format("2006-01-02 15:04"))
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
	l.SetFilteringEnabled(false) // typing is handled by listDialog.refilter
	l.Styles.Title = lipgloss.NewStyle().Foreground(colHighlight).Bold(true)
	return &listDialog{kind: kind, list: l, title: title, all: items}
}

// refilter shows the rows that match the typed filter, puts the cursor on the
// first and shows the filter in the title.
func (d *listDialog) refilter() {
	d.list.SetItems(filterItems(d.all, d.filter))
	d.list.Select(0)
	d.list.Title = d.title
	if d.filter != "" {
		d.list.Title += " · filter: " + d.filter + "█"
	}
}

// typed edits the filter for one key; false when the key is not for the filter.
func (d *listDialog) typed(m tea.KeyMsg) bool {
	switch {
	case m.Type == tea.KeyBackspace:
		if r := []rune(d.filter); len(r) > 0 {
			d.filter = string(r[:len(r)-1])
			d.refilter()
		}
		return true
	case m.Type == tea.KeySpace:
		if d.filter == "" {
			return true
		}
		d.filter += " "
	case m.Type == tea.KeyRunes && !m.Alt:
		for _, r := range m.Runes {
			if unicode.IsGraphic(r) {
				d.filter += string(r)
			}
		}
	default:
		return false
	}
	d.refilter()
	return true
}

// view is the dialog's text: the list, or "no matches".
func (d *listDialog) view() string {
	if d.filter != "" && len(d.list.Items()) == 0 {
		return d.list.Styles.Title.Render(d.list.Title) + "\n\nno matches"
	}
	return d.list.View()
}

// rowAt is the index (into the visible rows) of the row at screen (x, y), or
// -1. The box is centred on a w by h screen.
func (d *listDialog) rowAt(w, h, x, y int) int {
	box := styleDialog.Render(d.view())
	bw, bh := lipgloss.Size(box)
	x0, y0 := (w-bw)/2, (h-bh)/2
	// inside the border and padding, under the title and its blank line
	top := y0 + 1 + styleDialog.GetPaddingTop() + 2
	left := x0 + 1 + styleDialog.GetPaddingLeft()
	if x < left || x >= x0+bw-1-styleDialog.GetPaddingRight() || y < top {
		return -1
	}
	start := d.list.Paginator.Page * d.list.Paginator.PerPage
	i := start + y - top
	if y-top >= d.list.Paginator.PerPage || i >= len(d.list.Items()) {
		return -1
	}
	return i
}

// onListMouse handles the wheel and a click while the list shows.
func (a *app) onListMouse(m tea.MouseMsg) tea.Cmd {
	defer a.syncThemePreview()
	d := a.dlg
	if d.deleteTarget != nil || d.stopTarget != nil {
		return nil
	}
	switch {
	case m.Button == tea.MouseButtonWheelUp:
		d.list.CursorUp()
	case m.Button == tea.MouseButtonWheelDown:
		d.list.CursorDown()
	case m.Button == tea.MouseButtonLeft && m.Action == tea.MouseActionPress:
		if i := d.rowAt(a.width, a.height, m.X, m.Y); i >= 0 {
			d.list.Select(i)
			_, cmd := a.chooseListItem()
			return cmd
		}
	}
	return nil
}

// styleDialog frames a dialog; built in rebuildStyles.
var styleDialog lipgloss.Style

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
	if a.stv != nil {
		return a.statsScreen() // a whole screen, not a box
	}
	var box string
	switch {
	case a.dlg != nil:
		if target := a.dlg.stopTarget; target != nil {
			box = styleDialog.Render("Stop shell " + target.ID + " (" + truncate(oneLine(target.Command), 40) + ")?\n[y] stop   [n/esc] cancel")
		} else if target := a.dlg.deleteTarget; target != nil {
			box = styleDialog.Render("Delete session " + target.ID + " and all its sub-agent sessions?\n[y] delete   [n/esc] cancel")
		} else {
			box = styleDialog.Render(a.dlg.view())
		}
	case a.mcpv != nil:
		box = a.mcpViewBox()
	case a.cfgv != nil:
		box = a.configViewBox()
	case a.skv != nil:
		box = a.skillsViewBox()
	case a.pmv != nil:
		box = a.permissionsViewBox()
	case a.menu != nil:
		box = a.menuView()
	case a.updv != nil:
		box = a.updateViewBox()
	default:
		return ""
	}
	return lipgloss.Place(a.width, a.height, lipgloss.Center, lipgloss.Center, box)
}

const previewMaxLines = 20

const unarmedLine = "(finish typing — answer when the input is empty)"

// permView renders the permission request as a box that sits above the input,
// so the conversation stays visible. It shows the action, the resource and,
// when the tool supplied one, a preview of the change capped at 20 lines.
func (a *app) permView() string {
	if a.perm == nil {
		return ""
	}
	if a.perm.q != nil {
		return a.questionView()
	}
	rows, _ := a.permRows()
	if !a.perm.armed {
		rows = append(rows, styleDim.Render(unarmedLine))
	}
	return stylePermBox.Width(a.chatWidth() - stylePermBox.GetHorizontalBorderSize()).Render(strings.Join(rows, "\n"))
}

// permRows is the open request's rows, and whether they offer "always".
func (a *app) permRows() (rows []string, always bool) {
	e := a.perm.ev
	inner := max(a.chatWidth()-stylePermBox.GetHorizontalFrameSize(), 10)
	if l := a.perm.load; l != nil {
		return []string{truncate(fmt.Sprintf("load %s on %s? y/n", l.Model, l.Provider), inner), "", keysNoAlways}, false
	}
	resource := strings.TrimSpace(e.Resource)
	title := fmt.Sprintf("Allow %s: %s?", e.Action, resource)
	if a.perm.sub != "" {
		title = fmt.Sprintf("%s wants to %s %s", a.perm.agent, e.Action, resource)
	}
	// At most 20 lines below the headline, fewer on a short terminal so the
	// box fits and a few rows of chat stay visible.
	others := e.Others()
	keys, always := permKeys(e, inner)
	room := a.height - inputHeight - styleInputBox.GetVerticalFrameSize() - a.statusHeight()
	limit := min(previewMaxLines, max(room-4-6-len(others)-(len(keys)-1), 3))
	add := func(lines []string) {
		if n := len(lines); n > limit {
			lines = append(lines[:limit:limit], styleDim.Render(fmt.Sprintf("… %d more lines", n-limit)))
		}
		rows = append(rows, lines...)
		limit = max(limit-len(lines), 0)
	}
	head := hardwrap(oneLine(printable(title)), inner)
	command := splitLines(resource)
	if len(command) == 1 {
		rows = append(rows, head[0])
		add(head[1:])
		command = nil
	} else {
		// The lines follow; the first too when the headline cuts it.
		rows = append(rows, truncate(oneLine(printable(title)), inner))
		if first, _, _ := strings.Cut(title, "\n"); ansi.StringWidth(printable(first)) < inner {
			command = command[1:]
		}
	}
	for _, q := range others {
		rows = append(rows, truncate(oneLine(printable("also: "+q.Action+" "+strings.Join(q.Resources, "; "))), inner))
	}
	var lines []string
	for _, l := range command {
		lines = append(lines, hardwrap(printable(l), inner)...)
	}
	if e.Preview != "" {
		for _, l := range splitLines(strings.TrimRight(e.Preview, "\n")) {
			lines = append(lines, styleDiffLine(truncate(l, inner)))
		}
	}
	if len(lines) > 0 {
		rows = append(rows, "")
		add(lines)
	}
	// Besides the rows: the blank, the unarmed line and one line of chat.
	if len(keys) > 1 && len(rows)+len(keys)+stylePermBox.GetVerticalFrameSize()+3 > room {
		keys, always = []string{keysNoAlways}, false // not all of what it saves would show
	}
	return append(append(rows, ""), keys...), always
}

const keysNoAlways = "[y] yes  [n] no"

// permKeys is the rows that name the keys, at most width wide, and whether one
// is "always".
func permKeys(e agent.PermissionEvent, width int) ([]string, bool) {
	if e.NoAlways() {
		return []string{keysNoAlways}, false
	}
	always := alwaysText(e.Asks)
	if line := "[y] yes  " + always + "  [n] no"; ansi.StringWidth(line) <= width {
		return []string{line}, true
	}
	return append([]string{keysNoAlways}, splitLines(ansi.Wrap(always, width, ""))...), true
}

// alwaysText says what "always" would remember: prefixes that are saved, and
// actions, which need no naming when there is only one.
func alwaysText(asks []permission.Request) string {
	var save, grant []string
	add := func(to *[]string, text string) {
		if text = printable(text); !slices.Contains(*to, text) {
			*to = append(*to, text)
		}
	}
	for _, q := range asks {
		for _, p := range q.Save {
			add(&save, p)
		}
		if q.Save == nil {
			add(&grant, q.Action)
		}
	}
	session := "this session: " + strings.Join(grant, ", ")
	switch {
	case len(save) == 0 && len(grant) == 1:
		return "[a] always this session"
	case len(save) == 0:
		return "[a] always " + session
	case len(grant) == 0:
		return "[a] always in this project: " + strings.Join(save, ", ")
	}
	return "[a] always in this project: " + strings.Join(save, ", ") + "; " + session
}

// printable replaces what could hide or move text on the terminal, line breaks
// included, with spaces.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if !unicode.IsGraphic(r) {
			return ' '
		}
		return r
	}, s)
}

// hardwrap splits s into lines of at most width columns, keeping all of it.
func hardwrap(s string, width int) []string { return splitLines(ansi.Hardwrap(s, width, true)) }

// truncate cuts s to width columns.
func truncate(s string, width int) string { return ansi.Truncate(s, width, "…") }

// stylePermBox frames a permission or question box; built in rebuildStyles.
var stylePermBox lipgloss.Style

// openPermission queues the main agent's request.
func (a *app) openPermission(ev agent.PermissionEvent) { a.queuePerm(&permDialog{ev: ev}) }

// queuePerm shows p, or queues it behind the request that shows.
func (a *app) queuePerm(p *permDialog) {
	if a.perm != nil {
		a.permQ = append(a.permQ, p)
		return
	}
	a.showPerm(p)
}

// showPerm shows p and makes room for it.
func (a *app) showPerm(p *permDialog) {
	// Someone is waiting: close anything else that would hide the box.
	a.menu, a.mcpv, a.cfgv, a.skv, a.pmv, a.stv, a.updv = nil, nil, nil, nil, nil, nil, nil
	a.slashOff, a.atOff = a.input.Value(), a.input.Value()
	a.exitArmed = false
	p.armed = a.typingIdle()
	a.perm = p
	a.layout()
}

// nextPerm shows the oldest queued request that is not stale; stale ones
// are answered no.
func (a *app) nextPerm() {
	a.perm = nil
	for len(a.permQ) > 0 {
		p := a.permQ[0]
		a.permQ = a.permQ[1:]
		if a.stale(p) {
			p.deny()
			continue
		}
		a.showPerm(p)
		return
	}
	a.layout()
}

// dropStale answers no to every request whose sub-agent stopped, the one
// showing included.
func (a *app) dropStale() {
	kept := a.permQ[:0]
	for _, p := range a.permQ {
		if a.stale(p) {
			p.deny()
		} else {
			kept = append(kept, p)
		}
	}
	a.permQ = kept
	if a.perm != nil && a.stale(a.perm) {
		a.perm.deny()
		a.nextPerm()
	}
}

// parentPermPending reports whether a main-agent request shows or waits
// in the queue.
func (a *app) parentPermPending() bool {
	isParent := func(p *permDialog) bool { return p != nil && p.sub == "" && p.load == nil }
	if isParent(a.perm) {
		return true
	}
	for _, p := range a.permQ {
		if isParent(p) {
			return true
		}
	}
	return false
}

// dropParentPerms answers no to main-agent requests left when its turn
// ended; nobody waits for them.
func (a *app) dropParentPerms() {
	kept := a.permQ[:0]
	for _, p := range a.permQ {
		if p.sub == "" && p.load == nil {
			p.deny()
		} else {
			kept = append(kept, p)
		}
	}
	a.permQ = kept
	if p := a.perm; p != nil && p.sub == "" && p.load == nil {
		p.deny()
		a.nextPerm()
	}
}

// answerPermission replies to the open request and shows the next one. An
// answer to the main agent resumes reading its events. An "always" that can't
// be saved allows this call only.
func (a *app) answerPermission(allow, always bool) tea.Cmd {
	p := a.perm
	e := p.ev
	if p.load != nil {
		p.load.Reply <- allow
	} else {
		if always {
			if err := a.remember(p); err != nil {
				a.note("✗ not saved, allowed once: " + oneLine(err.Error()))
			}
		}
		e.Reply <- allow
	}
	a.nextPerm()
	if p.sub != "" || p.load != nil {
		return nil
	}
	return a.wait(a.events)
}

// remember records "always" for all of p's asks.
func (a *app) remember(p *permDialog) error {
	switch {
	case p.sub != "" && a.deps.Runner != nil:
		return a.deps.Runner.Always(p.sub, p.ev.Asks)
	case p.sub == "" && a.deps.Agent != nil:
		return a.deps.Agent.Rules.Always(p.ev.Asks)
	}
	return nil
}

func (a *app) onPermissionKey(m tea.KeyMsg) (tea.Model, tea.Cmd) {
	if a.perm.q != nil {
		return a.onQuestionKey(m)
	}
	switch m.String() {
	case "y":
		return a, a.answerPermission(true, false)
	case "a":
		if _, always := a.permRows(); !always {
			return a, nil // y/n only
		}
		return a, a.answerPermission(true, true)
	case "n", "esc":
		return a, a.answerPermission(false, false)
	case "ctrl+c":
		if a.perm.sub == "" && a.perm.load == nil {
			a.cancelled, a.stopped = true, true
			if a.cancel != nil {
				a.cancel()
			}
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
			items = append(items, pickItem{ref: pid + "/" + n, provider: pname, modelID: p.Models[n].ModelID, supported: p.Supported})
		}
	}
	w, h := a.dialogSize()
	a.dlg = newListDialog(dlgModels, "Select model", items, w, h)
}

// openSessions shows this directory's sessions, or a notice when busy.
func (a *app) openSessions() {
	if a.restorationBusy() {
		return
	}
	if a.running {
		a.note("busy: wait for the turn to finish before resuming a session")
		return
	}
	if a.deps.Agent == nil || a.subsBusy() {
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
	a.dlg = newListDialog(dlgSessions, "Sessions · ctrl+d delete", items, w, h)
}

// mcpChanged follows a change of MCP servers: between turns the context
// estimate is redone (the server's usage replaces it after a request).
func (a *app) mcpChanged() {
	if !a.running {
		a.usage = a.estimateUsage()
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
	defer a.syncThemePreview()
	if target := a.dlg.stopTarget; target != nil {
		switch m.String() {
		case "esc", "n", "ctrl+c":
			a.dlg.stopTarget = nil
		case "y":
			a.dlg.stopTarget = nil
			if jobs := a.jobs(); jobs != nil {
				if err := jobs.Stop(target.Session, target.ID); err != nil {
					a.note("✗ " + err.Error())
				}
			}
			a.refreshShells()
		}
		return a, nil
	}
	if target := a.dlg.deleteTarget; target != nil {
		switch m.String() {
		case "esc", "n", "ctrl+c":
			a.dlg.deleteTarget = nil
		case "y":
			a.dlg.deleteTarget = nil
			ag := a.deps.Agent
			if a.running || a.restorationBusy() || a.subsBusy() {
				return a, nil
			}
			if ag.Session != nil && ag.Session.Metadata().ID == target.ID {
				a.newSession()
				if ag.Session.Metadata().ID == target.ID {
					return a, nil
				}
			}
			if err := a.deps.Store.DeleteTree(ag.Dir, target.ID); err != nil {
				a.note("✗ " + err.Error())
			}
			a.openSessions()
		}
		return a, nil
	}
	d := a.dlg
	l := &d.list
	switch m.String() {
	case "ctrl+c":
		a.closeList()
		return a, nil
	case "esc":
		// A typed filter is cleared first; only then does esc close.
		if d.filter == "" {
			a.closeList()
			return a, nil
		}
		d.filter = ""
		d.refilter()
	case "enter":
		if len(l.Items()) > 0 {
			return a.chooseListItem()
		}
	case "ctrl+d":
		if selected, ok := l.SelectedItem().(sessionItem); ok {
			d.deleteTarget = &selected.meta
		}
	case "up", "ctrl+p":
		l.CursorUp()
	case "down", "ctrl+n":
		l.CursorDown()
	case "pgup", "pgdown", "home", "end":
		var cmd tea.Cmd
		*l, cmd = l.Update(m)
		return a, cmd
	default:
		d.typed(m)
	}
	return a, nil
}

// closeList closes the list dialog; a default-model pick returns to /config.
func (a *app) closeList() {
	if a.dlg.kind == dlgThemes {
		a.cancelThemes()
	}
	a.dlg = nil
	if a.pickDefault {
		a.pickDefault = false
		a.openConfig()
	}
}

func (a *app) chooseListItem() (tea.Model, tea.Cmd) {
	switch v := a.dlg.list.SelectedItem().(type) {
	case themeItem:
		a.chooseTheme(v.name)
	case messageItem:
		if a.dlg.kind == dlgFork {
			a.dlg = nil
			text := ""
			for _, row := range a.deps.Agent.Session.History() {
				if row.N == v.index {
					text = row.Message.Content
					break
				}
			}
			fork, err := a.deps.Store.Fork(a.deps.Agent.Session, v.index)
			if err != nil {
				a.note(err.Error())
			} else {
				a.resume(fork.Metadata().ID)
				if a.deps.Agent.Session.Metadata().ID == fork.Metadata().ID {
					a.input.SetValue(text)
				}
			}
			return a, nil
		}
		a.dlg = nil
		a.chat.sel = v.index + 1
		a.follow = false
		a.refresh()
		a.view.SetYOffset(a.chat.cursorLine)
	case pickItem:
		if !v.supported {
			return a, nil
		}
		a.dlg = nil
		cmd := a.switchModel(v.ref)
		if a.pickDefault {
			a.chooseDefault(v.ref)
		}
		return a, cmd
	case sessionItem:
		a.dlg = nil
		a.resume(v.meta.ID)
	case shellItem:
		if v.info.Running {
			info := v.info
			a.dlg.stopTarget = &info
		} else {
			a.dlg = nil
			a.note(fmt.Sprintf("shell %s %s after %s: %s", v.info.ID, v.info.State, fmtElapsed(v.info.Elapsed), v.info.Path))
		}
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
		ag.Provider = a.deps.Usage.Wrap(provider.NewModelClient(p.BaseURL, p.APIKey, nil, m.RefusesImages), a.deps.Config.BaseRef(ref), ag.UsageMeta("main"))
		ag.Model = m.ModelID
		ag.Window = a.windows.For(a.deps.Config, ref)
	}
	a.modelRef = ref
	a.deps.Window = m.Context
	return a.windowCmd(ref, m, p)
}

// windowCmd looks the window up over HTTP, unless the config already has it;
// the answer is cached, so the agent's compaction reads it too.
func (a *app) windowCmd(ref string, m config.Model, p config.Provider) tea.Cmd {
	if m.Context > 0 {
		return nil
	}
	w := a.windows
	return func() tea.Msg { return windowMsg{ref: ref, n: w.Lookup(ref, m, p.BaseURL, p.APIKey)} }
}

// resume loads a stored session into the agent and rebuilds the chat.
func (a *app) resume(id string) {
	if a.restorationBusy() {
		return
	}
	if a.subsBusy() {
		return
	}
	sess, err := a.deps.Store.TryOpen(id)
	if err != nil {
		a.note("✗ " + err.Error())
		return
	}
	a.leaveSession()
	a.deps.Agent.Session = sess
	a.showSession()
	a.pendingNote()
	a.undoInputs = nil
	a.refresh()
}

// syncTitle copies the session title for the sidebar.
func (a *app) syncTitle() {
	if ag := a.deps.Agent; ag != nil && ag.Session != nil {
		a.sessionTitle = ag.Session.Metadata().Title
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
	h := ag.Session.History()
	a.chat.reset(itemsFromHistory(h))
	a.otherReq = 0
	for _, it := range h {
		if it.Compaction != nil {
			a.otherReq += it.Compaction.Request
		}
	}
	a.usage = a.estimateUsage()
	a.follow = true
}

// estimateUsage measures the system prompt, the instructions loaded last,
// the tool definitions and history locally, so the meter shows the fixed
// cost before any request is made.
func (a *app) estimateUsage() tokens.Breakdown {
	ag := a.deps.Agent
	if ag == nil || ag.Tools == nil {
		return tokens.Breakdown{}
	}
	var msgs []provider.Message
	if ag.Session != nil {
		msgs = ag.Session.View()
	}
	reg := ag.Registry() // one registry for both, so defs and sources agree
	return tokens.Measure(ag.SystemText(""), ag.LastInstructions(), ag.DefsOf(reg), reg.Source, msgs, 0)
}

// itemsFromMessages rebuilds transcript items. Tool results become collapsed
// rows titled with the tool name; diffs are not stored, so none are shown.
func itemsFromMessages(msgs []provider.Message) []*item {
	var b itemBuilder
	for _, m := range msgs {
		b.add(m)
	}
	return b.out
}

// itemsFromHistory is itemsFromMessages for a session's History: a
// compaction is one dim note.
func itemsFromHistory(h []session.Item) []*item {
	var b itemBuilder
	for _, it := range h {
		if c := it.Compaction; c != nil {
			label := "compacted"
			if c.Before > 0 || c.After > 0 {
				label = tokens.CompactLabel(c.Before, c.After, c.Estimated)
			}
			b.out = append(b.out, &item{kind: itemCompact, text: label, summary: c.Summary})
			continue
		}
		b.add(it.Message)
	}
	return b.out
}

type itemBuilder struct {
	names map[string]string
	args  map[string]string
	out   []*item
}

func (b *itemBuilder) add(m provider.Message) {
	if b.names == nil {
		b.names, b.args = map[string]string{}, map[string]string{}
	}
	switch m.Role {
	case provider.User:
		if reason, ok := compact.StallReason(m.Content); ok {
			// The harness's note after a stalled turn, not typed.
			b.out = append(b.out, &item{kind: itemNote, text: stallLabel(reason)})
			return
		}
		if line, ok := backgroundShell(m.Content); ok {
			// A background job's notice handed to the model, not typed.
			b.out = append(b.out, &item{kind: itemNote, text: line})
			return
		}
		if name, ok := backgroundResult(m.Content); ok {
			// A sub-agent's result handed to the model, not typed.
			b.out = append(b.out, &item{kind: itemNote, text: "◆ " + name + " result"})
			return
		}
		b.out = append(b.out, &item{kind: itemUser, text: m.Content})
	case provider.Assistant:
		for _, c := range m.ToolCalls {
			b.names[c.ID], b.args[c.ID] = c.Name, c.Args
		}
		if strings.TrimSpace(m.Content) != "" {
			b.out = append(b.out, &item{kind: itemAssistant, text: m.Content, final: true})
		}
	case provider.ToolRole:
		name := b.names[m.ToolCallID]
		if name == "" {
			name = "tool"
		}
		b.out = append(b.out, &item{kind: itemTool, id: m.ToolCallID, name: name, args: b.args[m.ToolCallID], output: m.Content})
	}
}

// backgroundResult reports whether a stored user message is a sub-agent's
// <background-result>, and the agent's name.
func backgroundResult(content string) (string, bool) {
	const prefix = `<background-result agent="`
	if !strings.HasPrefix(content, prefix) {
		return "", false
	}
	name, _, ok := strings.Cut(content[len(prefix):], `"`)
	return name, ok
}

// backgroundShell reports whether a stored user message is a background
// shell job's notice, and its first line.
func backgroundShell(content string) (string, bool) {
	rest, ok := strings.CutPrefix(content, `<background-result shell="`)
	if !ok {
		return "", false
	}
	_, rest, ok = strings.Cut(rest, `">`)
	if !ok {
		return "", false
	}
	line, _, _ := strings.Cut(rest, "\n")
	return strings.TrimSuffix(line, "</background-result>"), true
}

// isHarnessMessage reports whether a stored user message was written by the
// harness (a report or a stall note) and not typed.
func isHarnessMessage(content string) bool {
	_, stall := compact.StallReason(content)
	return stall || strings.HasPrefix(content, "<background-result")
}
