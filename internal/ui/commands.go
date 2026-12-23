package ui

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	osc52 "github.com/aymanbagabas/go-osc52/v2"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/fewmysteriessolved/springcode/internal/lsp"
)

// command is one entry of the slash list and the ctrl+p menu. Adding a
// command means adding one entry to commandList.
type command struct {
	Name    string
	Aliases []string
	Desc    string
	Key     string // key hint, shown in the menu; "" when none
	Run     func(a *app) tea.Cmd
	// RunArgs runs the argument form "/name <args>" (the text after the name).
	// When set and the input has a space it takes precedence over Run.
	RunArgs func(a *app, args string) tea.Cmd
}

const (
	modeBuild = "BUILD"
	modePlan  = "PLAN"

	maxSlashRows = 8
	exitWindow   = 2 * time.Second
)

// exitTimeoutMsg clears the "press ctrl+c again" hint.
type exitTimeoutMsg struct{ seq int }

// commandList returns the commands in display order. It is a function, not a
// variable, because /help reads it.
func commandList() []command {
	return []command{
		{Name: "fork", Desc: "fork through a user message", Run: (*app).openFork},
		{Name: "timeline", Desc: "jump to a chat message", Run: func(a *app) tea.Cmd { return a.openMessages("") }},
		{Name: "find", Desc: "search chat messages: /find [text]", Run: func(a *app) tea.Cmd { return a.openMessages("") }, RunArgs: (*app).openMessages},
		{Name: "export", Desc: "export the session: /export md|json [clipboard|path]", Run: func(a *app) tea.Cmd { return a.exportSession("") }, RunArgs: (*app).exportSession},
		{Name: "queue", Desc: "hold until turn ends", Run: func(a *app) tea.Cmd { return a.queueArgs("") }, RunArgs: (*app).queueArgs},
		{Name: "queued", Desc: "edit or remove waiting messages", Run: func(a *app) tea.Cmd { return a.manageQueue("") }, RunArgs: (*app).manageQueue},
		{Name: "editor", Desc: "edit the draft in VISUAL or EDITOR", Run: (*app).editDraft},
		{Name: "model", Aliases: []string{"models"}, Desc: "switch model", Key: "ctrl+o",
			Run: func(a *app) tea.Cmd { a.openPicker(); return nil }},
		{Name: "effort", Desc: "reasoning effort: /effort low|medium|high|off",
			Run: func(a *app) tea.Cmd { return a.setEffort("") }, RunArgs: (*app).setEffort},
		{Name: "sessions", Desc: "resume a session", Key: "ctrl+s",
			Run: func(a *app) tea.Cmd { a.openSessions(); return nil }},
		{Name: "rename", Desc: "rename the current session: /rename <title>",
			Run: func(a *app) tea.Cmd { a.note("usage: /rename <title>"); return nil }, RunArgs: (*app).renameSession},
		{Name: "mcp", Desc: "MCP servers",
			Run: func(a *app) tea.Cmd { a.openMCP(); return nil }},
		{Name: "config", Desc: "settings",
			Run: func(a *app) tea.Cmd { a.openConfig(); return nil }},
		{Name: "new", Desc: "start a new session", Run: (*app).newSession},
		{Name: "compact", Desc: "summarize the conversation to free context", Run: (*app).compactCmd},
		{Name: "undo", Desc: "take back the last message and its file changes", Run: (*app).undoCmd},
		{Name: "redo", Desc: "bring it back", Run: (*app).redoCmd},
		{Name: "plan", Desc: "plan mode: no file changes",
			Run: func(a *app) tea.Cmd { return a.setMode(modePlan) }},
		{Name: "build", Desc: "build mode: full tools",
			Run: func(a *app) tea.Cmd { return a.setMode(modeBuild) }},
		{Name: "auto", Desc: "only your ask rules and .env files ask", Key: "shift+tab",
			Run: func(a *app) tea.Cmd { return a.setManual(false) }},
		{Name: "manual", Desc: "ask before edits, commands and MCP tools", Key: "shift+tab",
			Run: func(a *app) tea.Cmd { return a.setManual(true) }},
		{Name: "sidebar", Desc: "toggle the sidebar",
			Run: func(a *app) tea.Cmd { a.sidebarHidden = !a.sidebarHidden; a.layout(); return nil }},
		{Name: "statusbar", Desc: "toggle the status bar",
			Run: func(a *app) tea.Cmd { a.statusbarOff = !a.statusbarOff; a.layout(); return nil }},
		{Name: "statusline", Desc: "configure the bottom bar (e.g. /statusline show current path)",
			Run:     (*app).statusLine,
			RunArgs: func(a *app, args string) tea.Cmd { return a.statusLineArgs(args) }},
		{Name: "permissions", Desc: "saved always answers",
			Run: func(a *app) tea.Cmd { a.openPermissions(); return nil }},
		{Name: "stats", Aliases: []string{"usage"}, Desc: "usage statistics", Run: (*app).openStats},
		{Name: "shells", Desc: "background shell jobs: list and stop", Run: (*app).openShells},
		{Name: "skills", Desc: "turn skills on or off",
			Run: func(a *app) tea.Cmd { a.openSkills(); return nil }},
		{Name: "themes", Aliases: []string{"theme"}, Desc: "switch colour theme", Run: func(a *app) tea.Cmd { a.openThemes(); return nil }},
		{Name: "copy", Desc: "copy the last answer", Run: (*app).copyLast},
		{Name: "expand", Desc: "open all thinking and tool groups", Key: "alt+↑↓ enter", Run: func(a *app) tea.Cmd { a.chat.SetOpen(true); a.refresh(); return nil }},
		{Name: "collapse", Desc: "close them", Run: func(a *app) tea.Cmd { a.chat.SetOpen(false); a.refresh(); return nil }},
		{Name: "update", Desc: "check for a newer springcode release", Run: (*app).updateCmd},
		{Name: "help", Desc: "show keys and commands", Run: func(a *app) tea.Cmd { a.note(helpText()); return nil }},
		{Name: "exit", Aliases: []string{"quit"}, Desc: "quit springcode", Key: "ctrl+c", Run: (*app).quit},
	}
}

