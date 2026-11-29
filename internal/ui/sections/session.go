package sections

import (
	"os"
	"strings"

	"github.com/fewmysteriessolved/springcode/internal/ui/panel"
)

type sessionSection struct{}

func (sessionSection) ID() string    { return "session" }
func (sessionSection) Title() string { return "" }

func (sessionSection) View(s panel.State, width int) string {
	title := dim.Render("new session")
	if s.SessionTitle != "" {
		title = cream.Render(truncRight(oneLine(s.SessionTitle), width))
	}
	return title + "\n" + dim.Render(shortenPath(tildeHome(s.Dir), width))
}

// oneLine collapses all whitespace (titles come from the first message).
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// truncRight keeps the head of s within n cells, marking the cut with "…".
func truncRight(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	if n < 2 {
		return "…"
	}
	return string(r[:n-1]) + "…"
}

// shortenPath fits p in n cells by dropping leading directories, e.g.
// "~/…/lmodels". The root or "~" prefix is kept; a last element that is
// still too long is cut from the left.
func shortenPath(p string, n int) string {
	if len([]rune(p)) <= n {
		return p
	}
	prefix := "/"
	if strings.HasPrefix(p, "~/") {
		prefix = "~/"
	}
	lead := prefix + "…/"
	room := n - len([]rune(lead))
	if room < 2 {
		return truncLeft(p, n)
	}
	parts := strings.Split(strings.TrimPrefix(p, prefix), "/")
	tail := ""
	for i := len(parts) - 1; i >= 0; i-- {
		cand := parts[i]
		if tail != "" {
			cand += "/" + tail
		}
		if len([]rune(cand)) > room {
			break
		}
		tail = cand
	}
	if tail == "" {
		tail = truncLeft(parts[len(parts)-1], room)
	}
	return lead + tail
}

// tildeHome shows the home directory prefix of p as "~".
func tildeHome(p string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	if p == home {
		return "~"
	}
	if strings.HasPrefix(p, home+string(os.PathSeparator)) {
		return "~" + p[len(home):]
	}
	return p
}

func init() { panel.RegisterSection(sessionSection{}) }
