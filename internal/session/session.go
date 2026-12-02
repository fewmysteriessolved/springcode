// Package session persists conversations as append-only JSONL files.
//
// File format: line 1 is {"meta":{...}}; every later line is one record:
// {"msg":{...}} for a message (with its number n and step), and the markers
// {"step":..}, {"compact":..}, {"undo":..}, {"redo":..}, {"finish":..},
// {"commit":..} and {"snap":..}. Open replays them (view.go). A line of a
// kind this version does not know is skipped and kept as it is.
package session

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/provider"
)

const maxTitleRunes = 60

type Meta struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Dir   string `json:"dir"`
	Model string `json:"model"`
	// Parent is the ID of the session that started this one as a
	// sub-agent; empty for a main session.
	Parent string `json:"parent,omitempty"`
	// ParentStep is the step of the parent session that launched this one.
	ParentStep int       `json:"parent_step,omitempty"`
	Created    time.Time `json:"created"`
	Updated    time.Time `json:"updated"`
}

type Store struct{ Root string }

type Session struct {
	Meta Meta
	// Messages is the model's view of the conversation (see View). It is
	// recomputed by the session after every marker; nobody else appends.
	// Readers that may run while a turn writes use View.
	Messages []provider.Message

	path       string
	mu         sync.Mutex
	st         state
	readOffset int64
	readInfo   os.FileInfo
}

// Metadata returns a consistent copy of the metadata while a turn writes.
func (x *Session) Metadata() Meta {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.Meta
}

// On-disk records (provider types carry no JSON tags).
type toolCallRec struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Args string `json:"args"`
}

type msgRec struct {
	Role       provider.Role `json:"role"`
	Content    string        `json:"content,omitempty"`
	ToolCalls  []toolCallRec `json:"tool_calls,omitempty"`
	ToolCallID string        `json:"tool_call_id,omitempty"`
	N          int           `json:"n,omitempty"`
	Step       int           `json:"step,omitempty"`
}

type line struct {
	Meta    *Meta       `json:"meta,omitempty"`
	Msg     *msgRec     `json:"msg,omitempty"`
	Step    *stepRec    `json:"step,omitempty"`
	Compact *compactRec `json:"compact,omitempty"`
	Undo    *undoRec    `json:"undo,omitempty"`
	Redo    *redoRec    `json:"redo,omitempty"`
	Finish  *struct{}   `json:"finish,omitempty"`
	Commit  *struct{}   `json:"commit,omitempty"`
	Snap    *Snap       `json:"snap,omitempty"`
}

func toRec(m provider.Message) msgRec {
	r := msgRec{Role: m.Role, Content: m.Content, ToolCallID: m.ToolCallID}
	for _, c := range m.ToolCalls {
		r.ToolCalls = append(r.ToolCalls, toolCallRec{c.ID, c.Name, c.Args})
	}
	return r
}

func fromRec(r msgRec) provider.Message {
	m := provider.Message{Role: r.Role, Content: r.Content, ToolCallID: r.ToolCallID}
	for _, c := range r.ToolCalls {
		m.ToolCalls = append(m.ToolCalls, provider.ToolCall{ID: c.ID, Name: c.Name, Args: c.Args})
	}
	return m
}

func (s Store) file(id string) string { return filepath.Join(s.Root, id+".jsonl") }

func (s Store) New(dir, model string) (*Session, error) { return s.create(dir, model, "", "", 0) }

// NewChild creates a sub-agent's session: Meta.Parent is parent and the
// title is set from the start. List leaves child sessions out.
func (s Store) NewChild(dir, model, parent, title string) (*Session, error) {
	return s.NewChildOf(dir, model, parent, title, 0)
}

// NewChildOf is NewChild for a sub-agent launched by step parentStep of the
// parent (0: none recorded).
func (s Store) NewChildOf(dir, model, parent, title string, parentStep int) (*Session, error) {
	if r := []rune(title); len(r) > maxTitleRunes {
		title = string(r[:maxTitleRunes])
	}
	return s.create(dir, model, parent, title, parentStep)
}

func (s Store) create(dir, model, parent, title string, parentStep int) (*Session, error) {
	if err := os.MkdirAll(s.Root, 0o700); err != nil {
		return nil, err
	}
	var rnd [2]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return nil, err
	}
	now := time.Now()
	meta := Meta{
		ID:         now.Format("20060102-150405") + hex.EncodeToString(rnd[:]),
		Dir:        dir,
		Model:      model,
		Parent:     parent,
		ParentStep: parentStep,
		Title:      title,
		Created:    now,
		Updated:    now,
	}
	b, err := metaLine(meta)
	if err != nil {
		return nil, err
	}
	p := s.file(meta.ID)
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return nil, err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	return &Session{Meta: meta, path: p}, nil
}

