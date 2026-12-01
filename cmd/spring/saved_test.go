package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/testutil"
)

// Saved answers of the project's root count below it; an unusable place for
// them doesn't keep the app from running.
func TestPrintSavedAnswers(t *testing.T) {
	bin := build(t)
	for _, tc := range []struct {
		name    string
		prepare func(t *testing.T, data, root string)
		want    bool
	}{
		{"saved", func(t *testing.T, data, root string) {
			s, err := permission.OpenSaved(data, root)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Add([]permission.Rule{{Action: "shell", Resource: "echo *", Effect: permission.Allow}}); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"none", func(*testing.T, string, string) {}, false},
		{"no folder", func(t *testing.T, data, _ string) {
			if err := os.MkdirAll(data, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(data, "permissions"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}, false},
	} {
		call, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{
			"tool_calls": []any{map[string]any{"index": 0, "id": "c1", "type": "function",
				"function": map[string]any{"name": "shell", "arguments": `{"command":"echo ran > out"}`}}}}}}})
		mock := testutil.NewMock(t,
			[]string{string(call), `{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`, "[DONE]"},
			[]string{`{"choices":[{"delta":{"content":"done"}}]}`, `{"choices":[{"delta":{},"finish_reason":"stop"}]}`, "[DONE]"},
		)
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(root, "sub")
		for _, d := range []string{filepath.Join(root, ".git"), dir} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		home := t.TempDir()
		tc.prepare(t, filepath.Join(home, "data", "springcode"), root)
		cmd := exec.Command(bin, "--manual", "--print", "go")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "HOME="+home, "XDG_DATA_HOME="+filepath.Join(home, "data"),
			"OPENCODE_CONFIG="+writeCfg(t, mock.URL), "SPRINGCODE_CONFIG="+filepath.Join(home, "springcode.jsonc"))
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil || !strings.Contains(string(out), "done") {
			t.Errorf("%s: %v, %q, stderr %q", tc.name, err, out, stderr.String())
		}
		if _, err := os.Stat(filepath.Join(dir, "out")); (err == nil) != tc.want {
			t.Errorf("%s: ran %v", tc.name, err == nil)
		}
	}
}
