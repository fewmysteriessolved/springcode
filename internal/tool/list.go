package tool

import (
	"encoding/json"
	"strings"

	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/provider"
)

type listTool struct{}

func (listTool) Name() string          { return "list" }
func (listTool) Def() provider.ToolDef { return def("list") }

type listArgs struct{ Path string }

func (listTool) Requests(c Context, args json.RawMessage) ([]permission.Request, error) {
	var a listArgs
	if err := parse(args, &a); err != nil {
		return nil, err
	}
	pl := locate(c.Dir, a.Path)
	list := permission.Request{Action: "list", Resources: []string{c.Project.Resource(pl.abs)}}
	return pathRequests(c, pl, append([]permission.Request{list}, fileRequests(c, pl, "read", true)...)...), nil
}

func (listTool) Run(c Context, args json.RawMessage) (Result, error) {
	var a listArgs
	if err := parse(args, &a); err != nil {
		return Result{}, err
	}
	es, err := dirEntries(resolve(c, a.Path))
	if err != nil {
		return Result{}, err
	}
	return Result{Output: Cap(strings.Join(es, "\n")), Title: a.Path}, nil
}
