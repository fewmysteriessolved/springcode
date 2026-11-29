// Package tool defines the built-in tools the model can call.
package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/prompts"
)

// Context carries the working directory and cancellation for one call.
type Context struct {
	Dir string
	Ctx context.Context
}

// Result is a tool's outcome. Title is a one-line summary for the chat;
// Diff is a unified diff, set only by write and edit.
type Result struct {
	Output string
	Title  string
	Diff   string
}

type Tool interface {
	Name() string
	Def() provider.ToolDef
	// Permission returns the action (the tool name) and the resource it touches.
	Permission(args json.RawMessage) (action, resource string)
	Run(c Context, args json.RawMessage) (Result, error)
}

// Previewer is optionally implemented by tools that change files. Preview
// returns a unified diff of what Run would change, computed without writing,
// for the permission dialog. It returns "" when there is nothing to show.
type Previewer interface {
	Preview(c Context, args json.RawMessage) string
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

// resolve makes p absolute against the working directory ("" means the directory itself).
func resolve(c Context, p string) string {
	if p == "" {
		return c.Dir
	}
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(c.Dir, p)
}

func parse(args json.RawMessage, v any) error {
	if err := json.Unmarshal(args, v); err != nil {
		return fmt.Errorf("invalid arguments: %w", err)
	}
	return nil
}

// pathOf extracts the "path" argument for Permission, ignoring errors.
func pathOf(args json.RawMessage) string {
	var a struct{ Path string }
	_ = json.Unmarshal(args, &a)
	return a.Path
}
