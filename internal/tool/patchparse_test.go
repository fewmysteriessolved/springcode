package tool

import (
	"reflect"
	"strings"
	"testing"
)

func TestParsePatchValid(t *testing.T) {
	cases := []struct {
		name, text string
		want       []patchHunk
	}{
		{"add", "*** Begin Patch\n*** Add File: a.txt\n+one\n+two\n*** End Patch",
			[]patchHunk{{kind: 'A', path: "a.txt", add: []string{"one", "two"}, line: 2}}},
		{"delete", "*** Begin Patch\n*** Delete File: a.txt\n*** End Patch\n",
			[]patchHunk{{kind: 'D', path: "a.txt", line: 2}}},
		{"update", "*** Begin Patch\n*** Update File: a.txt\n@@\n keep\n-old\n+new\n*** End Patch",
			[]patchHunk{{kind: 'U', path: "a.txt", line: 2, chunks: []patchChunk{{old: []string{"keep", "old"}, new: []string{"keep", "new"}, line: 3}}}}},
		{"move", "*** Begin Patch\n*** Update File: a.txt\n*** Move to: b/c.txt\n@@\n-x\n+y\n*** End Patch",
			[]patchHunk{{kind: 'U', path: "a.txt", move: "b/c.txt", line: 2, chunks: []patchChunk{{old: []string{"x"}, new: []string{"y"}, line: 4}}}}},
		{"pure move", "*** Begin Patch\n*** Update File: a.txt\n*** Move to: b.txt\n*** End Patch",
			[]patchHunk{{kind: 'U', path: "a.txt", move: "b.txt", line: 2}}},
		{"context and eof", "*** Begin Patch\n*** Update File: a.txt\n@@ func main() {\n-x\n+y\n*** End of File\n*** End Patch",
			[]patchHunk{{kind: 'U', path: "a.txt", line: 2, chunks: []patchChunk{{ctx: "func main() {", old: []string{"x"}, new: []string{"y"}, eof: true, line: 3}}}}},
		{"several hunks and chunks", "*** Begin Patch\n*** Add File: n\n+a\n*** Update File: u\n@@\n-1\n+2\n@@\n-3\n+4\n*** Delete File: d\n*** End Patch",
			[]patchHunk{
				{kind: 'A', path: "n", add: []string{"a"}, line: 2},
				{kind: 'U', path: "u", line: 4, chunks: []patchChunk{
					{old: []string{"1"}, new: []string{"2"}, line: 5},
					{old: []string{"3"}, new: []string{"4"}, line: 8}}},
				{kind: 'D', path: "d", line: 11},
			}},
		{"first chunk without @@", "*** Begin Patch\n*** Update File: a\n-x\n+y\n*** End Patch",
			[]patchHunk{{kind: 'U', path: "a", line: 2, chunks: []patchChunk{{old: []string{"x"}, new: []string{"y"}, line: 3}}}}},
		{"crlf patch text", "*** Begin Patch\r\n*** Add File: a\r\n+x\r\n*** End Patch\r\n",
			[]patchHunk{{kind: 'A', path: "a", add: []string{"x"}, line: 2}}},
	}
	for _, c := range cases {
		got, err := parsePatch(c.text)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		for i := range got {
			for j := range got[i].chunks {
				got[i].chunks[j].kinds = nil // checked through the results of applying
			}
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\n got %+v\nwant %+v", c.name, got, c.want)
		}
	}
}

func TestParsePatchInvalid(t *testing.T) {
	cases := []struct{ name, text, want string }{
		{"empty", "  \n", "patch rejected: empty patch"},
		{"no hunks", "*** Begin Patch\n*** End Patch", "patch rejected: empty patch"},
		{"missing begin", "*** Add File: a\n+x\n*** End Patch", "patch verification failed: line 1: the patch must start with *** Begin Patch"},
		{"missing end", "*** Begin Patch\n*** Add File: a\n+x", "patch verification failed: line 3: the patch must end with *** End Patch"},
		{"hunk without header", "*** Begin Patch\n+x\n*** End Patch", "patch verification failed: line 2: expected *** Add File, *** Delete File or *** Update File"},
		{"add line without plus", "*** Begin Patch\n*** Add File: a\nx\n*** End Patch", "patch verification failed: line 3: a line of an added file must start with +"},
		{"unknown directive", "*** Begin Patch\n*** Rename File: a\n*** End Patch", "patch verification failed: line 2: unknown directive *** Rename File: a"},
		{"unknown directive in update", "*** Begin Patch\n*** Update File: a\n*** Bogus\n*** End Patch", "patch verification failed: line 3: unknown directive *** Bogus"},
		{"empty path", "*** Begin Patch\n*** Delete File: \n*** End Patch", "patch verification failed: line 2: missing file path"},
		{"add without lines", "*** Begin Patch\n*** Add File: a\n*** End Patch", "patch verification failed: line 2: *** Add File needs at least one + line"},
		{"update without changes", "*** Begin Patch\n*** Update File: a\n*** End Patch", "patch verification failed: line 2: *** Update File needs a change or *** Move to"},
		{"bad update line", "*** Begin Patch\n*** Update File: a\n@@\n?x\n*** End Patch", "patch verification failed: line 4: a change line must start with a space, - or +"},
	}
	for _, c := range cases {
		_, err := parsePatch(c.text)
		if err == nil || err.Error() != c.want {
			t.Errorf("%s: got %v, want %q", c.name, err, c.want)
		}
	}
	if _, err := parsePatch("*** Begin Patch\n*** Add File: a\n+x\n*** End Patch"); err != nil && strings.Contains(err.Error(), "x") {
		t.Error(err)
	}
}
