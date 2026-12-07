package ui

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/config"
	"github.com/fewmysteriessolved/springcode/internal/snapshot"
	"github.com/fewmysteriessolved/springcode/internal/ui/panel"
)

func spring() config.Spring {
	return config.Spring{SidebarSections: []string{"logo", "session", "model", "context", "files", "mcp"}, SidebarLogo: true, SidebarMinWidth: 100}
}

func sized(t *testing.T, d Deps, w, h int) *app {
	t.Helper()
	m, _ := New(d).Update(tea.WindowSizeMsg{Width: w, Height: h})
	return m.(*app)
}

func TestStatusbarHidden(t *testing.T) {
	sp := spring()
	sp.StatusbarHidden = true
	a := sized(t, Deps{Spring: sp}, 140, 30)
	lines := strings.Split(plain(a.View()), "\n")
	if last := lines[len(lines)-1]; !strings.Contains(last, "╰") {
		t.Errorf("last line is not the input box: %q", last)
	}
	b := sized(t, Deps{Spring: spring()}, 140, 30)
	lines = strings.Split(plain(b.View()), "\n")
	if last := lines[len(lines)-1]; !strings.Contains(last, "BUILD") || !strings.Contains(last, "ctx 0") {
		t.Errorf("status bar missing: %q", last)
	}
	if len(lines) != 30 {
		t.Errorf("view is %d lines, want 30", len(lines))
	}
}

func TestSidebarAutoHide(t *testing.T) {
	a := sized(t, Deps{Spring: spring()}, 140, 30)
	if !a.sidebarVisible() || a.chatWidth() != 140-sidebarWidth {
		t.Fatalf("sidebar should show: visible=%v chat=%d", a.sidebarVisible(), a.chatWidth())
	}
	if !strings.Contains(plain(a.View()), "Modified files") {
		t.Error("sidebar content missing")
	}
	m, _ := a.Update(tea.WindowSizeMsg{Width: 90, Height: 30})
	a = m.(*app)
	if a.sidebarVisible() || a.chatWidth() != 90 {
		t.Errorf("sidebar should hide: visible=%v chat=%d", a.sidebarVisible(), a.chatWidth())
	}
	if strings.Contains(plain(a.View()), "Modified files") {
		t.Error("sidebar still rendered")
	}
}

func TestFilesRefreshIsCommand(t *testing.T) {
	a := sized(t, Deps{Spring: spring()}, 140, 30) // no tracker by design
	if a.filesErr == nil || !strings.Contains(a.filesErr.Error(), "modified files unavailable") {
		t.Errorf("filesErr = %v", a.filesErr)
	}
	if a.refreshFiles() != nil {
		t.Error("refresh with no tracker should be a no-op")
	}
	m, _ := a.Update(filesMsg{stats: []snapshot.FileStat{{Path: "x.go", Added: 1}}})
	if got := plain(m.(*app).View()); !strings.Contains(got, "x.go") {
		t.Errorf("file not shown:\n%s", got)
	}
}

func TestTrackerErrorSurvivesTurn(t *testing.T) {
	a := sized(t, Deps{Spring: spring(), StartTracker: func() (*snapshot.Tracker, error) { return nil, nil }}, 140, 30)
	a.Update(trackerMsg{err: fmt.Errorf("start: %w", exec.ErrNotFound)})
	a.Update(agentMsg{ev: agent.ToolEndEvent{}})
	m, cmd := a.Update(agentMsg{ev: agent.TurnDoneEvent{}})
	if cmd != nil {
		if msg, ok := cmd().(filesMsg); ok {
			m, _ = m.Update(msg)
		}
	}
	a = m.(*app)
	if a.filesErr == nil || a.filesErr.Error() != "modified files unavailable: git not found" {
		t.Errorf("filesErr = %v", a.filesErr)
	}
	if !strings.Contains(strings.Join(strings.Fields(plain(a.View())), " "), "git not found") {
		t.Error("git not found no longer shown")
	}
}

func TestQueuedSendCanBeCancelled(t *testing.T) {
	var calls atomic.Int32
	run := func(ctx context.Context, text string, out chan<- agent.Event) {
		calls.Add(1)
		out <- agent.TurnDoneEvent{}
	}
	a := sized(t, Deps{Spring: spring(), Run: run, StartTracker: func() (*snapshot.Tracker, error) { return nil, nil }}, 140, 30)
	a.input.SetValue("hi")
	a.submit()
	if !strings.Contains(plain(a.View()), "waiting for snapshot…") {
		t.Error("no waiting line in chat")
	}
	a.Update(tea.KeyMsg{Type: tea.KeyEsc})
	a.Update(trackerMsg{})
	if a.running || calls.Load() != 0 {
		t.Error("cancelled send was still sent")
	}
}

