package tool

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/project"
)

func patchArgs(text string) json.RawMessage {
	b, _ := json.Marshal(map[string]string{"patchText": text})
	return b
}

func applyPatch(t *testing.T, dir, text string) (Result, error) {
	t.Helper()
	c := Context{Dir: dir, Project: project.Find(dir), Ctx: context.Background()}
	return patchTool{}.Run(c, patchArgs(text))
}

func wrap(body string) string { return "*** Begin Patch\n" + body + "*** End Patch" }

func readFile(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func exists(dir, name string) bool {
	_, err := os.Stat(filepath.Join(dir, name))
	return err == nil
}

func TestPatchAddDeleteUpdateMove(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "gone.txt", "bye\n")
	put(t, dir, "src/app.py", "def greet():\n    print(\"Hi\")\n\ndef other():\n    pass\n")
	put(t, dir, "old.txt", "one\ntwo\nthree\n")
	r, err := applyPatch(t, dir, wrap(`*** Add File: new/hello.txt
+Hello world
+second
*** Delete File: gone.txt
*** Update File: src/app.py
@@ def greet():
-    print("Hi")
+    print("Hello, world!")
@@ def other():
-    pass
+    return 1
*** Update File: old.txt
*** Move to: moved/new.txt
@@
 one
-two
+TWO
`))
	if err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, dir, "new/hello.txt"); got != "Hello world\nsecond\n" {
		t.Errorf("add: %q", got)
	}
	if exists(dir, "gone.txt") {
		t.Error("delete left the file")
	}
	if got := readFile(t, dir, "src/app.py"); got != "def greet():\n    print(\"Hello, world!\")\n\ndef other():\n    return 1\n" {
		t.Errorf("update: %q", got)
	}
	if exists(dir, "old.txt") || readFile(t, dir, "moved/new.txt") != "one\nTWO\nthree\n" {
		t.Errorf("move: old exists %v, new %q", exists(dir, "old.txt"), readFile(t, dir, "moved/new.txt"))
	}
	want := "A new/hello.txt\nD gone.txt\nM src/app.py\nR old.txt -> moved/new.txt"
	if strings.TrimSpace(r.Output) != want {
		t.Errorf("output %q, want %q", r.Output, want)
	}
	for _, p := range []string{"new/hello.txt", "src/app.py", "moved/new.txt"} {
		if !hasSuffixIn(r.Files, filepath.FromSlash(p)) {
			t.Errorf("Files lacks %s: %v", p, r.Files)
		}
	}
	for _, p := range []string{"new/hello.txt", "gone.txt", "src/app.py", "moved/new.txt"} {
		if !strings.Contains(r.Diff, p) {
			t.Errorf("diff lacks %s:\n%s", p, r.Diff)
		}
	}
}

func hasSuffixIn(files []string, suffix string) bool {
	for _, f := range files {
		if strings.HasSuffix(f, suffix) {
			return true
		}
	}
	return false
}

func TestPatchKeepsLineEndingsAndBOM(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "crlf.txt", "a\r\nb\r\nc\r\n")
	put(t, dir, "bom.txt", "\ufeffx\ny\n")
	_, err := applyPatch(t, dir, wrap(`*** Update File: crlf.txt
@@
 a
-b
+B
*** Update File: bom.txt
@@
-y
+Y
`))
	if err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, dir, "crlf.txt"); got != "a\r\nB\r\nc\r\n" {
		t.Errorf("crlf: %q", got)
	}
	if got := readFile(t, dir, "bom.txt"); got != "\ufeffx\nY\n" {
		t.Errorf("bom: %q", got)
	}
}

func TestPatchKeepsMissingFinalNewline(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "a.txt", "x\ny")
	if _, err := applyPatch(t, dir, wrap("*** Update File: a.txt\n@@\n-y\n+z\n")); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, dir, "a.txt"); got != "x\nz" {
		t.Errorf("got %q", got)
	}
}

