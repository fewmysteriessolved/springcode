package tool

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"

	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/provider"
)

type patchTool struct{}

// NewPatch returns the apply_patch tool. Which requests it is sent in is
// decided per model by the agent (see agent/policy.go): it replaces edit and
// write for the models that are trained on this patch format.
func NewPatch() Tool { return patchTool{} }

func (patchTool) Name() string          { return "apply_patch" }
func (patchTool) Def() provider.ToolDef { return def("apply_patch") }

type patchIn struct{ PatchText string }

func (patchTool) Requests(c Context, args json.RawMessage) ([]permission.Request, error) {
	var a patchIn
	if err := parse(args, &a); err != nil {
		return nil, err
	}
	hunks, err := parsePatch(a.PatchText)
	if err != nil {
		return nil, err
	}
	var reqs []permission.Request
	add := func(p string) {
		for _, r := range editRequests(c, p) {
			if !slices.ContainsFunc(reqs, func(have permission.Request) bool { return reflect.DeepEqual(have, r) }) {
				reqs = append(reqs, r)
			}
		}
	}
	for _, h := range hunks {
		add(h.path)
		if h.move != "" {
			add(h.move)
		}
	}
	return reqs, nil
}

// patchOp is one file operation checked against the files as they are.
type patchOp struct {
	h        patchHunk
	abs      string // the file
	moveAbs  string // where it goes, "" for none
	before   string // content, line ends as \n, no BOM
	after    string
	disk     []byte      // what to write
	mode     os.FileMode // of the file an update or move starts from
	diffName string
}

// planPatch checks the whole patch against the files without writing.
func planPatch(c Context, text string) ([]patchOp, error) {
	hunks, err := parsePatch(text)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	claim := func(h patchHunk, abs, written string) error {
		if seen[abs] {
			return fmt.Errorf("patch verification failed: line %d: %s is named more than once in the patch", h.line, written)
		}
		seen[abs] = true
		return nil
	}
	var ops []patchOp
	for _, h := range hunks {
		op := patchOp{h: h, abs: resolve(c, h.path), diffName: h.path}
		if err := claim(h, op.abs, h.path); err != nil {
			return nil, err
		}
		if h.move != "" {
			if m := resolve(c, h.move); m != op.abs {
				op.moveAbs, op.diffName = m, h.move
				if err := claim(h, m, h.move); err != nil {
					return nil, err
				}
				if _, err := os.Lstat(m); err == nil {
					return nil, fmt.Errorf("patch verification failed: line %d: cannot move to %s: it already exists", h.line, h.move)
				}
			}
		}
		switch h.kind {
		case 'A':
			if _, err := os.Lstat(op.abs); err == nil {
				return nil, fmt.Errorf("patch verification failed: line %d: cannot add %s: it already exists", h.line, h.path)
			}
			op.after = strings.Join(h.add, "\n") + "\n"
			op.disk = []byte(op.after)
		case 'D', 'U':
			raw, err := os.ReadFile(op.abs)
			if err != nil {
				if os.IsNotExist(err) {
					return nil, fmt.Errorf("patch verification failed: line %d: file not found: %s", h.line, h.path)
				}
				return nil, fmt.Errorf("patch verification failed: line %d: %s: %w", h.line, h.path, err)
			}
			op.mode = 0o644
			if st, err := os.Stat(op.abs); err == nil {
				op.mode = st.Mode().Perm()
			}
			src := string(raw)
			bom := strings.HasPrefix(src, "\ufeff")
			src = strings.TrimPrefix(src, "\ufeff")
			crlf := strings.Contains(src, "\r\n")
			if crlf {
				src = strings.ReplaceAll(src, "\r\n", "\n")
			}
			op.before = src
			if h.kind == 'U' {
				if op.after, err = applyChunks(h, src); err != nil {
					return nil, err
				}
				disk := op.after
				if crlf {
					disk = strings.ReplaceAll(disk, "\n", "\r\n")
				}
				if bom {
					disk = "\ufeff" + disk
				}
				op.disk = []byte(disk)
			}
		}
		ops = append(ops, op)
	}
	return ops, nil
}

// placement is where one change block goes: old lines at lines[at:at+n].
type placement struct {
	at, n int
	chunk patchChunk
}

// applyChunks applies the change blocks of an update to text.
func applyChunks(h patchHunk, text string) (string, error) {
	trailing := strings.HasSuffix(text, "\n")
	var lines []string
	if text != "" {
		lines = strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	}
	var places []placement
	for _, ch := range h.chunks {
		at, err := locateChunk(h, lines, ch)
		if err != nil {
			return "", err
		}
		places = append(places, placement{at: at, n: len(ch.old), chunk: ch})
	}
	sort.SliceStable(places, func(i, j int) bool { return places[i].at < places[j].at })
	var out []string
	pos := 0
	for _, p := range places {
		if p.at < pos {
			return "", fmt.Errorf("patch verification failed: %s: the block at line %d overlaps another block", h.path, p.chunk.line)
		}
		out = append(out, lines[pos:p.at]...)
		out = append(out, p.chunk.replacement(lines[p.at:p.at+p.n])...)
		pos = p.at + p.n
	}
	out = append(out, lines[pos:]...)
	res := strings.Join(out, "\n")
	if len(out) > 0 && (trailing || text == "") {
		res += "\n"
	}
	return res, nil
}

