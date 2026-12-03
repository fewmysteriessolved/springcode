package ui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/agents"
	"github.com/fewmysteriessolved/springcode/internal/config"
	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/project"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/session"
	"github.com/fewmysteriessolved/springcode/internal/skills"
	"github.com/fewmysteriessolved/springcode/internal/tool"
)

// subProv is an in-process provider that answers every request with text.
type subProv struct {
	mu    sync.Mutex
	reqs  []provider.Request
	text  string
	block bool // wait for cancellation instead of answering
}

func (f *subProv) Stream(ctx context.Context, req provider.Request) (<-chan provider.Event, error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	block := f.block
	f.mu.Unlock()
	if block {
		ch := make(chan provider.Event)
		go func() { <-ctx.Done(); close(ch) }()
		return ch, nil
	}
	ch := make(chan provider.Event, 2)
	ch <- provider.Event{Kind: provider.TextDelta, Text: f.text}
	ch <- provider.Event{Kind: provider.Done}
	close(ch)
	return ch, nil
}

func (f *subProv) requests() []provider.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]provider.Request(nil), f.reqs...)
}

var testDefs = []agents.Def{
	{Name: "boss", Mode: agents.ModePrimary, Model: "lmonster/muse-glimmer", Prompt: "be bossy",
		Tools: map[string]bool{"shell": false}, Rules: []permission.Rule{{Action: "edit", Resource: "*", Effect: "allow"}}},
	{Name: "build", Mode: agents.ModePrimary}, // opencode's built-in name: not a second BUILD pill
	{Name: "mason", Mode: agents.ModeSubagent, Description: "builds walls"},
	{Name: "muse", Mode: agents.ModeAll, Description: "easy tasks"},
	{Name: "sneaky", Mode: agents.ModeSubagent, Description: "model only", Hidden: true},
	{Name: "slow", Mode: agents.ModeSubagent, Description: "needs a model", Model: "lmonster/muse-glimmer"},
}

type agentsEnv struct {
	a      *app
	ag     *agent.Agent
	runner *agent.Runner
	prov   *subProv
	runs   []string // texts the parent turn ran with
	asks   chan LoadAsk
	msgs   chan tea.Msg
	store  session.Store
}

// newAgentsApp builds an app with a real Runner; ensure is the Runner's
// Ensure (nil means none).
func newAgentsApp(t *testing.T, ensure func(ctx context.Context, ref string) error) *agentsEnv {
	t.Helper()
	return newEnv(t, ensure, testDefs)
}

// newEnv is newAgentsApp with the definitions defs. A `build` agent is
// applied as main does at startup.
func newEnv(t *testing.T, ensure func(ctx context.Context, ref string) error, defs []agents.Def) *agentsEnv {
	t.Helper()
	store := session.Store{Root: t.TempDir()}
	sess, err := store.New("/proj", "meta/other")
	if err != nil {
		t.Fatal(err)
	}
	env := &agentsEnv{prov: &subProv{text: "fixed it"}, asks: make(chan LoadAsk), msgs: make(chan tea.Msg, 64)}
	ag := &agent.Agent{Provider: env.prov, Model: "meta/other", Rules: manualRules(nil),
		Tools: tool.NewRegistry(tool.Builtins()...), Session: sess, Dir: "/proj"}
	r := agent.NewRunner(agent.RunnerOptions{Defs: defs, Parent: ag, Store: store,
		Resolve: func(string) (provider.Provider, string, error) { return env.prov, "meta/muse-glimmer", nil },
		Ensure:  ensure})
	t.Cleanup(r.Close)
	ag.Runner = r
	for _, d := range defs {
		if d.Name == "build" {
			r.SetBase(&agent.Base{Tools: ag.Tools, Extra: ag.Extra, Rules: ag.Rules})
			ApplyDef(ag, d)
		}
	}
	env.ag, env.runner, env.store = ag, r, store
	m := New(Deps{Agent: ag, Runner: r, Agents: defs, Config: testConfig(), Store: store, LoadAsks: env.asks,
		Run: func(ctx context.Context, text string, out chan<- agent.Event) {
			env.runs = append(env.runs, text)
			out <- agent.TurnDoneEvent{}
		}})
	m, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	env.a = m.(*app)
	return env
}

// drive runs cmds (each in its own goroutine, as Bubble Tea does) and feeds
// their messages to the app until cond holds. Spinner ticks are dropped.
// Commands still pending when it returns deliver to the next drive call.
func (env *agentsEnv) drive(t *testing.T, cond func() bool, cmds ...tea.Cmd) {
	t.Helper()
	a := env.a
	start := func(c tea.Cmd) {
		if c != nil {
			go func() { env.msgs <- c() }()
		}
	}
	for _, c := range cmds {
		start(c)
	}
	deadline := time.After(5 * time.Second)
	for !cond() {
		select {
		case msg := <-env.msgs:
			switch v := msg.(type) {
			case nil:
				continue
			case tea.BatchMsg:
				for _, c := range v {
					start(c)
				}
				continue
			case spinner.TickMsg:
				continue
			}
			_, next := a.Update(msg)
			start(next)
		case <-deadline:
			t.Fatalf("drive timed out; view:\n%s", plain(a.View()))
		}
	}
}

