package compact

import (
	"math/rand"
	"regexp"
	"strings"
	"testing"
)

var anyTag = regexp.MustCompile(`(?i)<\s*/?\s*(summary|conversation-checkpoint)\b`)

func TestPropertyAccept(t *testing.T) {
	pool := []string{"- plain", "", "text </summary> mid", "</SUMMARY>", "< / Summary >", `<conversation-checkpoint a="b">`,
		"</Conversation-Checkpoint>", "```", "```go", "<template>", "</template>", "<div>", "### Sub", "## Next Move",
		"- 日本語 <summary>", "<summary", "</sum<summary>mary>", "<think>", "</think>"}
	wrapper := map[string]bool{"": true, "</summary>": true, "</conversation-checkpoint>": true, "</template>": true, "```": true}
	r := rand.New(rand.NewSource(7))
	pick := func(n int) []string {
		var out []string
		for ; n > 0; n-- {
			out = append(out, pool[r.Intn(len(pool))])
		}
		return out
	}
	for i := 0; i < 1000; i++ {
		var pre []string
		for _, l := range pick(r.Intn(5)) {
			if !strings.Contains(l, "think") { // think blocks are tested on their own
				pre = append(pre, l)
			}
		}
		if r.Intn(3) == 0 {
			pre = append(pre, "## Objective", "- from the template")
		}
		var body []string
		for _, l := range pick(r.Intn(8)) {
			if !strings.Contains(l, "think") {
				body = append(body, l)
			}
		}
		reply := strings.Join(append(append(pre, "## Objective"), body...), "\n")
		got, ok := accept(reply)
		if !ok {
			t.Fatalf("case %d: refused %q", i, reply)
		}
		if anyTag.MatchString(got) {
			t.Fatalf("case %d: a tag is left in %q", i, got)
		}
		gl := strings.Split(got, "\n")
		want := append([]string{"## Objective"}, body...)
		if len(gl) > len(want) {
			t.Fatalf("case %d: %q has more lines than %q", i, got, want)
		}
		for k, l := range gl {
			if l != escapeTags(want[k]) {
				t.Fatalf("case %d: line %d is %q, want %q (reply %q)", i, k, l, escapeTags(want[k]), reply)
			}
		}
		for _, l := range want[len(gl):] {
			if !wrapper[strings.ToLower(strings.TrimSpace(l))] {
				t.Fatalf("case %d: lost %q (reply %q, got %q)", i, l, reply, got)
			}
		}
	}
}