func TestPatchTrailingWhitespaceTolerated(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "a.txt", "keep  \nold\t\nend\n")
	if _, err := applyPatch(t, dir, wrap("*** Update File: a.txt\n@@\n keep\n-old\n+new\n")); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, dir, "a.txt"); got != "keep  \nnew\nend\n" {
		t.Errorf("got %q", got)
	}
}

func TestPatchEndOfFileAndInsertion(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "a.txt", "x\nend\nx\nend\n")
	// "x\nend" matches twice, but the marker pins the one at the end.
	if _, err := applyPatch(t, dir, wrap("*** Update File: a.txt\n@@\n x\n-end\n+END\n*** End of File\n")); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, dir, "a.txt"); got != "x\nend\nx\nEND\n" {
		t.Errorf("eof: %q", got)
	}
	// A block of added lines only goes to the end of the file.
	if _, err := applyPatch(t, dir, wrap("*** Update File: a.txt\n@@\n+tail\n")); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, dir, "a.txt"); got != "x\nend\nx\nEND\ntail\n" {
		t.Errorf("append: %q", got)
	}
}

func TestPatchContextHeaderPicksTheBlock(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "a.txt", "func a() {\n\treturn 1\n}\nfunc b() {\n\treturn 1\n}\n")
	if _, err := applyPatch(t, dir, wrap("*** Update File: a.txt\n@@ func b() {\n-\treturn 1\n+\treturn 2\n")); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, dir, "a.txt"); got != "func a() {\n\treturn 1\n}\nfunc b() {\n\treturn 2\n}\n" {
		t.Errorf("got %q", got)
	}
}

func TestPatchRefusals(t *testing.T) {
	cases := []struct{ name, patch, want string }{
		{"not found", "*** Update File: a.txt\n@@\n-nope\n+x\n", "a.txt"},
		{"twice", "*** Update File: a.txt\n@@\n-dup\n+x\n", "2 places"},
		{"add over existing", "*** Add File: a.txt\n+x\n", "already exists"},
		{"delete missing", "*** Delete File: none.txt\n", "none.txt"},
		{"update missing", "*** Update File: none.txt\n@@\n-x\n+y\n", "none.txt"},
		{"same path twice", "*** Update File: a.txt\n@@\n-one\n+1\n*** Update File: a.txt\n@@\n-two\n+2\n", "more than once"},
		{"move onto existing", "*** Update File: a.txt\n*** Move to: b.txt\n", "already exists"},
		{"bad grammar", "*** Add File: z\nx\n", "patch verification failed"},
	}
	for _, c := range cases {
		dir := t.TempDir()
		put(t, dir, "a.txt", "one\ntwo\ndup\ndup\n")
		put(t, dir, "b.txt", "b\n")
		_, err := applyPatch(t, dir, wrap(c.patch))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want it to contain %q", c.name, err, c.want)
		}
		if readFile(t, dir, "a.txt") != "one\ntwo\ndup\ndup\n" || readFile(t, dir, "b.txt") != "b\n" {
			t.Errorf("%s: a file changed", c.name)
		}
	}
	// The error names the hunk's file and its block.
	dir := t.TempDir()
	put(t, dir, "a.txt", "one\n")
	_, err := applyPatch(t, dir, wrap("*** Update File: a.txt\n@@\n-nope\n+x\n"))
	if err == nil || !strings.Contains(err.Error(), "patch verification failed") || !strings.Contains(err.Error(), "line 3") {
		t.Errorf("error does not name the block: %v", err)
	}
}

func TestPatchWritesNothingWhenPhaseOneFails(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "one.txt", "1\n")
	put(t, dir, "two.txt", "2\n")
	_, err := applyPatch(t, dir, wrap(`*** Update File: one.txt
@@
-1
+ONE
*** Add File: three.txt
+3
*** Update File: two.txt
@@
-missing
+x
`))
	if err == nil {
		t.Fatal("no error")
	}
	if readFile(t, dir, "one.txt") != "1\n" || readFile(t, dir, "two.txt") != "2\n" || exists(dir, "three.txt") {
		t.Error("a file was written although the patch did not verify")
	}
}

