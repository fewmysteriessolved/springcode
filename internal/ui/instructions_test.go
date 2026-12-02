package ui

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/instructions"
	"github.com/fewmysteriessolved/springcode/internal/project"
	"github.com/fewmysteriessolved/springcode/internal/session"
	"github.com/fewmysteriessolved/springcode/internal/tool"
)

// The meter counts the instructions before the first message, and loading
// them never happens in Update.
func TestInstructionsInMeterAtStartup(t *testing.T) {
	store := session.Store{Root: t.TempDir()}
	sess, err := store.New("/proj", "meta/other")
	if err != nil {
		t.Fatal(err)
	}
	var loads, starts atomic.Int32
	ag := &agent.Agent{Model: "m", Tools: tool.NewRegistry(tool.Builtins()...), Rules: manualRules(nil), Session: sess,
		Dir: "/proj", Project: project.Project{Dir: "/proj", Root: "/proj"},
		Instructions: func(ctx context.Context) []instructions.File {
			loads.Add(1)
			return []instructions.File{{Path: "/proj/AGENTS.md", Content: strings.Repeat("rule ", 400)}}
		}}
	m := New(Deps{Agent: ag, Config: testConfig(), Store: store, StartInstructions: func() { starts.Add(1) }})
	m, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	a := m.(*app)
	if loads.Load() != 0 || a.usage.Instructions != 0 {
		t.Fatalf("loaded in Update: %d, %+v", loads.Load(), a.usage)
	}
	cmd := a.loadInstructions()
	if cmd == nil {
		t.Fatal("no startup command")
	}
	msg := cmd()
	if starts.Load() != 1 || loads.Load() != 1 {
		t.Fatalf("starts %d loads %d", starts.Load(), loads.Load())
	}
	m, _ = m.Update(msg)
	if got := m.(*app).usage; got.Instructions < 400 || got.System == 0 || got.Total != got.System+got.Instructions+got.Tools+got.Chat {
		t.Fatalf("%+v", got)
	}
	if loads.Load() != 1 {
		t.Fatal("the estimate loads again")
	}
}