// matchCommands returns the commands whose name or alias starts with q
// (case-insensitive), in registry order.
func matchCommands(q string) []command {
	q = strings.ToLower(q)
	var out []command
	for _, c := range commandList() {
		names := append([]string{c.Name}, c.Aliases...)
		for _, n := range names {
			if strings.HasPrefix(n, q) {
				out = append(out, c)
				break
			}
		}
	}
	return out
}

// runSlashArgs runs the argument form of a slash command: text is "/name args"
// (or just "/name"). It reports whether it handled the input. A known command
// with no trailing text runs its plain Run; one with trailing text runs its
// RunArgs when it has one, otherwise it is not handled so the caller can send
// it to the agent as an ordinary message. Unknown commands are never handled.
func (a *app) runSlashArgs(text string) (tea.Cmd, bool) {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "/") {
		return nil, false
	}
	name := text[1:]
	args := ""
	if i := strings.IndexAny(name, " \t"); i >= 0 {
		args = name[i+1:]
		name = name[:i]
	}
	for _, c := range commandList() {
		names := append([]string{c.Name}, c.Aliases...)
		matched := false
		for _, n := range names {
			if strings.EqualFold(n, name) {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		switch {
		case args == "":
			return c.Run(a), true
		case c.RunArgs != nil:
			return c.RunArgs(a, args), true
		default:
			return nil, false // known command + text it does not take: send as a message
		}
	}
	return nil, false
}

func helpText() string {
	var b strings.Builder
	b.WriteString("keys: enter send · alt+enter newline · tab mode · esc stop turn · ctrl+p commands · ctrl+o model · ctrl+s sessions · ctrl+c stop / quit (twice)\nchat: drag to select and copy · click a row to open it · type in a list to filter it\nagents: tab cycles build, plan and primary agents · @name <task> runs a sub-agent · esc when idle stops the ones the model started\napproval: shift+tab auto/manual, also while a turn runs\ncommands:")
	for _, c := range commandList() {
		b.WriteString("\n  /" + c.Name + "  " + c.Desc)
		if c.Name == "undo" {
			b.WriteString("\n    not restored: ignored files, files outside the project, effects of commands elsewhere, nested repositories")
		}
	}
	return b.String()
}

func (a *app) quit() tea.Cmd {
	a.quitOnce.Do(func() { close(a.quitCh) })
	if a.cancel != nil {
		a.cancel()
	}
	r, ul, jobs := a.deps.Runner, a.deps.Usage, a.jobs()
	var lspm *lsp.Manager
	if a.deps.Agent != nil {
		lspm = a.deps.Agent.LSP
	}
	if r == nil && ul == nil && jobs == nil && lspm == nil {
		return tea.Quit
	}
	// Close cancels every sub-agent and waits for it: off the loop, and
	// not forever if a tool ignores its cancellation. Then the usage of
	// the requests that were cut off is written.
	return func() tea.Msg {
		if r != nil {
			r.CloseWithin(QuitWait)
		}
		if jobs != nil {
			// SIGTERM, SIGKILL after 3 s: no background job outlives us.
			jobs.StopAll()
			jobs.Cleanup()
		}
		lspm.Stop() // shutdown and exit, kill after 2 s; nil-safe
		ul.Flush(UsageFlushWait)
		return tea.QuitMsg{}
	}
}

// UsageFlushWait bounds how long quitting waits for the usage log.
const UsageFlushWait = 500 * time.Millisecond

// QuitWait bounds how long quitting waits for the sub-agents to stop.
const QuitWait = 3 * time.Second

// newSession starts a fresh session in the same directory.
func (a *app) restorationBusy() bool {
	if a.restoring {
		a.note("busy: restoring files")
		return true
	}
	return false
}

// maxClipboardExport is the most /export sends to the clipboard in one OSC 52
// sequence; terminals drop larger ones.
const maxClipboardExport = 100_000

func (a *app) exportSession(args string) tea.Cmd {
	if a.deps.Agent == nil || a.deps.Agent.Session == nil {
		a.note("no current session")
		return nil
	}
	format, dest, _ := strings.Cut(strings.TrimSpace(args), " ")
	history := a.deps.Agent.Session.History()
	var text string
	switch strings.ToLower(format) {
	case "md", "markdown":
		var b strings.Builder
		for _, row := range history {
			if row.Compaction != nil {
				fmt.Fprintf(&b, "## Summary\n\n%s\n\n", row.Compaction.Summary)
				continue
			}
			fmt.Fprintf(&b, "## %s\n\n%s\n\n", row.Message.Role, row.Message.Content)
		}
		text = b.String()
	case "json":
		data, err := json.MarshalIndent(history, "", "  ")
		if err != nil {
			a.note(err.Error())
			return nil
		}
		text = string(data) + "\n"
	default:
		a.note("usage: /export md|json [clipboard|new file path]")
		return nil
	}
	dest = strings.TrimSpace(dest)
	if dest == "" || dest == "clipboard" {
		if len(text) > maxClipboardExport {
			a.note(fmt.Sprintf("session is too large to copy (%d KB; terminals drop clipboard data over %d KB): /export %s <new file path> writes a file", len(text)/1000, maxClipboardExport/1000, strings.ToLower(format)))
			return nil
		}
		writeOSC52(text)
		a.note("copied session")
		return nil
	}
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		a.note(err.Error())
		return nil
	}
	_, writeErr := f.WriteString(text)
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		os.Remove(dest)
		a.note("could not finish writing " + dest)
		return nil
	}
	a.note("exported to " + dest)
	return nil
}

