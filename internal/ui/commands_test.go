package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/session"
	"github.com/fewmysteriessolved/springcode/internal/tool"
)

// isQuit runs cmd (with a short timeout, since a tick would block) and
// reports whether it yields tea.QuitMsg.
func isQuit(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	ch := make(chan tea.Msg, 1)
	go func() { ch <- cmd() }()
	select {
	case msg := <-ch:
		_, ok := msg.(tea.QuitMsg)
		return ok
	case <-time.After(100 * time.Millisecond):
		return false
	}
}

func names(cs []command) string {
	var n []string
	for _, c := range cs {
		n = append(n, c.Name)
	}
	return strings.Join(n, ",")
}

func sendKey(m tea.Model, k tea.KeyType) (tea.Model, tea.Cmd) { return m.Update(tea.KeyMsg{Type: k}) }

func TestSlashListFilters(t *testing.T) {
	m, _ := newDialogApp(t, nil)
	m = typeText(m, "/mo")
	cmds, open := m.(*app).slashCmds()
	if !open || names(cmds) != "model" {
		t.Fatalf("/mo -> %v %s", open, names(cmds))
	}
	if v := plain(m.View()); !strings.Contains(v, "/model") || strings.Contains(v, "/sessions") {
		t.Errorf("view:\n%s", v)
	}
	m, _ = newDialogApp(t, nil)
	m = typeText(m, "/s")
	if got := names(func() []command { c, _ := m.(*app).slashCmds(); return c }()); got != "sessions,sidebar,statusbar,statusline,stats,shells,skills" {
		t.Errorf("/s -> %s", got)
	}
	m, _ = newDialogApp(t, nil)
	m = typeText(m, "/Qu") // alias, case-insensitive
	if c, _ := m.(*app).slashCmds(); names(c) != "queue,queued,exit" {
		t.Errorf("/Qu -> %s", names(c))
	}
	m, _ = newDialogApp(t, nil)
	m = typeText(m, "/mo del")
	if _, open := m.(*app).slashCmds(); open {
		t.Error("list open after a space")
	}
}

func TestSlashEnterRuns(t *testing.T) {
	m, _ := newDialogApp(t, nil)
	a := m.(*app)
	if !a.sidebarVisible() {
		t.Skip("sidebar not visible at this size")
	}
	m = typeText(m, "/sidebar")
	m, _ = sendKey(m, tea.KeyEnter)
	if a.sidebarVisible() || a.input.Value() != "" {
		t.Errorf("sidebar visible=%v input=%q", a.sidebarVisible(), a.input.Value())
	}
}

func TestSlashTabCompletes(t *testing.T) {
	m, _ := newDialogApp(t, nil)
	m = typeText(m, "/sid")
	m, _ = sendKey(m, tea.KeyTab)
	if v := m.(*app).input.Value(); v != "/sidebar" {
		t.Errorf("input %q", v)
	}
}

func TestSlashUpDownEsc(t *testing.T) {
	m, _ := newDialogApp(t, nil)
	m = typeText(m, "/s")
	m, _ = sendKey(m, tea.KeyDown)
	m, _ = sendKey(m, tea.KeyTab)
	if v := m.(*app).input.Value(); v != "/sidebar" {
		t.Errorf("after down+tab %q", v)
	}
	m, _ = sendKey(m, tea.KeyEsc)
	if _, open := m.(*app).slashCmds(); open || m.(*app).input.Value() != "/sidebar" {
		t.Error("esc should close the list and keep the text")
	}
}

func TestUnknownCommandNotSent(t *testing.T) {
	called := false
	m, _ := newDialogApp(t, func(context.Context, string, chan<- agent.Event) { called = true })
	m = typeText(m, "/unknown")
	m, cmd := sendKey(m, tea.KeyEnter)
	if cmd != nil {
		pump(t, m, cmd)
	}
	if called || m.(*app).running {
		t.Fatal("unknown command was sent to the model")
	}
	if v := plain(m.View()); !strings.Contains(v, "unknown command: /unknown") {
		t.Errorf("no note:\n%s", v)
	}
}

func TestCtrlPMenuRuns(t *testing.T) {
	m, _ := newDialogApp(t, nil)
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
	v := plain(m.View())
	if !strings.Contains(v, "sessions") || !strings.Contains(v, "ctrl+o") {
		t.Fatalf("menu:\n%s", v)
	}
	m = typeText(m, "stat")
	m, _ = sendKey(m, tea.KeyEnter)
	a := m.(*app)
	if a.menu != nil || a.statusbarVisible() {
		t.Errorf("menu=%v statusbar=%v", a.menu != nil, a.statusbarVisible())
	}
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
	m, _ = sendKey(m, tea.KeyEsc)
	if m.(*app).menu != nil {
		t.Error("esc did not close the menu")
	}
}

func TestCtrlPNotOverPermission(t *testing.T) {
	m, _ := newDialogApp(t, nil)
	m.(*app).openPermission(agent.PermissionEvent{Action: "shell", Resource: "ls", Reply: make(chan bool, 1)})
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
	if m.(*app).menu != nil {
		t.Error("menu opened over the permission box")
	}
}