func TestPatchPartialFailureNamesCompleted(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes anywhere")
	}
	dir := t.TempDir()
	put(t, dir, "one.txt", "1\n")
	ro := filepath.Join(dir, "ro")
	if err := os.Mkdir(ro, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(ro, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(ro, 0o755) })
	_, err := applyPatch(t, dir, wrap("*** Update File: one.txt\n@@\n-1\n+ONE\n*** Add File: ro/new.txt\n+x\n"))
	if err == nil || !strings.Contains(err.Error(), "Completed before failure: one.txt") {
		t.Fatalf("got %v", err)
	}
	if readFile(t, dir, "one.txt") != "ONE\n" {
		t.Error("the first file was not left written")
	}
}

func TestPatchRequestsOnePerFile(t *testing.T) {
	c, home := inProject(t)
	text := wrap("*** Add File: a.txt\n+x\n*** Update File: b.txt\n*** Move to: c.txt\n@@\n-1\n+2\n*** Delete File: " + filepath.Join(home, "outside", "d.txt") + "\n")
	reqs, err := patchTool{}.Requests(c, patchArgs(text))
	if err != nil {
		t.Fatal(err)
	}
	var edits []string
	var ext []permission.Request
	for _, r := range reqs {
		switch r.Action {
		case "edit":
			if !r.DenyOnly {
				edits = append(edits, r.Resources...)
			}
		case "external_directory":
			ext = append(ext, r)
		}
	}
	if want := []string{"a.txt", "b.txt", "c.txt"}; len(edits) < 3 || strings.Join(edits[:3], ",") != strings.Join(want, ",") {
		t.Errorf("edit requests %v, want a.txt, b.txt, c.txt first", edits)
	}
	if len(ext) != 1 || !strings.HasSuffix(ext[0].Resources[0], "/outside/*") {
		t.Errorf("external_directory requests: %+v", ext)
	}
	if _, err := (patchTool{}).Requests(c, patchArgs("nonsense")); err == nil {
		t.Error("bad patch gave no error")
	}
}

func TestPatchPreviewShowsEveryFile(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "a.txt", "1\n")
	put(t, dir, "b.txt", "x\n")
	c := Context{Dir: dir, Project: project.Find(dir)}
	got := patchTool{}.Preview(c, patchArgs(wrap("*** Update File: a.txt\n@@\n-1\n+2\n*** Add File: n.txt\n+new\n*** Delete File: b.txt\n")))
	for _, want := range []string{"a.txt", "n.txt", "b.txt", "+2", "-1", "+new", "-x"} {
		if !strings.Contains(got, want) {
			t.Errorf("preview lacks %q:\n%s", want, got)
		}
	}
	if readFile(t, dir, "a.txt") != "1\n" || exists(dir, "n.txt") {
		t.Error("preview wrote")
	}
	if (patchTool{}).Preview(c, patchArgs("junk")) != "" {
		t.Error("preview of a bad patch")
	}
}

func TestPatchDef(t *testing.T) {
	d := patchTool{}.Def()
	if d.Name != "apply_patch" || !strings.Contains(string(d.Schema), "patchText") || !strings.Contains(d.Description, "*** Begin Patch") {
		t.Errorf("def: %+v", d)
	}
}

func TestPatchMoveKeepsMode(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "run.sh", "#!/bin/sh\necho a\n")
	if err := os.Chmod(filepath.Join(dir, "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := applyPatch(t, dir, wrap("*** Update File: run.sh\n*** Move to: bin/run.sh\n@@\n-echo a\n+echo b\n")); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(dir, "bin/run.sh"))
	if err != nil || st.Mode().Perm() != 0o755 {
		t.Errorf("mode %v, %v", st.Mode(), err)
	}
}
