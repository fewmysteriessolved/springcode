package session

import (
	"reflect"
	"testing"
)

func TestViewNumbers(t *testing.T) {
	_, x := newSess(t)
	if got := x.ViewNumbers(); len(got) != 0 {
		t.Fatalf("empty session: %v", got)
	}
	must(t, x.Append(um("q1")))   // 1
	must(t, x.Append(acall("a"))) // 2
	must(t, x.Append(res("a")))   // 3
	must(t, x.Append(am("done"))) // 4
	must(t, x.Append(um("q2")))   // 5
	must(t, x.Append(acall("b"))) // 6: its result never comes
	if got, want := x.ViewNumbers(), []int{1, 2, 3, 4, 5, 6}; len(x.View()) != 6 || !reflect.DeepEqual(got, want) {
		t.Fatalf("numbers %v for %d messages, want %v", got, len(x.View()), want)
	}
	must(t, x.Compact(Compaction{Summary: "s", Keep: 4}))
	nums := x.ViewNumbers()
	if want := []int{0, 4, 5}; !reflect.DeepEqual(nums, want) {
		t.Fatalf("after a compaction (the unanswered call is dropped): %v, want %v", nums, want)
	}
	view := x.View()
	if len(view) != len(nums) || !IsCheckpointText(view[0].Content) || view[1].Content != "done" || view[2].Content != "q2" {
		t.Fatalf("view %+v", view)
	}
}

func IsCheckpointText(s string) bool { return len(s) > 25 && s[:25] == "<conversation-checkpoint>" }
