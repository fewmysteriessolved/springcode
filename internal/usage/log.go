// Package usage keeps an append-only log of the tokens every request used,
// written by a wrapper around the providers. It stores counts, the model
// ref, the project root and the session ID: never prompt text, tool
// arguments, keys or URLs.
package usage

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
	"unicode/utf8"
)

// Entry is one request's usage.
type Entry struct {
	Time    time.Time `json:"t"`
	Model   string    `json:"model"` // provider/key as the user names it
	Project string    `json:"project,omitempty"`
	Session string    `json:"session,omitempty"`
	Kind    string    `json:"kind"` // main, sub, print or compact

	Input     int  `json:"in"`
	Cached    int  `json:"cached,omitempty"`
	Output    int  `json:"out"`
	Reasoning int  `json:"reasoning,omitempty"`
	Estimated bool `json:"est,omitempty"`
}

const (
	maxField = 512
	maxCount = 1e12
)

// Log is the usage file. A nil *Log records nothing.
type Log struct {
	path string

	mu      sync.Mutex
	running int
	idle    chan struct{} // closed when running drops to 0
	onErr   func(error)
	failed  bool
	gaveUp  bool // a Flush timed out: later ones do not wait again
}

// Open returns the log at <dataDir>/usage.jsonl. The file and folder are
// created on the first write.
func Open(dataDir string) *Log {
	return &Log{path: filepath.Join(dataDir, "usage.jsonl")}
}

// OnError sets the function called with the first failure to append from a
// wrapped request; later failures are silent. Set it before use.
func (l *Log) OnError(f func(error)) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.onErr = f
	l.mu.Unlock()
}

// fail reports err once.
func (l *Log) fail(err error) {
	l.mu.Lock()
	f, first := l.onErr, !l.failed
	l.failed = true
	l.mu.Unlock()
	if first && f != nil {
		f(err)
	}
}

// cut shortens s so that its JSON string form takes at most maxField bytes.
func cut(s string) string {
	for len(s) > 0 {
		b, _ := json.Marshal(s)
		if len(b)-2 <= maxField && len(s) <= maxField {
			return s
		}
		n := len(s) - 1
		if len(s) > maxField {
			n = maxField
		}
		for n > 0 && !utf8.RuneStart(s[n]) {
			n--
		}
		s = s[:n]
	}
	return s
}

// Append writes e as one line with a single O_APPEND write.
func (l *Log) Append(e Entry) error {
	if l == nil {
		return nil
	}
	e.Model, e.Project, e.Session = cut(e.Model), cut(e.Project), cut(e.Session)
	e.Kind = cut(e.Kind)
	e.Time = e.Time.UTC()
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	if err := os.MkdirAll(filepath.Dir(l.path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(l.path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(line)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	return werr
}

func (e Entry) valid() bool {
	for _, n := range []int{e.Input, e.Cached, e.Output, e.Reasoning} {
		if n < 0 || int64(n) > maxCount {
			return false
		}
	}
	return true
}

// Read returns the entries at or after from, oldest first. Lines that do
// not parse and lines with negative or absurd counts are skipped. A missing
// file is no entries.
func (l *Log) Read(from time.Time) ([]Entry, error) {
	if l == nil {
		return nil, nil
	}
	f, err := os.Open(l.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 8192)
	var out []Entry
	var line []byte
	var oversized bool
	for {
		part, prefix, err := r.ReadLine()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return out, nil
			}
			return out, err
		}
		if len(line)+len(part) <= 4*4096 {
			line = append(line, part...)
		} else {
			oversized = true
		}
		if prefix {
			continue
		}
		var e Entry
		if oversized {
			line = line[:0]
			oversized = false
			continue
		}
		if len(line) <= 4*4096 && json.Unmarshal(line, &e) == nil && e.valid() && !e.Time.Before(from) {
			out = append(out, e)
		}
		line = line[:0]
	}
}

// start and finish count the recorders that are running.
func (l *Log) start() {
	l.mu.Lock()
	if l.running == 0 {
		l.idle = make(chan struct{})
	}
	l.running++
	l.mu.Unlock()
}

func (l *Log) finish() {
	l.mu.Lock()
	l.running--
	if l.running == 0 {
		close(l.idle)
		l.gaveUp = false
	}
	l.mu.Unlock()
}

// Flush waits for the running recorders, at most d, and reports whether
// they all finished. Once one Flush has timed out, later ones return at
// once while the same recorders still run: quitting spends one budget in
// total.
func (l *Log) Flush(d time.Duration) bool {
	if l == nil {
		return true
	}
	t := time.NewTimer(d)
	defer t.Stop()
	for {
		l.mu.Lock()
		n, idle, gaveUp := l.running, l.idle, l.gaveUp
		l.mu.Unlock()
		if n == 0 {
			return true
		}
		if gaveUp {
			return false
		}
		select {
		case <-idle:
		case <-t.C:
			l.mu.Lock()
			l.gaveUp = true
			l.mu.Unlock()
			return false
		}
	}
}