// subRow is the agent row of the first sub-agent named name.
func subRow(a *app, name string) *subAgent {
	for _, it := range a.chat.items {
		if it.kind == itemAgent && it.sub.name == name {
			return it.sub
		}
	}
	return nil
}

func TestAgentRowRendersAndExpands(t *testing.T) {
	t0 := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	s := &subAgent{id: "s1", name: "muse", desc: "fix typo", state: agent.StateDone, calls: 4, tokens: 3100,
		started: t0, ended: t0.Add(12 * time.Second)}
	s.chat.AddUser("fix the typo in README")
	s.chat.Apply(agent.TextEvent{Text: "fixed it"})
	s.chat.Apply(agent.TurnDoneEvent{})
	c := &chat{items: []*item{{kind: itemUser, text: "hi"}, {kind: itemAgent, sub: s}}}
	out := plain(c.View(80))
	if !strings.Contains(out, "◆ muse · fix typo · 4 calls · 3.1k tok · 12s · done") {
		t.Fatalf("row text wrong:\n%s", out)
	}
	if strings.Contains(out, "fixed it") {
		t.Fatalf("transcript visible while collapsed:\n%s", out)
	}
	if !c.collapsible(c.items[1]) {
		t.Fatal("agent row must be collapsible")
	}
	c.MoveCursor(-1)
	if c.Selected() != 1 {
		t.Fatalf("cursor = %d, want the agent row", c.Selected())
	}
	c.ToggleCursor()
	out = plain(c.View(80))
	found := false
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "fixed it") && strings.HasPrefix(l, "    ") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expanded transcript not indented by 4:\n%s", out)
	}
	c.SetOpen(false)
	if strings.Contains(plain(c.View(80)), "fixed it") {
		t.Fatal("/collapse left the agent row open")
	}
	s.calls = 1
	if out := plain(c.View(80)); !strings.Contains(out, "· 1 call · ") {
		t.Fatalf("one call not singular:\n%s", out)
	}
	s.state, s.err = agent.StateFailed, errors.New("model not loaded")
	if out := plain(c.View(80)); !strings.Contains(out, "· failed: model not loaded") {
		t.Fatalf("failed state wrong:\n%s", out)
	}
}

func TestAtPickerFilters(t *testing.T) {
	env := newAgentsApp(t, nil)
	m := typeText(env.a, "@")
	v := plain(m.View())
	for _, want := range []string{"@mason", "@muse", "@slow"} {
		if !strings.Contains(v, want) {
			t.Errorf("picker missing %s:\n%s", want, v)
		}
	}
	if strings.Contains(v, "@sneaky") || strings.Contains(v, "@boss") {
		t.Errorf("picker offers a hidden or primary-only agent:\n%s", v)
	}
	m = typeText(m, "mu")
	v = plain(m.View())
	if !strings.Contains(v, "@muse") || strings.Contains(v, "@mason") {
		t.Errorf("picker not filtered:\n%s", v)
	}
	m, _ = press(m, "tab")
	if got := env.a.input.Value(); got != "@muse " {
		t.Errorf("tab completed to %q", got)
	}
	if strings.Contains(plain(m.View()), "easy tasks") {
		t.Error("picker still open after completion")
	}
}

func TestAtLaunchesDirect(t *testing.T) {
	env := newAgentsApp(t, nil)
	a := env.a
	typeText(a, "@muse fix the typo")
	_, cmd := press(a, "enter")
	if len(env.runs) != 0 {
		t.Fatal("the main model was involved")
	}
	if a.input.Value() != "" {
		t.Errorf("input not cleared: %q", a.input.Value())
	}
	env.drive(t, func() bool { s := subRow(a, "muse"); return s != nil && s.state == agent.StateDone }, cmd, a.waitSub())
	reqs := env.prov.requests()
	if len(reqs) != 1 || reqs[0].Messages[len(reqs[0].Messages)-1].Content != "fix the typo" {
		t.Fatalf("sub-agent requests = %+v", reqs)
	}
	v := plain(a.View())
	if !strings.Contains(v, "◆ muse · fix the typo · 0 calls") || !strings.Contains(v, "· done") {
		t.Errorf("row missing:\n%s", v)
	}
	if s := subRow(a, "muse"); s.fromModel {
		t.Error("@ launch marked as model-launched")
	}
}

func TestUnknownAtNotSent(t *testing.T) {
	env := newAgentsApp(t, nil)
	a := env.a
	for _, text := range []string{"@nobody do x", "@sneaky do y"} {
		a.input.SetValue(text)
		press(a, "enter")
		name := strings.Fields(text)[0]
		if !strings.Contains(plain(a.View()), "unknown agent "+name) {
			t.Errorf("no note for %s:\n%s", name, plain(a.View()))
		}
	}
	if len(env.runs) != 0 || len(env.prov.requests()) != 0 {
		t.Errorf("something was sent: runs=%v reqs=%d", env.runs, len(env.prov.requests()))
	}
}

