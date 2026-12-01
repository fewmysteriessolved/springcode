package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/testutil"
)

// printShell runs --print with a model that calls shell once, under approval
// in the springcode file ("" for none) and flags. It returns the tool message
// the model got, and whether the command ran.
func printShell(t *testing.T, bin, approval string, flags ...string) (result string, ran bool) {
	t.Helper()
	call, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{
		"tool_calls": []any{map[string]any{"index": 0, "id": "c1", "type": "function",
			"function": map[string]any{"name": "shell", "arguments": `{"command":"echo ran > out"}`}}}}}}})
	mock := testutil.NewMock(t,
		[]string{string(call), `{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`, "[DONE]"},
		[]string{`{"choices":[{"delta":{"content":"done"}}]}`, `{"choices":[{"delta":{},"finish_reason":"stop"}]}`, "[DONE]"},
	)
	sp := filepath.Join(t.TempDir(), "springcode.jsonc")
	body := "{}"
	if approval != "" {
		body = `{"approval": "` + approval + `"}`
	}
	if err := os.WriteFile(sp, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	env := []string{"OPENCODE_CONFIG=" + writeCfg(t, mock.URL), "SPRINGCODE_CONFIG=" + sp}
	if _, stderr, code := runSpringEnv(t, bin, dir, env, append(flags, "--print", "go")...); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	reqs := mock.Requests()
	if len(reqs) != 2 {
		t.Fatalf("got %d requests, want 2", len(reqs))
	}
	var second struct {
		Messages []struct{ Role, Content string }
	}
	if err := json.Unmarshal(reqs[1], &second); err != nil {
		t.Fatal(err)
	}
	m := second.Messages[len(second.Messages)-1]
	if m.Role != "tool" {
		t.Fatalf("last message = %+v", m)
	}
	_, err := os.Stat(filepath.Join(dir, "out"))
	return m.Content, err == nil
}

func TestPrintAutoRunsShell(t *testing.T) {
	bin := build(t)
	for _, tc := range []struct {
		approval string
		flags    []string
	}{{"", nil}, {"auto", nil}, {"", []string{"--auto"}}, {"manual", []string{"--auto"}}} {
		if result, ran := printShell(t, bin, tc.approval, tc.flags...); !ran {
			t.Errorf("approval %q, flags %v: not run: %q", tc.approval, tc.flags, result)
		}
	}
}

func TestPrintManualRefusesShell(t *testing.T) {
	bin := build(t)
	for _, tc := range []struct {
		approval string
		flags    []string
	}{{"manual", nil}, {"", []string{"--manual"}}, {"auto", []string{"--manual"}}} {
		if result, ran := printShell(t, bin, tc.approval, tc.flags...); ran || result != "user denied permission" {
			t.Errorf("approval %q, flags %v: ran %v, result %q", tc.approval, tc.flags, ran, result)
		}
	}
}

func TestBothFlagsExit2(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run([]string{"--auto", "--manual"}, &out, &errb); code != exitConfig {
		t.Fatalf("exit %d (stderr %q)", code, errb.String())
	}
	if got := errb.String(); got != "use --auto or --manual, not both\n" {
		t.Errorf("stderr = %q", got)
	}
}

// A bad value is fatal even when a flag would win.
func TestBadApprovalExit2(t *testing.T) {
	bin := build(t)
	sp := filepath.Join(t.TempDir(), "springcode.jsonc")
	if err := os.WriteFile(sp, []byte("{\n  \"approval\": \"ask\"\n}"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := []string{"OPENCODE_CONFIG=" + writeCfg(t, "http://127.0.0.1:0"), "SPRINGCODE_CONFIG=" + sp}
	_, stderr, code := runSpringEnv(t, bin, t.TempDir(), env, "--auto", "--config-source", "opencode", "--print", "hi")
	if code != 2 || !strings.HasPrefix(stderr, sp+":2: approval ") || strings.Count(stderr, "\n") != 1 {
		t.Errorf("exit %d, stderr %q", code, stderr)
	}
}
