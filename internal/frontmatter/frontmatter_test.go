package frontmatter

import "testing"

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
