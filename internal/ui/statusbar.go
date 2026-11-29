package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/fewmysteriessolved/springcode/internal/tokens"
	"github.com/fewmysteriessolved/springcode/internal/ui/panel"
)

// statusOrder is the left-to-right order of status bar items.
var statusOrder = []string{"mode", "model", "ctx", "speed", "files", "agents", "mcp"}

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
			return lipgloss.NewStyle().Background(bg).Foreground(colInk).Bold(true).Render(s.Mode)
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
		{"agents", func(panel.State) string { return styleDim.Render("agents 0") }}, // phase 2
		{"mcp", func(s panel.State) string {
			if len(s.MCPs) == 0 {
				return ""
			}
			on := 0
			for _, m := range s.MCPs {
				if m.Enabled && m.Connected {
					on++
				}
			}
			return styleDim.Render(fmt.Sprintf("mcp %d/%d", on, len(s.MCPs)))
		}},
	} {
		panel.RegisterItem(i)
	}
}

// renderStatusbar joins the items with "│" on a single line of width.
func renderStatusbar(s panel.State, width int) string {
	sep := styleDim.Render(" │ ")
	var parts []string
	for _, it := range panel.Items(statusOrder) {
		if v := it.View(s); v != "" {
			parts = append(parts, v)
		}
	}
	return lipgloss.NewStyle().MaxWidth(width).Render(strings.Join(parts, sep))
}
