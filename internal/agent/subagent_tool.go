package agent

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/tool"
	"github.com/fewmysteriessolved/springcode/prompts"
)

type subagentTool struct{ r *Runner }

// NewSubagentTool returns the `subagent` tool, which launches background
// sub-agents through r. Its description lists r's sub-agents as
// "- name: description", sorted by name.
func NewSubagentTool(r *Runner) tool.Tool { return subagentTool{r} }

func (subagentTool) Name() string { return "subagent" }

func (t subagentTool) Def() provider.ToolDef {
	desc := strings.TrimRight(prompts.Tool("subagent"), "\n")
	for _, d := range t.r.SubDefs() {
		desc += "\n- " + d.Name + ": " + strings.Join(strings.Fields(d.Description), " ")
	}
	return provider.ToolDef{Name: "subagent", Description: desc, Schema: json.RawMessage(prompts.Schema("subagent"))}
}

type subagentArgs struct {
	Agent       string `json:"agent"`
	Description string `json:"description"`
	Prompt      string `json:"prompt"`
	SessionID   string `json:"sessionID"`
}

// Requests names the agent that gets the prompt: a follow-up's own, whatever
// the call says.
func (t subagentTool) Requests(_ tool.Context, args json.RawMessage) ([]permission.Request, error) {
	var a subagentArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	name := cmp.Or(t.r.agentOf(a.SessionID), a.Agent, "*")
	return []permission.Request{{Action: "subagent", Resources: []string{name}}}, nil
}

func (t subagentTool) Run(c tool.Context, args json.RawMessage) (tool.Result, error) {
	var a subagentArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return tool.Result{}, fmt.Errorf("invalid arguments: %w", err)
	}
	if strings.TrimSpace(a.Prompt) == "" {
		return tool.Result{}, errors.New("prompt is required")
	}
	id, err := t.r.Start(c.Ctx, a.Agent, a.Description, a.Prompt, a.SessionID, true)
	if err != nil {
		return tool.Result{}, err
	}
	name := a.Agent
	if a.SessionID != "" {
		name = t.r.agentOf(id)
	}
	out := strings.NewReplacer("${ID}", id, "${AGENT}", name).Replace(prompts.SubagentRunning())
	return tool.Result{Output: out, Title: "subagent " + name + " · " + a.Description}, nil
}