func subEv(id, name string, ev agent.Event) subMsg {
	return subMsg{ev: agent.SubEvent{ID: id, Agent: name, Ev: ev}}
}

func TestPermissionQueueFIFO(t *testing.T) {
	m, _ := newDialogApp(t, nil)
	a := m.(*app)
	parent := make(chan bool, 1)
	sub := make(chan bool, 1)
	load := make(chan bool, 1)
	a.Update(subEv("s1", "muse", agent.SubStateEvent{ID: "s1", State: agent.StateRunning}))
	a.Update(agentMsg{ev: agent.PermissionEvent{ID: "p", Action: "shell", Resource: "ls", Reply: parent}})
	a.Update(subEv("s1", "muse", agent.PermissionEvent{ID: "q", Action: "edit", Resource: "a.go", Reply: sub}))
	a.Update(loadMsg{ask: LoadAsk{Model: "big", Provider: "LM Studio", Reply: load, Ctx: context.Background()}})

	if v := plain(a.View()); !strings.Contains(v, "Allow shell: ls?") || strings.Contains(v, "muse wants") {
		t.Fatalf("head is not the first request:\n%s", v)
	}
	press(a, "y")
	if v := plain(a.View()); !strings.Contains(v, "muse wants to edit a.go") {
		t.Fatalf("second request not shown:\n%s", v)
	}
	press(a, "n")
	if v := plain(a.View()); !strings.Contains(v, "load big on LM Studio? y/n") {
		t.Fatalf("load prompt not shown:\n%s", v)
	}
	press(a, "a") // not an answer for a load prompt
	if a.perm == nil {
		t.Fatal("a answered the load prompt")
	}
	press(a, "y")
	if a.perm != nil {
		t.Fatal("dialog still open after the last answer")
	}
	if !<-parent || <-sub || !<-load {
		t.Error("answers went to the wrong requests")
	}
}

func TestSubPermissionLabel(t *testing.T) {
	m, _ := newDialogApp(t, nil)
	a := m.(*app)
	a.Update(subEv("s1", "muse", agent.SubStateEvent{ID: "s1", State: agent.StateRunning}))
	reply := make(chan bool, 1)
	a.Update(subEv("s1", "muse", agent.PermissionEvent{ID: "q", Action: "edit", Resource: "make", Reply: reply,
		Asks: []permission.Request{{Action: "edit", Resources: []string{"make"}}}}))
	v := plain(a.View())
	if !strings.Contains(v, "muse wants to edit make") || !strings.Contains(v, "[y] yes  [a] always this session  [n] no") {
		t.Fatalf("label wrong:\n%s", v)
	}
	// The sub-agent is cancelled while its prompt shows: the prompt goes.
	a.Update(subEv("s1", "muse", agent.SubStateEvent{ID: "s1", State: agent.StateCancelled}))
	if a.perm != nil || <-reply {
		t.Fatal("stale prompt kept or allowed")
	}
	// A prompt from a finished sub-agent is answered no at once.
	late := make(chan bool, 1)
	a.Update(subEv("s1", "muse", agent.PermissionEvent{ID: "r", Action: "edit", Resource: "b", Reply: late}))
	if a.perm != nil || <-late {
		t.Fatal("stale prompt shown or allowed")
	}
}

func TestTabCyclesPrimaryAgents(t *testing.T) {
	env := newAgentsApp(t, nil)
	a, ag := env.a, env.ag
	a.modelRef = "lmonster/other"
	baseTools := len(ag.Tools.List())
	press(a, "tab")
	if a.mode != modePlan || !ag.Plan {
		t.Fatalf("first tab: mode=%s plan=%v", a.mode, ag.Plan)
	}
	press(a, "tab")
	if !strings.Contains(plain(a.View()), "BOSS") {
		t.Errorf("pill does not show the agent:\n%s", plain(a.View()))
	}
	if ag.Plan || ag.Prompt != "be bossy" || ag.Model != "meta/muse-glimmer" || a.modelRef != "lmonster/muse-glimmer" {
		t.Errorf("agent not applied: plan=%v prompt=%q model=%q ref=%q", ag.Plan, ag.Prompt, ag.Model, a.modelRef)
	}
	if _, ok := ag.Tools.Get("shell"); ok {
		t.Error("tools map not applied")
	}
	if decide(ag.Rules, "edit", "x") != permission.Allow {
		t.Error("permission not applied")
	}
	press(a, "tab") // muse is "all": also primary
	if a.mode != "muse" || ag.Prompt != "" {
		t.Errorf("third tab: mode=%s prompt=%q", a.mode, ag.Prompt)
	}
	press(a, "tab")
	if a.mode != modeBuild || ag.Prompt != "" || ag.Model != "meta/other" || a.modelRef != "lmonster/other" {
		t.Errorf("back to build: mode=%s prompt=%q model=%q ref=%q", a.mode, ag.Prompt, ag.Model, a.modelRef)
	}
	if len(ag.Tools.List()) != baseTools || decide(ag.Rules, "edit", "x") != permission.Ask {
		t.Error("build did not restore tools and rules")
	}
}