func (a *app) renameSession(title string) tea.Cmd {
	ag := a.deps.Agent
	if ag == nil || ag.Session == nil {
		a.note("no current session")
		return nil
	}
	title = strings.TrimSpace(title)
	if title == "" {
		a.note("usage: /rename <title>")
		return nil
	}
	if err := ag.Session.SetTitle(title); err != nil {
		a.note("✗ " + err.Error())
		return nil
	}
	a.syncTitle()
	a.refresh()
	return nil
}

func (a *app) newSession() tea.Cmd {
	if a.restorationBusy() {
		return nil
	}
	if a.running {
		a.note("busy: wait for the turn to finish before starting a new session")
		return nil
	}
	ag := a.deps.Agent
	if ag == nil || a.subsBusy() {
		return nil
	}
	sess, err := a.deps.Store.New(ag.Dir, a.modelRef)
	if err != nil {
		a.note("✗ " + err.Error())
		return nil
	}
	a.leaveSession()
	ag.Session = sess
	a.undoInputs = nil
	a.showSession()
	a.refresh()
	return nil
}

// writeOSC52 sends the clipboard escape to the terminal; tests replace it.
var writeOSC52 = func(text string) {
	seq := osc52.New(text)
	if os.Getenv("TMUX") != "" {
		seq = seq.Tmux()
	}
	_, _ = seq.WriteTo(os.Stderr)
}

