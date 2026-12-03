package config

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func loadLSP(t *testing.T, body string) (LSPSettings, []string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	writeFile(t, filepath.Join(dir, "springcode.jsonc"), body)
	cfg, s, err := LoadAll(LoadOptions{OpencodeGlobal: filepath.Join(dir, "none.json"), SpringGlobal: filepath.Join(dir, "springcode.jsonc"), ProjectDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	return cfg.LSP, s.TUINotes
}

func names(l LSPSettings) []string {
	var out []string
	for _, s := range l.Servers {
		out = append(out, s.Name)
	}
	return out
}

func TestLSPTable(t *testing.T) {
	cases := []struct {
		name, body string
		off        bool
		servers    []string
		notes      int
	}{
		{"absent", `{}`, false, []string{"gopls"}, 0},
		{"true", `{"lsp": true}`, false, []string{"gopls"}, 0},
		{"false", `{"lsp": false}`, true, nil, 0},
		{"empty map", `{"lsp": {}}`, false, []string{"gopls"}, 0},
		{"custom", `{"lsp": {"ts": {"command": ["tsls", "--stdio"], "extensions": [".ts", "tsx"]}}}`, false, []string{"gopls", "ts"}, 0},
		{"disable default", `{"lsp": {"gopls": {"disabled": true}}}`, false, nil, 0},
		{"disable by flag", `{"lsp": {"gopls": {"command": ["gopls"], "disabled": true}, "x": {"command": ["x"], "extensions": [".x"]}}}`, false, []string{"x"}, 0},
		{"bad entry", `{"lsp": {"a": 3, "b": {"command": "gopls"}, "c": {"command": []}, "d": {"command": ["d"]}}}`, false, []string{"gopls"}, 4},
		{"bad lsp", `{"lsp": "yes"}`, false, []string{"gopls"}, 1},
		{"override gopls", `{"lsp": {"gopls": {"command": ["my-gopls"], "extensions": [".go"]}}}`, false, []string{"gopls"}, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			l, notes := loadLSP(t, c.body)
			if l.Off != c.off || !reflect.DeepEqual(names(l), c.servers) || len(notes) != c.notes {
				t.Fatalf("got off=%v servers=%v notes=%v", l.Off, names(l), notes)
			}
		})
	}
}

func TestLSPServerFields(t *testing.T) {
	l, notes := loadLSP(t, `{"lsp": {"ts": {"command": ["tsls", "--stdio"], "extensions": [".ts", "tsx"], "env": {"A": "b"}, "initialization": {"k": 1}}}}`)
	var ts LSPServer
	for _, s := range l.Servers {
		if s.Name == "ts" {
			ts = s
		}
	}
	if len(notes) != 0 || !reflect.DeepEqual(ts.Command, []string{"tsls", "--stdio"}) ||
		!reflect.DeepEqual(ts.Extensions, []string{".ts", ".tsx"}) || ts.Env["A"] != "b" || ts.Init["k"] != float64(1) {
		t.Fatalf("%+v %v", ts, notes)
	}
	g := l.Servers[0]
	if g.Name != "gopls" || !reflect.DeepEqual(g.Command, []string{"gopls"}) || !reflect.DeepEqual(g.Extensions, []string{".go"}) {
		t.Fatalf("default gopls: %+v", g)
	}
}

func TestLSPBadEnvAndInitKeepServer(t *testing.T) {
	l, notes := loadLSP(t, `{"lsp": {"x": {"command": ["x"], "extensions": [".x"], "env": {"A": 1}, "initialization": "no"}}}`)
	if len(l.Servers) != 2 || len(notes) != 2 {
		t.Fatalf("%v %v", names(l), notes)
	}
	for _, n := range notes {
		if !strings.Contains(n, "lsp.x") {
			t.Fatalf("note %q", n)
		}
	}
}
