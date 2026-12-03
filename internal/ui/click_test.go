package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/fewmysteriessolved/springcode/internal/agent"
)

func mouse(a *app, x, y int, act tea.MouseAction, b tea.MouseButton) {
	a.Update(tea.MouseMsg{X: x, Y: y, Action: act, Button: b, Type: tea.MouseLeft})
}

func click(a *app, x, y int) {
	mouse(a, x, y, tea.MouseActionPress, tea.MouseButtonLeft)
	mouse(a, x, y, tea.MouseActionRelease, tea.MouseButtonLeft)
}

// screenRow finds the screen row of the first line containing s.
func screenRow(t *testing.T, a *app, s string) int {
	t.Helper()
	for i, l := range strings.Split(plain(a.View()), "\n") {
		if strings.Contains(l, s) {
			return i
		}
	}
	t.Fatalf("%q not on screen:\n%s", s, plain(a.View()))
	return -1
}

func TestClickLiveThinkingToggle(t *testing.T) {
	a, _ := speedApp(t)
	stream := func(events ...agent.Event) {
		for _, e := range events {
			a.Update(agentMsg{ev: e})
			a.Update(spinner.TickMsg{})
		}
	}
	stream(agent.ReasoningEvent{Text: "private", Summary: "Checking"})
	y := screenRow(t, a, "hinking")
	click(a, 3, y)
	stream(agent.ReasoningEvent{Summary: " inputs"})
	if !strings.Contains(plain(a.View()), "Checking inputs") {
		t.Fatal(plain(a.View()))
	}
	if a.chat.Selected() < 0 {
		t.Fatal("click did not move the cursor")
	}
	click(a, 3, screenRow(t, a, "hinking"))
	if strings.Contains(plain(a.View()), "Checking") {
		t.Fatal("second click did not close")
	}
}

func TestClickRequiresReleaseAtPress(t *testing.T) {
	captureCopy(t) // the drag below copies; keep it off the real terminal
	a := tidyApp(t)
	a.follow = false
	a.view.GotoTop()
	y := screenRow(t, a, "thought 1.0s")
	mouse(a, 3, y, tea.MouseActionPress, tea.MouseButtonLeft)
	mouse(a, 3, y+1, tea.MouseActionMotion, tea.MouseButtonLeft)
	mouse(a, 3, y+1, tea.MouseActionRelease, tea.MouseButtonLeft)
	if strings.Contains(plain(a.View()), "r1") {
		t.Fatal("drag counted as click")
	}
	mouse(a, 3, y, tea.MouseActionPress, tea.MouseButtonRight)
	mouse(a, 3, y, tea.MouseActionRelease, tea.MouseButtonRight)
	if strings.Contains(plain(a.View()), "r1") {
		t.Fatal("right click toggled")
	}
	click(a, 3, y)
	if !strings.Contains(plain(a.View()), "r1") {
		t.Fatal("click did not open")
	}
}

func TestClickFoldedToolAndNoOps(t *testing.T) {
	a := tidyApp(t)
	hidden := screenRow(t, a, "lines hidden")
	if strings.Count(plain(a.View()), "line\n") > 12 {
		t.Fatal("setup")
	}
	before := plain(a.View())
	click(a, 3, screenRow(t, a, "text")) // assistant text row: not collapsible
	click(a, a.chatWidth()+3, hidden)    // sidebar
	click(a, 3, a.view.Height+1)         // below the chat
	if plain(a.View()) != before || a.chat.Selected() >= 0 {
		t.Fatal("no-op click changed something")
	}
	click(a, 3, hidden)
	if strings.Contains(plain(a.View()), "lines hidden") {
		t.Fatalf("hidden lines still hidden:\n%s", plain(a.View()))
	}
}

func TestClickAfterScroll(t *testing.T) {
	a := tidyApp(t)
	for i := 0; i < 12; i++ {
		readCall(&a.chat, "x"+itoa(i), "f"+itoa(i)+".go")
		a.chat.Apply(agent.TextEvent{Text: "para " + itoa(i)})
	}
	a.refresh()
	a.follow = false
	a.view.SetYOffset(3)
	y := screenRow(t, a, "Read c.go")
	click(a, 2, y)
	sel := a.chat.Selected()
	if sel < 0 || a.chat.items[sel].text != "c.go" || !a.chat.items[sel].open {
		t.Fatalf("clicked row %d wrong or closed", sel)
	}
	if a.view.YOffset != 3 {
		t.Fatalf("view jumped to %d", a.view.YOffset)
	}
}

func TestWheelStillScrolls(t *testing.T) {
	a := tidyApp(t)
	for i := 0; i < 20; i++ {
		a.chat.Apply(agent.TextEvent{Text: "para " + itoa(i)})
		readCall(&a.chat, "w"+itoa(i), "w.go")
	}
	a.refresh()
	off := a.view.YOffset
	mouse(a, 3, 3, tea.MouseActionPress, tea.MouseButtonWheelUp)
	if a.view.YOffset >= off {
		t.Fatal("wheel did not scroll")
	}
	if a.chat.Selected() >= 0 {
		t.Fatal("wheel selected a row")
	}
}
