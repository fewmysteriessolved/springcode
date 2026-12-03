package ui

import (
	"strings"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/session"
	"github.com/fewmysteriessolved/springcode/internal/tool"
)

func TestChatReusedToolIDUpdatesNewestRunning(t *testing.T) {
	c := &chat{}
	c.Apply(agent.ToolStartEvent{ID: "c1", Name: "shell", Args: `{"command":"echo one"}`})
	c.Apply(agent.ToolEndEvent{ID: "c1", Result: tool.Result{Title: "first", Output: "OUT-ONE"}})
	c.Apply(agent.ToolStartEvent{ID: "c1", Name: "shell", Args: `{"command":"cat notes.txt"}`})
	c.Apply(agent.ToolEndEvent{ID: "c1", Result: tool.Result{Title: "second", Output: "OUT-TWO"}})
	var tools []*item
	c.tools(func(it *item) bool { tools = append(tools, it); return false })
	if len(tools) != 2 {
		t.Fatalf("tools = %d", len(tools))
	}
	if tools[0].running || tools[0].text != "first" || tools[0].output != "OUT-ONE" {
		t.Errorf("first block changed: %+v", tools[0])
	}
	if tools[1].running || tools[1].text != "second" || tools[1].output != "OUT-TWO" {
		t.Errorf("second block not updated: %+v", tools[1])
	}
}

func TestChatReusedToolIDEndWithoutRunningFallsBackToNewest(t *testing.T) {
	c := &chat{}
	c.Apply(agent.ToolStartEvent{ID: "c1", Name: "shell"})
	c.Apply(agent.ToolEndEvent{ID: "c1", Result: tool.Result{Title: "a"}})
	c.Apply(agent.ToolStartEvent{ID: "c1", Name: "shell"})
	c.Apply(agent.ToolEndEvent{ID: "c1", Result: tool.Result{Title: "b"}})
	c.Apply(agent.ToolEndEvent{ID: "c1", Result: tool.Result{Title: "late"}})
	var tools []*item
	c.tools(func(it *item) bool { tools = append(tools, it); return false })
	if tools[0].text != "a" || tools[1].text != "late" {
		t.Errorf("%q %q", tools[0].text, tools[1].text)
	}
}

func TestHistoryReusedToolIDsPairWithOwnCall(t *testing.T) {
	call := func(args string) provider.Message {
		return provider.Message{Role: provider.Assistant, ToolCalls: []provider.ToolCall{{ID: "c1", Name: "shell", Args: args}}}
	}
	res := func(out string) provider.Message {
		return provider.Message{Role: provider.ToolRole, ToolCallID: "c1", Content: out}
	}
	items := itemsFromHistory([]session.Item{
		{N: 1, Step: 1, Message: call(`{"command":"one"}`)},
		{N: 2, Step: 1, Message: res("R1")},
		{N: 3, Step: 2, Message: call(`{"command":"two"}`)},
		{N: 4, Step: 2, Message: res("R2")},
	})
	if len(items) != 2 || items[0].args != `{"command":"one"}` || items[0].output != "R1" ||
		items[1].args != `{"command":"two"}` || items[1].output != "R2" {
		t.Fatalf("%+v %+v", items[0], items[1])
	}
}

func TestPlaceAgentReusedIDsKeepOrder(t *testing.T) {
	c := &chat{}
	c.items = []*item{
		{kind: itemTool, id: "c1", text: "A"},
		{kind: itemTool, id: "c1", text: "B"},
	}
	ra, rb := &item{kind: itemNote, text: "rowA"}, &item{kind: itemNote, text: "rowB"}
	// Rebuild places the newest sub first so each takes its own slot.
	c.placeAgentsInOrder([]agentPlacement{{"c1", ra}, {"c1", rb}})
	if c.items[0] != ra || c.items[1] != rb || len(c.items) != 2 {
		var s []string
		for _, it := range c.items {
			s = append(s, it.text)
		}
		t.Fatalf("%s", strings.Join(s, ","))
	}
}
