package palette

import (
	"testing"

	"github.com/charmbracelet/lipgloss"
)

func restoreSpring(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		s, _ := Lookup("spring")
		Apply(s)
	})
}

func TestApplyMeta(t *testing.T) {
	restoreSpring(t)
	m, ok := Lookup("meta")
	if !ok {
		t.Fatal("meta not found")
	}
	Apply(m)
	if AccentHex != "#0082FB" || Accent != lipgloss.Color("#0082FB") {
		t.Errorf("accent = %s / %v", AccentHex, Accent)
	}
	if PanelHex != "#1A2230" {
		t.Errorf("panel = %s", PanelHex)
	}
	if Current() != "meta" {
		t.Errorf("current = %s", Current())
	}
}

func TestApplyCrush(t *testing.T) {
	restoreSpring(t)
	c, _ := Lookup("crush")
	Apply(c)
	if HighlightHex != "#FF60FF" || TealHex != "#00FFB2" || RedHex != "#FF577D" {
		t.Errorf("crush hex wrong: %s %s %s", HighlightHex, TealHex, RedHex)
	}
	if Highlight != lipgloss.Color("#FF60FF") {
		t.Errorf("highlight colour = %v", Highlight)
	}
}

func TestLookup(t *testing.T) {
	th, ok := Lookup("MeTa")
	if !ok || th.Name != "meta" {
		t.Errorf("Lookup(MeTa) = %v, %v", th, ok)
	}
	if _, ok := Lookup("dracula"); ok {
		t.Error("dracula should not be found")
	}
}

func TestThemesOrder(t *testing.T) {
	want := []string{"spring", "meta", "crush"}
	if len(Themes) != len(want) {
		t.Fatalf("got %d themes", len(Themes))
	}
	for i, n := range want {
		if Themes[i].Name != n {
			t.Errorf("Themes[%d] = %s, want %s", i, Themes[i].Name, n)
		}
	}
}

func TestOnChangeRuns(t *testing.T) {
	restoreSpring(t)
	n := 0
	OnChange(func() { n++ })
	m, _ := Lookup("meta")
	Apply(m)
	if n != 1 {
		t.Errorf("hook ran %d times, want 1", n)
	}
}

func TestSpringIsDefault(t *testing.T) {
	if AccentHex != "#FF9233" || Current() != "spring" {
		t.Errorf("default = %s / %s", AccentHex, Current())
	}
}
