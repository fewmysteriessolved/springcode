package tool

import (
	"encoding/json"
	"strings"

	"github.com/fewmysteriessolved/springcode/internal/provider"
)

type listTool struct{}

func (listTool) Name() string          { return "list" }
func (listTool) Def() provider.ToolDef { return def("list") }
func (listTool) Permission(args json.RawMessage) (string, string) {
	p := pathOf(args)
	if p == "" {
		p = "."
	}
	return "list", p
}

func (listTool) Run(c Context, args json.RawMessage) (Result, error) {
	var a struct{ Path string }
	if err := parse(args, &a); err != nil {
		return Result{}, err
	}
	es, err := dirEntries(resolve(c, a.Path))
	if err != nil {
		return Result{}, err
	}
	return Result{Output: Cap(strings.Join(es, "\n")), Title: a.Path}, nil
}
