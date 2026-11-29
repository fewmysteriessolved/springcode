package sections

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/fewmysteriessolved/springcode/internal/tokens"
	"github.com/fewmysteriessolved/springcode/internal/ui/palette"
	"github.com/fewmysteriessolved/springcode/internal/ui/panel"
)

type contextSection struct{}

func (contextSection) ID() string    { return "context" }
func (contextSection) Title() string { return "Context" }

func (contextSection) View(s panel.State, width int) string {
	b := s.Breakdown
	pct, known := tokens.Percent(b.Total, s.Window)
	limit, right := "?", ""
	if known {
		limit = tokens.Fmt(s.Window)
		right = highlight.Render(strconv.Itoa(pct) + "%")
	}
	head := spread(tokens.Fmt(b.Total)+" / "+limit, right, width)
	row := func(label string, n int) string { return dim.Render(spread(label, tokens.Fmt(n), width)) }
	return head + "\n" + gradientBar(b.Total, s.Window, width) + "\n" +
		row("system", b.System) + "\n" + row("tools", b.Tools) + "\n" + row("chat", b.Chat)
}

// gradientBar is width cells; used/window of them are filled with a
// honey-orange-sienna gradient. An unknown window leaves it empty.
func gradientBar(used, window, width int) string {
	if width < 1 {
		return ""
	}
	filled := 0
	if window > 0 {
		filled = min(used*width/window, width)
		if used > 0 && filled == 0 {
			filled = 1
		}
	}
	var sb strings.Builder
	for i := 0; i < filled; i++ {
		t := 0.0
		if width > 1 {
			t = float64(i) / float64(width-1)
		}
		sb.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color(gradientAt(barStops, t))).Render("█"))
	}
	sb.WriteString(dim.Render(strings.Repeat("░", width-filled)))
	return sb.String()
}

var barStops = []string{palette.HighlightHex, palette.AccentHex, palette.SiennaHex}

// gradientAt returns the colour at t (0..1) along stops, interpolating
// between neighbouring stops.
func gradientAt(stops []string, t float64) string {
	if len(stops) == 1 || t <= 0 {
		return stops[0]
	}
	if t >= 1 {
		return stops[len(stops)-1]
	}
	pos := t * float64(len(stops)-1)
	i := int(pos)
	return lerpHex(stops[i], stops[i+1], pos-float64(i))
}

func lerpHex(a, b string, t float64) string {
	var ar, ag, ab, br, bg, bb int
	fmt.Sscanf(a, "#%02x%02x%02x", &ar, &ag, &ab)
	fmt.Sscanf(b, "#%02x%02x%02x", &br, &bg, &bb)
	l := func(x, y int) int { return x + int(float64(y-x)*t+0.5) }
	return fmt.Sprintf("#%02x%02x%02x", l(ar, br), l(ag, bg), l(ab, bb))
}

func init() { panel.RegisterSection(contextSection{}) }
