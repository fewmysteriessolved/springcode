package ui

import (
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/lsp"
)

func TestConfigListsLanguageServers(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	m, _ := newDialogApp(t, nil)
	a := m.(*app)
	find := func(label string) (string, bool) {
		for _, r := range a.configRows() {
			if r.label == label {
				return r.value, true
			}
		}
		return "", false
	}
	if v, ok := find("LSP"); !ok || v != "off" {
		t.Fatalf("no manager: %q %v", v, ok)
	}
	a.deps.Agent.LSP = lsp.NewManager(t.TempDir(), []lsp.ServerConfig{{Name: "gopls", Command: []string{"gopls"}, Extensions: []string{".go"}}}, nil)
	t.Cleanup(a.deps.Agent.LSP.Stop)
	if v, ok := find("LSP gopls"); !ok || v != "not found" {
		t.Fatalf("with a manager: %q %v", v, ok)
	}
}