func TestAutoTurnOnModelLaunchedResult(t *testing.T) {
	runs := make(chan string, 8)
	gate := make(chan struct{})
	m := newTestApp(func(ctx context.Context, text string, out chan<- agent.Event) {
		runs <- text
		if text == "go" {
			<-gate
		}
		out <- agent.TurnDoneEvent{}
	})
	a := m.(*app)
	_, cmd := a.Update(subEv("s1", "muse", agent.SubDoneEvent{ID: "s1", Report: "ok", FromModel: true}))
	pump(t, a, cmd)
	if got := <-runs; got != "" {
		t.Fatalf("idle parent: auto-turn ran with %q, want no user text", got)
	}
	// While the parent runs, the result waits for its next request; the
	// auto-turn follows the turn's end.
	typeText(a, "go")
	_, turn := press(a, "enter")
	if got := <-runs; got != "go" {
		t.Fatalf("turn ran with %q", got)
	}
	if _, cmd := a.Update(subEv("s2", "muse", agent.SubDoneEvent{ID: "s2", Report: "ok", FromModel: true})); cmd != nil {
		pump(t, a, cmd)
	}
	select {
	case got := <-runs:
		t.Fatalf("auto-turn %q started while running", got)
	default:
	}
	close(gate)
	pump(t, a, turn)
	select {
	case got := <-runs:
		if got != "" {
			t.Fatalf("after the turn: ran %q, want an auto-turn", got)
		}
	default:
		t.Fatal("no auto-turn after the turn ended")
	}
}

func TestNoAutoTurnForAtLaunch(t *testing.T) {
	var runs []string
	m := newTestApp(func(ctx context.Context, text string, out chan<- agent.Event) {
		runs = append(runs, text)
		out <- agent.TurnDoneEvent{}
	})
	_, cmd := m.Update(subEv("s1", "muse", agent.SubDoneEvent{ID: "s1", Report: "ok", FromModel: false}))
	pump(t, m, cmd)
	if len(runs) != 0 {
		t.Fatalf("runs = %q, want none", runs)
	}
}

func TestAgentsSectionAndStatus(t *testing.T) {
	sp := spring()
	sp.SidebarSections = []string{"agents"}
	m := New(Deps{Spring: sp, Agents: testDefs})
	m, _ = m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	a := m.(*app)
	if v := plain(a.View()); !strings.Contains(v, "agents 0/0") || !strings.Contains(v, "None") {
		t.Errorf("empty state wrong:\n%s", v)
	}
	a.Update(subEv("s1", "muse", agent.SubStateEvent{ID: "s1", State: agent.StateRunning}))
	a.Update(subEv("s1", "muse", agent.UsageEvent{CompletionTokens: 200}))
	a.Update(subEv("s2", "slow", agent.SubStateEvent{ID: "s2", State: agent.StateRunning}))
	a.Update(subEv("s2", "slow", agent.SubStateEvent{ID: "s2", State: agent.StateDone}))
	v := plain(a.View())
	if !strings.Contains(v, "agents 1/2") {
		t.Errorf("status item wrong:\n%s", v)
	}
	for _, want := range []string{"Agents", "muse", "slow", "running", "done", "lmonster/muse-glimmer", "200 tok"} {
		if !strings.Contains(v, want) {
			t.Errorf("sidebar missing %q:\n%s", want, v)
		}
	}
}

func TestSkillsViewToggleSaves(t *testing.T) {
	dir := t.TempDir()
	mk := func(name string) skills.Skill {
		d := filepath.Join(dir, name)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "SKILL.md"), []byte("---\nname: "+name+"\ndescription: does "+name+"\n---\nbody"), 0o644); err != nil {
			t.Fatal(err)
		}
		return skills.Skill{Name: name, Description: "does " + name, Dir: d, Source: "project"}
	}
	all := []skills.Skill{mk("alpha"), mk("beta")}
	path := filepath.Join(dir, "springcode.jsonc")
	ag := &agent.Agent{Rules: manualRules(nil), Dir: "/proj",
		Tools: tool.NewRegistry(append(tool.Builtins(), skills.NewTool(all))...)}
	m := New(Deps{Agent: ag, Skills: all, SpringPath: path, Spring: spring()})
	m, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	a := m.(*app)
	a.input.SetValue("/skills")
	press(a, "enter")
	v := plain(a.View())
	if !strings.Contains(v, "alpha") || !strings.Contains(v, "does beta") || !strings.Contains(v, "project") {
		t.Fatalf("skills view wrong:\n%s", v)
	}
	press(a, " ")
	sp, err := config.LoadSpring(path)
	if err != nil || strings.Join(sp.SkillsDisabled, ",") != "alpha" {
		t.Fatalf("saved disabled = %v, %v", sp.SkillsDisabled, err)
	}
	st, ok := ag.Tools.Get("skill")
	if !ok || strings.Contains(st.Def().Description, "alpha") || !strings.Contains(st.Def().Description, "beta") {
		t.Fatalf("skill tool not rebuilt: %v", ok)
	}
	press(a, " ")
	sp, _ = config.LoadSpring(path)
	if len(sp.SkillsDisabled) != 0 {
		t.Errorf("re-enable not saved: %v", sp.SkillsDisabled)
	}
	if st, _ := ag.Tools.Get("skill"); !strings.Contains(st.Def().Description, "alpha") {
		t.Error("alpha not back in the skill tool")
	}
	press(a, "esc")
	if a.skv != nil {
		t.Error("esc did not close /skills")
	}
}

