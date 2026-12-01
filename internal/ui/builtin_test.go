package ui

import (
	"context"
	"strings"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/agents"
	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/provider"
)

func rule(action, effect string) permission.Rule {
	return permission.Rule{Action: action, Resource: "*", Effect: effect, Source: "/c/opencode.json"}
}

func f64(v float64) *float64 { return &v }

var builtinDefs = []agents.Def{
	{Name: "build", Mode: agents.ModePrimary, Prompt: "build prompt", Steps: 5, Temperature: f64(0.3),
		Tools: map[string]bool{"grep": false}, Rules: []permission.Rule{rule("edit", permission.Deny)}},
	{Name: "plan", Mode: agents.ModePrimary, Prompt: "plan prompt", Model: "lmonster/muse-glimmer", Steps: 7, Temperature: f64(0.1),
		Rules: []permission.Rule{rule("shell", permission.Allow)}},
	{Name: "mason", Mode: agents.ModeSubagent, Description: "builds walls"},
}

func TestBuildAgentApplies(t *testing.T) {
	env := newEnv(t, nil, builtinDefs)
	ag := env.ag
	if ag.Prompt != "build prompt" || ag.Steps != 5 || ag.Temperature == nil || *ag.Temperature != 0.3 {
		t.Errorf("prompt %q steps %d temperature %v", ag.Prompt, ag.Steps, ag.Temperature)
	}
	if _, ok := ag.Tools.Get("grep"); ok || decide(ag.Rules, "edit", "x") != permission.Deny {
		t.Error("tools and rules of build not applied")
	}
	// A sub-agent starts from the plain config: BUILD's tools, prompt and
	// temperature are not its own.
	env.ag.Provider = env.prov
	_, err := env.runner.Start(context.Background(), "mason", "d", "go", "", false)
	if err != nil {
		t.Fatal(err)
	}
	env.drive(t, func() bool { s := env.runner.Pending(); return s > 0 }, env.a.waitSub())
	reqs := env.prov.requests()
	if len(reqs) != 1 || !toolNames(reqs[0])["grep"] || reqs[0].Temperature != nil {
		t.Fatalf("sub-agent request %+v", reqs)
	}
	if strings.Contains(reqs[0].Messages[0].Content, "build prompt") {
		t.Error("the sub-agent got build's prompt")
	}
}

// BUILD's own grants, rules and setup come back exactly.
func TestTabRestoresBuild(t *testing.T) {
	env := newEnv(t, nil, builtinDefs)
	a, ag := env.a, env.ag
	if err := ag.Rules.Always([]permission.Request{{Action: "webfetch"}}); err != nil {
		t.Fatal(err)
	}
	tools := len(ag.Tools.List())
	press(a, "tab")
	if a.modelRef != "lmonster/muse-glimmer" || ag.Model != "meta/muse-glimmer" {
		t.Errorf("plan's model not applied: %s %s", a.modelRef, ag.Model)
	}
	if a.mode != modePlan || !ag.Plan || ag.Prompt != "plan prompt" || ag.Steps != 7 || *ag.Temperature != 0.1 ||
		decide(ag.Rules, "shell", "x") != permission.Allow || decide(ag.Rules, "edit", "x") == permission.Deny {
		t.Fatalf("plan not applied: %q %d %v", ag.Prompt, ag.Steps, ag.Temperature)
	}
	if _, ok := ag.Tools.Get("grep"); !ok {
		t.Error("plan took build's tool filter")
	}
	press(a, "tab")
	if a.mode != modeBuild || ag.Plan || ag.Prompt != "build prompt" || ag.Steps != 5 || *ag.Temperature != 0.3 {
		t.Fatalf("build not restored: %s %q %d", a.mode, ag.Prompt, ag.Steps)
	}
	if a.modelRef != "lmonster/other" || ag.Model != "meta/other" {
		t.Errorf("model not restored: %s %s", a.modelRef, ag.Model)
	}
	if decide(ag.Rules, "edit", "x") != permission.Deny || decide(ag.Rules, "webfetch", "x") != permission.Allow {
		t.Error("build's rules or its always grant lost")
	}
	if _, ok := ag.Tools.Get("grep"); ok || len(ag.Tools.List()) != tools {
		t.Error("build's tools not restored")
	}
	// A /config switch reaches the rules of the mode left and the plain ones.
	press(a, "tab")
	a.setRule("shell", permission.Deny)
	press(a, "tab")
	if decide(ag.Rules, "shell", "x") != permission.Deny {
		t.Error("switch lost on the way back to BUILD")
	}
	if b := env.runner.Base(); b == nil || decide(b.Rules, "shell", "x") != permission.Deny || decide(b.Rules, "edit", "x") == permission.Deny {
		t.Error("the runner's plain rules")
	}
}

