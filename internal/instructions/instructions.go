// Package instructions finds the AGENTS.md and CLAUDE.md files, the
// configured `instructions` and their URLs, and renders them for the system
// prompt.
package instructions

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/project"
)

const (
	maxFile      = 1 << 20 // the most a file or a URL's text may be
	urlTimeout   = 5 * time.Second
	maxRedirects = 5
)

// File is one instruction file and its text. Path is where it was found, or
// a URL without its query.
type File struct{ Path, Content string }

// Source is one entry of the `instructions` setting: a path, a glob or a URL.
type Source struct {
	Pattern string // as used: after {file:} and {env:} are put in
	Dir     string // the folder of the config file the entry is from
	// Written is the entry as written when Pattern came from a {file:} or
	// {env:} reference; notes name it instead of the value.
	Written string
}

// label is what notes call s.
func (s Source) label() string {
	if s.Written != "" {
		return s.Written
	}
	if isURL(s.Pattern) {
		return display(s.Pattern)
	}
	return s.Pattern
}

// Loader finds the instruction files. Its methods are safe for concurrent
// use.
type Loader struct {
	// Global are the candidates for the global file, best first: the first
	// that exists is used.
	Global  []string
	Project project.Project
	// Sources are the configured entries, in order.
	Sources []Source

	timeout time.Duration // of a URL; 0 means 5 s

	mu      sync.Mutex
	seen    map[string]bool   // notes reported
	fetches map[string]*fetch // by URL, once started
}

// fetch is one URL being read.
type fetch struct {
	done chan struct{}
	file *File
	note string
}

// Start fetches the URLs of the sources in the background, each within 5 s.
// A second call does nothing. It returns at once.
func (l *Loader) Start(ctx context.Context) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fetches != nil {
		return
	}
	l.fetches = map[string]*fetch{}
	timeout := l.timeout
	if timeout <= 0 {
		timeout = urlTimeout
	}
	for _, s := range l.Sources {
		if !isURL(s.Pattern) || l.fetches[s.Pattern] != nil {
			continue
		}
		f := &fetch{done: make(chan struct{})}
		l.fetches[s.Pattern] = f
		go func() {
			defer close(f.done)
			f.file, f.note = get(ctx, s, timeout)
		}()
	}
}

// Load reads the files now: the global file, those of the project from the
// working folder up to its root, nearest first, then the configured ones in
// order, each real file once. It waits for the URLs, which are fetched
// first if Start has not been called. Notes say what was skipped, each only
// the first time.
func (l *Loader) Load(ctx context.Context) ([]File, []string) {
	l.Start(context.WithoutCancel(ctx))
	r := &run{l: l, once: map[string]bool{}}
	r.root = realPath(l.Project.Root)

	r.global()
	r.walk()
	for _, s := range l.Sources {
		r.source(ctx, s)
	}
	return r.files, l.fresh(r.notes)
}

// fresh is the notes not yet reported.
func (l *Loader) fresh(notes []string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.seen == nil {
		l.seen = map[string]bool{}
	}
	var out []string
	for _, n := range notes {
		if !l.seen[n] {
			l.seen[n] = true
			out = append(out, n)
		}
	}
	return out
}

// run is one Load.
type run struct {
	l     *Loader
	root  string          // the project root, links resolved
	once  map[string]bool // real files taken
	files []File
	notes []string
}

func (r *run) note(format string, args ...any) {
	r.notes = append(r.notes, permission.Clean(fmt.Sprintf("instructions: "+format, args...)))
}

// global takes the first of the global candidates that exists.
func (r *run) global() {
	for _, p := range r.l.Global {
		if p == "" || !hasEntry(filepath.Dir(p), filepath.Base(p)) {
			continue
		}
		real := realPath(p)
		r.once[real] = true
		if text, st, why := readText(p); st != missing {
			r.add(p, text, st, why, p)
			return
		}
	}
}

// walk takes the project's files, nearest first.
func (r *run) walk() {
	for _, dir := range r.l.Project.Up() {
		for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
			if !hasEntry(dir, name) {
				continue
			}
			r.local(filepath.Join(dir, name), filepath.Join(dir, name))
			break // a folder's CLAUDE.md is read only without an AGENTS.md
		}
		if dir == r.l.Project.Root {
			break
		}
	}
}

// local takes a file of the project: not one that is a link to outside it.
func (r *run) local(path, name string) {
	real := realPath(path)
	if r.once[real] {
		return
	}
	if _, err := os.Stat(path); err == nil && !within(r.root, real) {
		r.once[real] = true
		r.note("%s is a link to outside the project, skipped", name)
		return
	}
	r.take(path, name, real)
}

// take reads path, if no file with the real path was taken.
func (r *run) take(path, name, real string) {
	if r.once[real] {
		return
	}
	text, st, why := readText(path)
	if st == missing {
		return
	}
	r.once[real] = true
	r.add(path, text, st, why, name)
}

func (r *run) add(path, text string, st state, why, name string) {
	switch st {
	case failed:
		r.note("%s: %s", name, why)
	case ok:
		r.files = append(r.files, File{Path: path, Content: text})
	}
}