func (a *app) copyLast() tea.Cmd {
	for i := len(a.chat.items) - 1; i >= 0; i-- {
		if it := a.chat.items[i]; it.kind == itemAssistant && strings.TrimSpace(it.text) != "" {
			writeOSC52(it.text)
			a.note("copied")
			return nil
		}
	}
	a.note("nothing to copy")
	return nil
}

// setMode switches BUILD, PLAN or a primary agent. While a turn runs the
// agent keeps its mode; applyMode hands the new one over when the turn ends.
func (a *app) setMode(mode string) tea.Cmd {
	if a.mode == mode {
		return nil
	}
	a.mode = mode
	if a.running {
		a.note("mode: " + strings.ToUpper(mode) + " (from next message)")
		return nil
	}
	return a.applyMode()
}

// applyMode sets the agent up for the mode and re-estimates the usage when
// it changed: plan mode, or a primary agent's prompt, tools, permissions
// and model.
func (a *app) applyMode() tea.Cmd {
	ag := a.deps.Agent
	if ag == nil || (a.applied == a.mode && ag.Plan == (a.mode == modePlan)) {
		return nil
	}
	var cmd tea.Cmd
	if a.applied != a.mode {
		if a.entered {
			a.leaveAgent()
		}
		if d, is := a.modeDef(a.mode); is {
			cmd = a.enterAgent(d)
		}
		a.applied = a.mode
	}
	ag.Plan = a.mode == modePlan
	a.usage = a.estimateUsage()
	return cmd
}

// toggleMode is Tab: BUILD → PLAN → each primary agent → BUILD.
func (a *app) toggleMode() tea.Cmd {
	modes := a.modes()
	next := modes[0]
	for i, m := range modes {
		if m == a.mode {
			next = modes[(i+1)%len(modes)]
		}
	}
	return a.setMode(next)
}

// slashQuery reports the text after "/" and whether the slash list is open.
func (a *app) slashQuery() (string, bool) {
	v := a.input.Value()
	// Under a prompt the list stays closed: keys typed there are text.
	if a.perm != nil || !strings.HasPrefix(v, "/") || strings.ContainsAny(v, " \t\n") || v == a.slashOff {
		return "", false
	}
	return v[1:], true
}

// slashCmds is the slash list's current matches.
func (a *app) slashCmds() ([]command, bool) {
	q, ok := a.slashQuery()
	if !ok {
		return nil, false
	}
	return matchCommands(q), true
}

func (a *app) slashSelected(cmds []command) int {
	return max(min(a.slashSel, len(cmds)-1), 0)
}

// slashView renders the list above the input; "" when closed or empty.
func (a *app) slashView() string {
	cmds, open := a.slashCmds()
	if !open || len(cmds) == 0 {
		return ""
	}
	sel := a.slashSelected(cmds)
	start := max(min(sel-maxSlashRows+1, len(cmds)-maxSlashRows), 0)
	end := min(start+maxSlashRows, len(cmds))
	rows := make([]string, 0, end-start)
	for i := start; i < end; i++ {
		row := "/" + cmds[i].Name + "  " + cmds[i].Desc
		if i == sel {
			row = lipgloss.NewStyle().Foreground(colAccent).Bold(true).Render(row)
		} else {
			row = "/" + cmds[i].Name + "  " + styleDim.Render(cmds[i].Desc)
		}
		rows = append(rows, row)
	}
	return stylePermBox.Width(a.chatWidth() - stylePermBox.GetHorizontalBorderSize()).Render(strings.Join(rows, "\n"))
}

