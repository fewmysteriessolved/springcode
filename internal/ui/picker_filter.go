package ui

import (
	"strings"

	"github.com/charmbracelet/bubbles/list"
)

// filterItems is the items whose FilterValue contains q, ignoring case, in
// their order. When none does, those that contain q's letters in order
// (a fuzzy match) take their place. An empty q keeps every item.
func filterItems(items []list.Item, q string) []list.Item {
	if q == "" {
		return items
	}
	q = strings.ToLower(q)
	var out []list.Item
	for _, it := range items {
		if strings.Contains(strings.ToLower(it.FilterValue()), q) {
			out = append(out, it)
		}
	}
	if len(out) > 0 {
		return out
	}
	for _, it := range items {
		if subsequence(q, strings.ToLower(it.FilterValue())) {
			out = append(out, it)
		}
	}
	return out
}

// subsequence reports whether s holds q's runes in order.
func subsequence(q, s string) bool {
	qr := []rune(q)
	for _, r := range s {
		if len(qr) == 0 {
			break
		}
		if r == qr[0] {
			qr = qr[1:]
		}
	}
	return len(qr) == 0
}
