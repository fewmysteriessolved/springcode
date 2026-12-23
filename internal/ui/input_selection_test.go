package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func pressKeys(a *app, keys ...tea.KeyType) {
	for _, k := range keys {
		a.Update(tea.KeyMsg{Type: k})
	}
}

func typed(a *app, s string) { a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}) }

// inputAt is the screen position of s inside the input box.
func inputAt(t *testing.T, a *app, s string) (x, y int) {
	t.Helper()
	lines := strings.Split(plain(a.View()), "\n")
	for y = a.view.Height; y < len(lines); y++ {
		if before, _, ok := strings.Cut(lines[y], s); ok {
			return textCells(before), y
		}
	}
	t.Fatalf("%q not in the input:\n%s", s, plain(a.View()))
	return 0, 0
}

func TestInputKeyboardSelection(t *testing.T) {
	sl, sr := tea.KeyShiftLeft, tea.KeyShiftRight
	for _, c := range []struct {
		name, text string
		keys       []tea.KeyMsg
		want       string
	}{
		{"left", "hello", []tea.KeyMsg{{Type: sl}, {Type: sl}}, "lo"},
		{"back again", "hello", []tea.KeyMsg{{Type: sl}, {Type: sl}, {Type: sr}}, "o"},
		{"word", "one two", []tea.KeyMsg{{Type: sl, Alt: true}}, "two"},
		{"ctrl word", "one two", []tea.KeyMsg{{Type: tea.KeyCtrlShiftLeft}}, "two"},
		{"line", "one\ntwo", []tea.KeyMsg{{Type: tea.KeyShiftHome}}, "two"},
		{"up", "one\ntwo", []tea.KeyMsg{{Type: tea.KeyShiftUp}}, "\ntwo"},
		{"all", "one\ntwo", []tea.KeyMsg{{Type: tea.KeyCtrlShiftHome}}, "one\ntwo"},
		{"collapsed by a move", "hello", []tea.KeyMsg{{Type: sl}, {Type: tea.KeyLeft}}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := selApp(t, 120)
			a.input.SetValue(c.text)
			for _, k := range c.keys {
				a.Update(k)
			}
			if got := a.inputSelected(); got != c.want {
				t.Fatalf("selected %q, want %q", got, c.want)
			}
		})
	}
}

func TestInputSelectionEdits(t *testing.T) {
	setup := func(t *testing.T) *app {
		a := selApp(t, 120)
		a.input.SetValue("one\ntwo three")
		a.Update(tea.KeyMsg{Type: tea.KeyLeft, Alt: true})
		pressKeys(a, tea.KeyShiftUp) // from before "three" to the end of "one"
		return a
	}
	t.Run("type", func(t *testing.T) {
		a := setup(t)
		typed(a, "X")
		if a.input.Value() != "oneXthree" {
			t.Fatalf("%q", a.input.Value())
		}
		typed(a, "Y")
		if a.input.Value() != "oneXYthree" {
			t.Fatalf("%q", a.input.Value())
		}
	})
	for _, k := range []tea.KeyType{tea.KeyBackspace, tea.KeyDelete} {
		a := setup(t)
		pressKeys(a, k)
		if a.input.Value() != "onethree" {
			t.Fatalf("%v: %q", k, a.input.Value())
		}
	}
	t.Run("paste", func(t *testing.T) {
		a := setup(t)
		a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(" & "), Paste: true})
		if a.input.Value() != "one & three" {
			t.Fatalf("%q", a.input.Value())
		}
	})
	t.Run("changed text drops it", func(t *testing.T) {
		a := setup(t)
		a.input.SetValue("other")
		pressKeys(a, tea.KeyBackspace)
		if a.input.Value() != "othe" {
			t.Fatalf("%q", a.input.Value())
		}
	})
}

func TestInputCtrlCCopiesSelection(t *testing.T) {
	got := captureCopy(t)
	a := selApp(t, 120)
	a.input.SetValue("hello")
	pressKeys(a, tea.KeyShiftLeft, tea.KeyShiftLeft, tea.KeyCtrlC)
	if len(*got) != 1 || (*got)[0] != "lo" || a.exitArmed {
		t.Fatalf("copied %q, exit armed %v", *got, a.exitArmed)
	}
	pressKeys(a, tea.KeyCtrlC)
	if !a.exitArmed {
		t.Fatal("ctrl+c without a selection must still arm the exit")
	}
}

func TestInputMouseSelection(t *testing.T) {
	got := captureCopy(t)
	a := selApp(t, 120)
	a.input.SetValue("hello wörld 日本 end\nsecond line")
	x0, y0 := inputAt(t, a, "wörld")
	x1, _ := inputAt(t, a, "本")
	drag(a, x0, y0, x1, y0)
	drag(a, x1, y0, x0, y0) // backwards marks the same text
	xs, ys := inputAt(t, a, "second")
	drag(a, x0, y0, xs+5, ys)
	want := []string{"wörld 日本", "wörld 日本", "wörld 日本 end\nsecond"}
	if strings.Join(*got, "|") != strings.Join(want, "|") {
		t.Fatalf("copied %q, want %q", *got, want)
	}
	if v := a.inputView(); strings.Count(v, "\x1b[7m") < 2 {
		t.Fatalf("selection not highlighted: %q", v)
	}
	typed(a, "X")
	if a.input.Value() != "hello X line" {
		t.Fatalf("%q", a.input.Value())
	}
}

func TestInputClickMovesCursor(t *testing.T) {
	got := captureCopy(t)
	a := selApp(t, 120)
	a.input.SetValue("hello world")
	x, y := inputAt(t, a, "world")
	click(a, x, y)
	typed(a, "X")
	if a.input.Value() != "hello Xworld" || len(*got) != 0 {
		t.Fatalf("%q, copied %q", a.input.Value(), *got)
	}
}

// Soft-wrapped text scrolled inside the box maps to the right characters.
func TestInputMouseSelectionWrappedAndScrolled(t *testing.T) {
	got := captureCopy(t)
	a := selApp(t, 60)
	var words []string
	for r := 'a'; r <= 'z'; r++ {
		words = append(words, strings.Repeat(string(r), 9))
	}
	a.input.SetValue("first\n" + strings.Join(words, " "))
	a.View()
	pressKeys(a, tea.KeyLeft) // the box scrolls to the cursor on a key after a render
	x0, y0 := inputAt(t, a, "vvvvvvvvv")
	x1, y1 := inputAt(t, a, "zzzzzzzz")
	drag(a, x0, y0, x1+8, y1)
	if want := strings.Join(words[21:], " "); len(*got) != 1 || (*got)[0] != want {
		t.Fatalf("copied %q, want %q", *got, want)
	}
	// dragging above the box scrolls it back
	mouse(a, x0, y0, tea.MouseActionPress, tea.MouseButtonLeft)
	for range 20 {
		mouse(a, 0, 0, tea.MouseActionMotion, tea.MouseButtonLeft)
	}
	mouse(a, 0, 0, tea.MouseActionRelease, tea.MouseButtonLeft)
	if want := "first\n" + strings.Join(words[:21], " ") + " v"; (*got)[1] != want {
		t.Fatalf("copied %q, want %q", (*got)[1], want)
	}
}