func TestTabTogglesMode(t *testing.T) {
	m, ag := newDialogApp(t, nil)
	m, _ = sendKey(m, tea.KeyTab)
	if !ag.Plan || !strings.Contains(plain(m.View()), "PLAN") {
		t.Fatalf("plan=%v view:\n%s", ag.Plan, plain(m.View()))
	}
	if m.(*app).input.Value() != "" {
		t.Error("tab reached the textarea")
	}
	m, _ = sendKey(m, tea.KeyTab)
	if ag.Plan || !strings.Contains(plain(m.View()), "BUILD") {
		t.Error("second tab did not return to BUILD")
	}
}

func TestModeWhileBusyAppliesNextTurn(t *testing.T) {
	release := make(chan struct{})
	m, ag := newDialogApp(t, func(ctx context.Context, _ string, out chan<- agent.Event) {
		<-release
		out <- agent.TurnDoneEvent{}
	})
	m = typeText(m, "go")
	m, cmd := sendKey(m, tea.KeyEnter)
	m, _ = sendKey(m, tea.KeyTab)
	if ag.Plan {
		t.Fatal("agent mode changed mid-turn")
	}
	if !strings.Contains(plain(m.View()), "mode: PLAN (from next message)") {
		t.Error("no busy note")
	}
	close(release)
	pump(t, m, cmd)
	if !ag.Plan {
		t.Error("mode not applied after the turn")
	}
}

func TestPlanModeShrinksUsage(t *testing.T) {
	store := session.Store{Root: t.TempDir()}
	ag := sessionAgent(t, store)
	a := New(Deps{Agent: ag, Config: testConfig(), Store: store, Spring: spring()}).(*app)
	before := a.usage
	a.setMode(modePlan)
	if a.usage.Tools >= before.Tools || a.usage.System <= before.System {
		t.Errorf("usage before %+v after %+v", before, a.usage)
	}
}

func TestTabInSlashListCompletes(t *testing.T) {
	m, ag := newDialogApp(t, nil)
	m = typeText(m, "/pl")
	m, _ = sendKey(m, tea.KeyTab)
	if m.(*app).mode != modeBuild || ag.Plan || m.(*app).input.Value() != "/plan" {
		t.Errorf("mode=%s input=%q", m.(*app).mode, m.(*app).input.Value())
	}
}

func TestNewSession(t *testing.T) {
	store := session.Store{Root: t.TempDir()}
	ag := sessionAgent(t, store, provider.Message{Role: provider.User, Content: "old question"},
		provider.Message{Role: provider.Assistant, Content: "old answer"})
	ag.Tools = tool.NewRegistry(tool.Builtins()...)
	_ = permission.Rules{}
	m, _ := New(Deps{Agent: ag, Config: testConfig(), Store: store, Spring: spring()}).Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	a := m.(*app)
	oldID := ag.Session.Meta.ID
	if !strings.Contains(plain(m.View()), "old answer") {
		t.Fatal("setup: no old chat")
	}
	m = typeText(m, "/new")
	m, _ = sendKey(m, tea.KeyEnter)
	if ag.Session.Meta.ID == oldID || len(ag.Session.Messages) != 0 {
		t.Errorf("session not fresh: %s %d", ag.Session.Meta.ID, len(ag.Session.Messages))
	}
	if strings.Contains(plain(m.View()), "old answer") || a.sessionTitle != "" {
		t.Error("chat or title not reset")
	}
	if a.usage.Total == 0 || a.usage.Chat != 0 {
		t.Errorf("usage %+v", a.usage)
	}
	// refused while busy
	a.running = true
	id := ag.Session.Meta.ID
	a.newSession()
	if ag.Session.Meta.ID != id {
		t.Error("new session started while busy")
	}
}

func TestCopyNoAnswer(t *testing.T) {
	var copied []string
	old := writeOSC52
	writeOSC52 = func(s string) { copied = append(copied, s) }
	defer func() { writeOSC52 = old }()
	m, _ := newDialogApp(t, nil)
	m = typeText(m, "/copy")
	m, _ = sendKey(m, tea.KeyEnter)
	if !strings.Contains(plain(m.View()), "nothing to copy") || len(copied) != 0 {
		t.Errorf("copied=%v view:\n%s", copied, plain(m.View()))
	}
	a := m.(*app)
	a.chat.items = append(a.chat.items, &item{kind: itemAssistant, text: "**raw** answer", final: true})
	a.copyLast()
	if len(copied) != 1 || copied[0] != "**raw** answer" || !strings.Contains(plain(a.View()), "copied") {
		t.Errorf("copied=%v", copied)
	}
}

func TestHelpListsCommands(t *testing.T) {
	m, _ := newDialogApp(t, nil)
	m, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: strings.Count(helpText(), "\n") + 20})
	m = typeText(m, "/help")
	m, _ = sendKey(m, tea.KeyEnter)
	if v := plain(m.View()); !strings.Contains(v, "/statusbar") || !strings.Contains(v, "ctrl+p") {
		t.Errorf("help:\n%s", v)
	}
}

