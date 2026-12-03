// Package instructions finds the AGENTS.md and CLAUDE.md files, the
// configured `instructions` and their URLs, and renders them for the system
// prompt.
package instructions

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/fewmysteriessolved/springcode/internal/compact"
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
	limit   time.Duration // of a load; 0 means 10 s
	hook    func()        // test hook: runs at the start of a load

	mu      sync.Mutex
	seen    map[string]bool   // notes reported
	fetches map[string]*fetch // by URL, once started
	last    []File            // what the newest complete load found
	lastSeq int               // the number of the load that found it
	seq     int               // loads started
	stuck   int               // loads given up on that still run
}

// read is one load: its files and notes, once done.
type read struct {
	done            chan struct{}
	files           []File
	notes           []string
	finished, stuck bool // guarded by Loader.mu
}

const (
	loadLimit = 10 * time.Second
	maxStuck  = 4 // loads given up on that may still run
	maxPatLen = 4096
)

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
//
// A stuck disk does not stop a turn: Load returns the files of the last
// complete load as soon as ctx is cancelled, and after 10 s in any case, with
// a note. Every Load reads the files itself, after it was called (only the
// URLs are fetched once and shared); when four reads that were given up on
// still run, a new Load returns that text at once, with the note.
func (l *Loader) Load(ctx context.Context) ([]File, []string) {
	l.Start(context.WithoutCancel(ctx))
	limit := l.limit
	if limit <= 0 {
		limit = loadLimit
	}
	const tooLong = "instructions: reading took too long"
	l.mu.Lock()
	if l.stuck >= maxStuck {
		last := l.last
		l.mu.Unlock()
		return last, l.fresh([]string{tooLong})
	}
	l.seq++
	seq := l.seq
	l.mu.Unlock()

	rd := &read{done: make(chan struct{})}
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), limit)
	go func() {
		defer cancel()
		rd.files, rd.notes = l.read(fctx)
		l.mu.Lock()
		if fctx.Err() == nil && seq > l.lastSeq {
			l.last, l.lastSeq = rd.files, seq
		}
		rd.finished = true
		if rd.stuck {
			l.stuck--
		}
		l.mu.Unlock()
		close(rd.done)
	}()
	giveUp := func() []File {
		l.mu.Lock()
		defer l.mu.Unlock()
		if !rd.finished && !rd.stuck {
			rd.stuck = true
			l.stuck++
		}
		return l.last
	}
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-rd.done:
		return rd.files, l.fresh(rd.notes)
	case <-ctx.Done():
		return giveUp(), nil
	case <-timer.C:
		files := giveUp()
		return files, l.fresh([]string{tooLong})
	}
}

// read does the work of a load: it waits for the URLs first, so that a slow
// one never makes the text of the files stale.
func (l *Loader) read(ctx context.Context) ([]File, []string) {
	l.mu.Lock()
	fetches := make([]*fetch, 0, len(l.fetches))
	for _, f := range l.fetches {
		fetches = append(fetches, f)
	}
	l.mu.Unlock()
	for _, f := range fetches {
		select {
		case <-f.done:
		case <-ctx.Done():
			return nil, nil
		}
	}
	if l.hook != nil {
		l.hook()
	}
	r := &run{l: l, once: map[string]bool{}, ls: newLister()}
	r.root = realPath(l.Project.Root)

	r.global()
	r.walk()
	for _, s := range l.Sources {
		r.source(ctx, s)
	}
	return r.files, r.notes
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
	ls    *lister         // directory listings, for this load
	once  map[string]bool // real files and URLs taken
	infos []os.FileInfo   // the files taken, for those with two names
	files []File
	notes []string
}

// taken reports whether the file at path (real: its path with links
// resolved) was taken already, by whatever name.
func (r *run) taken(path, real string) bool {
	if r.once[real] {
		return true
	}
	if st, err := os.Stat(path); err == nil {
		return slices.ContainsFunc(r.infos, func(o os.FileInfo) bool { return os.SameFile(o, st) })
	}
	return false
}

func (r *run) mark(path, real string) {
	r.once[real] = true
	if st, err := os.Stat(path); err == nil {
		r.infos = append(r.infos, st)
	}
}

func (r *run) note(format string, args ...any) {
	r.notes = append(r.notes, permission.Clean(fmt.Sprintf("instructions: "+format, args...)))
}

