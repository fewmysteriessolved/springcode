// Package provider defines the LLM provider abstraction and its
// OpenAI-compatible implementation.
package provider

import (
	"context"
	"encoding/json"
)

type Role string

const (
	System    Role = "system"
	User      Role = "user"
	Assistant Role = "assistant"
	ToolRole  Role = "tool"
)

type ToolCall struct {
	ID, Name, Args string // Args is raw JSON
}

type Message struct {
	Images []Image `json:"images,omitempty"`
	// Checkpoint identifies a generated session summary, never user text.
	Checkpoint bool `json:"-"`
	Role       Role
	Content    string
	ToolCalls  []ToolCall
	ToolCallID string
}

type ToolDef struct {
	Name, Description string
	Schema            json.RawMessage
}

type Request struct {
	Model    string
	Messages []Message
	Tools    []ToolDef
	// Temperature is sent as "temperature" when not nil, 0 included.
	Temperature *float64
	// ReasoningEffort is sent as "reasoning_effort" when not "": the model
	// variant, such as low, medium or high.
	ReasoningEffort string
}

type EventKind int

const (
	TextDelta EventKind = iota
	ToolCallDone
	Usage
	Done
	// ReasoningDelta is streamed thinking (reasoning_content or reasoning),
	// in Event.Text. It is never part of the answer.
	ReasoningDelta
	// ToolCallDelta is a streamed fragment of a tool call's arguments, in
	// Event.Text. The first one per call may be empty. ToolCallDone still
	// carries the complete call.
	ToolCallDelta
)

type Event struct {
	Summary                        string // provider-designated displayable reasoning summary delta
	Kind                           EventKind
	Text                           string
	Call                           ToolCall
	PromptTokens, CompletionTokens int
	// Presence flags distinguish a reported zero from a missing usage count.
	HasPromptTokens, HasCompletionTokens bool
	// CachedTokens and ReasoningTokens are the server's details of a Usage
	// event, 0 when it sent none.
	CachedTokens, ReasoningTokens int
	Err                           error // set on Done when the stream failed
}

type Provider interface {
	Stream(ctx context.Context, req Request) (<-chan Event, error)
}
