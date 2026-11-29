package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/prompts"
)

func run(t *testing.T, name, dir string, args any) (Result, error) {
	t.Helper()
	tl, ok := NewRegistry(Builtins()...).Get(name)
	if !ok {
		t.Fatalf("no tool %s", name)
	}
	b, _ := json.Marshal(args)
	return tl.Run(Context{Dir: dir, Ctx: context.Background()}, b)
}

func put(t *testing.T, dir, name, content string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

type m = map[string]any

func TestReadPaged(t *testing.T) {
	dir := t.TempDir()
	var sb strings.Builder
	for i := 1; i <= 3000; i++ {
		fmt.Fprintf(&sb, "line%d\n", i)
	}
	put(t, dir, "big.txt", sb.String())
	r, err := run(t, "read", dir, m{"path": "big.txt", "offset": 2990, "limit": 20})
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(r.Output, "\n"), "\n")
	if len(lines) != 11 || lines[0] != "2990: line2990" || lines[10] != "3000: line3000" {
		t.Fatalf("got %d lines: %q", len(lines), r.Output)
	}
}

func TestReadLongLineCapped(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "long.txt", strings.Repeat("x", 200*1024))
	r, err := run(t, "read", dir, m{"path": "long.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.Output, "[output truncated") || len(r.Output) > 50*1024+100 {
		t.Fatalf("len=%d", len(r.Output))
	}
}

func TestWriteCreates(t *testing.T) {
	dir := t.TempDir()
	r, err := run(t, "write", dir, m{"path": "new.txt", "content": "a\nb\nc\n"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Title != "new.txt +3 -0" {
		t.Fatalf("title %q", r.Title)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "new.txt"))
	if string(b) != "a\nb\nc\n" {
		t.Fatalf("content %q", b)
	}
}

func TestEditUnique(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "f.txt", "one\nold\nthree\n")
	r, err := run(t, "edit", dir, m{"path": "f.txt", "oldString": "old", "newString": "new"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.Diff, "\n-old") || !strings.Contains(r.Diff, "\n+new") {
		t.Fatalf("diff %q", r.Diff)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "f.txt"))
	if string(b) != "one\nnew\nthree\n" {
		t.Fatalf("content %q", b)
	}
}

func TestEditNotUnique(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "f.txt", "x\nx\n")
	_, err := run(t, "edit", dir, m{"path": "f.txt", "oldString": "x", "newString": "y"})
	if err == nil || !strings.Contains(err.Error(), "matches 2 times") {
		t.Fatalf("err %v", err)
	}
	if _, err := run(t, "edit", dir, m{"path": "f.txt", "oldString": "x", "newString": "y", "replaceAll": true}); err != nil {
		t.Fatal(err)
	}
}

func TestEditCRLF(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "f.txt", "a\r\nb\r\nc\r\n")
	if _, err := run(t, "edit", dir, m{"path": "f.txt", "oldString": "a\nb", "newString": "a\nB"}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "f.txt"))
	if string(b) != "a\r\nB\r\nc\r\n" {
		t.Fatalf("content %q", b)
	}
}

func TestEditMissHint(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "f.txt", "package main\n\nfunc hello() {}\n")
	_, err := run(t, "edit", dir, m{"path": "f.txt", "oldString": "func helo() {}", "newString": "x"})
	if err == nil || !strings.Contains(err.Error(), "3: func hello() {}") {
		t.Fatalf("err %v", err)
	}
}