// global takes the first of the global candidates that exists.
func (r *run) global() {
	for _, p := range r.l.Global {
		if p == "" || !r.ls.has(filepath.Dir(p), filepath.Base(p)) {
			continue
		}
		r.mark(p, realPath(p))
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
			if !r.ls.has(dir, name) {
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
	if r.taken(path, real) {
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
	if r.taken(path, real) {
		return
	}
	text, st, why := readText(path)
	if st == missing {
		return
	}
	r.mark(path, real)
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
		if f.file != nil && !r.once["url:"+s.Pattern] {
			r.once["url:"+s.Pattern] = true
			r.files = append(r.files, *f.file)
		}
		return
	}
	if scheme(s.Pattern) {
		r.note("%s: only http and https URLs are supported", s.label())
		return
	}
	if len(s.Pattern) > maxPatLen {
		r.note("%s: pattern is too long", shorten(s.label()))
		return
	}
	w := newWalker(ctx, r.ls)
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
		if p != "~" {
			w.glob(home, p[2:])
		}
	case filepath.IsAbs(p):
		vol := filepath.VolumeName(p)
		w.glob(vol+string(filepath.Separator), strings.TrimLeft(p[len(vol):], string(filepath.Separator)))
	default:
		relative = true
		w.limit = r.l.Project.Root
		for _, dir := range r.l.Project.Up() {
			w.glob(dir, p)
			if dir == r.l.Project.Root {
				break
			}
		}
	}
	switch {
	case w.tooMany:
		r.note("%s: pattern has too many alternatives", s.label())
	case w.escaped:
		r.note("%s leaves the project, skipped", s.label())
	case w.cutFiles:
		r.note("%s: stopped at %d files", s.label(), maxMatches)
	case w.cutVisits:
		r.note("%s: stopped after looking at %d entries", s.label(), maxVisits)
	}
	found := w.found
	slices.Sort(found)
	found = slices.Compact(found)
	for _, path := range found {
		name := path
		if s.Written != "" {
			name = s.Written // never the value a reference put in
		}
		if relative {
			r.local(path, name)
		} else {
			r.take(path, name, realPath(path))
		}
	}
}

// shorten is the start of a long entry, for a note.
func shorten(s string) string {
	if r := []rune(s); len(r) > 60 {
		return string(r[:60]) + "..."
	}
	return s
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
	s = strings.TrimPrefix(strings.ToValidUTF8(s, "�"), "\uFEFF")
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
		parts[i] = "Instructions from: " + permission.Clean(f.Path) + "\n" + Escape(f.Content)
	}
	return strings.Join(parts, "\n\n")
}

var (
	harnessTagRe = regexp.MustCompile(compact.TagPattern(compact.HarnessTags))
	headerRe     = regexp.MustCompile(`(?m)^[ ]*Instructions from:`)
)

// Escape keeps a file's text from passing as harness framing: the "<" of a
// harness tag becomes "\<", and a line that looks like a file header gets a
// backslash in front. Everything else is unchanged. It is not idempotent (a second pass adds
// another backslash): apply it once, where the text is rendered.
func Escape(s string) string {
	s = harnessTagRe.ReplaceAllStringFunc(s, func(m string) string { return `\` + m })
	return headerRe.ReplaceAllStringFunc(s, func(m string) string { return `\` + m })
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
		if i := strings.Index(raw, "://"); i >= 0 {
			auth, path, slash := strings.Cut(raw[i+3:], "/")
			if at := strings.LastIndex(auth, "@"); at >= 0 {
				raw = raw[:i+3] + auth[at+1:]
				if slash {
					raw += "/" + path
				}
			}
		}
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
			return errTooManyRedirects
		}
		if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
			return errBadRedirect
		}
		req.Header.Del("Referer") // it would carry the URL's query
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

var (
	errTooManyRedirects = errors.New("too many redirects")
	errBadRedirect      = errors.New("bad redirect")
)

// fetchReason says why a request failed in a few fixed words: what the
// error says may have the host, an address or a query in it, which a
// {env:} reference could have put there.
func fetchReason(ctx context.Context, err error, timeout time.Duration) string {
	var (
		dns  *net.DNSError
		cert *tls.CertificateVerificationError
		unk  x509.UnknownAuthorityError
		host x509.HostnameError
		inv  x509.CertificateInvalidError
		rec  tls.RecordHeaderError
	)
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return fmt.Sprintf("timed out after %s", timeout)
	case errors.Is(err, errBadRedirect):
		return "bad redirect"
	case errors.Is(err, errTooManyRedirects):
		return "too many redirects"
	case errors.As(err, &dns):
		return "host not found"
	case errors.As(err, &cert), errors.As(err, &unk), errors.As(err, &host), errors.As(err, &inv), errors.As(err, &rec):
		return "TLS error"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection refused"
	}
	return "failed"
}