func TestExitCommandQuitsAtOnce(t *testing.T) {
	m, _ := newDialogApp(t, nil)
	m = typeText(m, "/exit")
	_, cmd := sendKey(m, tea.KeyEnter)
	if !isQuit(cmd) {
		t.Error("/exit did not quit")
	}
}

func TestCtrlCTwiceQuits(t *testing.T) {
	m, _ := newDialogApp(t, nil)
	m, cmd := press(m, "ctrl+c")
	if isQuit(cmd) {
		t.Fatal("first ctrl+c quit")
	}
	if !strings.Contains(plain(m.View()), "press ctrl+c again to exit") {
		t.Errorf("no hint:\n%s", plain(m.View()))
	}
	_, cmd = press(m, "ctrl+c")
	if !isQuit(cmd) {
		t.Fatal("second ctrl+c did not quit")
	}
}

func TestCtrlCHintTimesOut(t *testing.T) {
	m, _ := newDialogApp(t, nil)
	m, _ = press(m, "ctrl+c")
	m, _ = m.Update(exitTimeoutMsg{seq: m.(*app).exitSeq})
	if strings.Contains(plain(m.View()), "press ctrl+c again") {
		t.Error("hint survived the timeout")
	}
	m, cmd := press(m, "ctrl+c")
	if isQuit(cmd) || !strings.Contains(plain(m.View()), "press ctrl+c again") {
		t.Error("ctrl+c after timeout should only arm again")
	}
}

func TestCtrlCOtherKeyClearsHint(t *testing.T) {
	m, _ := newDialogApp(t, nil)
	m, _ = press(m, "ctrl+c")
	m = typeText(m, "x")
	m, cmd := press(m, "ctrl+c")
	if isQuit(cmd) {
		t.Error("quit after an intervening key")
	}
}

func TestCtrlCCancelsTurnNotQuit(t *testing.T) {
	m := newTestApp(func(ctx context.Context, _ string, out chan<- agent.Event) {
		<-ctx.Done()
		out <- agent.TurnDoneEvent{Interrupted: true}
	})
	m = typeText(m, "go")
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m, c := press(m, "ctrl+c")
	if isQuit(c) || m.(*app).exitArmed {
		t.Fatal("ctrl+c during a turn must only cancel")
	}
	pump(t, m, cmd)
	if m.(*app).running {
		t.Error("turn not cancelled")
	}
}

func TestCtrlCClosesUIFirst(t *testing.T) {
	m, _ := newDialogApp(t, nil)
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
	m, _ = press(m, "ctrl+c")
	if m.(*app).menu != nil || m.(*app).exitArmed {
		t.Error("menu: ctrl+c should close it without arming")
	}
	m = typeText(m, "/s")
	m, _ = press(m, "ctrl+c")
	if _, open := m.(*app).slashCmds(); open || m.(*app).exitArmed {
		t.Error("slash list: ctrl+c should close it without arming")
	}
	m, _ = press(m, "ctrl+o")
	m, _ = press(m, "ctrl+c")
	if m.(*app).dlg != nil || m.(*app).exitArmed {
		t.Error("dialog: ctrl+c should close it without arming")
	}
}

func TestStaleExitTimeoutIgnored(t *testing.T) {
	m, _ := newDialogApp(t, nil)
	m, _ = press(m, "ctrl+c")
	stale := m.(*app).exitSeq
	m = typeText(m, "x") // clears the hint
	m, _ = press(m, "ctrl+c")
	m, _ = m.Update(exitTimeoutMsg{seq: stale})
	if !m.(*app).exitArmed {
		t.Fatal("stale timer cleared the new hint")
	}
	_, cmd := press(m, "ctrl+c")
	if !isQuit(cmd) {
		t.Fatal("second ctrl+c inside the window did not quit")
	}
}

func TestPermissionClosesMenu(t *testing.T) {
	m, _ := newDialogApp(t, nil)
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
	m, _ = m.Update(agentMsg{ev: agent.PermissionEvent{Action: "shell", Resource: "ls", Reply: make(chan bool, 1)}})
	a := m.(*app)
	if a.menu != nil || a.perm == nil || !strings.Contains(plain(m.View()), "Allow shell") {
		t.Errorf("menu=%v perm=%v", a.menu != nil, a.perm != nil)
	}
	m, _ = newDialogApp(t, nil)
	m = typeText(m, "/s")
	m, _ = m.Update(agentMsg{ev: agent.PermissionEvent{Action: "shell", Resource: "ls", Reply: make(chan bool, 1)}})
	if _, open := m.(*app).slashCmds(); open {
		t.Error("slash list still open over the permission box")
	}
}

func TestTitleMsgSyncsSidebar(t *testing.T) {
	m, ag := newDialogApp(t, nil)
	if err := ag.Session.SetTitle("Model written title"); err != nil {
		t.Fatal(err)
	}
	m, _ = m.Update(TitleMsg{})
	if got := m.(*app).sessionTitle; got != "Model written title" {
		t.Fatalf("sessionTitle %q", got)
	}
}