// Remove deletes a session's file (a launch that failed after creating it).
func (s Store) Remove(id string) { _ = os.Remove(s.file(id)) }

func metaLine(m Meta) ([]byte, error) {
	b, err := json.Marshal(line{Meta: &m})
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// Append writes one message line, in the current step, and fsyncs. It does
// not rewrite the file. A typed user message (not a report) begins a step
// first, as BeginStep does, and fails the same way while undone steps wait.
func (x *Session) Append(m provider.Message) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	lock, err := x.startMutationWithin(5*time.Second)
	if err != nil {
		return err
	}
	defer lock.Close()
	if m.Role == provider.User && !isReportOrRequest(m) {
		n, err := x.beginLocked(m.Content, "")
		if err != nil {
			return err
		}
		return x.appendMsgLocked(m, n)
	}
	return x.appendMsgLocked(m, x.st.cur())
}

// writeFile writes one line; tests replace it to fail.
var writeFile = func(f *os.File, b []byte) (int, error) { return f.Write(b) }

// appendLocked writes one record line with a single write and an fsync. A
// failed or short write is cut off again, so the file never keeps a
// fragment; a file that ends without a newline (a fragment from elsewhere)
// is first closed with one.
func (x *Session) appendLocked(l line) error {
	b, err := json.Marshal(l)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	f, err := os.OpenFile(x.path, os.O_RDWR|os.O_APPEND, 0)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	size := st.Size()
	if size > 0 {
		var last [1]byte
		if _, err := f.ReadAt(last[:], size-1); err == nil && last[0] != '\n' {
			b = append([]byte{'\n'}, b...)
		}
	}
	n, err := writeFile(f, b)
	if err == nil && n < len(b) {
		err = io.ErrShortWrite
	}
	if err == nil {
		err = f.Sync()
	}
	if err != nil {
		_ = f.Truncate(size)
		f.Close()
		return err
	}
	x.readOffset = size + int64(n)
	x.readInfo, _ = f.Stat()
	return f.Close()
}

func ptr[T any](v T) *T { return &v }

// SetTitle truncates t to 60 runes and rewrites the meta line via temp+rename.
func (x *Session) SetTitle(t string) error {
	if r := []rune(t); len(r) > maxTitleRunes {
		t = string(r[:maxTitleRunes])
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	lock, err := x.startMutationWithin(5*time.Second)
	if err != nil {
		return err
	}
	defer lock.Close()
	data, err := os.ReadFile(x.path)
	if err != nil {
		return err
	}
	i := bytes.IndexByte(data, '\n')
	if i < 0 {
		return errors.New("session: missing meta line")
	}
	meta := x.Meta
	meta.Title = t
	meta.Updated = time.Now()
	head, err := metaLine(meta)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(x.path), ".title-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err = writeTitlePart(tmp, head); err == nil {
		err = writeTitlePart(tmp, data[i+1:])
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	info, err := os.Stat(x.path)
	if err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), info.Mode().Perm()&0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), x.path); err != nil {
		return err
	}
	x.Meta = meta
	return nil
}

func readMeta(r *bufio.Reader) (Meta, int, error) {
	b, err := r.ReadBytes('\n')
	if err != nil && (err != io.EOF || len(b) == 0) {
		return Meta{}, 0, err
	}
	var l line
	if err := json.Unmarshal(b, &l); err != nil {
		return Meta{}, 0, err
	}
	if l.Meta == nil || l.Meta.ID == "" {
		return Meta{}, 0, errors.New("session: bad meta line")
	}
	return *l.Meta, len(b), nil
}

// List returns the main sessions whose Dir matches, newest first; sub-agent
// sessions (Parent set) are left out. Only the first line
// of each file is read; Updated comes from the file mtime.
func (s Store) List(dir string) ([]Meta, error) {
	ents, err := os.ReadDir(s.Root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Meta
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		f, err := os.Open(filepath.Join(s.Root, e.Name()))
		if err != nil {
			continue
		}
		m, _, err := readMeta(bufio.NewReader(f))
		var mt time.Time
		if st, serr := f.Stat(); serr == nil {
			mt = st.ModTime()
		}
		f.Close()
		if err != nil || m.Dir != dir || m.Parent != "" {
			continue
		}
		if !mt.IsZero() {
			m.Updated = mt
		}
		out = append(out, m)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Updated.After(out[j].Updated) })
	return out, nil
}

