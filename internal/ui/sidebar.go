package ui

import (
	"errors"
	"os/exec"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/fewmysteriessolved/springcode/internal/snapshot"
	"github.com/fewmysteriessolved/springcode/internal/ui/panel"
	_ "github.com/fewmysteriessolved/springcode/internal/ui/sections" // registers the built-in sections
)

// sidebarWidth is the sidebar's total width including its left border.
const sidebarWidth = 32

// filesMsg carries the result of a Tracker.Stats call run off the UI loop.
type filesMsg struct {
	stats []snapshot.FileStat
	err   error
}

// trackerMsg carries the result of Deps.StartTracker.
type trackerMsg struct {
	tracker *snapshot.Tracker
	err     error
}

// trackerReason is a short, one-line reason a tracker failed to start.
func trackerReason(err error) string {
	if errors.Is(err, snapshot.ErrTooLarge) {
		return snapshot.ErrTooLarge.Error()
	}
	if errors.Is(err, exec.ErrNotFound) {
		return "git not found"
	}
	return strings.Join(strings.Fields(err.Error()), " ")
}

var errNoTracker = errors.New("modified files unavailable")

// refreshFiles runs Tracker.Stats (which shells out to git) in a command.
// With no tracker it returns nil, so the start error (or errNoTracker set in
// New) stays on screen.
//
// Refreshes are coalesced: at most one runs at a time, and requests made
// meanwhile collapse into one more run when it finishes.
func (a *app) refreshFiles() tea.Cmd {
	t := a.tracker
	if t == nil {
		return nil
	}
	if a.filesBusy {
		a.filesDirty = true
		return nil
	}
	a.filesBusy = true
	return func() tea.Msg {
		stats, err := t.Stats()
		// Paths are shown from the working directory: ../b/x for a sibling.
		for i := range stats {
			stats[i].Path = t.DisplayPath(stats[i].Path)
		}
		sort.Slice(stats, func(i, j int) bool { return stats[i].Path < stats[j].Path })
		return filesMsg{stats: stats, err: err}
	}
}

func (a *app) sidebarVisible() bool {
	return !a.sidebarHidden && a.width >= a.deps.Spring.SidebarMinWidth && a.width > sidebarWidth+20
}

func (a *app) statusbarVisible() bool { return !a.statusbarOff }

// state builds the snapshot handed to sections and status items.
func (a *app) state() panel.State {
	s := panel.State{
		Window:        a.deps.Window,
		Breakdown:     a.usage,
		Files:         a.files,
		FilesErr:      a.filesErr,
		FilesPending:  !a.trackerReady,
		Mode:          strings.ToUpper(a.mode),
		Manual:        a.manual(),
		Agents:        a.panelAgents(),
		Busy:          a.running,
		Speed:         a.speed.panel(),
		OtherRequests: a.otherReq,
	}
	s.ProviderName, s.ModelName = a.modelNames()
	if ag := a.deps.Agent; ag != nil && ag.Effort != "" {
		s.ModelName += " · " + ag.Effort
	}
	s.SessionTitle = a.sessionTitle
	if a.deps.Agent != nil && a.deps.Agent.Session != nil {
		for _, t := range a.deps.Agent.Session.Todos() {
			s.Todos = append(s.Todos, panel.Todo{Content: t.Content, Status: t.Status})
		}
	}
	if a.deps.Agent != nil {
		s.Dir = a.deps.Agent.Dir
	}
	if a.deps.MCP != nil {
		for _, st := range a.deps.MCP.Statuses() {
			s.MCPs = append(s.MCPs, panel.MCPServer{
				Name: st.Name, Kind: st.Kind, State: string(st.State), Reason: st.Reason, Tools: st.Tools,
			})
		}
	}
	return s
}

// modelNames resolves the active model's provider and model display names.
func (a *app) modelNames() (provider, model string) {
	c := a.deps.Config
	if c == nil {
		if a.deps.Agent != nil {
			return "", a.deps.Agent.Model
		}
		return "", ""
	}
	refs := []string{a.modelRef, c.Model}
	for _, ref := range refs {
		if p, m, err := c.Resolve(ref); err == nil {
			return p.Name, m.Name
		}
	}
	if a.deps.Agent != nil {
		return "", a.deps.Agent.Model
	}
	return "", ""
}

// sidebarView renders the configured sections, height rows tall.
func (a *app) sidebarView(height int) string {
	inner := sidebarWidth - 1 - 2 // border + padding
	s := a.state()
	var blocks []string
	for _, sec := range panel.Sections(a.deps.Spring.SidebarSections) {
		if sec.ID() == "logo" && !a.deps.Spring.SidebarLogo {
			continue
		}
		body := sec.View(s, inner)
		if body == "" {
			continue // a section with nothing to show is left out
		}
		if t := sec.Title(); t != "" {
			title := styleDim.Render(t)
			if rest := inner - lipgloss.Width(t); rest > 1 { // dim rule after the title
				title += " " + styleDim.Render(strings.Repeat("─", rest-1))
			}
			body = title + "\n" + body
		}
		blocks = append(blocks, body)
	}
	style := lipgloss.NewStyle().
		Width(sidebarWidth-1).
		Height(height).
		MaxHeight(height).
		Padding(0, 1).
		Border(lipgloss.NormalBorder(), false, false, false, true).
		BorderForeground(colBorder)
	return style.Render(strings.Join(blocks, "\n\n\n")) // two blank lines between sections
}
