package mcp

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// logCap is the most stderr kept per server start.
const logCap = 1 << 20

// logWriter takes a server's stderr: it writes up to logCap bytes to the log
// file (truncated on each start), then one marker, and drops the rest. It
// also remembers the last non-empty line for failure reasons. With no path
// only the last line is kept.
type logWriter struct {
	mu        sync.Mutex
	f         *os.File
	n         int
	truncated bool
	tail      []byte // the unfinished line, at most 512 bytes
	last      string
}

func openLog(path string) *logWriter {
	w := &logWriter{}
	if path == "" {
		return w
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return w
	}
	w.f, _ = os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	return w
}

func (w *logWriter) Write(p []byte) (int, error) {
	if w == nil {
		return len(p), nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.remember(p)
	if w.f == nil || w.truncated {
		return len(p), nil
	}
	room := logCap - w.n
	chunk := p
	if len(chunk) > room {
		chunk = chunk[:room]
	}
	n, _ := w.f.Write(chunk)
	w.n += n
	if len(chunk) < len(p) {
		w.truncated = true
		w.f.WriteString("\n[log truncated at 1 MB]\n")
	}
	return len(p), nil
}

// remember tracks the last complete non-empty line.
func (w *logWriter) remember(p []byte) {
	w.tail = append(w.tail, p...)
	for {
		i := bytes.IndexByte(w.tail, '\n')
		if i < 0 {
			break
		}
		if line := strings.TrimSpace(string(w.tail[:i])); line != "" {
			w.last = line
		}
		w.tail = w.tail[i+1:]
	}
	if len(w.tail) > 512 {
		w.tail = w.tail[len(w.tail)-512:]
	}
}

// LastLine is the last non-empty stderr line, including an unfinished one.
func (w *logWriter) LastLine() string {
	if w == nil {
		return ""
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if s := strings.TrimSpace(string(w.tail)); s != "" {
		return s
	}
	return w.last
}

func (w *logWriter) Close() error {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return nil
	}
	err := w.f.Close()
	w.f = nil
	w.truncated = true // late writes from a closing process are dropped
	return err
}
