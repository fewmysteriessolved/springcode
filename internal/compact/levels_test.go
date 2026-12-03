package compact

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/fewmysteriessolved/springcode/internal/provider"
)

func TestCutText(t *testing.T) {
	short := strings.Repeat("é", 2000)
	if got := cutText(short); got != short {
		t.Error("2000 characters are left as they are")
	}
	long := strings.Repeat("a", 1000) + strings.Repeat("é", 500) + strings.Repeat("日", 1000)
	want := strings.Repeat("a", 1000) + "\n[… 500 characters cut …]\n" + strings.Repeat("日", 1000)
	// 500 é in the middle are the ones cut: head is 1000 a, tail the 1000 日.
	if got := cutText(long); got != want {
		t.Errorf("got %q", got)
	}
	for _, s := range []string{strings.Repeat("日本語", 2000), strings.Repeat("x", 2001), strings.Repeat("😀", 5000)} {
		got := cutText(s)
		if !utf8.ValidString(got) {
			t.Error("cut in the middle of a character")
		}
		if len(got) > len(s) {
			t.Errorf("a cut must not grow the text: %d > %d", len(got), len(s))
		}
	}
	// Text that would not get shorter is left alone.
	if s := strings.Repeat("x", 2001); cutText(s) != s {
		t.Error("2001 characters would grow by the marker")
	}
}