// loadEnv launches @slow, whose model needs loading, and waits for the
// load prompt.
func loadEnv(t *testing.T) *agentsEnv {
	t.Helper()
	var env *agentsEnv
	ask := AskLoad(nil)
	env = newAgentsApp(t, func(ctx context.Context, ref string) error { return ask(ctx, "big", "LM Studio") })
	ask = AskLoad(env.asks)
	a := env.a
	a.input.SetValue("@slow do it")
	_, cmd := press(a, "enter")
	env.drive(t, func() bool { s := subRow(a, "slow"); return a.perm != nil && s.state == agent.StateWaiting }, cmd, a.waitSub(), a.waitLoad())
	v := plain(a.View())
	if !strings.Contains(v, "load big on LM Studio? y/n") || !strings.Contains(v, "waiting for model") {
		t.Fatalf("load prompt or state missing:\n%s", v)
	}
	return env
}

func TestLoadPromptYes(t *testing.T) {
	env := loadEnv(t)
	a := env.a
	_, cmd := press(a, "y")
	env.drive(t, func() bool { s := subRow(a, "slow"); return s.state == agent.StateDone }, cmd)
	if len(env.prov.requests()) != 1 {
		t.Errorf("requests = %d, want 1", len(env.prov.requests()))
	}
}

func TestLoadPromptNoFailsAgent(t *testing.T) {
	env := loadEnv(t)
	a := env.a
	_, cmd := press(a, "n")
	env.drive(t, func() bool { s := subRow(a, "slow"); return s.state == agent.StateFailed }, cmd)
	if v := plain(a.View()); !strings.Contains(v, "failed: model not loaded") {
		t.Errorf("row missing the failure:\n%s", v)
	}
	if len(env.prov.requests()) != 0 {
		t.Error("a declined model was used")
	}
}

func TestSubagentCallMergedWithRow(t *testing.T) {
	m, _ := newDialogApp(t, nil)
	a := m.(*app)
	a.Update(agentMsg{ev: agent.ToolStartEvent{ID: "c1", Name: "subagent",
		Args: `{"agent":"muse","description":"fix typo","prompt":"fix the typo"}`}})
	a.Update(subEv("s1", "muse", agent.SubStateEvent{ID: "s1", State: agent.StateRunning}))
	a.Update(subEv("s1", "muse", agent.TextEvent{Text: "working"}))
	a.Update(agentMsg{ev: agent.ToolEndEvent{ID: "c1",
		Result: tool.Result{Output: "running (sessionID: s1)\nThe sub-agent is working.", Title: "subagent muse · fix typo"}}})
	v := plain(a.View())
	if strings.Count(v, "◆ muse") != 1 || !strings.Contains(v, "◆ muse · fix typo") || strings.Contains(v, "subagent muse") {
		t.Fatalf("launch not shown once as the agent row:\n%s", v)
	}
	s := subRow(a, "muse")
	if !s.fromModel || s.chat.items[0].kind != itemUser || s.chat.items[0].text != "fix the typo" {
		t.Errorf("row: fromModel=%v first=%+v", s.fromModel, s.chat.items[0])
	}
	a.chat.SetOpen(true)
	a.refresh()
	if v := plain(a.View()); !strings.Contains(v, "working") {
		t.Errorf("/expand did not open the agent row:\n%s", v)
	}
}

func TestEscIdleCancelsModelLaunched(t *testing.T) {
	env := newAgentsApp(t, nil)
	a := env.a
	env.prov.block = true
	if _, err := env.runner.Start(context.Background(), "muse", "model job", "work", "", true); err != nil {
		t.Fatal(err)
	}
	a.input.SetValue("@mason build")
	_, cmd := press(a, "enter")
	both := func() bool {
		m, b := subRow(a, "muse"), subRow(a, "mason")
		return m != nil && b != nil && m.state == agent.StateRunning && b.state == agent.StateRunning
	}
	env.drive(t, both, cmd, a.waitSub())
	_, cmd = press(a, "esc")
	env.drive(t, func() bool { return subRow(a, "muse").state == agent.StateCancelled }, cmd)
	if s := subRow(a, "mason"); s.state != agent.StateRunning {
		t.Errorf("@ launch stopped too: %s", s.state)
	}
}