func TestGlob(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "a.go", "")
	put(t, dir, "sub/b.go", "")
	put(t, dir, "c.txt", "")
	put(t, dir, ".git/d.go", "")
	put(t, dir, ".hidden.go", "")
	r, err := run(t, "glob", dir, m{"pattern": "**/*.go"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Output != "a.go\nsub/b.go" {
		t.Fatalf("out %q", r.Output)
	}
}

func TestGrep(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "a.txt", "foo\nxaxb\na.b\n")
	put(t, dir, "bin.dat", "a.b\x00")
	r, err := run(t, "grep", dir, m{"pattern": "a.b"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Output != "a.txt:2: xaxb\na.txt:3: a.b" {
		t.Fatalf("regex out %q", r.Output)
	}
	r, _ = run(t, "grep", dir, m{"pattern": "a.b", "literal": true})
	if r.Output != "a.txt:3: a.b" {
		t.Fatalf("literal out %q", r.Output)
	}
}

func TestList(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "a.txt", "")
	put(t, dir, "d/x", "")
	r, err := run(t, "list", dir, m{})
	if err != nil || r.Output != "a.txt\nd/" {
		t.Fatalf("%q %v", r.Output, err)
	}
}

func TestShellOutputCapped(t *testing.T) {
	r, err := run(t, "shell", t.TempDir(), m{"command": "seq 1 5000"})
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(r.Output, "\n")
	if lines[1999] != "2000" || !strings.Contains(r.Output, "[output truncated: 3000 more lines]") {
		t.Fatalf("lines=%d tail=%q", len(lines), lines[len(lines)-1])
	}
}

func TestShellTimeout(t *testing.T) {
	start := time.Now()
	_, err := run(t, "shell", t.TempDir(), m{"command": "sleep 5", "timeout": 200})
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("err %v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("took %v", time.Since(start))
	}
}

func TestDefsMatchPrompts(t *testing.T) {
	r := NewRegistry(Builtins()...)
	defs := r.Defs()
	if len(defs) != 7 {
		t.Fatalf("%d defs", len(defs))
	}
	for _, d := range defs {
		if d.Description == "" || d.Description != prompts.Tool(d.Name) {
			t.Errorf("%s description mismatch", d.Name)
		}
		if !json.Valid(d.Schema) {
			t.Errorf("%s schema invalid", d.Name)
		}
		if r.Source(d.Name) != "builtin" {
			t.Errorf("%s source", d.Name)
		}
	}
}

type stubTool struct{ name string }

func (s stubTool) Name() string                               { return s.name }
func (stubTool) Def() provider.ToolDef                        { return provider.ToolDef{} }
func (stubTool) Permission(json.RawMessage) (string, string)  { return "", "" }
func (stubTool) Run(Context, json.RawMessage) (Result, error) { return Result{}, nil }

func TestCombineDropsCollisions(t *testing.T) {
	builtins := []Tool{stubTool{"read"}, stubTool{"edit"}, stubTool{"shell"}}
	mcpTools := []Tool{stubTool{"github_read"}, stubTool{"read"}, stubTool{"shell"}}
	r, dropped := Combine(builtins, mcpTools)
	if len(dropped) != 2 || dropped[0] != "read" || dropped[1] != "shell" {
		t.Fatalf("dropped = %v", dropped)
	}
	defs := r.Defs()
	if len(defs) != 4 { // read, edit, shell, github_read
		t.Fatalf("%d defs: %v", len(defs), dropped)
	}
	if _, ok := r.Get("github_read"); !ok {
		t.Fatal("mcp tool missing from registry")
	}
}

func TestPermissionTuples(t *testing.T) {
	r := NewRegistry(Builtins()...)
	cases := map[string][3]string{
		"shell": {`{"command":"ls"}`, "shell", "ls"},
		"edit":  {`{"path":"a.go","oldString":"a","newString":"b"}`, "edit", "a.go"},
		"read":  {`{"path":"a.go"}`, "read", "a.go"},
	}
	for name, c := range cases {
		tl, _ := r.Get(name)
		a, res := tl.Permission(json.RawMessage(c[0]))
		if a != c[1] || res != c[2] {
			t.Errorf("%s: %q %q", name, a, res)
		}
	}
}

func nLines(n int) string {
	var sb strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&sb, "l%d\n", i)
	}
	return sb.String()
}

func TestCapExactly2000(t *testing.T) {
	s := nLines(2000)
	if Cap(s) != s {
		t.Fatal("exactly 2000 lines must pass through untouched")
	}
}

func TestCap2001(t *testing.T) {
	out := Cap(nLines(2001))
	if !strings.HasSuffix(out, "[output truncated: 1 more lines]") || strings.Count(out, "\n") != 2000 {
		t.Fatalf("tail %q", out[len(out)-60:])
	}
}

