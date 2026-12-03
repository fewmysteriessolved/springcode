// Package lsp is a small language-server client: it reports the new
// error-severity diagnostics of a file an edit tool has just written. It
// speaks JSON-RPC over stdio and has no navigation features.
package lsp

import "unicode/utf16"

// RuneCol converts a UTF-16 column (what the protocol counts in) into a
// 1-based column in runes for the line. A column past the end of the line
// ends up just after its last rune; a column in the middle of a surrogate
// pair rounds down to the pair's rune.
func RuneCol(line string, utf16Col int) int {
	if utf16Col < 0 {
		utf16Col = 0
	}
	units, col := 0, 1
	for _, r := range line {
		if units >= utf16Col {
			return col
		}
		units += len(utf16.Encode([]rune{r}))
		if units > utf16Col {
			return col
		}
		col++
	}
	return col
}
