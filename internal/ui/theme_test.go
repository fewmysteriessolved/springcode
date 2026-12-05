package ui

import (
	"testing"

	"github.com/charmbracelet/lipgloss"

	"github.com/fewmysteriessolved/springcode/internal/config"
	"github.com/fewmysteriessolved/springcode/internal/ui/palette"
)

func applyTheme(t *testing.T, name string) {
	t.Helper()
	th, ok := palette.Lookup(name)
	if !ok {
		t.Fatalf("no theme %q", name)
	}
	spring, _ := palette.Lookup("spring")
	t.Cleanup(func() { palette.Apply(spring) })
	palette.Apply(th)
}

func TestRestyleOnApply(t *testing.T) {
	applyTheme(t, "meta")
	if got := styleSpin.GetForeground(); got != lipgloss.Color("#0082FB") {
		t.Errorf("styleSpin = %v", got)
	}
	if got := styleInputBox.GetBorderBottomForeground(); got != lipgloss.Color("#0082FB") {
		t.Errorf("styleInputBox border = %v", got)
	}
	if got := styleDialog.GetBorderBottomForeground(); got != lipgloss.Color("#1C3A63") {
		t.Errorf("styleDialog border = %v", got)
	}
	if got := stylePermBox.GetBorderBottomForeground(); got != lipgloss.Color("#1C3A63") {
		t.Errorf("stylePermBox border = %v", got)
	}
	if got := styleOutput.GetBackground(); got != lipgloss.Color("#1A2230") {
		t.Errorf("styleOutput bg = %v", got)
	}
	if codeSpanColor != "#66B8FF" {
		t.Errorf("codeSpanColor = %q", codeSpanColor)
	}
	if calendarShades[3] != lipgloss.Color("#0082FB") {
		t.Errorf("calendarShades[3] = %v", calendarShades[3])
	}
}

func TestChatRestyleDropsCache(t *testing.T) {
	it := &item{kind: itemAssistant, text: "hello `x`", final: true}
	c := &chat{items: []*item{it}}
	c.View(80)
	if it.cacheOut == "" {
		t.Fatal("expected a cached render")
	}
	c.restyle()
	if it.cacheOut != "" {
		t.Errorf("cacheOut not cleared: %q", it.cacheOut)
	}
}

func TestNewAppliesTheme(t *testing.T) {
	spring, _ := palette.Lookup("spring")
	t.Cleanup(func() { palette.Apply(spring) })
	New(Deps{Spring: config.Spring{Theme: "meta"}})
	if got := palette.Current(); got != "meta" {
		t.Errorf("Current = %q, want meta", got)
	}
	New(Deps{Spring: config.Spring{Theme: "dracula"}})
	if got := palette.Current(); got != "spring" {
		t.Errorf("Current = %q, want spring", got)
	}
}