// A run of the main agent that calls shell once.
type shellOnce struct{ calls int }

func (p *shellOnce) Stream(_ context.Context, _ provider.Request) (<-chan provider.Event, error) {
	ch := make(chan provider.Event, 3)
	if p.calls == 0 {
		ch <- provider.Event{Kind: provider.ToolCallDone, Call: provider.ToolCall{ID: "s1", Name: "shell", Args: `{"command":"echo hi"}`}}
	} else {
		ch <- provider.Event{Kind: provider.TextDelta, Text: "done"}
	}
	p.calls++
	ch <- provider.Event{Kind: provider.Done}
	close(ch)
	return ch, nil
}

func TestPlanAgentCannotLoosen(t *testing.T) {
	env := newEnv(t, nil, builtinDefs) // plan allows shell
	a, ag := env.a, env.ag
	press(a, "tab")
	if decide(ag.Rules, "shell", "echo hi") != permission.Allow {
		t.Fatal("plan's rule not applied")
	}
	ag.Provider = &shellOnce{}
	out := make(chan agent.Event)
	go func() { ag.Run(context.Background(), "go", out); close(out) }()
	asked := false
	for ev := range out {
		if p, ok := ev.(agent.PermissionEvent); ok {
			asked = p.Action == "shell"
			p.Reply <- false
		}
	}
	if !asked {
		t.Error("shell ran in PLAN without asking")
	}
}

func TestBuiltinsNotOffered(t *testing.T) {
	defs := []agents.Def{
		{Name: "build", Mode: agents.ModeAll, Description: "b"},
		{Name: "plan", Mode: agents.ModeAll, Description: "p"},
		{Name: "Plan", Mode: agents.ModeSubagent, Description: "p"},
		{Name: "muse", Mode: agents.ModeAll, Description: "m"},
	}
	env := newEnv(t, nil, defs)
	a := env.a
	if got := strings.Join(a.modes(), ","); got != "BUILD,PLAN,muse" {
		t.Errorf("modes %s", got)
	}
	var subs []string
	for _, d := range env.runner.SubDefs() {
		subs = append(subs, d.Name)
	}
	if strings.Join(subs, ",") != "muse" {
		t.Errorf("sub-agents %v", subs)
	}
	for _, d := range a.atDefs() {
		if d.IsBuiltin() {
			t.Errorf("@%s offered", d.Name)
		}
	}
	if _, err := env.runner.Start(context.Background(), "build", "d", "x", "", false); err == nil {
		t.Error("build started as a sub-agent")
	}
}

func TestConfigRowSetByAgent(t *testing.T) {
	env := newEnv(t, nil, builtinDefs)
	a := env.a
	// The project's own lock still shows with an agent's rules active.
	cfg := testConfig()
	cfg.Permissions = permission.Set{Project: []permission.Rule{{Action: "shell", Resource: "*", Effect: "ask", Source: "/proj/opencode.json"}}}
	a.deps.Config = cfg
	env.ag.Rules = permission.NewRules(nil, cfg.Permissions, nil).With(builtinDefs[0].Rules)
	if e, file := a.rule("shell"); e != permission.Ask || file != "opencode.json" {
		t.Errorf("project lock: %q %q", e, file)
	}
	if e, file := a.rule("edit"); e != permission.Deny || file != "agent build" {
		t.Errorf("agent rule: %q %q", e, file)
	}
	a.cfgv = &configView{}
	a.cycleRule("edit")
	if !strings.Contains(a.cfgv.msg, "set by agent build; not changed") || decide(env.ag.Rules, "edit", "x") != permission.Deny {
		t.Errorf("msg %q", a.cfgv.msg)
	}
}
