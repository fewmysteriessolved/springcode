package config

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/fewmysteriessolved/springcode/internal/instructions"
	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/project"
)

// doc is one config file that exists.
type doc struct {
	path     string
	spring   bool // a springcode file
	global   bool
	uiOnly   bool     // only its UI keys count, for the config source
	tuiNotes []string // notes about the `tui` and `stall_check` blocks, which /config shows
	data     []byte
	std      []byte // data as plain JSON, every byte at the offset it had in data
	// Set by parse: the file without its bad values, as written (raw) and
	// expanded (tree). The model and a list of skills are not in tree.
	raw, tree map[string]any
	model     *modelValue
	skills    []string
	// instructions are the entries of the `instructions` list.
	instructions []instructions.Source
	notes        []string
}

// discover reads the config files that opts selects for src, lowest priority
// first: the global ones, then those of ProjectDir and every folder above it.
// The notes are about files above the project that can't be read; any other
// such file is an error.
func discover(opts LoadOptions, src string) (docs []*doc, notes []string, err error) {
	if src != SourceSpringcode {
		for _, p := range globalOpencodeFiles(opts.OpencodeGlobal) {
			d := &doc{path: p, global: true}
			if docs, err = readGlobal(docs, d); err != nil {
				return nil, nil, err
			}
		}
	}
	d := &doc{path: opts.SpringGlobal, global: true, spring: true, uiOnly: src == SourceOpencode}
	if docs, err = readGlobal(docs, d); err != nil {
		return nil, nil, err
	}
	globals := slices.Clone(docs)

	proj := project.Find(opts.ProjectDir)
	up := proj.Up()
	inside := slices.Index(up, proj.Root) // the folders up to here
	for _, class := range []struct {
		name   string
		spring bool
	}{{"opencode.json", false}, {".opencode/opencode.json", false}, {"springcode.json", true}} {
		if !class.spring && src == SourceSpringcode {
			continue
		}
		for i := len(up) - 1; i >= 0; i-- {
			for _, ext := range []string{"", "c"} {
				path := filepath.Join(up[i], class.name+ext)
				d := &doc{path: path, spring: class.spring, uiOnly: class.spring && src == SourceOpencode}
				found, err := statFile(path)
				// Only as the same kind of file and for the same keys: else
				// its rules, say, would be lost.
				if found && slices.ContainsFunc(globals, func(g *doc) bool {
					return g.spring == d.spring && g.uiOnly == d.uiOnly && sameFile(g.path, path)
				}) {
					continue
				}
				if found && err == nil {
					d.data, err = os.ReadFile(path)
				}
				switch {
				case err == nil && found:
					docs = append(docs, d)
				case err == nil || errors.Is(err, fs.ErrNotExist):
				case i <= inside:
					return nil, nil, cleanError{err}
				default:
					notes = append(notes, readNote(path, found, err))
				}
			}
		}
	}
	return docs, uniq(notes), nil
}

// globalOpencodeFiles are the global opencode files to read for path: both
// opencode.json and opencode.jsonc of its folder, .json first, as opencode
// does; but only the file itself when $OPENCODE_CONFIG names it.
func globalOpencodeFiles(path string) []string {
	base := filepath.Base(path)
	if path == "" || base != "opencode.json" && base != "opencode.jsonc" || path == os.Getenv("OPENCODE_CONFIG") {
		return []string{path}
	}
	dir := filepath.Dir(path)
	return []string{filepath.Join(dir, "opencode.json"), filepath.Join(dir, "opencode.jsonc")}
}

// readGlobal adds the global file d to docs, if it exists.
func readGlobal(docs []*doc, d *doc) ([]*doc, error) {
	if d.path == "" {
		return docs, nil
	}
	b, err := os.ReadFile(d.path)
	if errors.Is(err, fs.ErrNotExist) {
		return docs, nil
	}
	if err != nil {
		return nil, cleanError{err}
	}
	d.data = b
	return append(docs, d), nil
}

// statFile reports whether there is something at path, and why it can't be
// read as a file.
func statFile(path string) (found bool, err error) {
	st, err := os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
		return false, nil
	case err != nil:
		return false, err
	case !st.Mode().IsRegular():
		return true, &fs.PathError{Op: "read", Path: path, Err: errors.New("not a file")}
	}
	return true, nil
}

