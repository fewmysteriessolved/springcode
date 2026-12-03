package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/testutil"
)

// todoCfg is a config with the mock provider, a top-level tools map and a
// build agent.
func todoCfg(t *testing.T, baseURL, top, build string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "opencode.jsonc")
	body := `{
  "model": "mock/m",
  "provider": {"mock": {"npm": "@ai-sdk/openai-compatible", "name": "Mock",
    "options": {"baseURL": "` + baseURL + `", "apiKey": "k"},
    "models": {"m": {"name": "M"}}}},
  ` + top + `
  "agents": {"build": ` + build + `}
}`
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// todowrite is not in the request unless a tools map names it true: the
// config's, or the build agent's, which wins.
func TestPrintTodowriteOffByDefault(t *testing.T) {
	bin := build(t)
	for _, c := range []struct {
		name, top, build string
		want             bool
	}{
		{"default", ``, `{}`, false},
		{"global on", `"tools": {"todowrite": true},`, `{}`, true},
		{"global on, short name", `"tools": {"todo": true},`, `{}`, true},
		{"global on, agent off", `"tools": {"todowrite": true},`, `{"tools": {"todowrite": false}}`, false},
		{"agent on", ``, `{"tools": {"todowrite": true}}`, true},
		{"star on is not enough", `"tools": {"*": true},`, `{}`, false},
		{"global off", `"tools": {"todowrite": false},`, `{}`, false},
	} {
		mock := testutil.NewMock(t, []string{`{"choices":[{"delta":{"content":"ok"}}]}`, "[DONE]"})
		cfg := todoCfg(t, mock.URL, c.top, c.build)
		if _, stderr, code := runSpring(t, bin, t.TempDir(), cfg, "--print", "go"); code != 0 {
			t.Fatalf("%s: exit %d, stderr %q", c.name, code, stderr)
		}
		reqs := mock.Requests()
		if len(reqs) != 1 {
			t.Fatalf("%s: %d requests", c.name, len(reqs))
		}
		if got := slices.Contains(toolNamesOf(t, reqs[0]), "todowrite"); got != c.want {
			t.Errorf("%s: todowrite sent = %v, want %v", c.name, got, c.want)
		}
	}
}
