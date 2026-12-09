package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/agents"
	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/project"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/tokens"
	"github.com/fewmysteriessolved/springcode/internal/tool"
	"github.com/fewmysteriessolved/springcode/internal/ui/panel"
)

// ---- the load prompt ----

// LoadAsk asks the user whether to load a model ("load MODEL on PROVIDER?
// y/n"). It waits in the same queue as permission requests. Ctx belongs to
// the sub-agent that asks: once it ends, the prompt is dropped unanswered.
type LoadAsk struct {
	Model, Provider string
	Reply           chan<- bool // buffered: answering never blocks
	Ctx             context.Context
}

// ErrNotLoaded fails a sub-agent whose model the user declined to load.
var ErrNotLoaded = errors.New("model not loaded")

// AskLoad returns a function that asks through ch (Deps.LoadAsks) and
// waits: nil on y, ErrNotLoaded on n, ctx's error if it ends first.
func AskLoad(ch chan<- LoadAsk) func(ctx context.Context, model, provider string) error {
	return func(ctx context.Context, model, prov string) error {
		reply := make(chan bool, 1)
		select {
		case ch <- LoadAsk{Model: model, Provider: prov, Reply: reply, Ctx: ctx}:
		case <-ctx.Done():
			return ctx.Err()
		}
		select {
		case ok := <-reply:
			if !ok {
				return ErrNotLoaded
			}
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// loadMsg carries one load prompt into the Bubble Tea loop.
type loadMsg struct{ ask LoadAsk }

// waitLoad reads the next load prompt; nil when there is no channel.
func (a *app) waitLoad() tea.Cmd {
	ch := a.deps.LoadAsks
	if ch == nil {
		return nil
	}
	return func() tea.Msg { return loadMsg{ask: <-ch} }
}

// ---- sub-agent rows ----

// subMsg carries one sub-agent event into the Bubble Tea loop.
type subMsg struct{ ev agent.SubEvent }

// subAgent is one sub-agent of the session: its row and its transcript.
type subAgent struct {
	id, name, desc string
	model          string // provider/model ref, for the sidebar
	state          string
	err            error
	fromModel      bool   // launched by the main model (not with @)
	step           int    // the undo step of the session it belongs to; 0 none
	callID         string // the parent's subagent tool call that launched it
	calls, tokens  int
	compacting     bool // writing a summary of its conversation
	started, ended time.Time
	chat           chat
}

func (s *subAgent) finished() bool {
	return s.state == agent.StateDone || s.state == agent.StateFailed || s.state == agent.StateCancelled
}

// working is running or waiting for its model: what the status count shows.
func (s *subAgent) working() bool {
	return s.state == agent.StateRunning || s.state == agent.StateWaiting
}

const stateCompacting = "compacting…"

// stateText is the state, or the countdown while a failed request waits to
// be sent again.
func (s *subAgent) stateText(now time.Time) string {
	if s.working() && s.chat.retry != nil {
		return s.chat.retry.text(now)
	}
	if s.compacting && !s.finished() {
		return stateCompacting
	}
	if s.state == agent.StateFailed && s.err != nil {
		return "failed: " + oneLine(s.err.Error())
	}
	return s.state
}

func (s *subAgent) duration(now time.Time) time.Duration {
	switch {
	case s.started.IsZero():
		return 0
	case !s.ended.IsZero():
		return s.ended.Sub(s.started)
	}
	return now.Sub(s.started)
}

// fmtAge is "12s", "1m05s" or "1h02m".
func fmtAge(d time.Duration) string {
	d = d.Round(time.Second)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
}

// rowParts are the row's segments after the name: description, calls,
// tokens, duration (the state follows them).
func (s *subAgent) rowParts(now time.Time) []string {
	var parts []string
	if s.desc != "" {
		parts = append(parts, s.desc)
	}
	calls := itoa(s.calls) + " calls"
	if s.calls == 1 {
		calls = "1 call"
	}
	return append(parts, calls, tokens.Fmt(s.tokens)+" tok", fmtAge(s.duration(now)))
}

// renderAgent is "◆ muse · fix typo · 4 calls · 3.1k tok · 12s · done";
// open, the sub-agent's transcript follows, indented by 4.
func (c *chat) renderAgent(it *item, width int) string {
	s := it.sub
	state := s.stateText(c.clock())
	switch {
	case s.state == agent.StateFailed:
		state = styleErr.Render(state)
	case s.working():
		state = styleDim.Render(state) + " " + styleDim.Render(c.frame)
	default:
		state = styleDim.Render(state)
	}
	row := "  " + styleDim.Render(marker(true, it.open)) + styleToolName.Render("◆ "+s.name) +
		styleDim.Render(" · "+strings.Join(s.rowParts(c.clock()), " · ")+" · ") + state
	row = truncate(row, max(width, 10))
	if !it.open {
		return row
	}
	s.chat.frame, s.chat.dir, s.chat.now, s.chat.toolOut = c.frame, c.dir, c.now, c.toolOut
	body := s.chat.View(max(width-4, 20))
	if body == "" {
		return row
	}
	lines := splitLines(body)
	for i, l := range lines {
		if l != "" {
			lines[i] = "    " + l
		}
	}
	return row + "\n" + joinLines(lines)
}

// waitSub reads the next sub-agent event; nil when there is no Runner or it
// has closed. It is always pending while the app runs, so the Runner's
// events never pile up.
func (a *app) waitSub() tea.Cmd {
	r := a.deps.Runner
	if r == nil {
		return nil
	}
	ch := r.Events()
	return func() tea.Msg {
		e, ok := <-ch
		if !ok {
			return nil
		}
		return subMsg{ev: e}
	}
}

// sub is the row of sub-agent id, created (and appended to the chat) on
// first sight. A row first seen through its events was launched by the
// main model; @ launches mark theirs.
func (a *app) sub(id, name string) *subAgent {
	if it, ok := a.subs[id]; ok {
		return it.sub
	}
	model := a.modelRef
	if d, ok := a.agentDef(name); ok && d.Model != "" {
		model = d.Model
	}
	s := &subAgent{id: id, name: name, model: model, state: agent.StateQueued, fromModel: true}
	s.chat.now = a.chat.now
	if ag := a.deps.Agent; ag != nil && ag.Session != nil {
		s.step = ag.Session.Step()
	}
	it := &item{kind: itemAgent, sub: s}
	if a.subs == nil {
		a.subs = map[string]*item{}
	}
	a.subs[id] = it
	a.subOrder = append(a.subOrder, s)
	a.chat.items = append(a.chat.items, it)
	return s
}

func (a *app) agentDef(name string) (agents.Def, bool) {
	for _, d := range a.deps.Agents {
		if d.Name == name {
			return d, true
		}
	}
	return agents.Def{}, false
}

func (a *app) onSub(e agent.SubEvent) (tea.Model, tea.Cmd) {
	cmds := []tea.Cmd{a.waitSub()}
	s := a.sub(e.ID, e.Agent)
	switch ev := e.Ev.(type) {
	case agent.SubStateEvent:
		s.state, s.err = ev.State, ev.Err
		s.chat.clearRetry()
		switch {
		case s.finished():
			s.ended = a.now()
			s.chat.waiting = false
			a.dropStale()
		case ev.State == agent.StateRunning:
			if s.started.IsZero() || !s.ended.IsZero() { // a follow-up run counts afresh
				s.started, s.ended = a.now(), time.Time{}
			}
			cmds = append(cmds, a.startSpin())
		default:
			cmds = append(cmds, a.startSpin())
		}
	case agent.SubDoneEvent:
		switch {
		case !ev.FromModel, a.stopped:
			// @ launches never start a turn, and after the user stopped
			// work the result waits for the next message.
		case a.running, a.queued, !a.trackerReady, a.restoring:
			a.autoPending = true // the turn's end (or the snapshot) starts it
		default:
			cmds = append(cmds, a.startTurn(""))
		}
	case agent.PermissionEvent:
		if s.finished() {
			ev.Reply <- false // a stale prompt: its sub-agent has stopped
			break
		}
		a.queuePerm(&permDialog{ev: ev, sub: e.ID, agent: e.Agent})
	case agent.ReasoningEvent, agent.ToolArgsEvent:
		s.chat.clearRetry()          // the next attempt is streaming
		return a, tea.Batch(cmds...) // nothing else shown
	case agent.ToolStartEvent:
		s.calls++
		s.chat.Apply(ev)
	case agent.UsageEvent:
		s.tokens = ev.Breakdown.Total + ev.CompletionTokens
		s.chat.Apply(ev)
	case agent.CompactEvent:
		s.compacting = ev.Running
		s.chat.Apply(ev)
	default:
		s.chat.Apply(ev)
	}
	a.refresh()
	return a, tea.Batch(cmds...)
}

// subagentArgs are the parent's subagent tool call arguments.
type subagentArgs struct {
	Agent       string `json:"agent"`
	Description string `json:"description"`
	Prompt      string `json:"prompt"`
	SessionID   string `json:"sessionID"`
}

// sessionIDOf finds the sub-agent ID in the subagent tool's result
// ("running (sessionID: ID)").
func sessionIDOf(out string) string {
	_, rest, ok := strings.Cut(out, "sessionID: ")
	if !ok {
		return ""
	}
	id, _, _ := strings.Cut(rest, ")")
	return strings.TrimSpace(id)
}

// mergeSubagentCall replaces the parent's finished subagent tool row with
// that sub-agent's row, so one launch shows once.
func (a *app) mergeSubagentCall(e agent.ToolEndEvent) {
	raw, ok := a.subCalls[e.ID]
	if !ok {
		return
	}
	delete(a.subCalls, e.ID)
	id := sessionIDOf(e.Result.Output)
	if e.Err != nil || id == "" {
		return // the tool row shows the error
	}
	var args subagentArgs
	_ = json.Unmarshal([]byte(raw), &args)
	name := args.Agent
	if it, ok := a.subs[id]; ok {
		name = it.sub.name
	}
	s := a.sub(id, name)
	s.fromModel = true
	s.callID = e.ID
	if args.Description != "" {
		s.desc = args.Description
	}
	if p := strings.TrimSpace(args.Prompt); p != "" {
		u := &item{kind: itemUser, text: p}
		if args.SessionID == "" { // the task comes first, whatever streamed already
			s.chat.items = append([]*item{u}, s.chat.items...)
		} else {
			s.chat.items = append(s.chat.items, u)
		}
	}
	a.chat.placeAgent(e.ID, a.subs[id])
}

// ---- @ launches ----

// atDefs are the sub-agents offered for @: not hidden.
func (a *app) atDefs() []agents.Def {
	if a.deps.Runner == nil {
		return nil
	}
	var out []agents.Def
	for _, d := range a.deps.Runner.SubDefs() {
		if !d.Hidden {
			out = append(out, d)
		}
	}
	return out
}

// atMatches is the open @ picker's entries; false when it is closed: the
// input is "@" plus a name being typed.
func (a *app) atMatches() ([]agents.Def, bool) {
	v := a.input.Value()
	start := strings.LastIndexFunc(v, unicode.IsSpace) + 1
	if a.perm != nil || !strings.HasPrefix(v[start:], "@") || v == a.atOff {
		return nil, false
	}
	q := strings.ToLower(v[start+1:])
	var out []agents.Def
	if start == 0 {
		for _, d := range a.atDefs() {
			if strings.HasPrefix(strings.ToLower(d.Name), q) {
				out = append(out, d)
			}
		}
	}
	if ag := a.deps.Agent; ag != nil && ag.Dir != "" {
		// The file list loads in the background (loadMentionFiles); until
		// it arrives the picker shows what is ready.
		for _, name := range a.mentionFiles {
			if strings.Contains(strings.ToLower(name), q) {
				out = append(out, agents.Def{Name: name})
			}
		}
	}
	return out, true
}

// mentionFilesMsg carries the project's file list for the @ picker.
type mentionFilesMsg struct {
	gen   int
	dir   string
	names []string
}

// loadMentionFiles starts the file scan when the @ picker is open and has no
// list yet. The scan can take long in a big tree, so it never runs on the UI
// goroutine.
func (a *app) loadMentionFiles() tea.Cmd {
	ag := a.deps.Agent
	if ag == nil || ag.Dir == "" || a.mentionFiles != nil || a.mentionBusy {
		return nil
	}
	if _, open := a.atMatches(); !open {
		return nil
	}
	a.mentionBusy = true
	gen, dir := a.mentionGen, ag.Dir
	return func() tea.Msg { return mentionFilesMsg{gen, dir, fileChoices(dir)} }
}

func (a *app) onMentionFiles(m mentionFilesMsg) {
	if m.gen != a.mentionGen || a.deps.Agent == nil || a.deps.Agent.Dir != m.dir {
		return // the input was sent or the folder changed meanwhile
	}
	a.mentionBusy = false
	a.mentionFiles = append([]string{}, a.frec.rank(m.dir, m.names, a.now())...)
}

// atView renders the picker above the input; "" when closed or empty.
func (a *app) atView() string {
	defs, open := a.atMatches()
	if !open || len(defs) == 0 {
		return ""
	}
	sel := max(min(a.atSel, len(defs)-1), 0)
	start := max(min(sel-maxSlashRows+1, len(defs)-maxSlashRows), 0)
	end := min(start+maxSlashRows, len(defs))
	inner := max(a.chatWidth()-stylePermBox.GetHorizontalFrameSize(), 10)
	rows := make([]string, 0, end-start)
	for i := start; i < end; i++ {
		desc := strings.Join(strings.Fields(defs[i].Description), " ")
		if i == sel {
			rows = append(rows, truncate(lipgloss.NewStyle().Foreground(colAccent).Bold(true).Render("@"+defs[i].Name+"  "+desc), inner))
		} else {
			rows = append(rows, truncate("@"+defs[i].Name+"  "+styleDim.Render(desc), inner))
		}
	}
	return stylePermBox.Width(a.chatWidth() - stylePermBox.GetHorizontalBorderSize()).Render(strings.Join(rows, "\n"))
}

// onAtKey handles keys while the picker is open; tab and enter complete
// the name. handled is false for keys that go on to the input.
func (a *app) onAtKey(m tea.KeyMsg, defs []agents.Def) (tea.Cmd, bool) {
	sel := max(min(a.atSel, len(defs)-1), 0)
	switch m.String() {
	case "up", "down":
		if len(defs) > 0 {
			d := 1
			if m.String() == "up" {
				d = len(defs) - 1
			}
			a.atSel = (sel + d) % len(defs)
		}
	case "tab", "enter":
		if len(defs) == 0 {
			return nil, false // enter: the unknown agent note
		}
		v := a.input.Value()
		if defs[sel].Description == "" && !a.isAtAgent(defs[sel].Name) {
			a.useFile(defs[sel].Name)
		}
		a.input.SetValue(strings.TrimRightFunc(v, func(r rune) bool { return !unicode.IsSpace(r) }) + project.FormatMention(defs[sel].Name) + " ")
		a.atSel = 0
	case "esc", "ctrl+c":
		a.atOff = a.input.Value()
	default:
		return nil, false
	}
	a.layout()
	return nil, true
}

// describe is a task's row description: its first line, at most 40 runes.
func describe(task string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(task), "\n")
	line = strings.Join(strings.Fields(line), " ")
	if r := []rune(line); len(r) > 40 {
		return string(r[:39]) + "…"
	}
	return line
}

// launchAt runs "@name task" directly as sub-agent name; the main model is
// not involved. An unknown or hidden name is only noted.
func (a *app) launchAt(text string) {
	body := text[1:]
	name, rest := body, ""
	if i := strings.IndexFunc(body, unicode.IsSpace); i >= 0 {
		name, rest = body[:i], strings.TrimSpace(body[i:])
	}
	known := false
	for _, d := range a.atDefs() {
		known = known || d.Name == name
	}
	if !known {
		a.note("unknown agent @" + name)
		return
	}
	if rest == "" {
		a.note("@" + name + " needs a task")
		return
	}
	var begin func() (int, error)
	if ag := a.deps.Agent; ag != nil && ag.Session != nil {
		// The launch is its own undo step; a new message makes undos final.
		// It begins only once the launch is certain to start.
		begin = func() (int, error) {
			if err := ag.Session.Commit(); err != nil {
				return 0, err
			}
			return ag.Session.BeginStep(rest, "@"+name)
		}
	}
	id, err := a.deps.Runner.StartWith(context.Background(), name, describe(rest), rest, "", false, begin)
	if err != nil {
		a.note("✗ " + oneLine(err.Error()))
		return
	}
	a.input.Reset()
	a.atOff, a.atSel, a.lastKey = "", 0, time.Time{}
	s := a.sub(id, name)
	s.fromModel, s.desc = false, describe(rest)
	s.chat.items = append(s.chat.items, &item{kind: itemUser, text: rest})
	a.follow = true
	a.layout()
}

// cancelModelSubs stops the sub-agents the main model launched (esc or
// ctrl+c while the parent is idle); false when none is working.
func (a *app) cancelModelSubs() bool {
	if a.deps.Runner == nil {
		return false
	}
	found := false
	for _, s := range a.subOrder {
		found = found || (s.fromModel && !s.finished())
	}
	if found {
		a.deps.Runner.CancelFromModel()
		a.stopped = true
	}
	return found
}

// subsBusy notes and reports true while sub-agents work: the session must
// not change under them.
func (a *app) subsBusy() bool {
	n := 0
	for _, s := range a.subOrder {
		if !s.finished() {
			n++
		}
	}
	if n == 0 {
		return false
	}
	a.note(fmt.Sprintf("%d sub-agents still running — wait, or press esc to cancel them", n))
	return true
}

// leaveSession ends the sub-agents' part in the current session before
// another replaces it: results not yet sent are added to its history, so
// the file stays complete, and the rows are forgotten. So are the session's
// "always" answers.
func (a *app) leaveSession() {
	if r, ag := a.deps.Runner, a.deps.Agent; r != nil && ag != nil && ag.Session != nil {
		for _, rep := range r.TakeReports() {
			if err := ag.Session.AppendStep(rep.Message, rep.Step); err != nil {
				a.note("✗ " + oneLine(err.Error()))
				break
			}
		}
	}
	if j, ag := a.jobs(), a.deps.Agent; j != nil && ag != nil && ag.Session != nil {
		// Notices of jobs that ended and were not yet sent stay with the
		// session whose job it was.
		if err := appendNotices(j, ag.Session); err != nil {
			a.note("✗ " + oneLine(err.Error()))
		}
	}
	a.subs, a.subOrder, a.subCalls, a.autoPending = nil, nil, nil, false
	a.clearGrants()
}

// subsWorking reports whether a sub-agent is queued, waiting or running.
func (a *app) subsWorking() bool {
	for _, s := range a.subOrder {
		if !s.finished() {
			return true
		}
	}
	return false
}

// panelAgents is the sub-agents for the sidebar, in launch order.
func (a *app) panelAgents() []panel.SubAgent {
	out := make([]panel.SubAgent, 0, len(a.subOrder))
	for _, s := range a.subOrder {
		out = append(out, panel.SubAgent{Name: s.name, Model: s.model, State: s.stateText(a.now()), Tokens: s.tokens})
	}
	return out
}

// ---- primary agents (Tab) ----

// modes is the Tab cycle: BUILD, PLAN, then each primary agent that is not
// hidden. BUILD and PLAN agents (opencode's built-ins, often configured) are
// never primary agents here: the two modes already have their pills, and
// the settings of such an agent apply to them.
func (a *app) modes() []string {
	out := []string{modeBuild, modePlan}
	for _, d := range a.deps.Agents {
		if d.IsPrimary() && !d.Hidden {
			out = append(out, d.Name)
		}
	}
	return out
}

func (a *app) primary(mode string) (agents.Def, bool) {
	if mode == modeBuild || mode == modePlan {
		return agents.Def{}, false
	}
	d, ok := a.agentDef(mode)
	return d, ok && d.IsPrimary()
}

// modeDef is the agent whose settings apply while the main chat is in mode:
// a primary agent, or the `plan` agent for PLAN. BUILD's own are applied at
// startup, so it has none to enter.
func (a *app) modeDef(mode string) (agents.Def, bool) {
	if mode == modePlan {
		if d, ok := a.agentDef("plan"); ok {
			return d, true
		}
		// Without settings of its own, PLAN is the plain config, not what
		// `build` made of BUILD. With no `build` either, it is BUILD itself.
		if a.buildDef() != nil {
			return agents.Def{Name: "plan", Mode: agents.ModePrimary}, true
		}
		return agents.Def{}, false
	}
	return a.primary(mode)
}

// baseAgent is a setup of the main agent.
type baseAgent struct {
	tools       *tool.Registry
	extra       func() []tool.Tool
	rules       permission.Rules
	prompt      string
	steps       int
	temperature *float64
	effort      string
	prov        provider.Provider
	model       string
	ref         string
	window      int
	winFn       func() int
}

// capture is the main agent's setup now.
func (a *app) capture() baseAgent {
	ag := a.deps.Agent
	return baseAgent{tools: ag.Tools, extra: ag.Extra, rules: ag.Rules, prompt: ag.Prompt, steps: ag.Steps,
		temperature: ag.Temperature, effort: ag.Effort, prov: ag.Provider, model: ag.Model, ref: a.modelRef, window: a.deps.Window, winFn: ag.Window}
}

// ApplyDef puts the settings of agent d on the main agent: its prompt, its
// rules (after the agent's own), its steps and temperature, and the tools it
// leaves on. main applies the `build` agent to BUILD at startup; the UI
// applies the others when their mode is entered.
func ApplyDef(ag *agent.Agent, d agents.Def) {
	ag.Prompt, ag.Steps, ag.Temperature = d.Prompt, d.Steps, d.Temperature
	ag.Rules = ag.Rules.With(d.Rules)
	ag.Tools, ag.Extra = filterSetup(ag.Tools, ag.Extra, d.Tools)
}

// filterSetup is a registry and its MCP tools with only the tools that on
// leaves on.
func filterSetup(tools *tool.Registry, extra func() []tool.Tool, on map[string]bool) (*tool.Registry, func() []tool.Tool) {
	if tools != nil {
		tools = tool.NewRegistry(agent.FilterTools(tools.List(), on)...)
	}
	if extra != nil {
		all := extra
		extra = func() []tool.Tool { return agent.FilterTools(all(), on) }
	}
	return tools, extra
}

// plainSetup is the main agent's setup before any agent's settings: what
// the config alone gives, and what sub-agents start from. While BUILD has no
// settings and nothing is entered, it is the main agent itself.
func (a *app) plainSetup() *baseAgent {
	if !a.pinned && !a.entered {
		a.plain = a.capture()
	}
	return &a.plain
}

// buildDef is the agent that sets up BUILD, if there is one.
func (a *app) buildDef() *agents.Def {
	if d, ok := a.agentDef("build"); ok {
		return &d
	}
	return nil
}

// curDef is the agent whose settings the main agent has now: the one
// entered, else BUILD's (which PLAN without its own keeps).
func (a *app) curDef() *agents.Def {
	if a.entered {
		return a.entry
	}
	return a.buildDef()
}

// toolsOf is the plain tools with those d leaves on; d may be nil.
func (a *app) toolsOf(d *agents.Def) (*tool.Registry, func() []tool.Tool) {
	p := a.plainSetup()
	if d == nil {
		return p.tools, p.extra
	}
	return filterSetup(p.tools, p.extra, d.Tools)
}

// enterAgent applies d, a primary agent or PLAN's, to the main agent over
// the plain setup, keeping the setup it had to restore later.
func (a *app) enterAgent(d agents.Def) tea.Cmd {
	ag := a.deps.Agent
	p := *a.plainSetup()
	a.saved = a.capture()
	a.entered, a.entry = true, &d
	ag.Tools, ag.Extra, ag.Rules = p.tools, p.extra, p.rules
	ApplyDef(ag, d)
	a.syncRunnerBase()
	if d.Model == "" || a.deps.Config == nil {
		return nil
	}
	if _, _, err := a.deps.Config.Resolve(d.Model); err != nil {
		a.note("✗ " + d.ModelError(err).Error())
		return nil
	}
	cmd := a.switchModel(d.Model)
	if a.modelRef == d.Model {
		a.agentRef = d.Model
		ag.Effort = d.Variant
	}
	return cmd
}

// leaveAgent restores the setup the main agent had when the agent was
// entered. A model the user picked meanwhile stays.
func (a *app) leaveAgent() {
	ag := a.deps.Agent
	b := a.saved
	ag.Tools, ag.Extra, ag.Rules, ag.Prompt = b.tools, b.extra, b.rules, b.prompt
	ag.Steps, ag.Temperature = b.steps, b.temperature
	if a.agentRef != "" && a.modelRef == a.agentRef {
		ag.Provider, ag.Model, ag.Effort = b.prov, b.model, b.effort
		a.modelRef, a.deps.Window = b.ref, b.window
		ag.Window = b.winFn
	}
	a.agentRef = ""
	a.saved, a.entered, a.entry = baseAgent{}, false, nil
	a.syncRunnerBase()
}

// syncRunnerBase hands the plain setup to the Runner: sub-agents start from
// it, never from the setup of the agent that runs the main chat. Without
// settings of any agent the Runner follows the main agent itself.
func (a *app) syncRunnerBase() {
	r := a.deps.Runner
	if r == nil {
		return
	}
	if !a.pinned && !a.entered {
		r.SetBase(nil)
		return
	}
	p := a.plain
	r.SetBase(&agent.Base{Tools: p.tools, Extra: p.extra, Rules: p.rules})
}

// clearGrants ends the "always" grants of the main agent and of the setups it
// can return to.
func (a *app) clearGrants() {
	if a.deps.Agent == nil {
		return
	}
	a.plainSetup().rules.ClearGrants()
	if a.entered {
		a.saved.rules.ClearGrants()
	}
	a.deps.Agent.Rules.ClearGrants()
}

// setRule changes an action's switch for the main agent and for the rules
// of every setup it can return to or sub-agents start from.
func (a *app) setRule(action, decision string) {
	if a.deps.Agent == nil {
		return
	}
	a.plainSetup().rules.SetSwitch(action, decision)
	if a.entered {
		a.saved.rules.SetSwitch(action, decision)
	}
	a.deps.Agent.Rules.SetSwitch(action, decision)
}

// fileChoices uses git's exclude rules in repositories. Ripgrep also reads
// nested ignore files outside repositories. Neither may be installed, so the
// last answer is a walk that reads the ignore files itself.
func fileChoices(dir string) []string {
	cmd := exec.Command("git", "ls-files", "-z", "--cached", "--others", "--exclude-standard", "--", ".")
	cmd.Dir = dir
	data, err := cmd.Output()
	if err != nil {
		cmd = exec.Command("rg", "--files", "--hidden", "--no-require-git", "-0", "-g", "!.git")
		cmd.Dir = dir
		data, err = cmd.Output()
	}
	raw := strings.Split(string(data), "\x00")
	if err != nil {
		raw = project.Files(dir)
	}
	times := map[string]int64{}
	var names []string
	for _, name := range raw {
		for name != "" && name != "." {
			if _, ok := times[name]; ok {
				break
			}
			st, e := os.Lstat(filepath.Join(dir, name))
			if e != nil {
				break
			}
			times[name] = st.ModTime().UnixNano()
			names = append(names, name)
			name = filepath.Dir(name)
		}
	}
	sort.Strings(names)
	sort.SliceStable(names, func(i, j int) bool { return times[names[i]] > times[names[j]] })
	return names
}
func (a *app) agentMention(text string) bool {
	if a.deps.Runner == nil || !strings.HasPrefix(text, "@") {
		return false
	}
	if strings.HasPrefix(text, `@"`) {
		return false
	}
	name := strings.Fields(text)[0][1:]
	for _, d := range a.atDefs() {
		if d.Name == name {
			return true
		}
	}
	path, _, _, _ := project.MentionRange(name)
	if ag := a.deps.Agent; ag != nil && ag.Dir != "" && path != "" {
		_, err := os.Lstat(filepath.Join(ag.Dir, path))
		if err == nil {
			return false
		}
	}
	return true
}

func (a *app) isAtAgent(name string) bool {
	v := a.input.Value()
	if strings.LastIndexFunc(v, unicode.IsSpace) >= 0 {
		return false // agents are only listed at the very start
	}
	for _, d := range a.atDefs() {
		if d.Name == name {
			return true
		}
	}
	return false
}
