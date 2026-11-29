package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fewmysteriessolved/springcode/internal/config"
	"github.com/fewmysteriessolved/springcode/internal/snapshot"
	"github.com/fewmysteriessolved/springcode/internal/ui/panel"
)

func spring() config.Spring {
	return config.Spring{SidebarSections: []string{"model", "context", "files"}, SidebarMinWidth: 100}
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
	a := sized(t, Deps{Spring: spring()}, 140, 30) // nil tracker
	cmd := a.refreshFiles()
	if cmd == nil {
		t.Fatal("no command")
	}
	msg := cmd().(filesMsg)
	if msg.err == nil || !strings.Contains(msg.err.Error(), "modified files unavailable") {
		t.Errorf("err = %v", msg.err)
	}
	m, _ := a.Update(filesMsg{stats: []snapshot.FileStat{{Path: "x.go", Added: 1}}})
	if got := plain(m.(*app).View()); !strings.Contains(got, "x.go") {
		t.Errorf("file not shown:\n%s", got)
	}
}

func TestStatusItems(t *testing.T) {
	s := panel.State{Mode: "BUILD", ModelName: "qwen3.8-27b", Window: 32768,
		Files: []snapshot.FileStat{{Path: "a", Added: 60, Removed: 1}, {Path: "b", Added: 7, Removed: 3}, {Path: "c"}}}
	s.Breakdown.Total = 18874
	got := plain(renderStatusbar(s, 200))
	want := "BUILD │ qwen3.8-27b │ ctx 57% │ 3 files +67 -4 │ agents 0 │ mcp 0/0"
	if !strings.Contains(got, want) {
		t.Errorf("got %q want %q", got, want)
	}
	s.Window = 0
	s.Breakdown.Total = 18400
	if got := plain(renderStatusbar(s, 200)); !strings.Contains(got, "ctx 18.4k │") {
		t.Errorf("unknown window: %q", got)
	}
}
