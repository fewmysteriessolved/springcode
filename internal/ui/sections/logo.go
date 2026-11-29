package sections

import (
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/fewmysteriessolved/springcode/internal/ui/palette"
	"github.com/fewmysteriessolved/springcode/internal/ui/panel"
)

const logoWidth = 29

var logoRule = strings.Repeat("╱", logoWidth)

var logoLetters = []string{
	"█▀▀▀ █▀▀█ █▀▀█ ▀█▀ █▄ █ █▀▀▀",
	"▀▀▀█ █▀▀▀ █▀█▀  █  █ ▀█ █ ▀█",
	"▀▀▀▀ ▀    ▀  ▀ ▀▀▀ ▀  ▀ ▀▀▀▀",
}

var logoStops = []string{palette.HighlightHex, palette.AccentHex, palette.SecondaryHex, palette.SiennaHex, palette.BorderHex}

type logoSection struct{}

func (logoSection) ID() string    { return "logo" }
func (logoSection) Title() string { return "" }

func (logoSection) View(s panel.State, width int) string {
	if width < logoWidth {
		return lipgloss.NewStyle().Foreground(palette.Accent).Render("spring")
	}
	rows := []string{
		logoGradient(logoRule),
		highlight.Bold(true).Render(" code"),
	}
	for _, l := range logoLetters {
		rows = append(rows, logoGradient(l))
	}
	rows = append(rows, logoGradient(logoRule))
	return strings.Join(rows, "\n")
}

// logoGradient colours each column of line along logoStops, left to right.
// Spaces are left unstyled.
func logoGradient(line string) string {
	var sb strings.Builder
	cols := []rune(line)
	for i, r := range cols {
		if r == ' ' {
			sb.WriteRune(r)
			continue
		}
		c := lipgloss.Color(gradientAt(logoStops, float64(i)/float64(len(cols)-1)))
		sb.WriteString(lipgloss.NewStyle().Foreground(c).Render(string(r)))
	}
	return sb.String()
}

func init() { panel.RegisterSection(logoSection{}) }
