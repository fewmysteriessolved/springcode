// Package prompts embeds the model-facing text: tool descriptions, tool input
// schemas and the system prompt. Adapted from opencode (see CREDITS.md).
package prompts

import (
	"embed"
	"strings"
)

//go:embed system.txt plan.txt tools/*.txt tools/*.json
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
