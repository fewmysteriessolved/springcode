package tool

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type hookCalls struct {
	mu    sync.Mutex
	calls [][2]string // abs, display
	reply string
}

func (h *hookCalls) hook(_ context.Context, abs, display string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls = append(h.calls, [2]string{abs, display})
	return h.reply
}

func runWith(t *testing.T, name string, c Context, args any) (Result, error) {
	t.Helper()
	b, _ := json.Marshal(args)
	for _, tl := range append(Builtins(), NewPatch()) {
		if tl.Name() == name {
			return tl.Run(c, b)
		}
	}
	t.Fatalf("no tool %s", name)
	return Result{}, nil
}

func TestWriteEditPatchAppendDiagnostics(t *testing.T) {
	block := "LSP errors in x.go:\n1:1 boom"
	cases := []struct {
		name string
		args func(dir string) any
	}{
		{"write", func(string) any { return map[string]any{"path": "x.go", "content": "package x\n"} }},
		{"edit", func(dir string) any {
			_ = os.WriteFile(filepath.Join(dir, "x.go"), []byte("package x\n"), 0o644)
			return map[string]any{"path": "x.go", "oldString": "package x", "newString": "package y"}
		}},
		{"apply_patch", func(string) any {
			return map[string]any{"patchText": wrap("*** Add File: x.go\n+package x\n")}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			h := &hookCalls{reply: block}
			args := c.args(dir)
			plain, err := runWith(t, c.name, Context{Dir: dir, Ctx: context.Background()}, args)
			if err != nil {
				t.Fatal(err)
			}
			_ = os.Remove(filepath.Join(dir, "x.go"))
			args = c.args(dir)
			res, err := runWith(t, c.name, Context{Dir: dir, Ctx: context.Background(), PostWrite: h.hook}, args)
			if err != nil {
				t.Fatal(err)
			}
			if res.Output != plain.Output+"\n"+block {
				t.Fatalf("output %q, want %q + block", res.Output, plain.Output)
			}
			if res.Diff != plain.Diff || res.Title != plain.Title {
				t.Fatalf("diff or title changed")
			}
			if len(h.calls) != 1 || h.calls[0][0] != filepath.Join(dir, "x.go") || h.calls[0][1] != "x.go" {
				t.Fatalf("calls %v", h.calls)
			}
		})
	}
}

func TestNoDiagnosticsLeavesResultAlone(t *testing.T) {
	dir := t.TempDir()
	h := &hookCalls{}
	res, err := runWith(t, "write", Context{Dir: dir, Ctx: context.Background(), PostWrite: h.hook}, map[string]any{"path": "x.go", "content": "a"})
	if err != nil || strings.Contains(res.Output, "LSP") || !strings.HasSuffix(res.Output, "x.go") {
		t.Fatalf("%q %v", res.Output, err)
	}
}

func TestFailedToolNeverCallsHook(t *testing.T) {
	dir := t.TempDir()
	h := &hookCalls{reply: "LSP errors in x:\n1:1 e"}
	c := Context{Dir: dir, Ctx: context.Background(), PostWrite: h.hook}
	if _, err := runWith(t, "edit", c, map[string]any{"path": "missing.go", "oldString": "a", "newString": "b"}); err == nil {
		t.Fatal("want an error")
	}
	if _, err := runWith(t, "apply_patch", c, map[string]any{"patchText": wrap("*** Update File: nope.go\n@@\n-a\n+b\n")}); err == nil {
		t.Fatal("want an error")
	}
	if len(h.calls) != 0 {
		t.Fatalf("calls %v", h.calls)
	}
}

func TestPatchDeleteDoesNotCallHook(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "gone.go"), []byte("x"), 0o644)
	h := &hookCalls{reply: "LSP errors in x:\n1:1 e"}
	res, err := runWith(t, "apply_patch", Context{Dir: dir, Ctx: context.Background(), PostWrite: h.hook}, map[string]any{"patchText": wrap("*** Delete File: gone.go\n")})
	if err != nil || len(h.calls) != 0 || strings.Contains(res.Output, "LSP") {
		t.Fatalf("%v %v %q", err, h.calls, res.Output)
	}
}
