package ui

import (
	"github.com/charmbracelet/bubbles/list"
	"github.com/charmbracelet/lipgloss"
	"github.com/tailscale/hujson"

	"github.com/fewmysteriessolved/springcode/internal/config"
	"github.com/fewmysteriessolved/springcode/internal/ui/palette"
)

// themeItem is one row of the /themes picker.
type themeItem struct {
	name    string
	current bool // the theme that was active when the picker opened
}

func (t themeItem) FilterValue() string { return t.name }

// openThemes shows the theme picker with the cursor on the active theme. It
// works while a turn runs.
func (a *app) openThemes() {
	cur := palette.Current()
	items := make([]list.Item, 0, len(palette.Themes))
	sel := 0
	for i, t := range palette.Themes {
		items = append(items, themeItem{name: t.Name, current: t.Name == cur})
		if t.Name == cur {
			sel = i
		}
	}
	w, h := a.dialogSize()
	a.dlg = newListDialog(dlgThemes, "Themes", items, w, h)
	a.dlg.origTheme = cur
	a.dlg.list.Select(sel)
}

// previewTheme applies the named theme and repaints everything that holds a
// colour: the chat's cached renders, the spinner, the input placeholder and an
// open dialog's title.
func (a *app) previewTheme(name string) {
	t, ok := palette.Lookup(name)
	if !ok {
		return
	}
	palette.Apply(t)
	a.chat.restyle()
	// Copies taken at construction.
	a.spin.Style = styleDim
	a.input.FocusedStyle.Placeholder = styleDim
	a.input.BlurredStyle.Placeholder = styleDim
	// The textarea renders through a pointer set by Focus/Blur; the one in
	// a.input aims at the copy newInput discarded, so point it here again.
	if a.input.Focused() {
		a.input.Focus()
	} else {
		a.input.Blur()
	}
	if a.dlg != nil {
		a.dlg.list.Styles.Title = lipgloss.NewStyle().Foreground(colHighlight).Bold(true)
	}
	a.refresh()
}

// syncThemePreview previews the row under the cursor of an open themes list.
func (a *app) syncThemePreview() {
	d := a.dlg
	if d == nil || d.kind != dlgThemes {
		return
	}
	if it, ok := d.list.SelectedItem().(themeItem); ok && it.name != palette.Current() {
		a.previewTheme(it.name)
	}
}

// chooseTheme keeps the theme, closes the picker and saves the choice.
func (a *app) chooseTheme(name string) {
	a.dlg = nil
	if name != palette.Current() {
		a.previewTheme(name)
	}
	if err := a.saveSpring(func(v *hujson.Value) error { return config.SetPath(v, name, "theme") }); err != nil {
		a.note(saveErr(err))
	}
}

// cancelThemes puts back the theme that was active when the picker opened.
func (a *app) cancelThemes() {
	orig := a.dlg.origTheme
	a.dlg = nil
	if orig != palette.Current() {
		a.previewTheme(orig)
	}
}