func TestCutInput(t *testing.T) {
	args := `{"content":"` + strings.Repeat(`a"b\`, 3000) + `"}`
	got := cutInput(args)
	if !json.Valid([]byte(got)) {
		t.Fatalf("not JSON: %.80s", got)
	}
	var o map[string]string
	if err := json.Unmarshal([]byte(got), &o); err != nil || !strings.Contains(o["_cut"], "characters cut") || len(o) != 1 {
		t.Errorf("%v %v", o, err)
	}
	small := `{"path":"a.go"}`
	if cutInput(small) != small {
		t.Error("small input is left alone")
	}
	if g := cutInput(`{"a":"` + strings.Repeat("日", 5000) + `"}`); !json.Valid([]byte(g)) {
		t.Error("unicode input must stay valid")
	}
}

func exch(i int) []provider.Message {
	id := fmt.Sprintf("c%d", i)
	return []provider.Message{
		user(fmt.Sprintf("Q%d %s", i, strings.Repeat("question ", 50))),
		calls("", call(id, `{"path":"`+strings.Repeat("p", 3000)+`"}`)),
		result(id, strings.Repeat(string(rune('a'+i)), 10000)),
		asst(fmt.Sprintf("A%d", i)),
	}
}

// rank says how much of exchange i is lost in ms: 0 nothing, 1 output cut,
// 2 output removed and input cut, 3 user text only, 4 omitted.
func rank(ms []provider.Message, i int) int {
	q, id := fmt.Sprintf("Q%d ", i), fmt.Sprintf("c%d", i)
	hasUser, hasCall := false, false
	r := 0
	for _, m := range ms {
		switch {
		case m.Role == provider.User && strings.HasPrefix(m.Content, q):
			hasUser = true
		case m.Role == provider.Assistant && len(m.ToolCalls) > 0 && m.ToolCalls[0].ID == id:
			hasCall = true
			if strings.HasPrefix(m.ToolCalls[0].Args, `{"_cut"`) {
				r = max(r, 2)
			}
		case m.Role == provider.ToolRole && m.ToolCallID == id:
			switch {
			case m.Content == "[output removed]":
				r = max(r, 2)
			case strings.Contains(m.Content, "characters cut"):
				r = max(r, 1)
			}
		}
	}
	switch {
	case !hasUser:
		return 4
	case !hasCall:
		return 3
	}
	return r
}

func four() []provider.Message {
	var ms []provider.Message
	for i := 0; i < 4; i++ {
		ms = append(ms, exch(i)...)
	}
	return ms
}

func TestLevels(t *testing.T) {
	ms := four()
	full := measure("", nil, ms)
	seen := map[int]bool{}
	min := 1 << 30
	for budget := full + 100; budget >= 0; budget -= 37 {
		got, err := fit(ms, 0, budget)
		if err != nil {
			if err != ErrTooLarge {
				t.Fatal(err)
			}
			continue
		}
		if c := measure("", nil, got); c > budget {
			t.Fatalf("budget %d, request %d", budget, c)
		}
		if e := valid(got); e != nil {
			t.Fatalf("budget %d: %v", budget, e)
		}
		min = budget
		prev := 5
		for i := 0; i < 4; i++ {
			r := rank(got, i)
			seen[r] = true
			if r > prev {
				t.Fatalf("budget %d: exchange %d loses less (%d) than an older one (%d)", budget, i, prev, r)
			}
			prev = r
		}
		if rank(got, 3) == 4 {
			t.Fatalf("budget %d: the newest exchange is omitted", budget)
		}
	}
	for r := 0; r <= 4; r++ {
		if !seen[r] {
			t.Errorf("level %d never reached (smallest budget that fit: %d)", r, min)
		}
	}
	if got, err := fit(ms, 0, full); err != nil || len(got) != len(ms) || rank(got, 0) != 0 {
		t.Errorf("a request that fits is left alone: %v", err)
	}
	if got, _ := fit(ms, 0, 0); len(got) != len(ms) {
		t.Error("budget 0 means no limit")
	}
}

func TestLevelsOneAtATime(t *testing.T) {
	ms := four()
	full := measure("", nil, ms)
	// Just under the full size: the oldest output goes first, the others stay.
	got, err := fit(ms, 0, full-10)
	if err != nil {
		t.Fatal(err)
	}
	if r := [4]int{rank(got, 0), rank(got, 1), rank(got, 2), rank(got, 3)}; r != [4]int{1, 0, 0, 0} {
		t.Errorf("ranks %v", r)
	}
	// An output is cut to 1000 head and 1000 tail.
	out := got[2].Content
	if !strings.HasPrefix(out, strings.Repeat("a", 1000)+"\n[… 8000 characters cut …]\n") || len(out) != 2000+len("\n[… 8000 characters cut …]\n") {
		t.Errorf("cut output %.60q (%d)", out, len(out))
	}
}

func TestLevelsKeepFixedParts(t *testing.T) {
	ms := four()
	fixed := 3000
	got, err := fit(ms, fixed, fixed+measure("", nil, ms)/2)
	if err != nil {
		t.Fatal(err)
	}
	if measure("", nil, got) > measure("", nil, ms)/2 {
		t.Error("the fixed part must count")
	}
	if _, err := fit(ms, 10_000_000, 5_000_000); err != ErrTooLarge {
		t.Errorf("got %v", err)
	}
}

func TestLevelsCheckpoint(t *testing.T) {
	cp := checkpoint(strings.Repeat("s", 9000))
	ms := append([]provider.Message{cp}, four()...)
	// Down to the newest exchange's user text and the checkpoint, intact.
	var lastWhole []provider.Message
	for budget := measure("", nil, ms); budget > 0; budget -= 23 {
		got, err := fit(ms, 0, budget)
		if err != nil {
			break
		}
		if got[0].Content == cp.Content {
			lastWhole = got
		} else if !strings.Contains(got[0].Content, "characters cut") || !IsCheckpoint(got[0]) {
			t.Fatalf("budget %d: checkpoint is %.80q", budget, got[0].Content)
		}
		if err := valid(got); err != nil {
			t.Fatal(err)
		}
	}
	if lastWhole == nil {
		t.Fatal("no budget kept the checkpoint")
	}
	for i := 0; i < 3; i++ {
		if rank(lastWhole, i) < 3 {
			t.Errorf("while the checkpoint was whole, exchange %d was at level %d: it must lose its details first", i, rank(lastWhole, i))
		}
	}
	// The cut checkpoint keeps its wrapper start and is 2000 characters of summary text or less.
	got, err := fit(ms, 0, 700)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got[0].Content, "<conversation-checkpoint>") {
		t.Errorf("%.40q", got[0].Content)
	}
}

func TestLevelsLeadingPart(t *testing.T) {
	// A part before the first user message is an exchange of its own.
	ms := append([]provider.Message{calls("", call("c9", "{}")), result("c9", strings.Repeat("z", 20000)), asst("tail")}, exch(0)...)
	got, err := fit(ms, 0, 300)
	if err != nil {
		t.Fatal(err)
	}
	if err := valid(got); err != nil {
		t.Error(err)
	}
	for _, m := range got {
		if m.Role == provider.ToolRole && m.ToolCallID == "c9" {
			t.Errorf("the oldest part should be gone by now: %.30q", m.Content)
		}
	}
}

// ---- property tests ----

