package ui

import (
	"context"
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/config"
	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/session"
)

// manualRules asks before edits, commands and MCP tools, under cfg's rules.
func manualRules(cfg map[string]string) permission.Rules {
	var global []permission.Rule
	for action, effect := range cfg {
		global = append(global, permission.Rule{Action: action, Resource: "*", Effect: effect})
	}
	r := permission.NewRules(new(permission.Mode), permission.Set{Global: global}, nil)
	r.Mode().SetManual(true)
	return r
}

// decide is r's effect for one resource.
func decide(r permission.Rules, action, resource string) string {
	return r.Decide(permission.Request{Action: action, Resources: []string{resource}}).Effect
}

func press(m tea.Model, s string) (tea.Model, tea.Cmd) {
	switch s {
	case "enter":
		return m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	case "esc":
		return m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	case "ctrl+o":
		return m.Update(tea.KeyMsg{Type: tea.KeyCtrlO})
	case "ctrl+s":
		return m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	case "ctrl+c":
		return m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	case "tab":
		return m.Update(tea.KeyMsg{Type: tea.KeyTab})
	}
	return m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)})
}

func testConfig() *config.Config {
	return &config.Config{
		Model: "lmonster/other",
		Providers: map[string]config.Provider{
			"lmonster": {ID: "lmonster", Name: "LMonster", BaseURL: "http://127.0.0.1:1/v1", Supported: true,
				Models: map[string]config.Model{
					"other":        {Name: "other", ModelID: "meta/other", Context: 1000},
					"muse-glimmer": {Name: "muse-glimmer", ModelID: "meta/muse-glimmer", Context: 8192},
				}},
			"claude": {ID: "claude", Name: "Claude", Supported: false,
				Models: map[string]config.Model{"sonnet": {Name: "sonnet", ModelID: "sonnet"}}},
		},
	}
}

func newDialogApp(t *testing.T, run func(ctx context.Context, text string, out chan<- agent.Event)) (tea.Model, *agent.Agent) {
	t.Helper()
	store := session.Store{Root: t.TempDir()}
	sess, err := store.New("/proj", "meta/other")
	if err != nil {
		t.Fatal(err)
	}
	ag := &agent.Agent{Model: "meta/other", Rules: manualRules(nil), Session: sess, Dir: "/proj"}
	m := New(Deps{Agent: ag, Config: testConfig(), Store: store, Run: run})
	m, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	return m, ag
}

// selectRef moves the open dialog list's cursor onto the entry with the ref.
func selectRef(t *testing.T, m tea.Model, ref string) {
	t.Helper()
	l := &m.(*app).dlg.list
	for i, it := range l.Items() {
		if pi, ok := it.(pickItem); ok && pi.ref == ref {
			l.Select(i)
			return
		}
	}
	t.Fatalf("no entry %q", ref)
}

func permissionRun(replies chan bool, n int) func(context.Context, string, chan<- agent.Event) {
	return func(ctx context.Context, text string, out chan<- agent.Event) {
		for i := 0; i < n; i++ {
			rc := make(chan bool, 1)
			out <- agent.PermissionEvent{ID: "p", Action: "edit", Resource: "a.go", Reply: rc,
				Asks: []permission.Request{{Action: "edit", Resources: []string{"a.go"}}}}
			replies <- <-rc
		}
		out <- agent.TurnDoneEvent{}
	}
}

func startTurn(t *testing.T, m tea.Model) (tea.Model, tea.Cmd) {
	m = typeText(m, "go")
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	// Run until the dialog (or the end) is reached.
	return m, cmd
}

func TestPermissionYes(t *testing.T) {
	replies := make(chan bool, 1)
	m, _ := newDialogApp(t, permissionRun(replies, 1))
	m, cmd := startTurn(t, m)
	msg := cmd() // batch
	for _, c := range msg.(tea.BatchMsg) {
		if c == nil {
			continue
		}
		if am, ok := c().(agentMsg); ok {
			m, _ = m.Update(am)
		}
	}
	v := plain(m.View())
	if !strings.Contains(v, "Allow edit: a.go?") || !strings.Contains(v, "[y] yes  [a] always this session  [n] no") {
		t.Fatalf("dialog missing:\n%s", v)
	}
	m, cmd = press(m, "y")
	m = pump(t, m, cmd)
	if got := <-replies; !got {
		t.Error("expected true reply")
	}
	if m.(*app).perm != nil {
		t.Error("dialog still open")
	}
}

func TestPermissionAlways(t *testing.T) {
	replies := make(chan bool, 2)
	m, ag := newDialogApp(t, permissionRun(replies, 1))
	m, cmd := startTurn(t, m)
	for _, c := range cmd().(tea.BatchMsg) {
		if c == nil {
			continue
		}
		if am, ok := c().(agentMsg); ok {
			m, _ = m.Update(am)
		}
	}
	m, cmd = press(m, "a")
	m = pump(t, m, cmd)
	if !<-replies {
		t.Error("expected true reply")
	}
	if decide(ag.Rules, "edit", "anything") != permission.Allow {
		t.Error("edit not allowed for the session")
	}
	if m.(*app).perm != nil {
		t.Error("dialog open")
	}
}