func TestStatusItems(t *testing.T) {
	s := panel.State{Mode: "BUILD", ModelName: "qwen3.8-27b", Window: 32768,
		Files: []snapshot.FileStat{{Path: "a", Added: 60, Removed: 1}, {Path: "b", Added: 7, Removed: 3}, {Path: "c"}}}
	s.Breakdown.Total = 18874
	got := plain(renderStatusbar(s, defaultStatusItems, 200))
	want := "BUILD AUTO │ qwen3.8-27b │ ctx 57% │ 3 files +67 -4 │ agents 0"
	if !strings.Contains(got, want) {
		t.Errorf("got %q want %q", got, want)
	}
	if strings.Contains(got, "mcp") {
		t.Errorf("mcp item should hide with no servers: %q", got)
	}
	s.MCPs = []panel.MCPServer{
		{Name: "github", Kind: "stdio", State: "running", Tools: 5},
		{Name: "context7", Kind: "remote", State: "off"},
		{Name: "slow", Kind: "stdio", State: "starting"},
	}
	if got := plain(renderStatusbar(s, defaultStatusItems, 200)); !strings.Contains(got, "mcp 1/3") {
		t.Errorf("mcp count wrong: %q", got)
	}
	s.Window = 0
	s.Breakdown.Total = 18400
	if got := plain(renderStatusbar(s, defaultStatusItems, 200)); !strings.Contains(got, "ctx 18.4k │") {
		t.Errorf("unknown window: %q", got)
	}
}

func TestTrackerErrorShown(t *testing.T) {
	a := sized(t, Deps{Spring: spring(), StartTracker: func() (*snapshot.Tracker, error) {
		return nil, fmt.Errorf("start: %w", exec.ErrNotFound)
	}}, 140, 30)
	cmd := a.Init()
	var tm trackerMsg
	var find func(tea.Cmd)
	find = func(c tea.Cmd) {
		if c == nil {
			return
		}
		switch m := c().(type) {
		case trackerMsg:
			tm = m
		case tea.BatchMsg:
			for _, sub := range m {
				find(sub)
			}
		}
	}
	find(cmd)
	if tm.err == nil {
		t.Fatal("Init did not start the tracker")
	}
	m, _ := a.Update(tm)
	a = m.(*app)
	const line = "modified files unavailable: git not found"
	if a.filesErr == nil || a.filesErr.Error() != line {
		t.Fatalf("filesErr = %v, want %q", a.filesErr, line)
	}
	// The sidebar is narrow and wraps the line, so compare with the wrap undone.
	words := strings.Join(strings.Fields(plain(a.View())), " ")
	if !strings.Contains(words, "modified files unavailable:") {
		t.Errorf("error not shown:\n%s", words)
	}
	if !strings.Contains(words, "git not found") {
		t.Errorf("reason not shown:\n%s", words)
	}
}

func TestSubmitWaitsForTracker(t *testing.T) {
	var calls atomic.Int32
	run := func(ctx context.Context, text string, out chan<- agent.Event) {
		calls.Add(1)
		out <- agent.TurnDoneEvent{}
	}
	a := sized(t, Deps{Spring: spring(), Run: run, StartTracker: func() (*snapshot.Tracker, error) { return nil, nil }}, 140, 30)
	a.input.SetValue("hi")
	a.submit()
	if calls.Load() != 0 || a.running {
		t.Fatalf("ran before the tracker was ready: calls=%d", calls.Load())
	}
	if !strings.Contains(plain(a.View()), "preparing snapshot…") {
		t.Error("no preparing indicator")
	}
	a.Update(trackerMsg{})
	if !a.running {
		t.Fatal("queued message was not sent after the tracker was ready")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && calls.Load() == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	if calls.Load() != 1 {
		t.Errorf("Run called %d times, want 1", calls.Load())
	}
}

func TestWindowLookupAsync(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Write([]byte(`{"models":[{"key":"id1","max_context_length":4096}]}`))
	}))
	defer srv.Close()
	cfg := &config.Config{Model: "p/m", Providers: map[string]config.Provider{"p": {
		ID: "p", Name: "P", BaseURL: srv.URL + "/v1", Supported: true,
		Models: map[string]config.Model{"m": {Name: "M", ModelID: "id1"}}}}}
	a := New(Deps{Config: cfg, Spring: spring()}).(*app)
	cmd := a.Init()
	if hits.Load() != 0 {
		t.Fatal("HTTP happened before the command ran")
	}
	var got *windowMsg
	var find func(tea.Cmd)
	find = func(c tea.Cmd) {
		if c == nil {
			return
		}
		switch m := c().(type) {
		case windowMsg:
			got = &m
		case tea.BatchMsg:
			for _, sub := range m {
				find(sub)
			}
		}
	}
	find(cmd)
	if got == nil || got.n != 4096 || hits.Load() != 1 {
		t.Fatalf("window msg = %+v, hits = %d", got, hits.Load())
	}
}

