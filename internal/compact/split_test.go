package compact

import (
	"strings"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/provider"
)

func TestSplit(t *testing.T) {
	// A message of n tokens is about 4n bytes.
	tok := func(n int) string { return strings.Repeat("x", 4*n) }
	cases := []struct {
		name string
		msgs []provider.Message
		keep int
		cut  int
		ok   bool
	}{
		{"pairs: cut at the oldest user that fits",
			[]provider.Message{
				user(tok(50)), calls("", call("1", "{}")), result("1", tok(50)), asst(tok(10)),
				user(tok(50)), calls("", call("2", "{}")), result("2", tok(50)), asst(tok(10)),
				user(tok(50)), asst(tok(10)),
			}, 180, 4, true},
		{"keep fits only the last exchange",
			[]provider.Message{user("a"), asst("b"), user(tok(30)), asst(tok(30)), user(tok(30)), asst(tok(30))},
			70, 4, true},
		{"several calls in one message stay together",
			[]provider.Message{
				user(tok(10)), asst(tok(10)),
				user(tok(10)), calls("", call("1", "{}"), call("2", "{}"), call("3", "{}")),
				result("1", tok(40)), result("2", tok(40)), result("3", tok(40)), asst(tok(5)),
			}, 150, 2, true},
		{"no user in the kept range: an assistant message",
			[]provider.Message{
				user(tok(10)),
				calls("", call("1", "{}")), result("1", tok(10)),
				calls("", call("2", "{}")), result("2", tok(10)),
				calls("", call("3", "{}")), result("3", tok(10)),
				asst(tok(5)),
			}, 30, 5, true},
		{"giant output: the newest call/result group stays whole",
			[]provider.Message{
				user(tok(10)), calls("", call("1", "{}")), result("1", tok(10)),
				calls("", call("2", "{}")), result("2", tok(5000)),
			}, 100, 3, true},
		{"giant output of a single call",
			[]provider.Message{user(tok(10)), calls("", call("1", "{}")), result("1", tok(5000))},
			100, 1, true},
		{"one message, all kept", []provider.Message{user(tok(10))}, 1000, 0, false},
		{"one message, nothing kept", []provider.Message{user(tok(10))}, 0, 1, true},
		{"all small", []provider.Message{user("a"), asst("b"), user("c"), asst("d")}, 1000, 0, false},
		{"nothing", nil, 1000, 0, false},
		{"keep nothing", []provider.Message{user("a"), asst("b"), user("c"), asst("d")}, 0, 4, true},
		{"keep nothing after a result",
			[]provider.Message{user("a"), calls("", call("1", "{}")), result("1", "r")}, 0, 3, true},
		{"keep nothing, a call still waiting", []provider.Message{user("a"), asst("b"), calls("", call("1", "{}"))}, 0, 2, true},
		{"only a checkpoint", []provider.Message{checkpoint("s")}, 0, 0, false},
		{"checkpoint and less than keep", []provider.Message{checkpoint("s"), user("a"), asst("b")}, 1000, 0, false},
		{"checkpoint then a long tail",
			[]provider.Message{checkpoint("s"), asst(tok(30)), user(tok(30)), asst(tok(30)), user(tok(30)), asst(tok(30))},
			70, 4, true},
		{"checkpoint, the rest fits: the oldest user of it",
			[]provider.Message{checkpoint(tok(100)), asst(tok(10)), user(tok(10)), asst(tok(10))},
			40, 2, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cut, ok := Split(c.msgs, c.keep)
			if ok != c.ok || (ok && cut != c.cut) {
				t.Fatalf("Split = %d, %v; want %d, %v", cut, ok, c.cut, c.ok)
			}
			if ok {
				checkCut(t, c.msgs, cut)
			}
		})
	}
}

// checkCut checks what holds for every cut: something to summarize, and
// no call parted from its results.
func checkCut(t *testing.T, msgs []provider.Message, cut int) {
	t.Helper()
	if cut < 1 || cut > len(msgs) {
		t.Fatalf("cut %d of %d", cut, len(msgs))
	}
	if cut == 1 && IsCheckpoint(msgs[0]) {
		t.Fatalf("only the checkpoint before the cut")
	}
	if err := valid(msgs[:cut]); err != nil {
		t.Fatalf("before the cut: %v", err)
	}
	if err := valid(msgs[cut:]); err != nil && valid(msgs) == nil {
		t.Fatalf("after the cut: %v", err)
	}
}

func TestKeepNumber(t *testing.T) {
	nums := []int{0, 7, 8, 9, 12}
	for _, c := range []struct{ cut, want int }{{1, 7}, {2, 8}, {4, 12}, {5, 13}} {
		if got, ok := KeepNumber(nums, c.cut); !ok || got != c.want {
			t.Errorf("cut %d: %d, %v; want %d", c.cut, got, ok, c.want)
		}
	}
	for _, cut := range []int{0, 6, -1} {
		if _, ok := KeepNumber(nums, cut); ok {
			t.Errorf("cut %d is not valid", cut)
		}
	}
}