// Open loads a session. A torn (unparseable or unterminated) final line is
// dropped and truncated from the file so later appends stay line-aligned.
func (s Store) Open(id string) (*Session, error) {
	return s.openWithin(id, 5*time.Second)
}

// TryOpen lets interactive callers report contention without waiting.
func (s Store) TryOpen(id string) (*Session, error) {
	return s.openWithin(id, 0)
}

func (s Store) openWithin(id string, wait time.Duration) (*Session, error) {
	p := s.file(id)
	lock, err := lockSessionWithin(p, wait)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	return loadSession(p)
}

// loadSession replays and repairs the file while its transaction lock is held.
func loadSession(p string) (*Session, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := bufio.NewReader(f)
	meta, good0, err := readMeta(r)
	if err != nil {
		return nil, err
	}
	x := &Session{Meta: meta, path: p}
	if st, err := f.Stat(); err == nil {
		x.Meta.Updated = st.ModTime()
	}
	good := int64(good0) // offset just past the last intact line
	torn := false
	for {
		b, err := r.ReadBytes('\n')
		if len(b) > 0 {
			var l line
			complete := b[len(b)-1] == '\n'
			if jerr := json.Unmarshal(b, &l); jerr == nil && complete {
				x.st.replay(l)
				good += int64(len(b))
			} else if !complete {
				torn = true
			} else {
				good += int64(len(b)) // corrupt complete line mid-file: skip
			}
		}
		if err != nil {
			if err != io.EOF {
				return nil, err
			}
			break
		}
	}
	if torn {
		if err := os.Truncate(p, good); err != nil {
			return nil, err
		}
	}
	x.Messages = x.st.view()
	x.readOffset = good
	x.readInfo, _ = os.Stat(p)
	return x, nil
}

func writeTitlePart(f *os.File, b []byte) error {
	n, err := writeFile(f, b)
	if err == nil && n != len(b) {
		return io.ErrShortWrite
	}
	return err
}

// The sidecar inode remains stable across title renames. Closing the descriptor releases flock.
func lockSession(path string) (*os.File, error) {
	// Interactive mutations never wait for another process.
	return lockSessionWithin(path, 0)
}

func lockSessionWithin(path string, wait time.Duration) (*os.File, error) {
	deadline := time.Now().Add(wait)
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if (err == syscall.EWOULDBLOCK || err == syscall.EAGAIN) && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
			continue
		}
		if err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}
func (x *Session) startMutation() (*os.File, error) {
	return x.startMutationWithin(0)
}

func (x *Session) startMutationWithin(wait time.Duration) (*os.File, error) {
	lock, err := lockSessionWithin(x.path, wait)
	if err != nil {
		return nil, err
	}
	if e := x.refreshLocked(); e != nil {
		lock.Close()
		return nil, e
	}
	return lock, nil
}

// refreshLocked consumes only other handles' appended records. Renames and
// truncations invalidate the cursor. The sidecar transaction protects repair.
func (x *Session) refreshLocked() error {
	f, e := os.Open(x.path)
	if e != nil {
		return e
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil {
		return e
	}
	if x.readInfo == nil || !os.SameFile(x.readInfo, info) || info.Size() < x.readOffset {
		fresh, e := loadSession(x.path)
		if e != nil {
			return e
		}
		x.st, x.Messages, x.Meta = fresh.st, fresh.Messages, fresh.Meta
		x.readOffset, x.readInfo = fresh.readOffset, fresh.readInfo
		return nil
	}
	if info.Size() == x.readOffset {
		return nil
	}
	if _, e := f.Seek(x.readOffset, io.SeekStart); e != nil {
		return e
	}
	r := bufio.NewReader(f)
	for {
		b, e := r.ReadBytes('\n')
		if len(b) > 0 {
			if b[len(b)-1] != '\n' {
				if e := os.Truncate(x.path, x.readOffset); e != nil {
					return e
				}
			} else {
				var l line
				if json.Unmarshal(b, &l) == nil {
					x.st.replay(l)
				}
				x.readOffset += int64(len(b))
			}
		}
		if e != nil {
			if e != io.EOF {
				return e
			}
			break
		}
	}
	x.Messages = x.st.view()
	x.readInfo = info
	return nil
}

// LockRecovery serializes the UI file operation from planning through finish.
// Process exit releases the lease without clearing any recovery marker.
func (x *Session) LockRecovery() (*os.File, error) {
	lease, err := lockSessionWithin(x.path+".recovery", 0)
	if err != nil {
		return nil, err
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	lock, err := x.startMutation()
	if err != nil {
		lease.Close()
		return nil, err
	}
	lock.Close()
	return lease, nil
}