func randText(r *rand.Rand, max int) string {
	n := r.Intn(max + 1)
	var b strings.Builder
	alphabet := []string{"a", "b", " ", "\n", "é", "日", "😀", "\"", "\\", "{"}
	for i := 0; i < n; i++ {
		b.WriteString(alphabet[r.Intn(len(alphabet))])
	}
	return b.String()
}

func jsonArgs(s string) string {
	b, _ := json.Marshal(map[string]string{"x": s})
	return string(b)
}

func randConv(r *rand.Rand) []provider.Message {
	var ms []provider.Message
	if r.Intn(4) == 0 {
		ms = append(ms, checkpoint(randText(r, 3000)))
	}
	if r.Intn(5) == 0 { // a leading part with no user message
		ms = append(ms, asst(randText(r, 200)))
	}
	n := 1 + r.Intn(7)
	id := 0
	size := func() int {
		switch r.Intn(6) {
		case 0:
			return 20000
		case 1:
			return 6000
		}
		return 300
	}
	for i := 0; i < n; i++ {
		ms = append(ms, user(randText(r, size())))
		for s := r.Intn(4); s > 0; s-- {
			var cs []provider.ToolCall
			for k := 1 + r.Intn(3); k > 0; k-- {
				id++
				cs = append(cs, call(fmt.Sprintf("id%d", id), jsonArgs(randText(r, size()))))
			}
			ms = append(ms, calls(randText(r, 50), cs...))
			order := r.Perm(len(cs))
			for _, k := range order {
				ms = append(ms, result(cs[k].ID, randText(r, size())))
			}
		}
		if r.Intn(3) > 0 {
			ms = append(ms, asst(randText(r, size())))
		}
	}
	return ms
}

// blowupLimit is a guard against runaway cost (an exponential or unbounded
// loop), not a speed target: these cases take well under a second, and a
// 1 s limit failed whenever other test packages loaded the machine. The
// limit is far above any loaded run and far below the test timeout.
const blowupLimit = 30 * slowdown * time.Second

func TestPropertyLevels(t *testing.T) {
	start := time.Now()
	r := rand.New(rand.NewSource(1))
	tooLarge, fitted := 0, 0
	for i := 0; i < 60; i++ {
		ms := randConv(r)
		if err := valid(ms); err != nil {
			t.Fatalf("generator: %v", err)
		}
		full := measure("sys", tools(), ms)
		budget := 1 + r.Intn(1+full>>r.Intn(9))
		fixed := measure("sys", tools(), nil)
		got, err := fit(ms, fixed, budget)
		again, err2 := fit(ms, fixed, budget)
		if err != err2 || fmt.Sprint(got) != fmt.Sprint(again) {
			t.Fatalf("case %d: not deterministic", i)
		}
		if err != nil {
			if err != ErrTooLarge {
				t.Fatal(err)
			}
			tooLarge++
			continue
		}
		fitted++
		if c := measure("sys", tools(), got); c > budget {
			t.Fatalf("case %d: %d > budget %d", i, c, budget)
		}
		if e := valid(got); e != nil {
			t.Fatalf("case %d: %v", i, e)
		}
		for _, m := range got {
			if !utf8.ValidString(m.Content) {
				t.Fatalf("case %d: broken text", i)
			}
			for _, c := range m.ToolCalls {
				if c.Args != "" && !json.Valid([]byte(c.Args)) {
					t.Fatalf("case %d: input is not JSON: %.60s", i, c.Args)
				}
			}
		}
	}
	if fitted < 20 || tooLarge < 5 {
		t.Errorf("the generator is not exercising both outcomes: %d fitted, %d too large", fitted, tooLarge)
	}
	if d := time.Since(start); d > blowupLimit {
		t.Errorf("took %v", d)
	}
}