// replacement is the lines that take the place of the block's old lines,
// which the file has as have. Context lines keep the file's text, so a match
// that ignored trailing whitespace does not change it.
func (ch patchChunk) replacement(have []string) []string {
	var out []string
	i, j := 0, 0 // in old, in new
	for _, k := range ch.kinds {
		switch k {
		case ' ':
			out = append(out, have[i])
			i, j = i+1, j+1
		case '-':
			i++
		default:
			out = append(out, ch.new[j])
			j++
		}
	}
	return out
}

// locateChunk is the one place in lines the block's old lines are at.
func locateChunk(h patchHunk, lines []string, ch patchChunk) (int, error) {
	fail := func(format string, a ...any) (int, error) {
		return 0, fmt.Errorf("patch verification failed: %s: the block at line %d of the patch %s", h.path, ch.line, fmt.Sprintf(format, a...))
	}
	var ctxAt []int
	if ch.ctx != "" {
		for i, l := range lines {
			if strings.TrimSpace(l) == strings.TrimSpace(ch.ctx) {
				ctxAt = append(ctxAt, i)
			}
		}
		if len(ctxAt) == 0 {
			return fail("names the context line %q, which is not in the file", ch.ctx)
		}
	}
	if len(ch.old) == 0 { // only added lines: after the context line, else at the end
		switch {
		case ch.ctx == "":
			return len(lines), nil
		case len(ctxAt) > 1:
			return fail("names the context line %q, which is in %d places", ch.ctx, len(ctxAt))
		}
		return ctxAt[0] + 1, nil
	}
	cands := matchLines(lines, ch.old, func(a, b string) bool { return a == b }, ch, ctxAt)
	if len(cands) == 0 {
		cands = matchLines(lines, ch.old, func(a, b string) bool {
			return strings.TrimRight(a, " \t\r") == strings.TrimRight(b, " \t\r")
		}, ch, ctxAt)
	}
	switch len(cands) {
	case 0:
		return fail("matches nowhere in the file. The context and - lines must match the file exactly")
	case 1:
		return cands[0], nil
	}
	return fail("matches %d places in the file. Add context lines or an @@ line to make it unique", len(cands))
}

// matchLines lists where old occurs in lines, after the context line when
// there is one and at the end of the file when the block says so.
func matchLines(lines, old []string, eq func(a, b string) bool, ch patchChunk, ctxAt []int) []int {
	var out []int
	for p := 0; p+len(old) <= len(lines); p++ {
		ok := true
		for i := range old {
			if !eq(lines[p+i], old[i]) {
				ok = false
				break
			}
		}
		if !ok || (ch.eof && p+len(old) != len(lines)) {
			continue
		}
		if ch.ctx != "" && !slices.ContainsFunc(ctxAt, func(k int) bool { return k < p }) {
			continue
		}
		out = append(out, p)
	}
	return out
}

func (o patchOp) diff() (string, int, int) {
	return unifiedDiff(o.diffName, o.before, o.after)
}

func (patchTool) Preview(c Context, args json.RawMessage) string {
	var a patchIn
	if parse(args, &a) != nil {
		return ""
	}
	ops, err := planPatch(c, a.PatchText)
	if err != nil {
		return ""
	}
	diff, _, _ := patchDiff(ops)
	return diff
}

// patchDiff joins the diffs of all files.
func patchDiff(ops []patchOp) (diff string, added, removed int) {
	var parts []string
	for _, o := range ops {
		d, a, r := o.diff()
		added, removed = added+a, removed+r
		if d != "" {
			parts = append(parts, d)
		}
	}
	return strings.Join(parts, "\n"), added, removed
}

func (patchTool) Run(c Context, args json.RawMessage) (Result, error) {
	var a patchIn
	if err := parse(args, &a); err != nil {
		return Result{}, err
	}
	if strings.TrimSpace(a.PatchText) == "" {
		return Result{}, errors.New("patch rejected: empty patch")
	}
	ops, err := planPatch(c, a.PatchText)
	if err != nil {
		return Result{}, err
	}
	var done, files, lines []string
	for _, o := range ops {
		if err := o.write(); err != nil {
			msg := err.Error()
			if len(done) > 0 {
				msg += ". Completed before failure: " + strings.Join(done, ", ")
			}
			return Result{}, errors.New(msg)
		}
		done = append(done, o.h.path)
		switch {
		case o.h.kind == 'A':
			lines, files = append(lines, "A "+o.h.path), append(files, o.abs)
		case o.h.kind == 'D':
			lines = append(lines, "D "+o.h.path)
		case o.moveAbs != "":
			lines, files = append(lines, "R "+o.h.path+" -> "+o.h.move), append(files, o.moveAbs)
		default:
			lines, files = append(lines, "M "+o.h.path), append(files, o.abs)
		}
	}
	diff, add, del := patchDiff(ops)
	noun := "files"
	if len(ops) == 1 {
		noun = "file"
	}
	return withDiagnostics(c, Result{
		Output: strings.Join(lines, "\n"),
		Title:  fmt.Sprintf("%d %s +%d -%d", len(ops), noun, add, del),
		Diff:   diff,
		Files:  files,
	}, files...), nil
}

// write does the operation.
func (o patchOp) write() error {
	put := func(abs string) error {
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if o.h.kind == 'U' {
			mode = o.mode // a moved file keeps its mode
		}
		return os.WriteFile(abs, o.disk, mode)
	}
	switch {
	case o.h.kind == 'D':
		return os.Remove(o.abs)
	case o.moveAbs != "":
		if err := put(o.moveAbs); err != nil {
			return err
		}
		return os.Remove(o.abs)
	}
	return put(o.abs)
}
