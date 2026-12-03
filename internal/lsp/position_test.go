package lsp

import "testing"

func TestRuneCol(t *testing.T) {
	cases := []struct {
		line string
		u16  int
		want int
	}{
		{"abc", 0, 1},
		{"abc", 2, 3},
		{"abc", 3, 4},
		{"abc", 99, 4},
		{"😀x := bad", 3, 3}, // the emoji is 2 UTF-16 units, 1 rune
		{"😀x := bad", 2, 2},
		{"😀x := bad", 1, 1}, // inside the pair: rounds down
		{"é😀é!", 4, 4},
		{"é😀é!", 5, 5},
		{"abc", -1, 1},
	}
	for _, c := range cases {
		if got := RuneCol(c.line, c.u16); got != c.want {
			t.Errorf("RuneCol(%q, %d) = %d, want %d", c.line, c.u16, got, c.want)
		}
	}
}
