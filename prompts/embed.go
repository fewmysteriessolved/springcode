// Package prompts embeds the model-facing text: tool descriptions, tool input
// schemas and the system prompt. Adapted from opencode (see CREDITS.md).
package prompts

import (
	"embed"
	"strings"
)

//go:embed system.txt plan.txt agent_report.txt subagent_running.txt tools/*.txt tools/*.json
var files embed.FS

func read(name string) string {
	b, err := files.ReadFile(name)
	if err != nil {
		panic("prompts: missing embedded file " + name)
	}
	return string(b)
}

// Tool returns the description of the named tool.
func Tool(name string) string { return read("tools/" + name + ".txt") }

// Schema returns the JSON schema of the named tool's input.
func Schema(name string) string { return strings.TrimSpace(read("tools/" + name + ".schema.json")) }

// System returns the system prompt.
func System() string { return read("system.txt") }

// Plan returns the line appended to the system prompt in plan mode.
func Plan() string { return read("plan.txt") }

// AgentReport is the request a sub-agent gets when its steps are used up.
func AgentReport() string { return strings.TrimSpace(read("agent_report.txt")) }

// SubagentRunning is the subagent tool's result, with ${ID} and ${AGENT}
// to fill in.
func SubagentRunning() string { return strings.TrimSpace(read("subagent_running.txt")) }
