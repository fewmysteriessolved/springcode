package tool

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/fewmysteriessolved/springcode/internal/provider"
)

type writeTool struct{}

func (writeTool) Name() string          { return "write" }
func (writeTool) Def() provider.ToolDef { return def("write") }
func (writeTool) Permission(args json.RawMessage) (string, string) {
	return "write", pathOf(args)
}

func (writeTool) Preview(c Context, args json.RawMessage) string {
	var a struct{ Path, Content string }
	if parse(args, &a) != nil {
		return ""
	}
	old, _ := os.ReadFile(resolve(c, a.Path))
	diff, _, _ := unifiedDiff(a.Path, string(old), a.Content)
	return diff
}

func (writeTool) Run(c Context, args json.RawMessage) (Result, error) {
	var a struct{ Path, Content string }
	if err := parse(args, &a); err != nil {
		return Result{}, err
	}
	full := resolve(c, a.Path)
	old, rerr := os.ReadFile(full)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return Result{}, err
	}
	if err := os.WriteFile(full, []byte(a.Content), 0o644); err != nil {
		return Result{}, err
	}
	diff, add, del := unifiedDiff(a.Path, string(old), a.Content)
	verb := "Wrote"
	if rerr != nil {
		verb = "Created"
	}
	return Result{
		Output: fmt.Sprintf("%s file successfully: %s", verb, a.Path),
		Title:  fmt.Sprintf("%s +%d -%d", a.Path, add, del),
		Diff:   diff,
	}, nil
}
