// Package tool defines the built-in tools the model can call.
package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/project"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/prompts"
)

// Context carries the working directory, the project around it and
// cancellation for one call.
type Context struct {
	Dir     string
	Project project.Project
	Ctx     context.Context
	// SetTodos stores the session's todo list; nil when nothing keeps it.
	SetTodos func([]TodoItem) error
	// Ask puts questions to the user and returns one answer list per
	// question; nil when there is no user to ask (--print, sub-agents).
	Ask func(context.Context, []Question) ([][]string, error)
	// CheckURL evaluates a redirect target of webfetch against the
	// permission rules without asking: an error (a deny) stops the call, any
	// other outcome passes, the first hop having been approved. Nil: no check.
	CheckURL func(url string) error
	// Jobs runs background shell commands; nil where none may start
	// (sub-agents).
	Jobs *Jobs
	// SessionID is the session the call belongs to (a job's owner).
	SessionID string
	// PostWrite is called after edit, write and apply_patch have written a
	// file (abs is its path, display the path as the call showed it). What
	// it returns, such as new language-server errors, is appended to the
	// call's output; "" appends nothing. Nil: no check (plan mode,
	// sub-agents, LSP off).
	PostWrite func(ctx context.Context, abs, display string) string
}

// Result is a tool's outcome. Title is a one-line summary for the chat;
// Diff is a unified diff, set only by the tools that change files. Files
// lists the files that exist after a call that wrote them (apply_patch), for
// whatever checks them afterwards.
type Result struct {
	Images []provider.Image
	Output string
	Title  string
	Diff   string
	Files  []string
}

type Tool interface {
	Name() string
	Def() provider.ToolDef
	// Requests is what the call needs permission for, each request with at
	// least one resource. A shell command that can't be analysed gives an
	// OpaqueError; any other error means bad arguments.
	Requests(c Context, args json.RawMessage) ([]permission.Request, error)
	Run(c Context, args json.RawMessage) (Result, error)
}

// Previewer is optionally implemented by tools that change files. Preview
// returns a unified diff of what Run would change, computed without writing,
// for the permission dialog. It returns "" when there is nothing to show.
type Previewer interface {
	Preview(c Context, args json.RawMessage) string
}

// Headliner is optionally implemented by tools whose resources don't say all
// of what a call does. Headline is what the permission dialog shows instead.
type Headliner interface {
	Headline(args json.RawMessage) string
}

type Registry struct {
	order  []Tool
	byName map[string]Tool
}

func NewRegistry(tools ...Tool) *Registry {
	r := &Registry{byName: map[string]Tool{}}
	for _, t := range tools {
		r.order = append(r.order, t)
		r.byName[t.Name()] = t
	}
	return r
}

// Combine merges groups of tools, in order, into one registry. A later tool
// whose name an earlier group already took is skipped; the dropped names are
// returned so the caller can report them.
func Combine(groups ...[]Tool) (*Registry, []string) {
	seen := map[string]bool{}
	var all []Tool
	var dropped []string
	for _, g := range groups {
		for _, t := range g {
			if seen[t.Name()] {
				dropped = append(dropped, t.Name())
				continue
			}
			seen[t.Name()] = true
			all = append(all, t)
		}
	}
	return NewRegistry(all...), dropped
}

func (r *Registry) Defs() []provider.ToolDef {
	defs := make([]provider.ToolDef, len(r.order))
	for i, t := range r.order {
		defs[i] = t.Def()
	}
	return defs
}

func (r *Registry) Get(name string) (Tool, bool) {
	t, ok := r.byName[name]
	return t, ok
}

// Sourcer is optionally implemented by tools that do not come built in.
// Source returns where the tool comes from: an MCP server's name.
type Sourcer interface {
	Source() string
}

// ReadOnly is implemented by non-built-in tools that only read (the skill
// tool): plan mode does not make them ask, unlike MCP tools.
type ReadOnly interface {
	ReadOnly()
}

// Source reports where a tool comes from: its Sourcer's answer, else
// "builtin".
func (r *Registry) Source(name string) string {
	if s, ok := r.byName[name].(Sourcer); ok {
		return s.Source()
	}
	return "builtin"
}

// List returns the registry's tools in order.
func (r *Registry) List() []Tool { return append([]Tool(nil), r.order...) }

// Names lists the names of the built-in tools, the ones the prompt texts may
// name in ${TOOL:...} and ${IF:...}. Later tasks append their tools here.
var Names = []string{"read", "write", "edit", "glob", "grep", "list", "shell", "skill", "subagent", "todowrite", "question", "webfetch", "apply_patch"}

// Builtins returns all built-in tools in a fixed order.
func Builtins() []Tool {
	return []Tool{readTool{}, writeTool{}, editTool{}, globTool{}, grepTool{}, listTool{}, shellTool{}}
}

const (
	maxLines = 2000
	maxBytes = 50 * 1024
)

// Cap limits s to 2000 lines or 50 KB and appends a notice only when
// something was actually dropped.
func Cap(s string) string {
	cut, lines := -1, 0
	for i := 0; i < len(s); i++ {
		if i >= maxBytes {
			cut = i
			break
		}
		if s[i] == '\n' {
			lines++
			if lines == maxLines {
				cut = i
				break
			}
		}
	}
	if cut < 0 {
		return s
	}
	rest := s[cut:]
	if s[cut] == '\n' {
		rest = rest[1:]
		if rest == "" {
			return s
		}
	} else if idx := strings.IndexByte(rest, '\n'); idx >= 0 {
		rest = rest[idx+1:]
	} else {
		rest = ""
	}
	more := strings.Count(rest, "\n")
	if rest != "" && !strings.HasSuffix(rest, "\n") {
		more++
	}
	return s[:cut] + fmt.Sprintf("\n[output truncated: %d more lines]", more)
}

// def builds the ToolDef for a tool from its embedded prompt files.
func def(name string) provider.ToolDef {
	return provider.ToolDef{Name: name, Description: prompts.Tool(name), Schema: json.RawMessage(prompts.Schema(name))}
}

func parse(args json.RawMessage, v any) error {
	if err := json.Unmarshal(args, v); err != nil {
		return fmt.Errorf("invalid arguments: %w", err)
	}
	return nil
}
