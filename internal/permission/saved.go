package permission

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

// Saved is a project's "always" answers, kept in a file that every springcode
// process in the project shares. It is safe for concurrent use.
type Saved struct {
	path string

	mu    sync.RWMutex
	rules []Rule // the file's, as last read or written
}

// openWait is how long opening waits for another process's lock.
var openWait = 2 * time.Second

// changeWait is the same for a change, which runs on the UI goroutine.
const changeWait = 250 * time.Millisecond

const lockPause = 5 * time.Millisecond

// OpenSaved reads the answers of the project at root. With an error there may
// be fewer than the file has, or none, but the Saved is never nil: later
// changes try again.
func OpenSaved(dataDir, root string) (*Saved, error) {
	sum := sha1.Sum([]byte(root))
	s := &Saved{path: filepath.Join(dataDir, "permissions", hex.EncodeToString(sum[:])[:12]+".json")}
	unlock, err := s.lock(openWait)
	if err != nil {
		return s, fmt.Errorf("saved always answers are not available: %w", err)
	}
	defer unlock()
	entries, err := s.read()
	if err != nil {
		return s, err
	}
	var ignored []string
	for _, e := range entries {
		if e.err != nil {
			ignored = append(ignored, e.String())
		}
	}
	s.set(entries)
	if len(ignored) > 0 {
		return s, fmt.Errorf("%s: ignored saved answers: %s", s.path, strings.Join(ignored, ", "))
	}
	return s, nil
}

// Rules are the answers, oldest first.
func (s *Saved) Rules() []Rule {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.rules)
}

// Add saves rules that aren't there yet, all or, on an error, none.
func (s *Saved) Add(rules []Rule) error {
	for _, r := range rules {
		if err := savable(r); err != nil {
			return err
		}
	}
	return s.change(func(entries []entry) ([]entry, error) {
		for _, r := range rules {
			if slices.ContainsFunc(entries, func(e entry) bool { return e.is(r) }) {
				continue
			}
			e := entry{rule: r}
			var err error
			if e.raw, err = json.Marshal(savedRule{Action: r.Action, Resource: r.Resource, Effect: r.Effect}); err != nil {
				return nil, err
			}
			entries = append(entries, e)
		}
		return entries, nil
	})
}

// Remove takes r out.
func (s *Saved) Remove(r Rule) error {
	return s.change(func(entries []entry) ([]entry, error) {
		return slices.DeleteFunc(entries, func(e entry) bool { return e.is(r) }), nil
	})
}

// savedRule is a rule in the file.
type savedRule struct {
	Action   string `json:"action"`
	Resource string `json:"resource"`
	Effect   string `json:"effect"`
}

// entry is one element of the file. One with err is not a rule, but it stays
// in the file.
type entry struct {
	raw  json.RawMessage
	rule Rule
	err  error
}

func (e entry) is(r Rule) bool {
	return e.err == nil && e.rule.Action == r.Action && e.rule.Resource == r.Resource
}

func (e entry) String() string {
	if e.rule == (Rule{}) {
		return fmt.Sprintf("%q", e.raw)
	}
	return fmt.Sprintf("%s %q", strings.Trim(fmt.Sprintf("%q", e.rule.Action), `"`), e.rule.Resource)
}

// savable is why r can't be a saved answer: they allow shell commands by their
// first words, and show as what they are.
func savable(r Rule) error {
	first, _, _ := strings.Cut(r.Resource, " ")
	switch {
	case r.Action != "shell" || r.Effect != Allow:
		return fmt.Errorf("%q %q can't be saved: only allowed shell commands are", r.Action, r.Resource)
	case first == "" || strings.ContainsAny(first, "*?"):
		return fmt.Errorf("%q can't be saved: it doesn't start with a command", r.Resource)
	case !utf8.ValidString(r.Resource) || strings.ContainsFunc(r.Resource, func(c rune) bool { return !unicode.IsGraphic(c) }):
		return fmt.Errorf("%q can't be saved: it has control characters", r.Resource)
	}
	return nil
}

func (s *Saved) set(entries []entry) {
	var rules []Rule
	for _, e := range entries {
		if e.err == nil {
			rules = append(rules, e.rule)
		}
	}
	s.mu.Lock()
	s.rules = rules
	s.mu.Unlock()
}

// lock keeps other processes, and other Saved, from changing the file. It
// waits for at most wait.
func (s *Saved) lock(wait time.Duration) (unlock func(), err error) {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(s.path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for end := time.Now().Add(wait); ; time.Sleep(lockPause) {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			// Unlock explicitly: a child forked while the lock is held keeps
			// the open file description (and so the lock) until it execs.
			return func() { syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
		}
		if err != syscall.EWOULDBLOCK && err != syscall.EINTR || time.Until(end) < lockPause {
			f.Close()
			return nil, &fs.PathError{Op: "lock", Path: f.Name(), Err: err}
		}
	}
}

func (s *Saved) read() ([]entry, error) {
	b, err := os.ReadFile(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var raws []json.RawMessage
	if err = json.Unmarshal(b, &raws); err == nil && raws == nil {
		err = errors.New("not a list")
	}
	if err != nil {
		return nil, fmt.Errorf("%s: saved always answers can't be read: %w", s.path, err)
	}
	entries := make([]entry, len(raws))
	for i, raw := range raws {
		var r savedRule
		e := entry{raw: raw}
		if e.err = json.Unmarshal(raw, &r); e.err == nil {
			e.rule = Rule{Action: r.Action, Resource: r.Resource, Effect: r.Effect}
			e.err = savable(e.rule)
		}
		entries[i] = e
	}
	return entries, nil
}

// change edits the file as it is now and writes it in one step.
func (s *Saved) change(edit func([]entry) ([]entry, error)) error {
	unlock, err := s.lock(changeWait)
	if err != nil {
		return err
	}
	defer unlock()
	entries, err := s.read()
	if err != nil {
		return err
	}
	before := len(entries)
	if entries, err = edit(entries); err != nil {
		return err
	}
	if len(entries) != before {
		if err := s.write(entries); err != nil {
			return err
		}
	}
	s.set(entries)
	return nil
}

func (s *Saved) write(entries []entry) error {
	raws := make([]json.RawMessage, len(entries))
	for i, e := range entries {
		raws[i] = e.raw
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(raws); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(s.path), ".saved-*.tmp") // mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // no-op after a successful rename
	if _, err := f.Write(b.Bytes()); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), s.path)
}
