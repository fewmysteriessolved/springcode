package tool

import (
	"path/filepath"
	"strings"
)

// diagnose asks the post-write hook about a file the call has written and
// returns the text to append to the result, or "".
func diagnose(c Context, abs, display string) string {
	if c.PostWrite == nil {
		return ""
	}
	ctx := c.Ctx
	if ctx == nil {
		return ""
	}
	return c.PostWrite(ctx, abs, display)
}

// withDiagnostics appends the hook's answer for each file to the output.
func withDiagnostics(c Context, res Result, files ...string) Result {
	var blocks []string
	for _, abs := range files {
		display := abs
		if rel, err := filepath.Rel(c.Dir, abs); err == nil && !strings.HasPrefix(rel, "..") {
			display = filepath.ToSlash(rel)
		}
		if b := diagnose(c, abs, display); b != "" {
			blocks = append(blocks, b)
		}
	}
	if len(blocks) > 0 {
		res.Output += "\n" + strings.Join(blocks, "\n")
	}
	return res
}
