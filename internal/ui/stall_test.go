package ui

import (
	"strings"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/compact"
	"github.com/fewmysteriessolved/springcode/internal/provider"
)

func TestStallEventRow(t *testing.T) {
	var c chat
	c.Apply(agent.TextEvent{Text: "I will edit it."})
	c.Apply(agent.StallEvent{Reason: "described an edit without making it"})
	if n := len(c.items); n != 2 || c.items[1].kind != itemNote || c.items[1].text != "stall check: continued — described an edit without making it" {
		t.Fatalf("items %+v", c.items)
	}
}

// A stored stall note is a harness row, not something the user typed.
func TestResumedStallNoteRow(t *testing.T) {
	items := itemsFromMessages([]provider.Message{
		{Role: provider.User, Content: "fix it"},
		{Role: provider.Assistant, Content: "I will edit it."},
		{Role: provider.User, Content: compact.StallNote("described an edit")},
	})
	if len(items) != 3 || items[2].kind != itemNote || items[2].text != "stall check: continued — described an edit" {
		t.Fatalf("items %+v", items)
	}
	if !isHarnessMessage(compact.StallNote("x")) || isHarnessMessage("fix it") {
		t.Error("isHarnessMessage")
	}
}

func TestConfigShowsStallCheck(t *testing.T) {
	m, _ := newDialogApp(t, nil)
	a := m.(*app)
	value := func() string {
		for _, r := range a.configRows() {
			if r.label == "Stall check" {
				return r.value
			}
		}
		t.Fatal("no Stall check row")
		return ""
	}
	if value() != "off" {
		t.Errorf("default %q", value())
	}
	a.deps.Agent.Stall = agent.StallSettings{Enabled: true, MaxRetries: 2}
	if v := value(); !strings.HasPrefix(v, "on (session model, 2 retries") {
		t.Errorf("on %q", v)
	}
}