func toolNames(req provider.Request) map[string]bool {
	out := map[string]bool{}
	for _, d := range req.Tools {
		out[d.Name] = true
	}
	return out
}

func TestSubagentUnderPrimaryUsesBaseTools(t *testing.T) {
	env := newAgentsApp(t, nil)
	a := env.a
	press(a, "tab")
	press(a, "tab")
	if a.mode != "boss" {
		t.Fatalf("mode = %s", a.mode)
	}
	if _, ok := env.ag.Tools.Get("shell"); ok {
		t.Fatal("boss did not drop shell")
	}
	env.ag.Provider = env.prov // boss's model is a real endpoint; mason runs on it
	a.input.SetValue("@mason build")
	_, cmd := press(a, "enter")
	env.drive(t, func() bool { s := subRow(a, "mason"); return s != nil && s.state == agent.StateDone }, cmd, a.waitSub())
	if reqs := env.prov.requests(); len(reqs) != 1 || !toolNames(reqs[0])["shell"] {
		t.Fatalf("sub-agent under a primary agent lacks the base tools: %+v", reqs)
	}
	press(a, "tab") // back through muse to BUILD clears the base snapshot
	press(a, "tab")
	if a.mode != modeBuild {
		t.Fatalf("mode = %s", a.mode)
	}
}

func TestNewRefusedWhileSubsRun(t *testing.T) {
	env := newAgentsApp(t, nil)
	a := env.a
	env.prov.block = true
	a.input.SetValue("@mason build")
	_, cmd := press(a, "enter")
	env.drive(t, func() bool { return subRow(a, "mason").state == agent.StateRunning }, cmd, a.waitSub())
	old := env.ag.Session
	a.newSession()
	const note = "1 sub-agents still running — wait, or press esc to cancel them"
	if env.ag.Session != old || !strings.Contains(plain(a.View()), note) {
		t.Fatalf("/new not refused:\n%s", plain(a.View()))
	}
	a.openSessions()
	if a.dlg != nil {
		t.Error("session list opened while a sub-agent runs")
	}
	a.resume(old.Meta.ID)
	if env.ag.Session != old {
		t.Error("resume switched while a sub-agent runs")
	}
}

