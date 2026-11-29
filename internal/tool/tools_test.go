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