// source takes the files of one configured entry.
func (r *run) source(ctx context.Context, s Source) {
	if isURL(s.Pattern) {
		r.l.mu.Lock()
		f := r.l.fetches[s.Pattern]
		r.l.mu.Unlock()
		select {
		case <-f.done:
		case <-ctx.Done():
			return
		}
		if f.note != "" {
			r.note("%s: %s", s.label(), f.note)
		}
		if f.file != nil && !r.once[f.file.Path] {
			r.once[f.file.Path] = true
			r.files = append(r.files, *f.file)
		}
		return
	}
	if scheme(s.Pattern) {
		r.note("%s: only http and https URLs are supported", s.label())
		return
	}
	w := &walker{}
	var found []string
	relative := false
	switch p := s.Pattern; {
	case p == "":
		return
	case p == "~" || strings.HasPrefix(p, "~/"):
		home, err := os.UserHomeDir()
		if err != nil {
			r.note("%s: no home folder", s.label())
			return
		}
		found = w.glob(filepath.Join(home, p[1:]))
	case filepath.IsAbs(p):
		found = w.glob(p)
	default:
		relative = true
		for _, dir := range r.l.Project.Up() {
			found = append(found, w.glob(filepath.Join(dir, p))...)
			if dir == r.l.Project.Root {
				break
			}
		}
	}
	switch {
	case w.cutFiles:
		r.note("%s: stopped at %d files", s.label(), maxMatches)
	case w.cutVisits:
		r.note("%s: stopped after looking at %d entries", s.label(), maxVisits)
	}
	slices.Sort(found)
	found = slices.Compact(found)
	for _, path := range found {
		name := path
		if s.Written != "" {
			name = s.Written // never the value a reference put in
		}
		if !relative {
			r.take(path, name, realPath(path))
			continue
		}
		if !within(r.l.Project.Root, path) {
			r.note("%s leaves the project, skipped", s.label())
			continue
		}
		r.local(path, name)
	}
}

// within reports whether p is dir or in it.
func within(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// realPath is p with its links resolved; as given when that fails.
func realPath(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

// hasEntry reports whether dir has an entry named exactly name: on a disk
// that ignores case, agents.md is not AGENTS.md.
func hasEntry(dir, name string) bool {
	d, err := os.Open(dir)
	if err != nil {
		return false
	}
	defer d.Close()
	for {
		names, err := d.Readdirnames(256)
		if slices.Contains(names, name) {
			return true
		}
		if err != nil {
			return false
		}
	}
}

type state int

const (
	missing state = iota // nothing there
	blank                // nothing in it
	failed               // why says what
	ok
)

// readText reads the file at path: a regular file (a link is followed) of
// at most 1 MB, cleaned of what the terminal or the model should not get.
func readText(path string) (text string, st state, why string) {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", missing, ""
		}
		return "", failed, reason(err)
	}
	switch {
	case !info.Mode().IsRegular():
		return "", failed, "not a regular file"
	case info.Size() > maxFile:
		return "", failed, "too large (over 1 MB)"
	}
	f, err := os.Open(path)
	if err != nil {
		return "", failed, reason(err)
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	switch {
	case err != nil:
		return "", failed, reason(err)
	case len(b) > maxFile:
		return "", failed, "too large (over 1 MB)"
	}
	if text = clean(string(b)); text == "" {
		return "", blank, ""
	}
	return text, ok, ""
}

func reason(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		err = pe.Err
	}
	return "cannot read: " + err.Error()
}

// clean is s with invalid UTF-8 replaced, control characters other than
// newline and tab dropped, and the blank space around it trimmed.
func clean(s string) string {
	s = strings.ToValidUTF8(s, "�")
	s = strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	return strings.TrimRight(strings.TrimLeft(s, "\n"), " \t\n")
}

// Render is the files as the system prompt has them: each as
// "Instructions from: <path>", a line and its text, with a blank line
// between files.
func Render(files []File) string {
	parts := make([]string, len(files))
	for i, f := range files {
		parts[i] = "Instructions from: " + f.Path + "\n" + f.Content
	}
	return strings.Join(parts, "\n\n")
}

// isURL reports whether s is an http or https URL.
func isURL(s string) bool {
	s = strings.ToLower(s)
	return strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://")
}

// scheme reports whether s starts with a URL scheme that is not http.
func scheme(s string) bool {
	i := strings.Index(s, "://")
	if i <= 0 {
		return false
	}
	for _, r := range s[:i] {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '+' || r == '-' || r == '.') {
			return false
		}
	}
	return true
}

// display is u without its query, fragment and credentials.
func display(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		raw, _, _ = strings.Cut(raw, "?")
		raw, _, _ = strings.Cut(raw, "#")
		return raw
	}
	u.RawQuery, u.ForceQuery, u.Fragment, u.RawFragment, u.User = "", false, "", "", nil
	return u.String()
}

// get fetches one URL: a plain GET with no headers of ours, within timeout.
func get(ctx context.Context, s Source, timeout time.Duration) (*File, string) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.Pattern, nil)
	if err != nil {
		return nil, "not a valid URL"
	}
	client := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > maxRedirects {
			return fmt.Errorf("stopped after %d redirects", maxRedirects)
		}
		if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
			return errors.New("redirected to something other than http or https")
		}
		return nil
	}}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fetchReason(ctx, err, timeout)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Sprintf("HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxFile+1))
	switch {
	case err != nil:
		return nil, fetchReason(ctx, err, timeout)
	case len(b) > maxFile:
		return nil, "too large (over 1 MB)"
	case slices.Contains(b, 0):
		return nil, "not text"
	}
	text := clean(string(b))
	if text == "" {
		return nil, ""
	}
	return &File{Path: display(s.Pattern), Content: text}, ""
}

// fetchReason says why a request failed, never with the URL's query.
func fetchReason(ctx context.Context, err error, timeout time.Duration) string {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Sprintf("timed out after %s", timeout)
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return err.Error()
}