func TestPropertySplitAndSummarize(t *testing.T) {
	start := time.Now()
	r := rand.New(rand.NewSource(2))
	for i := 0; i < 80; i++ {
		ms := randConv(r)
		keep := r.Intn(6000)
		cut, ok := Split(ms, keep)
		cut2, ok2 := Split(ms, keep)
		if cut != cut2 || ok != ok2 {
			t.Fatal("Split is not deterministic")
		}
		if !ok {
			continue
		}
		checkCut(t, ms, cut)
		before := ms[:cut]
		budget := 200 + r.Intn(measure("s", tools(), before)+1)
		m := &mock{steps: []step{say(goodSummary, 0, 0)}}
		prev := ""
		if IsCheckpoint(before[0]) {
			prev = "x"
		}
		sum, _, err := Summarize(context.Background(), Request{Provider: m, Model: "m", System: "s", Tools: tools(),
			Messages: before, Previous: prev, Budget: budget})
		if err == ErrTooLarge {
			if len(m.reqs) != 0 {
				t.Fatal("too large, yet sent")
			}
			continue
		}
		if err != nil || sum != goodSummary {
			t.Fatalf("case %d: %q %v", i, sum, err)
		}
		req := m.reqs[0]
		if e := valid(req.Messages[1:]); e != nil {
			t.Fatalf("case %d: %v", i, e)
		}
		if req.Messages[0].Role != provider.System || req.Messages[len(req.Messages)-1].Role != provider.User {
			t.Fatal("system first, prompt last")
		}
		if c := measure("s", tools(), req.Messages[1:]); c > budget {
			t.Fatalf("case %d: sent %d, budget %d", i, c, budget)
		}
	}
	if d := time.Since(start); d > blowupLimit {
		t.Errorf("took %v", d)
	}
}

func TestLevelsNewestNeverOmitted(t *testing.T) {
	// A conversation of one part with no user message cannot be shortened to
	// nothing: there is no summary of nothing.
	ms := []provider.Message{calls("", call("c9", "{}")), result("c9", strings.Repeat("z", 20000))}
	if got, err := fit(ms, 0, 1); err != ErrTooLarge {
		t.Errorf("got %d messages, %v", len(got), err)
	}
}

// groupsOf lists the tool-call ids of the assistant messages in ms.
func callIDs(ms []provider.Message) []string {
	var out []string
	for _, m := range ms {
		for _, c := range m.ToolCalls {
			out = append(out, c.ID)
		}
	}
	return out
}

func longTurn(head provider.Message, n int) []provider.Message {
	ms := []provider.Message{head}
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("g%d", i)
		ms = append(ms, calls("", call(id, `{"path":"p"}`)), result(id, strings.Repeat("o", 200)))
	}
	return append(ms, asst("all done"))
}

func TestLevelsLongTurnKeepsNewestGroups(t *testing.T) {
	for name, head := range map[string]provider.Message{"checkpoint": checkpoint("summary"), "user": user("do everything")} {
		t.Run(name, func(t *testing.T) {
			ms := longTurn(head, 40)
			full := measure("", nil, ms)
			for _, pct := range []int{90, 50, 10, 4} {
				got, err := fit(ms, 0, full*pct/100)
				if err != nil {
					t.Fatalf("%d%%: %v", pct, err)
				}
				if len(got) < 3 || got[0].Content != head.Content || got[len(got)-1].Content != "all done" {
					t.Fatalf("%d%%: %d messages left of %d", pct, len(got), len(ms))
				}
				// What stays of the calls is the newest ones, whole: oldest groups go first.
				ids := callIDs(got)
				for k, id := range ids {
					if want := fmt.Sprintf("g%d", 40-len(ids)+k); id != want {
						t.Fatalf("%d%%: kept %v", pct, ids)
					}
				}
				if err := valid(got); err != nil {
					t.Fatal(err)
				}
				if c := measure("", nil, got); c > full*pct/100 {
					t.Fatalf("%d%%: %d tokens", pct, c)
				}
			}
		})
	}
	// The same in a thousand messages: not one.
	ms := longTurn(user("go"), 5000)
	got, err := fit(ms, 0, measure("", nil, ms)/10)
	if err != nil || len(got) < 100 {
		t.Errorf("%d messages, %v", len(got), err)
	}
	// Nothing smaller than the user text and the newest group.
	if _, err := fit(longTurn(user("go"), 40), 0, 2); err != ErrTooLarge {
		t.Errorf("got %v", err)
	}
}

func TestPropertyNewestGroupStays(t *testing.T) {
	r := rand.New(rand.NewSource(5))
	for i := 0; i < 100; i++ {
		ms := randConv(r)
		budget := 1 + r.Intn(1+measure("", nil, ms)>>r.Intn(9))
		got, err := fit(ms, 0, budget)
		if err != nil {
			continue
		}
		last, now := ms[len(ms)-1], got[len(got)-1]
		if len(got) == 0 || now.Role != last.Role || now.ToolCallID != last.ToolCallID {
			t.Fatalf("case %d: the newest message is gone", i)
		}
	}
}
