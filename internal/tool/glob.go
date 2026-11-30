package tool

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"

	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/provider"
)

const defaultSearchLimit = 100

type globTool struct{}

func (globTool) Name() string          { return "glob" }
func (globTool) Def() provider.ToolDef { return def("glob") }

type globArgs struct {
	Pattern, Path string
	Limit         int
}

func (globTool) Requests(c Context, args json.RawMessage) ([]permission.Request, error) {
	var a globArgs
	if err := parse(args, &a); err != nil {
		return nil, err
	}
	return external([]string{outside(c, c.Dir, a.Path)}, permission.Request{Action: "glob", Resources: []string{cmp.Or(a.Pattern, "*")}}), nil
}

func (globTool) Run(c Context, args json.RawMessage) (Result, error) {
	var a globArgs
	if err := parse(args, &a); err != nil {
		return Result{}, err
	}
	if a.Limit <= 0 {
		a.Limit = defaultSearchLimit
	}
	root := resolve(c, a.Path)
	var found []string
	truncated := false
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if c.Ctx != nil && c.Ctx.Err() != nil {
			return c.Ctx.Err()
		}
		if p == root {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if globMatch(a.Pattern, rel) {
			if len(found) >= a.Limit {
				truncated = true
				return filepath.SkipAll
			}
			found = append(found, rel)
		}
		return nil
	})
	if err != nil {
		return Result{}, err
	}
	sort.Strings(found)
	out := strings.Join(found, "\n")
	if truncated {
		out += fmt.Sprintf("\n[results limited to %d files]", a.Limit)
	}
	return Result{Output: Cap(out), Title: fmt.Sprintf("%s (%d files)", a.Pattern, len(found))}, nil
}