// onSlashKey handles keys while the slash list is open; handled is false for
// keys that go on to the input.
func (a *app) onSlashKey(m tea.KeyMsg, cmds []command) (tea.Cmd, bool) {
	sel := a.slashSelected(cmds)
	switch m.String() {
	case "up", "down":
		if len(cmds) > 0 {
			d := 1
			if m.String() == "up" {
				d = len(cmds) - 1
			}
			a.slashSel = (sel + d) % len(cmds)
		}
	case "tab":
		if len(cmds) > 0 {
			a.input.SetValue("/" + cmds[sel].Name)
			a.slashSel = 0
		}
	case "esc", "ctrl+c":
		a.slashOff = a.input.Value()
	case "enter":
		if len(cmds) == 0 {
			a.note("unknown command: " + strings.TrimSpace(a.input.Value()))
			a.input.Reset()
			break
		}
		a.input.Reset()
		a.slashSel = 0
		cmd := cmds[sel].Run(a)
		a.layout()
		return cmd, true
	default:
		return nil, false
	}
	a.layout()
	return nil, true
}

// cmdMenu is the ctrl+p menu.
type cmdMenu struct {
	filter string
	sel    int
}

func (a *app) menuCmds() []command { return matchCommands(a.menu.filter) }

func (a *app) onMenuKey(m tea.KeyMsg) (tea.Model, tea.Cmd) {
	cmds := a.menuCmds()
	n := len(cmds)
	switch m.String() {
	case "esc", "ctrl+c", "ctrl+p":
		a.menu = nil
	case "up":
		if n > 0 {
			a.menu.sel = (a.menu.sel + n - 1) % n
		}
	case "down":
		if n > 0 {
			a.menu.sel = (a.menu.sel + 1) % n
		}
	case "enter":
		if n == 0 {
			return a, nil
		}
		c := cmds[max(min(a.menu.sel, n-1), 0)]
		a.menu = nil
		cmd := c.Run(a)
		a.layout()
		return a, cmd
	case "backspace":
		if r := []rune(a.menu.filter); len(r) > 0 {
			a.menu.filter = string(r[:len(r)-1])
			a.menu.sel = 0
		}
	default:
		if m.Type == tea.KeyRunes || m.Type == tea.KeySpace {
			a.menu.filter += strings.TrimSpace(string(m.Runes))
			a.menu.sel = 0
		}
	}
	return a, nil
}

func (a *app) menuView() string {
	cmds := a.menuCmds()
	w, _ := a.dialogSize()
	inner := w
	nameW := 0
	for _, c := range commandList() {
		nameW = max(nameW, len(c.Name))
	}
	sel := max(min(a.menu.sel, len(cmds)-1), 0)
	rows := []string{styleDim.Render("> ") + a.menu.filter + styleDim.Render("▏"), ""}
	for i, c := range cmds {
		left := fmt.Sprintf("%-*s  %s", nameW, c.Name, c.Desc)
		pad := max(inner-lipgloss.Width(left)-lipgloss.Width(c.Key), 1)
		var row string
		if i == sel {
			row = lipgloss.NewStyle().Foreground(colAccent).Bold(true).Render(left) + strings.Repeat(" ", pad) + styleDim.Render(c.Key)
		} else {
			row = left + strings.Repeat(" ", pad) + styleDim.Render(c.Key)
		}
		rows = append(rows, row)
	}
	if len(cmds) == 0 {
		rows = append(rows, styleDim.Render("no matching command"))
	}
	return styleDialog.Width(inner + 6).Render(strings.Join(rows, "\n"))
}

// setEffort sets the reasoning effort sent with the main agent's requests
// for this session; "" shows it, "off" stops sending it. Any value passes,
// as servers name their levels differently (minimal, xhigh, ...).
func (a *app) setEffort(args string) tea.Cmd {
	ag := a.deps.Agent
	if ag == nil {
		return nil
	}
	v := strings.ToLower(strings.TrimSpace(args))
	switch {
	case v == "":
		cur := ag.Effort
		if cur == "" {
			cur = "off (model default)"
		}
		a.note("effort: " + cur + "  (/effort low|medium|high|off)")
		return nil
	case a.running:
		a.note("busy: wait for the turn to finish before changing effort")
		return nil
	case v == "off" || v == "none" || v == "default":
		ag.Effort = ""
	case strings.ContainsAny(v, " \t#/"):
		a.note("usage: /effort low|medium|high|off")
		return nil
	default:
		ag.Effort = v
	}
	if ag.Effort == "" {
		a.note("effort: off")
	} else {
		a.note("effort: " + ag.Effort)
	}
	a.refresh()
	return nil
}
