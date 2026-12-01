package tool

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/provider"
)

type grepTool struct{}

func (grepTool) Name() string          { return "grep" }
func (grepTool) Def() provider.ToolDef { return def("grep") }

type grepArgs struct {
	Pattern, Path, Include string
	Literal                bool
	CaseSensitive          *bool
	Limit                  int
}

func parseGrep(args json.RawMessage) (a grepArgs, err error) {
	if err = parse(args, &a); err == nil && a.Pattern == "" {
		err = fmt.Errorf("pattern must not be empty")
	}
	return a, err
}

func (grepTool) Requests(c Context, args json.RawMessage) ([]permission.Request, error) {
	a, err := parseGrep(args)
	if err != nil {
		return nil, err
	}
	pl := locate(c.Dir, a.Path)
	// Of a file it prints the content, as read does.
	reqs := fileRequests(c, pl, "read", !fileExists(pl.abs))
	reqs = append(reqs, permission.Request{Action: "grep", Resources: []string{a.Pattern}})
	return pathRequests(c, pl, reqs...), nil
}

const maxMatchLine = 500

func (grepTool) Run(c Context, args json.RawMessage) (Result, error) {
	a, err := parseGrep(args)
	if err != nil {
		return Result{}, err
	}
	if a.Limit <= 0 {
		a.Limit = defaultSearchLimit
	}
	expr := a.Pattern
	if a.Literal {
		expr = regexp.QuoteMeta(expr)
	}
	if a.CaseSensitive != nil && !*a.CaseSensitive {
		expr = "(?i)" + expr
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return Result{}, fmt.Errorf("invalid pattern: %w", err)
	}
	root := resolve(c, a.Path)
	st, err := os.Stat(root)
	if err != nil {
		return Result{}, fmt.Errorf("Path not found: %s", a.Path)
	}
	base := root
	if !st.IsDir() {
		base = filepath.Dir(root)
	}
	var out []string
	truncated := false
	search := func(p string) bool { // reports whether to stop
		rel, _ := filepath.Rel(c.Dir, p)
		if strings.HasPrefix(rel, "..") {
			rel = p
		}
		b, err := os.ReadFile(p)
		if err != nil || isBinary(b) {
			return false
		}
		for i, line := range strings.Split(string(b), "\n") {
			if !re.MatchString(line) {
				continue
			}
			if len(out) >= a.Limit {
				truncated = true
				return true
			}
			line = strings.TrimSuffix(line, "\r")
			if len(line) > maxMatchLine {
				line = line[:maxMatchLine] + "..."
			}
			out = append(out, fmt.Sprintf("%s:%d: %s", filepath.ToSlash(rel), i+1, line))
		}
		return false
	}
	if !st.IsDir() {
		search(root)
	} else {
		err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if c.Ctx != nil && c.Ctx.Err() != nil {
				return c.Ctx.Err()
			}
			if d.IsDir() {
				if d.Name() == ".git" || d.Name() == "node_modules" {
					return filepath.SkipDir
				}
				return nil
			}
			if a.Include != "" {
				rel, _ := filepath.Rel(base, p)
				if !globMatch(a.Include, filepath.ToSlash(rel)) {
					return nil
				}
			}
			if search(p) {
				return filepath.SkipAll
			}
			return nil
		})
		if err != nil {
			return Result{}, err
		}
	}
	res := strings.Join(out, "\n")
	if truncated {
		res += fmt.Sprintf("\n[results limited to %d matches]", a.Limit)
	}
	return Result{Output: Cap(res), Title: fmt.Sprintf("%s (%d matches)", a.Pattern, len(out))}, nil
}