func TestNewFlushesPendingResultsToOldSession(t *testing.T) {
	env := newAgentsApp(t, nil)
	a := env.a
	a.input.SetValue("@muse fix the typo")
	_, cmd := press(a, "enter")
	env.drive(t, func() bool { s := subRow(a, "muse"); return s != nil && s.state == agent.StateDone }, cmd, a.waitSub())
	old := env.ag.Session
	a.newSession()
	if env.ag.Session == old {
		t.Fatal("/new refused after the sub-agent finished")
	}
	if env.runner.Pending() != 0 || len(env.ag.Session.Messages) != 0 {
		t.Errorf("result leaked into the new session: pending=%d msgs=%d", env.runner.Pending(), len(env.ag.Session.Messages))
	}
	reopened, err := env.store.Open(old.Meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	msgs := reopened.Messages
	if len(msgs) == 0 || !strings.Contains(msgs[len(msgs)-1].Content, `<background-result agent="muse"`) {
		t.Fatalf("old session lacks the result: %+v", msgs)
	}
	if len(a.subs) != 0 || len(a.subOrder) != 0 || strings.Contains(plain(a.View()), "◆ muse") {
		t.Error("old rows kept")
	}
}

func TestPromptDoesNotStealTyping(t *testing.T) {
	m, _ := newDialogApp(t, nil)
	a := m.(*app)
	typeText(a, "ca")
	a.Update(subEv("s1", "muse", agent.SubStateEvent{ID: "s1", State: agent.StateRunning}))
	reply := make(chan bool, 1)
	_, cmd := a.Update(subEv("s1", "muse", agent.PermissionEvent{ID: "q", Action: "shell", Resource: "rm -rf x", Reply: reply}))
	if cmd == nil {
		t.Fatal("no arming timer")
	}
	v := plain(a.View())
	if !strings.Contains(v, "muse wants to shell rm -rf x") || !strings.Contains(v, "(finish typing — answer when the input is empty)") {
		t.Fatalf("unarmed prompt wrong:\n%s", v)
	}
	typeText(a, "nya")
	if got := a.input.Value(); got != "canya" {
		t.Errorf("typing went to the prompt: input %q", got)
	}
	select {
	case r := <-reply:
		t.Fatalf("typing answered the prompt: %v", r)
	default:
	}
	if a.perm == nil {
		t.Fatal("prompt gone")
	}
}

func TestPromptArmsWhenIdle(t *testing.T) {
	m, _ := newDialogApp(t, nil)
	a := m.(*app)
	clk := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	a.now = func() time.Time { return clk }
	typeText(a, "x")
	a.input.SetValue("") // erased: the input is empty, but the last key is recent
	reply := make(chan bool, 1)
	a.Update(loadMsg{ask: LoadAsk{Model: "big", Provider: "LM Studio", Reply: reply, Ctx: context.Background()}})
	if a.perm == nil || a.perm.armed {
		t.Fatal("prompt armed right after a key")
	}
	clk = clk.Add(200 * time.Millisecond)
	a.Update(armMsg{seq: a.armSeq})
	if a.perm.armed {
		t.Fatal("armed before 500 ms")
	}
	typeText(a, "y") // still goes to the input
	if a.input.Value() != "y" || len(reply) != 0 {
		t.Fatalf("input %q, replies %d", a.input.Value(), len(reply))
	}
	a.input.SetValue("")
	clk = clk.Add(600 * time.Millisecond)
	a.Update(armMsg{seq: a.armSeq})
	if !a.perm.armed || strings.Contains(plain(a.View()), "finish typing") {
		t.Fatal("not armed once idle")
	}
	press(a, "y")
	if !<-reply || a.perm != nil {
		t.Fatal("armed prompt did not take the answer")
	}
}

func TestAutoTurnRespectsCancelAndSnapshot(t *testing.T) {
	runs := make(chan string, 8)
	m := newTestApp(func(ctx context.Context, text string, out chan<- agent.Event) {
		runs <- text
		if text == "go" {
			<-ctx.Done()
			out <- agent.TurnDoneEvent{Interrupted: true}
			return
		}
		out <- agent.TurnDoneEvent{}
	})
	a := m.(*app)
	typeText(a, "go")
	_, turn := press(a, "enter")
	<-runs
	press(a, "esc")
	pump(t, a, turn)
	// A result that raced the cancel does not start a turn.
	_, cmd := a.Update(subEv("s1", "muse", agent.SubDoneEvent{ID: "s1", FromModel: true}))
	pump(t, a, cmd)
	if len(runs) != 0 {
		t.Fatalf("auto-turn after the user stopped: %q", <-runs)
	}
	// Before the snapshot baseline it waits for it.
	a.stopped, a.trackerReady = false, false
	_, cmd = a.Update(subEv("s2", "muse", agent.SubDoneEvent{ID: "s2", FromModel: true}))
	pump(t, a, cmd)
	if len(runs) != 0 {
		t.Fatal("auto-turn before the snapshot")
	}
	_, cmd = a.Update(trackerMsg{})
	pump(t, a, cmd)
	if got := <-runs; got != "" {
		t.Fatalf("after the snapshot: ran %q", got)
	}
}

func TestInvisibleAtPickerKeepsEsc(t *testing.T) {
	env := newAgentsApp(t, nil)
	a := env.a
	gate := make(chan struct{})
	a.deps.Run = func(ctx context.Context, text string, out chan<- agent.Event) {
		<-ctx.Done()
		close(gate)
		out <- agent.TurnDoneEvent{Interrupted: true}
	}
	typeText(a, "go")
	press(a, "enter")
	typeText(a, "@zz") // no agent matches: the picker is not shown
	press(a, "esc")
	select {
	case <-gate:
	case <-time.After(2 * time.Second):
		t.Fatal("esc did not reach the running turn")
	}
}

// cancellableAskRun is a main-agent turn like agent.Run's: it asks once,
// waits for the answer or cancellation, then offers TurnDoneEvent for 1 s.
func cancellableAskRun(env *agentsEnv, reply chan bool) func(context.Context, string, chan<- agent.Event) {
	return func(ctx context.Context, text string, out chan<- agent.Event) {
		env.runs = append(env.runs, text)
		if text != "go" {
			out <- agent.TurnDoneEvent{}
			return
		}
		rc := make(chan bool, 1)
		out <- agent.PermissionEvent{ID: "p", Action: "shell", Resource: "make", Reply: rc}
		select {
		case r := <-rc:
			reply <- r
		case <-ctx.Done():
		}
		select {
		case out <- agent.TurnDoneEvent{Interrupted: ctx.Err() != nil}:
		case <-time.After(time.Second):
		}
	}
}

func TestEscWithUnarmedMainPromptFinishesTurn(t *testing.T) {
	env := newAgentsApp(t, nil)
	a := env.a
	reply := make(chan bool, 1)
	a.deps.Run = cancellableAskRun(env, reply)
	typeText(a, "go")
	_, turn := press(a, "enter")
	a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("ca")}) // typing: the prompt comes unarmed
	env.drive(t, func() bool { return a.perm != nil }, turn)
	if a.perm.armed {
		t.Fatal("prompt armed while typing")
	}
	_, cmd := press(a, "esc")
	env.drive(t, func() bool { return !a.running }, cmd)
	if a.perm != nil {
		t.Error("main prompt still shown after the turn ended")
	}
	_, next := press(a, "enter")
	env.drive(t, func() bool { return !a.running && len(env.runs) == 2 }, next)
	if env.runs[1] != "ca" {
		t.Errorf("new message not sent: runs %q", env.runs)
	}
}