func TestPermissionEscDenies(t *testing.T) {
	replies := make(chan bool, 1)
	m, _ := newDialogApp(t, permissionRun(replies, 1))
	m, cmd := startTurn(t, m)
	for _, c := range cmd().(tea.BatchMsg) {
		if c == nil {
			continue
		}
		if am, ok := c().(agentMsg); ok {
			m, _ = m.Update(am)
		}
	}
	m, cmd = press(m, "esc")
	pump(t, m, cmd)
	if <-replies {
		t.Error("esc should deny")
	}
}

func TestPermissionCtrlCCancelsTurn(t *testing.T) {
	replies := make(chan bool, 1)
	m, _ := newDialogApp(t, permissionRun(replies, 1))
	m, cmd := startTurn(t, m)
	for _, c := range cmd().(tea.BatchMsg) {
		if c == nil {
			continue
		}
		if am, ok := c().(agentMsg); ok {
			m, _ = m.Update(am)
		}
	}
	m, cmd = press(m, "ctrl+c")
	m = pump(t, m, cmd)
	if <-replies {
		t.Error("ctrl+c should not allow")
	}
	a := m.(*app)
	if a.perm != nil || a.running {
		t.Errorf("perm=%v running=%v", a.perm, a.running)
	}
}

func TestPickerUnsupportedDisabled(t *testing.T) {
	m, ag := newDialogApp(t, nil)
	m, _ = press(m, "ctrl+o")
	v := plain(m.View())
	if !strings.Contains(v, "not supported yet") {
		t.Fatalf("picker missing marker:\n%s", v)
	}
	selectRef(t, m, "claude/sonnet")
	m, _ = press(m, "enter")
	if m.(*app).dlg == nil {
		t.Error("picker closed on unsupported entry")
	}
	if ag.Model != "meta/other" {
		t.Errorf("model changed to %q", ag.Model)
	}
}

func TestPickerSwitch(t *testing.T) {
	m, ag := newDialogApp(t, nil)
	m, _ = press(m, "ctrl+o")
	selectRef(t, m, "lmonster/muse-glimmer")
	m, cmd := press(m, "enter")
	m = pump(t, m, cmd)
	if ag.Model != "meta/muse-glimmer" {
		t.Errorf("Agent.Model = %q", ag.Model)
	}
	if ag.Provider == nil {
		t.Error("provider not set")
	}
	a := m.(*app)
	if a.dlg != nil {
		t.Error("picker still open")
	}
	if a.deps.Window != 8192 {
		t.Errorf("window = %d", a.deps.Window)
	}
	if !strings.Contains(plain(m.View()), "muse-glimmer") {
		t.Errorf("status bar lacks model:\n%s", plain(m.View()))
	}
}

func TestPickerRefusedWhileBusy(t *testing.T) {
	block := make(chan struct{})
	defer close(block)
	m, _ := newDialogApp(t, func(ctx context.Context, text string, out chan<- agent.Event) { <-block })
	m, _ = startTurn(t, m)
	m, _ = press(m, "ctrl+o")
	a := m.(*app)
	if a.dlg != nil {
		t.Error("picker opened while busy")
	}
	if !strings.Contains(plain(m.View()), "busy") {
		t.Errorf("no notice:\n%s", plain(m.View()))
	}
}

func TestResumeSession(t *testing.T) {
	m, ag := newDialogApp(t, nil)
	store := m.(*app).deps.Store
	old, err := store.New("/proj", "meta/other")
	if err != nil {
		t.Fatal(err)
	}
	if err := old.SetTitle("old chat"); err != nil {
		t.Fatal(err)
	}
	old.Append(provider.Message{Role: provider.User, Content: "question one"})
	old.Append(provider.Message{Role: provider.Assistant, Content: "answer one"})

	m, _ = press(m, "ctrl+s")
	if !strings.Contains(plain(m.View()), "old chat") {
		t.Fatalf("session list missing title:\n%s", plain(m.View()))
	}
	// Entries are newest first; pick the stored one by title.
	l := &m.(*app).dlg.list
	for i, it := range l.Items() {
		if si, ok := it.(sessionItem); ok && si.meta.ID == old.Meta.ID {
			l.Select(i)
		}
	}
	m, cmd := press(m, "enter")
	m = pump(t, m, cmd)
	v := plain(m.View())
	if !strings.Contains(v, "question one") || !strings.Contains(v, "answer one") {
		t.Errorf("chat not rebuilt:\n%s", v)
	}
	if ag.Session.Meta.ID != old.Meta.ID || len(ag.Session.Messages) != 2 {
		t.Errorf("agent session not switched: %+v", ag.Session.Meta)
	}
}

