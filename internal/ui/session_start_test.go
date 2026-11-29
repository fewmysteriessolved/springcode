package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/session"
	"github.com/fewmysteriessolved/springcode/internal/tool"
)

func sessionAgent(t *testing.T, store session.Store, msgs ...provider.Message) *agent.Agent {
	t.Helper()
	sess, err := store.New("/proj", "meta/other")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range msgs {
		if err := sess.Append(m); err != nil {
			t.Fatal(err)
		}
	}
	return &agent.Agent{
		Model: "m", Rules: permission.NewRules(nil), Session: sess, Dir: "/proj",
		Tools: tool.NewRegistry(tool.Builtins()...),
	}
}

func TestStartupShowsExistingSession(t *testing.T) {
	store := session.Store{Root: t.TempDir()}
	ag := sessionAgent(t, store,
		provider.Message{Role: provider.User, Content: "earlier question"},
		provider.Message{Role: provider.Assistant, Content: "earlier answer"})
	m, _ := New(Deps{Agent: ag, Config: testConfig(), Store: store, Spring: spring()}).Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	v := plain(m.View())
	if !strings.Contains(v, "earlier question") || !strings.Contains(v, "earlier answer") {
		t.Errorf("startup chat is empty for a resumed session:\n%s", v)
	}
}

func TestContextMeterEstimatedAtStartAndResume(t *testing.T) {
	store := session.Store{Root: t.TempDir()}
	fresh := sessionAgent(t, store)
	a := New(Deps{Agent: fresh, Config: testConfig(), Store: store, Spring: spring()}).(*app)
	if a.usage.System == 0 || a.usage.Tools == 0 || a.usage.Total == 0 {
		t.Fatalf("fresh session meter is empty: %+v", a.usage)
	}
	base := a.usage.Total

	old := sessionAgent(t, store, provider.Message{Role: provider.User, Content: strings.Repeat("word ", 400)})
	a.resume(old.Session.Meta.ID)
	if a.usage.Chat == 0 || a.usage.Total <= base {
		t.Errorf("meter after resume = %+v, want chat tokens above the base %d", a.usage, base)
	}
}
