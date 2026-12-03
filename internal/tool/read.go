package tool

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/provider"
)

type readTool struct{}

func (readTool) Name() string          { return "read" }
func (readTool) Def() provider.ToolDef { return def("read") }

type readArgs struct {
	Path          string
	Offset, Limit int
}

func (readTool) Requests(c Context, args json.RawMessage) ([]permission.Request, error) {
	var a readArgs
	if err := parse(args, &a); err != nil {
		return nil, err
	}
	pl := locate(c.Dir, a.Path)
	if c.Jobs != nil && pl.written == "" && c.Jobs.IsLog(pl.abs) {
		// The log of a background job the model started: outside the
		// project, but springcode wrote it for the model to read.
		return fileRequests(c, pl, "read", false), nil
	}
	return pathRequests(c, pl, fileRequests(c, pl, "read", false)...), nil
}

func (readTool) Run(c Context, args json.RawMessage) (Result, error) {
	var a readArgs
	if err := parse(args, &a); err != nil {
		return Result{}, err
	}
	full := resolve(c, a.Path)
	st, err := os.Stat(full)
	if err != nil {
		return Result{}, fmt.Errorf("File not found: %s", a.Path)
	}
	offset, limit := max(a.Offset, 1), a.Limit
	if limit <= 0 || limit > maxLines {
		limit = maxLines
	}
	var all []string
	if st.IsDir() {
		all, err = dirEntries(full)
	} else {
		var b []byte
		if b, err = os.ReadFile(full); err == nil {
			if strings.HasPrefix(http.DetectContentType(b), "image/") {
				im, err := provider.NormalizeImage(b)
				if err != nil {
					return Result{}, fmt.Errorf("read image %s: %w", a.Path, err)
				}
				return Result{Output: "[Image 1]", Title: a.Path, Images: []provider.Image{im}}, nil
			}
			all = splitLines(strings.ReplaceAll(string(b), "\r\n", "\n"))
		}
	}
	if err != nil {
		return Result{}, err
	}
	if offset > len(all) && len(all) > 0 {
		return Result{}, fmt.Errorf("offset %d is beyond the end (%d lines)", offset, len(all))
	}
	end := min(offset-1+limit, len(all))
	var sb strings.Builder
	shown := 0
	for i := offset - 1; i < end; i++ {
		line := all[i] + "\n"
		if !st.IsDir() {
			line = fmt.Sprintf("%d: %s", i+1, line)
		}
		if shown > 0 && sb.Len()+len(line) > maxBytes {
			break
		}
		sb.WriteString(line)
		shown++
	}
	out := Cap(sb.String())
	if next := offset + shown; next <= len(all) {
		out += fmt.Sprintf("\n[%d more lines; continue with offset %d]", len(all)-next+1, next)
	}
	return Result{Output: out, Title: a.Path}, nil
}

// dirEntries lists a directory's entries, directories suffixed with "/".
func dirEntries(dir string) ([]string, error) {
	es, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(es))
	for i, e := range es {
		out[i] = e.Name()
		if e.IsDir() {
			out[i] += "/"
		}
	}
	return out, nil
}