func TestPermissionBoxShowsPreviewAboveInput(t *testing.T) {
	m, _ := newDialogApp(t, nil)
	m, _ = m.Update(agentMsg{ev: agent.TextEvent{Text: "visible chat text"}})
	var lines []string
	lines = append(lines, "--- a.txt", "+++ a.txt", "@@ -1,40 +1,40 @@")
	for i := 1; i <= 30; i++ {
		lines = append(lines, fmt.Sprintf("+added%02d", i))
	}
	m, _ = m.Update(agentMsg{ev: agent.PermissionEvent{ID: "p", Action: "edit", Resource: "a.txt", Preview: strings.Join(lines, "\n"), Reply: make(chan bool, 1)}})
	v := plain(m.View())
	for _, want := range []string{"visible chat text", "Allow edit: a.txt?", "+added01", "more lines", "[y] yes"} {
		if !strings.Contains(v, want) {
			t.Errorf("missing %q:\n%s", want, v)
		}
	}
	if strings.Contains(v, "+added30") {
		t.Errorf("preview not capped:\n%s", v)
	}
	if h := strings.Count(v, "\n") + 1; h != 30 {
		t.Errorf("view is %d lines, want 30", h)
	}
	m, _ = press(m, "n")
	if strings.Contains(plain(m.View()), "Allow edit") {
		t.Error("box still shown after answering")
	}
}

func TestPermissionPreviewCapAt20Lines(t *testing.T) {
	m, _ := newDialogApp(t, nil)
	m, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 60})
	var lines []string
	for i := 1; i <= 50; i++ {
		lines = append(lines, fmt.Sprintf("+added%02d", i))
	}
	m, _ = m.Update(agentMsg{ev: agent.PermissionEvent{ID: "p", Action: "write", Resource: "a.txt", Preview: strings.Join(lines, "\n"), Reply: make(chan bool, 1)}})
	v := plain(m.View())
	if !strings.Contains(v, "+added20") || strings.Contains(v, "+added21") || !strings.Contains(v, "… 30 more lines") {
		t.Errorf("cap wrong:\n%s", v)
	}
}

// A stored sub-agent result is not shown as something the user typed.
func TestResumedBackgroundResultRow(t *testing.T) {
	items := itemsFromMessages([]provider.Message{
		{Role: provider.User, Content: "fix it"},
		{Role: provider.User, Content: `<background-result agent="muse" id="s1">done: renamed</background-result>`},
	})
	if len(items) != 2 || items[0].kind != itemUser {
		t.Fatalf("items = %+v", items)
	}
	if it := items[1]; it.kind != itemNote || it.text != "◆ muse result" {
		t.Errorf("result row = %+v", it)
	}
}

func TestPermissionListsOtherAsks(t *testing.T) {
	m, _ := newDialogApp(t, nil)
	m, _ = m.Update(agentMsg{ev: agent.PermissionEvent{ID: "p", Action: "shell", Resource: "cat /etc/x", Reply: make(chan bool, 1),
		Asks: []permission.Request{
			{Action: "external_directory", Resources: []string{"/etc/*", "/" + strings.Repeat("long", 60) + "/*"}},
			{Action: "shell", Resources: []string{"cat /etc/x"}, Save: []string{"cat *"}},
		}}})
	v := plain(m.View())
	for _, want := range []string{"Allow shell: cat /etc/x?", "also: external_directory /etc/*; /long", "…", "[a] always in this project: cat *; this session: external_directory"} {
		if !strings.Contains(v, want) {
			t.Errorf("missing %q:\n%s", want, v)
		}
	}
	if strings.Contains(v, "also: shell") {
		t.Errorf("headline listed again:\n%s", v)
	}
	if h := strings.Count(v, "\n") + 1; h != 30 {
		t.Errorf("view is %d lines, want 30", h)
	}
}

func TestPermissionNoAlways(t *testing.T) {
	m, ag := newDialogApp(t, nil)
	reply := make(chan bool, 1)
	m, _ = m.Update(agentMsg{ev: agent.PermissionEvent{ID: "p", Action: "shell", Resource: "sudo rm x", Reply: reply,
		Asks: []permission.Request{
			{Action: "shell", Resources: []string{"sudo rm x"}},
			{Action: "shell", Resources: []string{"rm x\ny"}, Inner: true, NoAlways: true},
		}}})
	v := plain(m.View())
	if strings.Contains(v, "[a]") || !strings.Contains(v, "[y] yes  [n] no") || !strings.Contains(v, "also: shell rm x y") {
		t.Errorf("dialog wrong:\n%s", v)
	}
	m, _ = press(m, "a")
	if m.(*app).perm == nil || len(reply) != 0 {
		t.Error("a answered")
	}
	if decide(ag.Rules, "shell", "ls") != permission.Ask {
		t.Error("a granted the action")
	}
	press(m, "y")
	if !<-reply {
		t.Error("y did not allow")
	}
}