func TestEscWithMainPromptQueuedBehindSubPrompt(t *testing.T) {
	env := newAgentsApp(t, nil)
	a := env.a
	reply := make(chan bool, 1)
	a.deps.Run = cancellableAskRun(env, reply)
	typeText(a, "go")
	_, turn := press(a, "enter")
	a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("ca")})
	a.Update(subEv("s1", "muse", agent.SubStateEvent{ID: "s1", State: agent.StateRunning}))
	sub := make(chan bool, 1)
	a.Update(subEv("s1", "muse", agent.PermissionEvent{ID: "q", Action: "edit", Resource: "a.go", Reply: sub}))
	env.drive(t, func() bool { return len(a.permQ) == 1 }, turn)
	_, cmd := press(a, "ctrl+c")
	env.drive(t, func() bool { return !a.running }, cmd)
	if len(a.permQ) != 0 || a.perm == nil || a.perm.sub != "s1" {
		t.Fatalf("sub prompt not kept alone: perm=%+v queue=%d", a.perm, len(a.permQ))
	}
	select {
	case r := <-sub:
		t.Fatalf("sub prompt answered by the cancel: %v", r)
	default:
	}
	_, next := press(a, "enter")
	env.drive(t, func() bool { return !a.running && len(env.runs) == 2 }, next)
	if env.runs[1] != "ca" {
		t.Errorf("new message not sent: runs %q", env.runs)
	}
}

func TestUnarmedPromptKeepsPickersClosed(t *testing.T) {
	env := newAgentsApp(t, nil)
	a := env.a
	typeText(a, "/")
	a.Update(subEv("s1", "muse", agent.SubStateEvent{ID: "s1", State: agent.StateRunning}))
	a.Update(subEv("s1", "muse", agent.PermissionEvent{ID: "q", Action: "edit", Resource: "a.go", Reply: make(chan bool, 1)}))
	typeText(a, "m")
	if _, open := a.slashCmds(); open {
		t.Error("slash list reopened under the prompt")
	}
	a.input.SetValue("@mu")
	if _, open := a.atMatches(); open {
		t.Error("@ picker reopened under the prompt")
	}
}

// A main-agent request that raced the cancel is answered no at once: no
// dialog, and the turn's end is still read.
func TestPermissionAfterCancelIsDenied(t *testing.T) {
	env := newAgentsApp(t, nil)
	a := env.a
	gate := make(chan struct{})
	reply := make(chan bool, 1)
	a.deps.Run = func(ctx context.Context, text string, out chan<- agent.Event) {
		env.runs = append(env.runs, text)
		if text != "go" {
			out <- agent.TurnDoneEvent{}
			return
		}
		<-ctx.Done()
		<-gate
		rc := make(chan bool, 1)
		out <- agent.PermissionEvent{ID: "p", Action: "shell", Resource: "make", Reply: rc}
		reply <- <-rc
		out <- agent.TurnDoneEvent{Interrupted: true}
	}
	typeText(a, "go")
	_, turn := press(a, "enter")
	if _, cmd := press(a, "esc"); cmd != nil {
		env.drive(t, func() bool { return true }, cmd)
	}
	close(gate)
	env.drive(t, func() bool { return len(reply) == 1 }, turn)
	if <-reply {
		t.Error("request after the cancel was allowed")
	}
	if a.perm != nil {
		t.Error("dialog opened after the cancel")
	}
	env.drive(t, func() bool { return !a.running }) // the wait issued for it reads TurnDone
	typeText(a, "next")
	_, next := press(a, "enter")
	env.drive(t, func() bool { return !a.running && len(env.runs) == 2 }, next)
}

func TestSpacedFileMentionReadsRange(t *testing.T) {
	env := newAgentsApp(t, nil)
	env.ag.Dir = t.TempDir()
	env.ag.Project = project.Find(env.ag.Dir)
	const name = "release notes.md"
	if err := os.WriteFile(filepath.Join(env.ag.Dir, name), []byte("excluded-first\nincluded-second\nincluded-third\nexcluded-fourth\n"), 0600); err != nil {
		t.Fatal(err)
	}
	env.a.mentionFiles = []string{name}
	m := typeText(env.a, "@release")
	press(m, "tab")
	got := env.a.input.Value()
	if got != `@"release notes.md" ` {
		t.Fatalf("completed to %q", got)
	}
	prompt := strings.TrimSpace(got) + "#2-3 summarize"
	if env.a.agentMention(prompt) {
		t.Fatal("completed file routed to a sub-agent")
	}
	env.ag.Rules = manualRules(map[string]string{"read": "allow"})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	env.ag.Run(ctx, prompt, make(chan agent.Event, 64))
	for _, req := range env.prov.requests() {
		for _, msg := range req.Messages {
			if msg.Role == provider.User && strings.Contains(msg.Content, "included-second") && strings.Contains(msg.Content, "included-third") && !strings.Contains(msg.Content, "excluded-") {
				return
			}
		}
	}
	t.Fatal("provider did not receive the selected lines")
}
