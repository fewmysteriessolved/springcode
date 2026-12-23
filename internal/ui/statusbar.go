package ui

import (
	"fmt"
	"os"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/tailscale/hujson"

	"github.com/fewmysteriessolved/springcode/internal/config"
	"github.com/fewmysteriessolved/springcode/internal/tokens"
	"github.com/fewmysteriessolved/springcode/internal/ui/panel"
)

// statusItemOrder is the canonical left-to-right order of every available
// status bar item. The items actually shown are configured by /statusline
// (statusbar.items); defaultStatusItems is what shows when nothing is set —
// everything except the opt-in "path".
var (
	statusItemOrder    = []string{"mode", "model", "ctx", "speed", "files", "agents", "mcp", "path"}
	defaultStatusItems = []string{"mode", "model", "ctx", "speed", "files", "agents", "mcp"}
)

type statusItem struct {
	id   string
	view func(panel.State) string
}

func (i statusItem) ID() string                { return i.id }
func (i statusItem) View(s panel.State) string { return i.view(s) }

func init() {
	for _, i := range []statusItem{
		{"mode", func(s panel.State) string {
			bg := colAccent
			if s.Mode == modePlan {
				bg = colSienna
			}
			approval := styleDim.Render("AUTO")
			if s.Manual {
				approval = lipgloss.NewStyle().Foreground(colHighlight).Bold(true).Render("MANUAL")
			}
			return lipgloss.NewStyle().Background(bg).Foreground(colInk).Bold(true).Render(s.Mode) + " " + approval
		}},
		{"model", func(s panel.State) string { return styleDim.Render(s.ModelName) }},
		{"ctx", func(s panel.State) string {
			if p, ok := tokens.Percent(s.Breakdown.Total, s.Window); ok {
				return styleDim.Render(fmt.Sprintf("ctx %d%%", p))
			}
			return styleDim.Render("ctx " + tokens.Fmt(s.Breakdown.Total))
		}},
		{"speed", func(s panel.State) string {
			if s.Speed.Live <= 0 {
				return ""
			}
			return styleDim.Render(fmt.Sprintf("%d tok/s", s.Speed.Live))
		}},
		{"files", func(s panel.State) string {
			var add, del int
			for _, f := range s.Files {
				add, del = add+f.Added, del+f.Removed
			}
			return styleDim.Render(fmt.Sprintf("%d files +%d -%d", len(s.Files), add, del))
		}},
		{"agents", func(s panel.State) string {
			on := 0
			for _, ag := range s.Agents {
				if ag.State == "running" || ag.State == "waiting for model" {
					on++
				}
			}
			return styleDim.Render(fmt.Sprintf("agents %d/%d", on, len(s.Agents)))
		}},
		{"mcp", func(s panel.State) string {
			if len(s.MCPs) == 0 {
				return ""
			}
			on := 0
			for _, m := range s.MCPs {
				if m.State == "running" {
					on++
				}
			}
			return styleDim.Render(fmt.Sprintf("mcp %d/%d", on, len(s.MCPs)))
		}},
		{"path", func(s panel.State) string { return styleDim.Render(currentPath(s)) }},
	} {
		panel.RegisterItem(i)
	}
}

// currentPath is the working directory to show in the status bar: the agent's
// dir when set, else the process cwd.
func currentPath(s panel.State) string {
	if s.Dir != "" {
		return s.Dir
	}
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	return dir
}

// renderStatusbar joins the items in order with "│" on a single line of width.
func renderStatusbar(s panel.State, order []string, width int) string {
	sep := styleDim.Render(" │ ")
	var parts []string
	for _, it := range panel.Items(order) {
		if v := it.View(s); v != "" {
			parts = append(parts, v)
		}
	}
	return lipgloss.NewStyle().MaxWidth(width).Render(strings.Join(parts, sep))
}

// statusbarView is the bottom row: the items, and the version at the right
// end when there is room for it.
func (a *app) statusbarView() string {
	bar := renderStatusbar(a.state(), a.statusItems(), a.width)
	gap := a.width - lipgloss.Width(bar) - lipgloss.Width(a.deps.Version)
	if a.deps.Version == "" || gap < 1 {
		return bar
	}
	return bar + strings.Repeat(" ", gap) + styleDim.Render(a.deps.Version)
}

// statusItems is the configured order of status bar items: the springcode
// setting when present, else the default. Unknown IDs are dropped by panel.Items.
func (a *app) statusItems() []string {
	if len(a.deps.Spring.StatusbarItems) > 0 {
		return a.deps.Spring.StatusbarItems
	}
	return defaultStatusItems
}

// ---- /statusline ----