func TestFilesRefreshCoalesced(t *testing.T) {
	a := sized(t, Deps{Spring: spring()}, 140, 30)
	a.tracker = &snapshot.Tracker{} // never run: the commands are not executed
	if a.refreshFiles() == nil {
		t.Fatal("first refresh should start a command")
	}
	for i := 0; i < 5; i++ {
		if a.refreshFiles() != nil {
			t.Fatal("refresh while one is in flight must not start another")
		}
	}
	_, cmd := a.Update(filesMsg{stats: []snapshot.FileStat{{Path: "x.go", Added: 1}}})
	if cmd == nil {
		t.Fatal("the pending refresh should run once the first finishes")
	}
	_, cmd = a.Update(filesMsg{stats: []snapshot.FileStat{{Path: "x.go", Added: 2}}})
	if cmd != nil || a.filesBusy {
		t.Fatal("exactly one pending refresh expected")
	}
}

func TestFailedStatsKeepsLastGoodList(t *testing.T) {
	a := sized(t, Deps{Spring: spring()}, 140, 30)
	a.Update(filesMsg{stats: []snapshot.FileStat{{Path: "x.go", Added: 1}}})
	a.Update(filesMsg{err: fmt.Errorf("fatal: Unable to create index.lock")})
	got := plain(a.View())
	if !strings.Contains(got, "x.go") || strings.Contains(got, "fatal") {
		t.Errorf("last good list not kept:\n%s", got)
	}
}

func TestTrackerTooLargeReleasesQueuedSend(t *testing.T) {
	var calls atomic.Int32
	run := func(ctx context.Context, text string, out chan<- agent.Event) {
		calls.Add(1)
		out <- agent.TurnDoneEvent{}
	}
	a := sized(t, Deps{Spring: spring(), Run: run, StartTracker: func() (*snapshot.Tracker, error) { return nil, nil }}, 140, 30)
	a.input.SetValue("hi")
	a.submit()
	a.Update(trackerMsg{err: snapshot.ErrTooLarge})
	if !a.running {
		t.Fatal("queued send was not released")
	}
	if a.filesErr == nil || a.filesErr.Error() != "modified files unavailable: project too large" {
		t.Errorf("filesErr = %v", a.filesErr)
	}
}

func TestSidebarLogoHasNoHeading(t *testing.T) {
	a := sized(t, Deps{Spring: spring()}, 140, 40)
	lines := strings.Split(plain(a.sidebarView(40)), "\n")
	if !strings.Contains(lines[0], "code") {
		t.Errorf("sidebar should open with the logo, got %q", lines[0])
	}
}

// Each titled section is preceded by two blank lines and headed by the dim
// title, a space and a dim rule filling the width.
func TestSidebarTitlesHaveDivider(t *testing.T) {
	cfg := &config.Config{Model: "p/m", Providers: map[string]config.Provider{"p": {
		ID: "p", Name: "P", Models: map[string]config.Model{"m": {Name: "M"}}}}}
	a := sized(t, Deps{Spring: spring(), Config: cfg, Agent: &agent.Agent{Dir: "/tmp/x"}}, 140, 60)
	inner := sidebarWidth - 1 - 2
	lines := strings.Split(plain(a.sidebarView(60)), "\n")
	for _, title := range []string{"Model", "Context", "Modified files", "MCPs"} {
		idx := -1
		for i, l := range lines {
			if strings.HasPrefix(strings.TrimLeft(l, "│ "), title+" ─") {
				idx = i
			}
		}
		if idx < 0 {
			t.Errorf("title %q with divider not found:\n%s", title, strings.Join(lines, "\n"))
			continue
		}
		head := strings.TrimRight(strings.TrimPrefix(lines[idx], "│ "), " ")
		if w := ansi.StringWidth(head); w != inner {
			t.Errorf("title line %q is %d wide, want %d", head, w, inner)
		}
		if !strings.HasSuffix(head, "─") {
			t.Errorf("rule does not fill the line: %q", head)
		}
		if idx < 2 || strings.Trim(lines[idx-1], "│ ") != "" || strings.Trim(lines[idx-2], "│ ") != "" {
			t.Errorf("title %q not preceded by two blank lines", title)
		}
		if idx >= 3 && strings.Trim(lines[idx-3], "│ ") == "" {
			t.Errorf("title %q preceded by more than two blank lines", title)
		}
	}
}

// The title is dim (#A8998A) and not bold, like its rule.
func TestSidebarTitleDim(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(prev)
	a := sized(t, Deps{Spring: spring()}, 140, 60)
	raw := a.sidebarView(60)
	want := lipgloss.NewStyle().Foreground(lipgloss.Color("#A8998A")).Render("Context")
	if !strings.Contains(raw, want) {
		t.Errorf("title not rendered dim and plain; want %q in sidebar", want)
	}
	if strings.Contains(raw, lipgloss.NewStyle().Foreground(colHighlight).Bold(true).Render("Context")) {
		t.Error("title still highlighted and bold")
	}
}
