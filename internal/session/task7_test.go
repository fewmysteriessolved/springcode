package session

import "testing"

func TestViewWithNumbersAligned(t *testing.T) {
	_, x := newSess(t)
	turn(t, x, "one")
	turn(t, x, "two")
	must(t, x.Compact(Compaction{Summary: "S", Keep: 3, Estimated: true}))
	v, n := x.ViewWithNumbers()
	if len(v) != len(n) || len(v) != 3 || n[0] != 0 || n[1] != 3 || n[2] != 4 {
		t.Fatalf("%d messages, numbers %v", len(v), n)
	}
	if c := x.History()[4].Compaction; c == nil || !c.Estimated {
		t.Fatalf("estimated flag lost: %+v", x.History())
	}
}