// readNote says that path can't be read, or the folder it is in.
func readNote(path string, found bool, err error) string {
	if !found {
		path = filepath.Dir(path)
	}
	var pe *fs.PathError
	if errors.As(err, &pe) {
		err = pe.Err
	}
	return cleanText(fmt.Sprintf("cannot read %s: %v", path, err))
}

// sameFile reports whether a and b lead to one file. The names differ in
// case at most: two hard links are two files.
func sameFile(a, b string) bool {
	sa, errA := os.Stat(a)
	sb, errB := os.Stat(b)
	if errA != nil || errB != nil || !os.SameFile(sa, sb) {
		return false
	}
	ra, errA := realPath(a)
	rb, errB := realPath(b)
	return errA == nil && errB == nil && strings.EqualFold(ra, rb)
}

func realPath(p string) (string, error) {
	p, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(p)
}

// uniq keeps the first of each note.
func uniq(notes []string) []string {
	var out []string
	for _, n := range notes {
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// note adds a note about d. Text from the file can't change the terminal.
func (d *doc) note(format string, args ...any) {
	d.notes = append(d.notes, cleanText(d.path+": "+fmt.Sprintf(format, args...)))
}

// cleanError is an error whose text has no control characters: it names
// files by paths that may have them.
type cleanError struct{ err error }

func (e cleanError) Error() string { return cleanText(e.err.Error()) }
func (e cleanError) Unwrap() error { return e.err }

// cleanText is s with its control characters replaced.
func cleanText(s string) string { return permission.Clean(s) }

// A path in {file:path} may have {env:NAME} in it.
var refs = regexp.MustCompile(`\{env:([^}]*)\}|\{file:((?:\{env:[^}]*\}|[^}])*)\}`)

// expanded is a string after expansion: what could not be put in is left
// empty, and named as written.
type expanded struct {
	text  string
	files []string // paths that can't be read
	vars  []string // environment variables that are not set
}

// expand replaces each {env:NAME} in s with that environment variable and
// each {file:path} with the trimmed text of that file. A path is relative to
// file, the config file s is from, or starts with ~/. What is put in is not
// expanded again.
func expand(file, s string) expanded {
	var e expanded
	e.text = refs.ReplaceAllStringFunc(s, func(ref string) string {
		m := refs.FindStringSubmatch(ref)
		if strings.HasPrefix(ref, "{env:") {
			v, ok := os.LookupEnv(m[1])
			if !ok {
				e.vars = append(e.vars, firstNonEmpty(m[1], ref))
			}
			return v
		}
		if m[2] == "" {
			e.files = append(e.files, ref)
			return ""
		}
		path := expand(file, m[2])
		e.vars = append(e.vars, path.vars...)
		p := expandHome(path.text)
		if !filepath.IsAbs(p) {
			p = filepath.Join(filepath.Dir(file), p)
		}
		b, err := ReadRef(p)
		if err != nil {
			e.files = append(e.files, m[2])
		}
		return strings.TrimSpace(string(b))
	})
	return e
}

// MaxRefSize is the most a {file:} reference reads.
const MaxRefSize = 1 << 20

// ReadRef reads the file of a {file:} reference: a regular file (a link is
// followed) of at most MaxRefSize bytes. A FIFO, a device or a folder is an
// error, and is never opened.
func ReadRef(path string) ([]byte, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	if st.Size() > MaxRefSize {
		return nil, errors.New("file too large")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, MaxRefSize+1))
	if err == nil && len(b) > MaxRefSize {
		err = errors.New("file too large")
	}
	return b, err
}

// Expand expands s as a string of the config file. The error names a file
// that can't be read.
func Expand(file, s string) (string, error) {
	e := expand(file, s)
	if len(e.files) > 0 {
		return "", errors.New("cannot read " + e.files[0])
	}
	return e.text, nil
}

// problem says why e can't be part of a rule, or is "".
func (e expanded) problem() string {
	switch {
	case len(e.files) > 0:
		return "cannot read " + e.files[0]
	case len(e.vars) > 0:
		return e.vars[0] + " is not set"
	}
	return ""
}
