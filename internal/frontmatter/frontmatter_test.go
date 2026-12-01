package frontmatter

import (
	"strings"
	"testing"
)

func TestSplitFences(t *testing.T) {
	for _, c := range []struct {
		in, front, body string
		has, unclosed   bool
	}{
		{"---\na: 1\n---\nbody", "a: 1", "body", true, false},
		{"---  \na: 1\n--- \t\nbody", "a: 1", "body", true, false},
		{"\xef\xbb\xbf---\r\na: 1\r\n---\r\nbody", "a: 1", "body", true, false},
		{"---\na: 1\n---", "a: 1", "", true, false},
		{"---\na: 1\nbody", "a: 1\nbody", "", false, true},
		{"no front", "", "no front", false, false},
		{"----\na: 1\n---\n", "", "----\na: 1\n---\n", false, false},
	} {
		r := Split(c.in)
		if r.Front != c.front || r.Body != c.body || r.Has != c.has || r.Unclosed != c.unclosed {
			t.Errorf("%q: %+v", c.in, r)
		}
	}
}

func TestSanitize(t *testing.T) {
	got := Sanitize("description: Use when: building\nmode: all\nmodel: \"a: b\"\nlist: [a, b] tail\nok: [a: b]")
	want := "description: \"Use when: building\"\nmode: all\nmodel: \"a: b\"\nlist: \"[a, b] tail\"\nok: [a: b]"
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if k, l := RuleKey("a: 1\n  permission: x\ntools:\n"); k != "tools" || l != 3 {
		t.Errorf("%q %d", k, l)
	}
}

func TestSanitizeLeavesRuleKeys(t *testing.T) {
	for _, in := range []string{
		"tools: {bash: false},\nd: a: b",
		"permission: bash: deny\nd: a: b",
		"permissions: &p {bash: *b}\nd: a: b",
	} {
		got := Sanitize(in)
		first, _, _ := strings.Cut(in, "\n")
		if g, _, _ := strings.Cut(got, "\n"); g != first || !strings.Contains(got, `d: "a: b"`) {
			t.Errorf("%q -> %q", in, got)
		}
	}
	for _, in := range []string{`"permission": x`, `'tools':`, "  \"permission\":", "permissions :"} {
		wantKey := strings.HasPrefix(in, " ")
		if k, _ := RuleKey(in); (k == "") != wantKey {
			t.Errorf("%q: key %q", in, k)
		}
	}
	if k, l := RuleKey("a: 1\n'tools': {x: 1}"); k != "tools" || l != 2 {
		t.Errorf("%q %d", k, l)
	}
}

func TestSplitLeadingBlankLines(t *testing.T) {
	r := Split("\n  \n\t\n---\na: 1\n---\nbody")
	if !r.Has || r.Front != "a: 1" || r.Body != "body" || r.Lead != 3 {
		t.Errorf("%+v", r)
	}
	if r := Split("\n\nbody\n---\na: 1\n---"); r.Has || r.Unclosed {
		t.Errorf("a fence after text: %+v", r)
	}
	if r := Split("\n---\na: 1"); !r.Unclosed || r.Lead != 1 || r.Front != "a: 1" {
		t.Errorf("unclosed: %+v", r)
	}
}
