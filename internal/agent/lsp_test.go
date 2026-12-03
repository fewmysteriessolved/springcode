package agent

import (
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/lsp"
)

func TestPostWriteHook(t *testing.T) {
	m := lsp.NewManager(t.TempDir(), nil, nil)
	t.Cleanup(m.Stop)
	if (&Agent{}).postWrite() != nil {
		t.Error("no manager, no hook")
	}
	if (&Agent{LSP: m, Plan: true}).postWrite() != nil {
		t.Error("plan mode must not check files")
	}
	if (&Agent{LSP: m}).postWrite() == nil {
		t.Error("build mode with a manager has a hook")
	}
}