// statusItemAliases maps the friendly names users type to canonical item IDs.
var statusItemAliases = map[string]string{
	"path": "path", "dir": "path", "directory": "path", "cwd": "path",
	"current path": "path", "working directory": "path", "location": "path",
	"mode": "mode",
	"name": "model", "model": "model",
	"ctx": "ctx", "context": "ctx", "usage": "ctx",
	"speed": "speed", "tok/s": "speed", "tokens per second": "speed",
	"files": "files", "changed files": "files", "modified files": "files",
	"agents": "agents",
	"mcp":    "mcp",
}

// statusItemID resolves a friendly name to its canonical item ID.
func statusItemID(s string) (string, bool) {
	id := strings.ToLower(strings.TrimSpace(s))
	if id == "" {
		return "", false
	}
	if v, ok := statusItemAliases[id]; ok {
		return v, true
	}
	return "", false
}

// persistStatusItems stores items in memory and the springcode file, returning
// a note on failure ("" when saved or session-only). The change applies for
// this session even if the save is refused.
func (a *app) persistStatusItems(items []string) string {
	a.deps.Spring.StatusbarItems = items
	saved := append([]string{}, items...)
	return saveErr(a.saveSpring(func(v *hujson.Value) error { return config.SetPath(v, saved, "statusbar", "items") }))
}

// statusLine is the no-argument form: it reports the current configuration and
// how to change it.
func (a *app) statusLine() tea.Cmd {
	shown := a.statusItems()
	var avail []string
	for _, id := range statusItemOrder {
		if contains(shown, id) {
			avail = append(avail, id)
		} else {
			avail = append(avail, styleDim.Render(id+" (off)"))
		}
	}
	var b strings.Builder
	b.WriteString("bottom bar shows: " + strings.Join(shown, ", ") + "\n")
	b.WriteString("available: " + strings.Join(avail, ", ") + "\n")
	b.WriteString("usage: /statusline show <item> · hide <item> · reset")
	a.note(b.String())
	return nil
}

// statusline verbs. A leading verb selects the action; without one the whole
// argument is treated as a bare item name to show (e.g. "current path").
var (
	statusShowVerbs  = map[string]bool{"show": true, "add": true, "on": true, "enable": true}
	statusHideVerbs  = map[string]bool{"hide": true, "remove": true, "drop": true, "off": true}
	statusResetVerbs = map[string]bool{"reset": true, "default": true}
)

// statusLineArgs handles "/statusline <args>", e.g. "show current path".
func (a *app) statusLineArgs(args string) tea.Cmd {
	args = strings.TrimSpace(args)
	if args == "" {
		return a.statusLine()
	}
	fields := strings.Fields(args)
	verb, rest := fields[0], strings.Join(fields[1:], " ")
	switch {
	case statusResetVerbs[strings.ToLower(verb)]:
		a.resetStatusItems()
	case statusHideVerbs[strings.ToLower(verb)]:
		if id, ok := statusItemID(rest); ok {
			a.removeStatusItem(id)
		} else {
			a.statusLineHelp(rest)
		}
	default: // a show verb, or a bare item name (the whole argument)
		name := rest
		if !statusShowVerbs[strings.ToLower(verb)] {
			name = args
		}
		if strings.TrimSpace(name) == "" {
			return a.statusLine() // "/statusline show" with no item: just help
		}
		if id, ok := statusItemID(name); ok {
			a.addStatusItem(id)
		} else {
			a.statusLineHelp(name)
		}
	}
	return nil
}

// statusLineHelp notes that name is not a known item and lists the valid ones.
func (a *app) statusLineHelp(name string) {
	var b strings.Builder
	b.WriteString("unknown statusline item: " + name + "\navailable: ")
	for i, id := range statusItemOrder {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(id)
	}
	a.note(b.String())
}

func (a *app) addStatusItem(id string) {
	cur := append([]string{}, a.statusItems()...)
	if contains(cur, id) {
		a.note("statusline: " + id + " is already shown")
		return
	}
	cur = append(cur, id)
	if msg := a.persistStatusItems(cur); msg != "" {
		a.note(msg)
		return
	}
	a.note("statusline: showing " + id)
}

func (a *app) removeStatusItem(id string) {
	cur := a.statusItems()
	var next []string
	for _, s := range cur {
		if s != id {
			next = append(next, s)
		}
	}
	if len(next) == len(cur) {
		a.note("statusline: " + id + " is not shown")
		return
	}
	if msg := a.persistStatusItems(next); msg != "" {
		a.note(msg)
		return
	}
	a.note("statusline: hid " + id)
}

func (a *app) resetStatusItems() {
	if msg := a.persistStatusItems(append([]string{}, defaultStatusItems...)); msg != "" {
		a.note(msg)
		return
	}
	a.note("statusline: reset to default")
}