func TestReadDefaultLimitHint(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "f.txt", nLines(2500))
	r, err := run(t, "read", dir, m{"path": "f.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.Output, "2000: l2000\n") || strings.Contains(r.Output, "2001: ") ||
		!strings.HasSuffix(r.Output, "[500 more lines; continue with offset 2001]") || strings.Contains(r.Output, "output truncated") {
		t.Fatalf("tail %q", r.Output[len(r.Output)-80:])
	}
}

func TestReadByteCapHint(t *testing.T) {
	dir := t.TempDir()
	var sb strings.Builder
	for i := 0; i < 1000; i++ {
		sb.WriteString(strings.Repeat("x", 99) + "\n")
	}
	put(t, dir, "f.txt", sb.String())
	r, err := run(t, "read", dir, m{"path": "f.txt"})
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(r.Output, "\n")
	shown := len(lines) - 2 // body lines; then blank, then hint
	if shown >= 1000 || shown < 400 || len(r.Output) > maxBytes+100 {
		t.Fatalf("shown=%d len=%d", shown, len(r.Output))
	}
	want := fmt.Sprintf("[%d more lines; continue with offset %d]", 1000-shown, shown+1)
	if lines[len(lines)-1] != want {
		t.Fatalf("hint %q want %q", lines[len(lines)-1], want)
	}
}

func TestPickShell(t *testing.T) {
	has := func(...string) func(string) bool { return func(p string) bool { return p == "/bin/bash" } }
	none := func(string) bool { return false }
	cases := []struct {
		env    string
		exists func(string) bool
		want   string
	}{
		{"/bin/zsh", none, "/bin/zsh"},
		{"/usr/local/bin/bash", none, "/usr/local/bin/bash"},
		{"/bin/sh", has(), "/bin/sh"},
		{"/usr/bin/fish", has(), "/bin/bash"},
		{"/usr/bin/nu", none, "/bin/sh"},
		{"", has(), "/bin/bash"},
		{"", none, "/bin/sh"},
	}
	for _, c := range cases {
		if got := pickShell(c.env, c.exists); got != c.want {
			t.Errorf("pickShell(%q) = %q, want %q", c.env, got, c.want)
		}
	}
}

func TestPreviewDoesNotWrite(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "a.txt", "one\ntwo\n")
	reg := NewRegistry(Builtins()...)
	c := Context{Dir: dir, Ctx: context.Background()}

	ed, _ := reg.Get("edit")
	d := ed.(Previewer).Preview(c, json.RawMessage(`{"path":"a.txt","oldString":"two","newString":"TWO"}`))
	if !strings.Contains(d, "-two") || !strings.Contains(d, "+TWO") {
		t.Errorf("edit preview = %q", d)
	}
	if got := ed.(Previewer).Preview(c, json.RawMessage(`{"path":"a.txt","oldString":"nope","newString":"x"}`)); got != "" {
		t.Errorf("failing edit should preview nothing, got %q", got)
	}
	wr, _ := reg.Get("write")
	d = wr.(Previewer).Preview(c, json.RawMessage(`{"path":"new.txt","content":"hello\n"}`))
	if !strings.Contains(d, "+hello") {
		t.Errorf("write preview = %q", d)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(b) != "one\ntwo\n" {
		t.Errorf("edit preview wrote: %q", b)
	}
	if _, err := os.Stat(filepath.Join(dir, "new.txt")); err == nil {
		t.Error("write preview created the file")
	}
}

// sourcedTool is a stub that reports an MCP server as its source.
type sourcedTool struct {
	stubTool
	src string
}

func (s sourcedTool) Source() string { return s.src }

func TestRegistrySource(t *testing.T) {
	r, _ := Combine([]Tool{stubTool{"read"}}, []Tool{sourcedTool{stubTool{"fs_read"}, "fs"}})
	if got := r.Source("read"); got != "builtin" {
		t.Errorf("Source(read) = %q", got)
	}
	if got := r.Source("fs_read"); got != "fs" {
		t.Errorf("Source(fs_read) = %q, want fs", got)
	}
	if got := len(r.List()); got != 2 {
		t.Errorf("List has %d tools", got)
	}
}
