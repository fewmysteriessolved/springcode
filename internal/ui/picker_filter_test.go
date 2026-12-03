package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/fewmysteriessolved/springcode/internal/config"
)

type strItem string

func (s strItem) FilterValue() string { return string(s) }

func vals(items []list.Item) []string {
	var out []string
	for _, it := range items {
		out = append(out, it.FilterValue())
	}
	return out
}

func TestFilterItems(t *testing.T) {
	items := []list.Item{strItem("Beta qwen"), strItem("alpha"), strItem("QWEN two"), strItem("gamma")}
	if got := filterItems(items, ""); len(got) != 4 {
		t.Fatalf("empty filter keeps all, got %v", vals(got))
	}
	// substring, any case, original order
	got := vals(filterItems(items, "qWe"))
	if strings.Join(got, "|") != "Beta qwen|QWEN two" {
		t.Fatalf("substring: %v", got)
	}
	// fuzzy only when nothing contains the text
	got = vals(filterItems(items, "qwn"))
	if strings.Join(got, "|") != "Beta qwen|QWEN two" {
		t.Fatalf("fuzzy: %v", got)
	}
	items = append(items, strItem("qwn exact"))
	got = vals(filterItems(items, "qwn"))
	if strings.Join(got, "|") != "qwn exact" {
		t.Fatalf("substring hides fuzzy: %v", got)
	}
	if got := filterItems(items, "zzz"); len(got) != 0 {
		t.Fatalf("zzz: %v", vals(got))
	}
}

func filterConfig() *config.Config {
	mk := func(id, name string, models ...string) config.Provider {
		p := config.Provider{ID: id, Name: name, BaseURL: "http://127.0.0.1:1/v1", Supported: true, Models: map[string]config.Model{}}
		for _, m := range models {
			p.Models[m] = config.Model{Name: m, ModelID: "vendor/" + m, Context: 1000}
		}
		return p
	}
	return &config.Config{Model: "alpha/llama-x", Providers: map[string]config.Provider{
		"alpha": mk("alpha", "Alpha Labs", "llama-x", "llama-y"),
		"beta":  mk("beta", "Beta Cloud", "qwen-coder", "qwen-max"),
		"gamma": mk("gamma", "Gamma", "mistral-s"),
	}}
}

func pickerApp(t *testing.T) (*app, func(s string)) {
	m, _ := newDialogApp(t, nil)
	a := m.(*app)
	a.deps.Config = filterConfig()
	press(a, "ctrl+o")
	if a.dlg == nil {
		t.Fatal("picker did not open")
	}
	return a, func(s string) {
		for _, r := range s {
			if r == ' ' {
				a.Update(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}})
			} else {
				press(a, string(r))
			}
		}
	}
}

func refs(a *app) []string {
	var out []string
	for _, it := range a.dlg.list.Items() {
		out = append(out, it.(pickItem).ref)
	}
	return out
}

func backspace(a *app) { a.Update(tea.KeyMsg{Type: tea.KeyBackspace}) }

func TestPickerTypeFilters(t *testing.T) {
	a, typ := pickerApp(t)
	if len(refs(a)) != 5 {
		t.Fatalf("refs = %v", refs(a))
	}
	typ("qwen")
	if got := strings.Join(refs(a), ","); got != "beta/qwen-coder,beta/qwen-max" {
		t.Fatalf("qwen: %s", got)
	}
	if v := plain(a.View()); !strings.Contains(v, "Select model · filter: qwen█") {
		t.Fatalf("filter not in the title:\n%s", v)
	}
	// backspace widens
	backspace(a)
	backspace(a)
	backspace(a)
	backspace(a)
	if len(refs(a)) != 5 {
		t.Fatalf("after backspace: %v", refs(a))
	}
}

func TestPickerCaseProviderAndModelID(t *testing.T) {
	a, typ := pickerApp(t)
	typ("Q")
	if len(refs(a)) != 2 {
		t.Fatalf("Q: %v", refs(a))
	}
	press(a, "esc")
	typ("alpha labs") // provider display name, with a space
	if got := strings.Join(refs(a), ","); got != "alpha/llama-x,alpha/llama-y" {
		t.Fatalf("provider: %s", got)
	}
	press(a, "esc")
	typ("vendor/mistral") // model id
	if got := strings.Join(refs(a), ","); got != "gamma/mistral-s" {
		t.Fatalf("model id: %s", got)
	}
}

