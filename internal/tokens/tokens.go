// Package tokens estimates prompt size and looks up model context windows.
package tokens

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/config"
	"github.com/fewmysteriessolved/springcode/internal/lmstudio"
	"github.com/fewmysteriessolved/springcode/internal/provider"
)

// Estimate is ceil(len(bytes)/4), the heuristic opencode uses.
func Estimate(s string) int { return (len(s) + 3) / 4 }

// Breakdown splits a prompt's token estimate by part.
type Breakdown struct {
	System, Instructions, Tools, Chat, Total int
	ToolsBy                                  map[string]int // by tool source: "builtin" or MCP server name
}

// Measure estimates what is serialized on the wire: the system prompt, the
// instruction files (counted apart: system has none of them), each
// tool as an OpenAI function definition, and each message's content plus
// tool-call fields. When serverPrompt > 0 the parts are scaled to sum to it,
// with rounding error assigned to Chat.
func Measure(system, instructions string, tools []provider.ToolDef, toolSource func(name string) string, chat []provider.Message, serverPrompt int) Breakdown {
	b := Breakdown{System: Estimate(system), Instructions: Estimate(instructions), ToolsBy: map[string]int{}}
	for _, t := range tools {
		n := Estimate(toolJSON(t))
		b.Tools += n
		src := "builtin"
		if toolSource != nil {
			src = toolSource(t.Name)
		}
		b.ToolsBy[src] += n
	}
	for _, m := range chat {
		b.Chat += Estimate(m.Content) + Estimate(m.ToolCallID) + m.ImageTokens()
		for _, c := range m.ToolCalls {
			b.Chat += Estimate(c.ID) + Estimate(c.Name) + Estimate(c.Args)
		}
	}
	b.Total = b.System + b.Instructions + b.Tools + b.Chat
	if serverPrompt > 0 {
		scale(&b, serverPrompt)
	}
	return b
}

func scale(b *Breakdown, server int) {
	sum := b.System + b.Instructions + b.Tools + b.Chat
	if sum == 0 {
		b.Chat, b.Total = server, server
		return
	}
	f := float64(server) / float64(sum)
	round := func(n int) int { return int(float64(n)*f + 0.5) }
	parts := []*int{&b.System, &b.Instructions, &b.Tools}
	for _, p := range parts {
		*p = round(*p)
	}
	// Rounding up may leave the parts above the server's count: the largest
	// give way, so that none is negative and the chat gets the rest.
	for over := b.System + b.Instructions + b.Tools - server; over > 0; over-- {
		big := parts[0]
		for _, p := range parts[1:] {
			if *p > *big {
				big = p
			}
		}
		*big--
	}
	for k, v := range b.ToolsBy {
		b.ToolsBy[k] = min(round(v), b.Tools)
	}
	b.Chat = server - b.System - b.Instructions - b.Tools
	b.Total = server
}

func toolJSON(t provider.ToolDef) string {
	params := t.Schema
	if len(params) == 0 {
		params = json.RawMessage(`{}`)
	}
	type fn struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  json.RawMessage `json:"parameters"`
	}
	out, err := json.Marshal(struct {
		Type     string `json:"type"`
		Function fn     `json:"function"`
	}{"function", fn{t.Name, t.Description, params}})
	if err != nil {
		return t.Name + t.Description + string(t.Schema)
	}
	return string(out)
}

// Window returns the model's context window: the configured value, else the
// loaded (or maximum) context length reported by LM Studio, else 0.
func Window(m config.Model, lmBaseURL, apiKey string, hc *http.Client) int {
	if m.Context > 0 {
		return m.Context
	}
	if hc == nil {
		hc = &http.Client{Timeout: 5 * time.Second}
	}
	root := lmstudio.Root(lmBaseURL)
	req, err := http.NewRequest(http.MethodGet, root+"/api/v1/models", nil)
	if err != nil {
		return 0
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0
	}
	var body struct {
		Models []struct {
			Key       string `json:"key"`
			MaxCtx    int    `json:"max_context_length"`
			Instances []struct {
				Config struct {
					Ctx int `json:"context_length"`
				} `json:"config"`
			} `json:"loaded_instances"`
		} `json:"models"`
	}
	if json.NewDecoder(resp.Body).Decode(&body) != nil {
		return 0
	}
	for _, e := range body.Models {
		if e.Key != m.ModelID {
			continue
		}
		if len(e.Instances) > 0 && e.Instances[0].Config.Ctx > 0 {
			return e.Instances[0].Config.Ctx
		}
		return e.MaxCtx
	}
	return 0
}

// Percent returns used/window as a rounded-down percentage; false if window is 0.
func Percent(used, window int) (int, bool) {
	if window <= 0 {
		return 0, false
	}
	return used * 100 / window, true
}

// Fmt formats a token count: plain below 1000, else one-decimal thousands.
func Fmt(n int) string {
	if n < 1000 {
		return fmt.Sprint(n)
	}
	return fmt.Sprintf("%.1fk", float64(n)/1000)
}