func TestPermissionMultiLineCommand(t *testing.T) {
	m, _ := newDialogApp(t, nil)
	cmd := "cat > main.go <<X\n\tpackage x\x1b[8m\n" + strings.Repeat("line\n", 30) + "X\n"
	m, _ = m.Update(agentMsg{ev: agent.PermissionEvent{ID: "p", Action: "shell", Resource: cmd, Reply: make(chan bool, 1),
		Asks: []permission.Request{{Action: "shell", Resources: []string{"cat"}}}}})
	if v := m.View(); strings.Contains(v, "\x1b[8m") {
		t.Error("an escape sequence of the command reached the terminal")
	}
	v := plain(m.View())
	for _, want := range []string{"Allow shell: cat > main.go <<X package x [8m line", "│  package x", "│ line", "more lines", "[y] yes"} {
		if !strings.Contains(v, want) {
			t.Errorf("missing %q:\n%s", want, v)
		}
	}
	if h := strings.Count(v, "\n") + 1; h != 30 {
		t.Errorf("view is %d lines, want 30", h)
	}
}

func TestPermissionHeadlineOneLine(t *testing.T) {
	m, _ := newDialogApp(t, nil)
	m, _ = m.Update(subEv("s1", "muse", agent.PermissionEvent{ID: "q", Action: "edit", Resource: "a\r\nb\tc", Reply: make(chan bool, 1)}))
	if v := plain(m.View()); !strings.Contains(v, "muse wants to edit a b c") {
		t.Errorf("headline:\n%s", v)
	}
}

func TestPermissionLongCommandWraps(t *testing.T) {
	long := "echo " + strings.Repeat("word ", 37) + "> main.go" // 199 characters
	show := func(w, h int, resource string) string {
		m, _ := newDialogApp(t, nil)
		m, _ = m.Update(tea.WindowSizeMsg{Width: w, Height: h})
		m, _ = m.Update(agentMsg{ev: agent.PermissionEvent{ID: "p", Action: "shell", Resource: resource, Reply: make(chan bool, 1),
			Asks: []permission.Request{
				{Action: "external_directory", Resources: []string{"/etc/*"}},
				{Action: "shell", Resources: []string{"echo"}},
			}}})
		v := plain(m.View())
		if n := strings.Count(v, "\n") + 1; n != h {
			t.Errorf("view is %d lines, want %d", n, h)
		}
		for _, want := range []string{"Allow shell: echo word", "also: external_directory /etc/*", "[y] yes"} {
			if !strings.Contains(v, want) {
				t.Errorf("missing %q:\n%s", want, v)
			}
		}
		return v
	}
	// The text of the box, its line breaks taken out: a word may be split.
	flat := func(v string) string { return strings.NewReplacer("│", "", "\n", "", " ", "").Replace(v) }
	for _, size := range [][2]int{{80, 24}, {120, 30}} {
		v := show(size[0], size[1], long)
		if !strings.Contains(flat(v), "word>main.go?") || strings.Contains(v, "more lines") {
			t.Errorf("%v: the end is not shown:\n%s", size, v)
		}
		// Both the first and the further lines of a multi-line command.
		v = show(size[0], size[1], long+" <<X\n"+strings.Repeat("y", 150)+"END\nX")
		f := flat(v)
		if !strings.Contains(f, "word>main.go<<X") {
			t.Errorf("%v: the first line is cut:\n%s", size, v)
		}
		if !strings.Contains(f, "yEND") && !strings.Contains(v, "more lines") {
			t.Errorf("%v: a further line is cut:\n%s", size, v)
		}
	}
	if v := show(80, 24, "echo "+strings.Repeat("word ", 1000)); !strings.Contains(v, "more lines") {
		t.Errorf("not capped:\n%s", v)
	}
}

func TestPermissionLongPathWithPreview(t *testing.T) {
	for _, h := range []int{24, 30} {
		m, _ := newDialogApp(t, nil)
		m, _ = m.Update(tea.WindowSizeMsg{Width: 80, Height: h})
		m, _ = m.Update(agentMsg{ev: agent.PermissionEvent{ID: "p", Action: "edit", Resource: strings.Repeat("dir/", 300) + "f",
			Preview: strings.Repeat("+added\n", 40), Reply: make(chan bool, 1)}})
		v := plain(m.View())
		if n := strings.Count(v, "\n") + 1; n != h || !strings.Contains(v, "… 40 more lines") || !strings.Contains(v, "[y] yes") {
			t.Errorf("%d lines, want %d:\n%s", n, h, v)
		}
	}
}
