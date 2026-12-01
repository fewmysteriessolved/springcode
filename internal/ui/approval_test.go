package ui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fewmysteriessolved/springcode/internal/agent"
)

const (
	noteManual = "manual: asks before edits, commands and MCP tools"
	noteAuto   = "auto: only your ask rules and .env files ask"
)

// autoApp is a dialog app in auto mode.
func autoApp(t *testing.T, run func(context.Context, string, chan<- agent.Event)) (tea.Model, *agent.Agent) {
	t.Helper()
	m, ag := newDialogApp(t, run)
	ag.Rules.Mode().SetManual(false)
	return m, ag
}

func lastNote(a *app) string {
	if n := len(a.chat.items); n > 0 && a.chat.items[n-1].kind == itemNote {
		return a.chat.items[n-1].text
	}
	return ""
}

func TestShiftTabToggles(t *testing.T) {
	m, ag := autoApp(t, nil)
	a := m.(*app)
	mode := ag.Rules.Mode()
	want := func(manual bool, when string) {
		t.Helper()
		if mode.Manual() != manual {
			t.Fatalf("%s: manual = %v, want %v", when, mode.Manual(), manual)
		}
	}
	sendKey(m, tea.KeyShiftTab)
	want(true, "first")
	if got := lastNote(a); got != noteManual {
		t.Errorf("note %q", got)
	}
	if decide(ag.Rules, "shell", "ls") != "ask" {
		t.Error("shell does not ask in manual")
	}
	sendKey(m, tea.KeyShiftTab)
	want(false, "second")
	if got := lastNote(a); got != noteAuto {
		t.Errorf("note %q", got)
	}
	if a.mode != modeBuild || ag.Plan {
		t.Error("shift+tab changed the BUILD mode")
	}

	// While typing, with the slash list open, and in PLAN.
	typeText(m, "/mo")
	sendKey(m, tea.KeyShiftTab)
	want(true, "slash list")
	if got := a.input.Value(); got != "/mo" {
		t.Errorf("input %q", got)
	}
	a.input.SetValue("")
	a.setMode(modePlan)
	sendKey(m, tea.KeyShiftTab)
	want(false, "plan")
	if !ag.Plan {
		t.Error("shift+tab left PLAN")
	}

	// Open dialogs keep the key.
	for name, open := range map[string]func(){
		"menu": func() { a.menu = &cmdMenu{} }, "model": a.openPicker,
		"mcp": func() { a.mcpv = &mcpView{} }, "config": a.openConfig, "skills": func() { a.skv = &skillsView{} },
	} {
		open()
		if a.dialogView() == "" {
			t.Fatalf("%s did not open", name)
		}
		sendKey(m, tea.KeyShiftTab)
		want(false, name+" dialog")
		a.menu, a.dlg, a.mcpv, a.cfgv, a.skv = nil, nil, nil, nil, nil
	}

	runCommand(a, "manual")
	want(true, "/manual")
	runCommand(a, "manual")
	want(true, "/manual again")
	runCommand(a, "auto")
	want(false, "/auto")
	if got := lastNote(a); got != noteAuto {
		t.Errorf("note %q", got)
	}

	// Without an agent there is nothing to switch.
	sendKey(New(Deps{}), tea.KeyShiftTab)
}

func TestToggleWhileRunning(t *testing.T) {
	release := make(chan struct{})
	m, ag := autoApp(t, func(_ context.Context, _ string, out chan<- agent.Event) {
		<-release
		out <- agent.TurnDoneEvent{}
	})
	m, cmd := startTurn(t, m)
	a := m.(*app)
	sendKey(m, tea.KeyShiftTab)
	if !a.running || !ag.Rules.Mode().Manual() || lastNote(a) != noteManual {
		t.Fatalf("running %v, manual %v, note %q", a.running, ag.Rules.Mode().Manual(), lastNote(a))
	}
	typeText(m, "/auto")
	sendKey(m, tea.KeyEnter)
	if !a.running || ag.Rules.Mode().Manual() {
		t.Error("/auto did not switch during the turn")
	}
	close(release)
	pump(t, m, cmd)
}

// A prompt that takes keys keeps shift+tab; under an unarmed one it toggles.
// Either way the prompt stays until answered.
func TestTogglePromptStays(t *testing.T) {
	m, ag := newDialogApp(t, nil)
	a := m.(*app)
	mode := ag.Rules.Mode()
	typeText(a, "ca")
	reply := make(chan bool, 1)
	a.Update(subEv("s1", "muse", agent.SubStateEvent{ID: "s1", State: agent.StateRunning}))
	a.Update(subEv("s1", "muse", agent.PermissionEvent{ID: "q", Action: "shell", Resource: "ls", Reply: reply}))
	if a.perm == nil || a.perm.armed {
		t.Fatal("want an unarmed prompt")
	}
	p := a.perm
	sendKey(a, tea.KeyShiftTab)
	if mode.Manual() {
		t.Error("an unarmed prompt blocked shift+tab")
	}
	if a.perm != p || len(reply) != 0 || a.input.Value() != "ca" {
		t.Fatalf("prompt %v, replies %d, input %q", a.perm, len(reply), a.input.Value())
	}
	a.perm.armed = true
	sendKey(a, tea.KeyShiftTab)
	if mode.Manual() || a.perm != p || len(reply) != 0 {
		t.Error("an armed prompt let shift+tab through")
	}
	press(a, "n")
	if <-reply || a.perm != nil {
		t.Error("the prompt did not take its answer")
	}
}

func TestStatusShowsApproval(t *testing.T) {
	m, ag := autoApp(t, nil)
	a := m.(*app)
	want := func(s string) {
		t.Helper()
		if got := statusbarLine(a); !strings.HasPrefix(got, s+" │") {
			t.Errorf("status bar %q, want %q first", got, s)
		}
	}
	want("BUILD AUTO")
	sendKey(m, tea.KeyShiftTab)
	want("BUILD MANUAL")
	a.setMode(modePlan)
	want("PLAN MANUAL")
	a.mode = "muse"
	ag.Rules.Mode().SetManual(false)
	want("MUSE AUTO")
}

// The mode belongs to the run: a new or another session, and a primary agent,
// keep it, and no file is written.
func TestApprovalKept(t *testing.T) {
	path := springFile(t, "{}\n")
	env := newAgentsApp(t, nil)
	env.a.deps.SpringPath = path
	env.ag.Rules.Mode().SetManual(false)
	sendKey(env.a, tea.KeyShiftTab)
	first := env.ag.Session
	runCommand(env.a, "new")
	if env.ag.Session == first || statusWord(env.a) != "MANUAL" {
		t.Error("/new changed the mode")
	}
	env.a.setMode("boss")
	if statusWord(env.a) != "MANUAL" {
		t.Error("a primary agent changed the mode")
	}
	sendKey(env.a, tea.KeyShiftTab)
	env.a.setMode(modeBuild)
	if statusWord(env.a) != "AUTO" {
		t.Error("leaving the primary agent brought the old mode back")
	}
	if got := readJSON(t, path); at(got, "approval") != nil {
		t.Errorf("approval written: %v", got)
	}
}

func statusWord(a *app) string {
	return strings.Fields(statusbarLine(a))[1]
}

func TestHelpListsApproval(t *testing.T) {
	for _, s := range []string{"shift+tab auto/manual", "/auto  ", "/manual  "} {
		if !strings.Contains(helpText(), s) {
			t.Errorf("help lacks %q:\n%s", s, helpText())
		}
	}
}
