package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/fewmysteriessolved/springcode/internal/config"
	"github.com/fewmysteriessolved/springcode/internal/ui/palette"
	"github.com/muesli/termenv"
)

func themesApp(t *testing.T, sp config.Spring, path string) *app {
	t.Helper()
	t.Cleanup(func() { palette.Apply(palette.Themes[0]) })
	a := sized(t, Deps{Spring: sp, SpringPath: path}, 140, 40)
	runCommand(a, "themes")
	return a
}

// trueColor makes lipgloss emit colour sequences for the test.
func trueColor(t *testing.T) {
	t.Helper()
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
}

const (
	springDimSeq = "38;2;168;153;138"
	metaDimSeq   = "38;2;138;153;173"
)

func TestThemesOpens(t *testing.T) {
	a := themesApp(t, spring(), "")
	if a.dlg == nil || a.dlg.kind != dlgThemes {
		t.Fatal("not open")
	}
	if n := len(a.dlg.list.Items()); n != 3 {
		t.Errorf("items = %d", n)
	}
	if a.dlg.list.Index() != 0 {
		t.Errorf("index = %d", a.dlg.list.Index())
	}
	if v := plain(a.View()); !strings.Contains(v, "current") {
		t.Errorf("no current marker:\n%s", v)
	}
}

func TestThemesOpensOnCurrent(t *testing.T) {
	sp := spring()
	sp.Theme = "crush"
	a := themesApp(t, sp, "")
	if a.dlg.list.Index() != 2 {
		t.Errorf("index = %d", a.dlg.list.Index())
	}
}

func TestThemesPreview(t *testing.T) {
	trueColor(t)
	a := themesApp(t, spring(), "")
	if v := a.input.View(); !strings.Contains(v, springDimSeq) {
		t.Fatalf("placeholder not spring dim before preview: %q", v)
	}
	press(a, "down")
	if palette.Current() != "meta" {
		t.Fatalf("current = %s", palette.Current())
	}
	if got := styleSpin.GetForeground(); got != lipgloss.Color("#0082FB") {
		t.Errorf("styleSpin = %v", got)
	}
	if got := a.spin.Style.GetForeground(); got != styleDim.GetForeground() {
		t.Errorf("spinner keeps old dim: %v", got)
	}
	if v := a.input.View(); !strings.Contains(v, metaDimSeq) || strings.Contains(v, springDimSeq) {
		t.Errorf("rendered placeholder keeps old colour: %q", v)
	}
	if got := a.dlg.list.Styles.Title.GetForeground(); got != lipgloss.Color("#66B8FF") {
		t.Errorf("dialog title = %v", got)
	}
	press(a, "down")
	if palette.Current() != "crush" {
		t.Fatalf("current = %s", palette.Current())
	}
}

func TestThemesEscReverts(t *testing.T) {
	trueColor(t)
	path := springFile(t, "")
	a := themesApp(t, spring(), path)
	press(a, "down")
	press(a, "down")
	press(a, "esc")
	if palette.Current() != "spring" || a.dlg != nil {
		t.Errorf("current = %s, dlg = %v", palette.Current(), a.dlg)
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("file written")
	}
	if v := a.input.View(); !strings.Contains(v, springDimSeq) || strings.Contains(v, metaDimSeq) {
		t.Errorf("rendered placeholder not restored: %q", v)
	}
}

func TestThemesEscRevertsFromOtherTheme(t *testing.T) {
	sp := spring()
	sp.Theme = "meta"
	a := themesApp(t, sp, "")
	press(a, "down")
	press(a, "ctrl+c")
	if palette.Current() != "meta" || a.dlg != nil {
		t.Errorf("current = %s", palette.Current())
	}
}

func TestThemesEnterSaves(t *testing.T) {
	path := springFile(t, `{"model":"x/y"}`)
	a := themesApp(t, spring(), path)
	press(a, "down")
	press(a, "enter")
	if a.dlg != nil || palette.Current() != "meta" {
		t.Fatalf("dlg=%v current=%s", a.dlg, palette.Current())
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), `"theme": "meta"`) && !strings.Contains(string(b), `"theme":"meta"`) {
		t.Errorf("file: %s", b)
	}
	if !strings.Contains(string(b), "x/y") {
		t.Errorf("lost content: %s", b)
	}
}

func TestThemesSessionOnly(t *testing.T) {
	path := springFile(t, "")
	sp := spring()
	sp.ConfigSource = config.SourceOpencode
	a := themesApp(t, sp, path)
	press(a, "down")
	press(a, "enter")
	if palette.Current() != "meta" {
		t.Errorf("current = %s", palette.Current())
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("file written")
	}
}

func TestThemesSaveError(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	a := themesApp(t, spring(), filepath.Join(blocker, "springcode.jsonc"))
	press(a, "down")
	press(a, "enter")
	if palette.Current() != "meta" {
		t.Errorf("current = %s", palette.Current())
	}
	last := a.chat.items[len(a.chat.items)-1]
	if last.kind != itemNote || !strings.Contains(last.text, "not saved") {
		t.Errorf("note = %+v", last)
	}
}

func TestThemesRestylesChat(t *testing.T) {
	a := themesApp(t, spring(), "")
	n := 0
	old := renderMarkdown
	renderMarkdown = func(text string, width int) (string, error) { n++; return old(text, width) }
	t.Cleanup(func() { renderMarkdown = old })
	a.chat.items = append(a.chat.items, &item{kind: itemAssistant, text: "hi `code`", final: true})
	a.refresh()
	before := n
	if before == 0 {
		t.Fatal("markdown not rendered")
	}
	press(a, "down")
	if n == before {
		t.Error("cached markdown not re-rendered after a theme change")
	}
}

func TestThemesInHelp(t *testing.T) {
	if !strings.Contains(helpText(), "/themes") {
		t.Error("/themes missing from help")
	}
}