func TestPickerFuzzyOnlyWithoutSubstring(t *testing.T) {
	a, typ := pickerApp(t)
	typ("qwn")
	if got := strings.Join(refs(a), ","); got != "beta/qwen-coder,beta/qwen-max" {
		t.Fatalf("fuzzy: %s", got)
	}
}

func TestPickerEscClearsThenCloses(t *testing.T) {
	a, typ := pickerApp(t)
	typ("qwen")
	press(a, "esc")
	if a.dlg == nil || len(refs(a)) != 5 {
		t.Fatalf("first esc should clear the filter: dlg=%v refs=%v", a.dlg != nil, refs(a))
	}
	press(a, "esc")
	if a.dlg != nil {
		t.Fatal("second esc should close")
	}
}

func TestPickerEnterPicksHighlighted(t *testing.T) {
	a, typ := pickerApp(t)
	typ("qwen")
	press(a, "down")
	_, cmd := press(a, "enter")
	if cmd != nil {
		cmd()
	}
	if a.dlg != nil || a.modelRef != "beta/qwen-max" {
		t.Fatalf("dlg=%v modelRef=%q", a.dlg != nil, a.modelRef)
	}
}

func TestPickerNoMatches(t *testing.T) {
	a, typ := pickerApp(t)
	before := a.modelRef
	typ("zzz")
	if v := plain(a.View()); !strings.Contains(v, "no matches") {
		t.Fatalf("no 'no matches':\n%s", v)
	}
	press(a, "enter")
	if a.dlg == nil || a.modelRef != before {
		t.Fatal("enter acted on a hidden row")
	}
}

func TestPickerCursorGoesToFirstMatch(t *testing.T) {
	a, typ := pickerApp(t)
	a.dlg.list.Select(4)
	typ("l")
	if a.dlg.list.Index() != 0 {
		t.Fatalf("cursor at %d", a.dlg.list.Index())
	}
	press(a, "down")
	press(a, "ctrl+n")
	press(a, "ctrl+p")
	if a.dlg.list.Index() != 1 {
		t.Fatalf("cursor at %d", a.dlg.list.Index())
	}
	typ("a")
	if a.dlg.list.Index() != 0 {
		t.Fatalf("cursor after change at %d", a.dlg.list.Index())
	}
}

func TestPickerClickAndWheel(t *testing.T) {
	a, typ := pickerApp(t)
	a.Update(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonWheelDown})
	a.Update(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonWheelDown})
	if a.dlg.list.Index() != 2 {
		t.Fatalf("wheel down: cursor %d", a.dlg.list.Index())
	}
	a.Update(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonWheelUp})
	if a.dlg.list.Index() != 1 {
		t.Fatalf("wheel up: cursor %d", a.dlg.list.Index())
	}
	typ("qwen")
	y := screenRow(t, a, "beta/qwen-max")
	x := strings.Index(strings.Split(plain(a.View()), "\n")[y], "beta/qwen-max")
	click(a, x+2, y)
	if a.dlg != nil || a.modelRef != "beta/qwen-max" {
		t.Fatalf("click did not pick: dlg=%v ref=%q", a.dlg != nil, a.modelRef)
	}
}

func TestSessionListTypeFiltersAndCtrlD(t *testing.T) {
	e := newSessEnv(t, 0)
	for _, title := range []string{"alpha work", "beta play"} {
		s, err := e.store.New(e.root, "m")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SetTitle(title); err != nil {
			t.Fatal(err)
		}
	}
	press(e.a, "ctrl+s")
	for _, r := range "beta" {
		press(e.a, string(r))
	}
	items := e.a.dlg.list.Items()
	if len(items) != 1 || items[0].(sessionItem).meta.Title != "beta play" {
		t.Fatalf("items = %v", items)
	}
	press(e.a, "ctrl+d")
	if e.a.dlg.deleteTarget == nil || e.a.dlg.deleteTarget.Title != "beta play" {
		t.Fatalf("ctrl+d target = %+v", e.a.dlg.deleteTarget)
	}
	if v := plain(e.a.View()); !strings.Contains(v, "Delete session") {
		t.Fatalf("no confirmation:\n%s", v)
	}
}

func TestTimelineTypeFilters(t *testing.T) {
	e := newSessEnv(t, 2)
	e.say(t, "first question", "reply 1")
	e.say(t, "second question", "reply 2")
	e.slash(t, "/timeline")
	for _, r := range "second" {
		press(e.a, string(r))
	}
	items := e.a.dlg.list.Items()
	if len(items) != 1 || !strings.Contains(items[0].(messageItem).label, "second question") {
		t.Fatalf("items = %v", items)
	}
}
