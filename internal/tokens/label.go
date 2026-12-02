package tokens

import "fmt"

// short is a token count the way the compaction row shows it: 900, 2.1k,
// 91k.
func short(n int) string {
	switch {
	case n < 1000:
		return fmt.Sprint(n)
	case n < 10000:
		s := fmt.Sprintf("%.1f", float64(n)/1000)
		if s[len(s)-1] == '0' {
			s = s[:len(s)-2]
		}
		return s + "k"
	}
	return fmt.Sprintf("%dk", (n+500)/1000)
}

// CompactLabel is the text of a compaction row: the size of the conversation
// before and after it. After is always an estimate; Before is when
// estimated.
func CompactLabel(before, after int, estimated bool) string {
	b := short(before)
	if estimated {
		b = "~" + b
	}
	return "compacted · " + b + " → ~" + short(after) + " tok"
}
