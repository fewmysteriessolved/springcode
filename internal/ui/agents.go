package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/agents"
	"github.com/fewmysteriessolved/springcode/internal/permission"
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
	fromModel      bool // launched by the main model (not with @)
	calls, tokens  int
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

func (s *subAgent) stateText() string {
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
	state := s.stateText()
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
	s.chat.frame, s.chat.dir, s.chat.now = c.frame, c.dir, c.now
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
		case a.running, a.queued, !a.trackerReady:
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
		return a, tea.Batch(cmds...) // nothing shown
	case agent.ToolStartEvent:
		s.calls++
		s.chat.Apply(ev)
	case agent.UsageEvent:
		s.tokens = ev.Breakdown.Total + ev.CompletionTokens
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
	if a.deps.Runner == nil || a.perm != nil || !strings.HasPrefix(v, "@") || strings.ContainsAny(v, " \t\n") || v == a.atOff {
		return nil, false
	}
	q := strings.ToLower(v[1:])
	var out []agents.Def
	for _, d := range a.atDefs() {
		if strings.HasPrefix(strings.ToLower(d.Name), q) {
			out = append(out, d)
		}
	}
	return out, true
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
		a.input.SetValue("@" + defs[sel].Name + " ")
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
	id, err := a.deps.Runner.Start(context.Background(), name, describe(rest), rest, "", false)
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
		for _, m := range r.TakeResults() {
			if err := ag.Session.Append(m); err != nil {
				a.note("✗ " + oneLine(err.Error()))
				break
			}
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
		out = append(out, panel.SubAgent{Name: s.name, Model: s.model, State: s.stateText(), Tokens: s.tokens})
	}
	return out
}

// ---- primary agents (Tab) ----

// modes is the Tab cycle: BUILD, PLAN, then each primary agent that is not
// hidden. Agents named build or plan (opencode's built-ins, often
// configured) are left out: the built-in modes already have those pills.
func (a *app) modes() []string {
	out := []string{modeBuild, modePlan}
	for _, d := range a.deps.Agents {
		if n := strings.ToLower(d.Name); n == "build" || n == "plan" {
			continue
		}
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

// baseAgent is the main agent's own setup, kept while a primary agent runs
// the main chat and restored when Tab leaves it.
type baseAgent struct {
	tools  *tool.Registry
	extra  func() []tool.Tool
	rules  permission.Rules
	prompt string
	prov   provider.Provider
	model  string
	ref    string
	window int
}

// enterAgent applies primary agent d to the main agent: its prompt, tools,
// permissions and model.
func (a *app) enterAgent(d agents.Def) tea.Cmd {
	ag := a.deps.Agent
	a.base = baseAgent{tools: ag.Tools, extra: ag.Extra, rules: ag.Rules, prompt: ag.Prompt,
		prov: ag.Provider, model: ag.Model, ref: a.modelRef, window: a.deps.Window}
	a.syncRunnerBase()
	ag.Prompt = d.Prompt
	ag.Rules = ag.Rules.With(d.PermissionRules())
	a.filterAgentTools(d)
	if d.Model == "" || a.deps.Config == nil {
		return nil
	}
	cmd := a.switchModel(d.Model)
	if a.modelRef == d.Model {
		a.agentRef = d.Model
	}
	return cmd
}

// filterAgentTools gives the main agent the base tools that d leaves on.
func (a *app) filterAgentTools(d agents.Def) {
	ag := a.deps.Agent
	if a.base.tools != nil {
		ag.Tools = tool.NewRegistry(agent.FilterTools(a.base.tools.List(), d.Tools)...)
	}
	if extra := a.base.extra; extra != nil {
		ag.Extra = func() []tool.Tool { return agent.FilterTools(extra(), d.Tools) }
	}
}

// leaveAgent restores the main agent's own setup. A model the user picked
// meanwhile stays.
func (a *app) leaveAgent() {
	ag := a.deps.Agent
	ag.Tools, ag.Extra, ag.Rules, ag.Prompt = a.base.tools, a.base.extra, a.base.rules, a.base.prompt
	if a.agentRef != "" && a.modelRef == a.agentRef {
		ag.Provider, ag.Model = a.base.prov, a.base.model
		a.modelRef, a.deps.Window = a.base.ref, a.base.window
	}
	a.agentRef = ""
	a.base = baseAgent{}
	if r := a.deps.Runner; r != nil {
		r.SetBase(nil)
	}
}

// syncRunnerBase hands the base setup to the Runner while a primary agent
// runs the main chat: sub-agents start from BUILD's tools and rules, never
// from the primary agent's.
func (a *app) syncRunnerBase() {
	if r := a.deps.Runner; r != nil {
		r.SetBase(&agent.Base{Tools: a.base.tools, Extra: a.base.extra, Rules: a.base.rules})
	}
}

// clearGrants ends the main agent's session grants and, while a primary agent
// runs, those of its own setup too.
func (a *app) clearGrants() {
	if a.deps.Agent == nil {
		return
	}
	if _, ok := a.primary(a.applied); ok {
		a.base.rules.ClearGrants()
	}
	a.deps.Agent.Rules.ClearGrants()
}

// setRule changes an action's switch for the main agent and, while a primary
// agent runs, for its rules too.
func (a *app) setRule(action, decision string) {
	if a.deps.Agent == nil {
		return
	}
	if _, ok := a.primary(a.applied); ok {
		a.base.rules.SetSwitch(action, decision)
	}
	a.deps.Agent.Rules.SetSwitch(action, decision)
}
