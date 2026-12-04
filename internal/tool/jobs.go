package tool

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	// MaxJobs is how many background shell jobs may run at once.
	MaxJobs = 8
	// MaxJobLog is how much output a job's log file keeps.
	MaxJobLog = 10 << 20
	// stopGrace is how long a stopped job has to exit after SIGTERM before
	// its process group gets SIGKILL.
	stopGrace = 3 * time.Second
	// tailPoll is the least time between two reads of a log for a live tail.
	tailPoll = 500 * time.Millisecond

	noticeLines   = 20
	noticeLineCap = 500
)

// Job states, as JobInfo.State shows them (an exit is "exited N").
const (
	StateRunning  = "running"
	StateSignal   = "signalled"
	StateStopped  = "stopped"
	StateTimedOut = "timed out"
)

// Notice is what the model is told when a job ends.
type Notice struct {
	ID      string
	Session string // the session whose job it was
	Text    string
}

// JobEvent says a job started or ended; the UI reads them from Events.
type JobEvent struct {
	ID      string
	Session string
	Done    bool
	Text    string // the first line of the notice, when Done
}

// JobInfo is a snapshot of one job for lists.
type JobInfo struct {
	ID, Session, Command, State, Path string
	Running                           bool
	Elapsed                           time.Duration
	Pid                               int
}

// Jobs runs the shell commands a model starts in the background: one
// manager per agent. Each job has its own process group and a log file
// under <root>/shell.
type Jobs struct {
	mu      sync.Mutex
	root    string
	ownRoot bool
	jobs    []*Job
	seq     map[string]int // jobs started per session
	notices []Notice
	events  chan JobEvent

	killAfter time.Duration    // grace between SIGTERM and SIGKILL
	logCap    int64            // bytes a log keeps
	now       func() time.Time // injectable clock for the tail cache
}

// NewJobs makes a manager whose logs go under root; "" creates a temporary
// folder on first use, which StopAll removes.
func NewJobs(root string) *Jobs {
	return &Jobs{root: root, seq: map[string]int{}, events: make(chan JobEvent, 64), killAfter: stopGrace, logCap: MaxJobLog, now: time.Now}
}

// Root is the folder holding the logs' "shell" folder.
func (js *Jobs) Root() string {
	js.mu.Lock()
	defer js.mu.Unlock()
	return js.root
}

// Events delivers a job's start and end. It never blocks the jobs: a reader
// that falls behind misses events.
func (js *Jobs) Events() <-chan JobEvent { return js.events }

func (js *Jobs) emit(e JobEvent) {
	select {
	case js.events <- e:
	default:
	}
}

// Job is one background command.
type Job struct {
	ID, Session, Command string
	Pid                  int
	Path                 string
	Started              time.Time

	js   *Jobs
	done chan struct{}

	mu     sync.Mutex
	state  string // running, an "exited N", or one of the State constants
	reason string // why a stop was asked: StateStopped or StateTimedOut
	ended  time.Time
	cut    bool

	timer, killTimer *time.Timer

	tailAt    time.Time
	tailN     int
	tailLive  bool
	tailLines []string
}

// Running reports whether the job has not ended.
func (j *Job) Running() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.state == StateRunning
}

// Done is closed when the job has ended.
func (j *Job) Done() <-chan struct{} { return j.done }

func (j *Job) info(now time.Time) JobInfo {
	j.mu.Lock()
	defer j.mu.Unlock()
	end := j.ended
	if j.state == StateRunning {
		end = now
	}
	return JobInfo{ID: j.ID, Session: j.Session, Command: j.Command, State: j.state, Path: j.Path, Running: j.state == StateRunning,
		Elapsed: end.Sub(j.Started), Pid: j.Pid}
}

// Info is the job's snapshot.
func (j *Job) Info() JobInfo { return j.info(j.js.now()) }

// Tail is the last n lines of the log. A running job's log is read at most
// every 500 ms; the end of a job always reads afresh.
func (j *Job) Tail(n int) []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	live := j.state == StateRunning
	now := j.js.now()
	if j.tailN == n && j.tailLive == live && live && now.Sub(j.tailAt) < tailPoll {
		return j.tailLines
	}
	if j.tailN == n && j.tailLive == live && !live && j.tailLines != nil {
		return j.tailLines
	}
	j.tailLines = tailLines(j.Path, n, 0)
	if j.tailLines == nil {
		j.tailLines = []string{}
	}
	j.tailAt, j.tailN, j.tailLive = now, n, live
	return j.tailLines
}

// tailLines is the last n lines of the file, each cut to lineCap bytes when
// lineCap > 0. Only the file's last 64 KiB are read.
func tailLines(path string, n, lineCap int) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil
	}
	const window = 64 << 10
	off := max(st.Size()-window, 0)
	buf := make([]byte, st.Size()-off)
	if _, err := f.ReadAt(buf, off); err != nil && err != io.EOF {
		return nil
	}
	if off > 0 { // the first line is probably cut
		if i := bytes.IndexByte(buf, '\n'); i >= 0 {
			buf = buf[i+1:]
		}
	}
	lines := strings.Split(strings.TrimRight(string(buf), "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return nil
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	if lineCap > 0 {
		for i, l := range lines {
			if len(l) > lineCap {
				lines[i] = l[:lineCap]
			}
		}
	}
	return lines
}

// capWriter writes to the log up to the cap, then drops the rest (and says
// so) without ever failing the command.
type capWriter struct {
	j    *Job
	f    *os.File
	left int64
}

func (w *capWriter) Write(p []byte) (int, error) {
	n := len(p)
	if int64(len(p)) > w.left {
		p = p[:w.left]
		w.j.mu.Lock()
		w.j.cut = true
		w.j.mu.Unlock()
	}
	if len(p) > 0 {
		w.left -= int64(len(p))
		w.f.Write(p)
	}
	return n, nil
}

// Start runs command in dir in its own process group, for the session with
// that ID. timeout > 0 stops it when it expires. It returns at once.
func (js *Jobs) Start(session, command, dir string, timeout time.Duration) (*Job, error) {
	js.mu.Lock()
	running := 0
	for _, j := range js.jobs {
		if j.Running() {
			running++
		}
	}
	if running >= MaxJobs {
		js.mu.Unlock()
		return nil, fmt.Errorf("too many background jobs running (limit %d): wait for one to finish, or stop one with /shells", MaxJobs)
	}
	if js.root == "" {
		d, err := os.MkdirTemp("", "springcode-")
		if err != nil {
			js.mu.Unlock()
			return nil, err
		}
		js.root, js.ownRoot = d, true
	}
	js.seq[session]++
	n := js.seq[session]
	id := "sh" + strconv.Itoa(n)
	dirPath := filepath.Join(js.root, "shell")
	if session != "" {
		dirPath = filepath.Join(dirPath, session)
	}
	j := &Job{ID: id, Session: session, Command: command, Path: filepath.Join(dirPath, id+".log"), Started: js.now(), js: js, done: make(chan struct{}), state: StateRunning}
	js.jobs = append(js.jobs, j) // counted as running from here: the limit holds
	js.mu.Unlock()

	fail := func(err error) (*Job, error) {
		js.mu.Lock()
		if k := slices.Index(js.jobs, j); k >= 0 {
			js.jobs = slices.Delete(js.jobs, k, k+1)
		}
		if js.seq[session] == n {
			js.seq[session]--
		}
		js.mu.Unlock()
		return nil, err
	}
	if err := os.MkdirAll(dirPath, 0o700); err != nil {
		return fail(err)
	}
	f, err := os.OpenFile(j.Path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fail(err)
	}
	w := &capWriter{j: j, f: f, left: js.logCap}
	cmd := exec.Command(pickShell(os.Getenv("SHELL"), fileExists), "-c", command)
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stdout, cmd.Stderr = w, w
	cmd.WaitDelay = 500 * time.Millisecond
	if err := cmd.Start(); err != nil {
		f.Close()
		os.Remove(j.Path)
		return fail(err)
	}
	j.mu.Lock()
	j.Pid = cmd.Process.Pid
	if timeout > 0 {
		j.timer = time.AfterFunc(timeout, func() { js.stop(j, StateTimedOut) })
	}
	j.mu.Unlock()
	js.emit(JobEvent{ID: id, Session: session})
	go func() {
		err := cmd.Wait()
		f.Close()
		js.finish(j, cmd, err)
	}()
	return j, nil
}

func (js *Jobs) finish(j *Job, cmd *exec.Cmd, err error) {
	// Whatever the command left running in its group (`sleep 30 & exit 0`)
	// dies with it. This is the last signal ever sent to the group: the state
	// is marked after it, and every other signal needs the state to be running.
	syscall.Kill(-j.Pid, syscall.SIGKILL)
	j.mu.Lock()
	switch {
	case j.reason != "":
		j.state = j.reason
	case err == nil:
		j.state = "exited 0"
	default:
		j.state = "exited -1"
		ee, ok := err.(*exec.ExitError)
		if !ok && errors.Is(err, exec.ErrWaitDelay) && cmd != nil && cmd.ProcessState != nil {
			// A child kept the output open past WaitDelay: the shell itself
			// did exit, so report its real status.
			ee, ok = &exec.ExitError{ProcessState: cmd.ProcessState}, true
		}
		if ok {
			if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
				j.state = StateSignal
			} else {
				j.state = "exited " + strconv.Itoa(ee.ExitCode())
			}
		}
	}
	j.ended = js.now()
	if j.timer != nil {
		j.timer.Stop()
	}
	if j.killTimer != nil {
		j.killTimer.Stop()
	}
	state, cut := j.state, j.cut
	elapsed := j.ended.Sub(j.Started)
	j.mu.Unlock()

	var b strings.Builder
	what := strings.Replace(state, "exited ", "exit ", 1)
	switch state {
	case StateSignal:
		what = "killed by a signal"
	case StateStopped:
		what = "stopped"
	}
	fmt.Fprintf(&b, "Background shell %s finished: %s after %d s. Output: %s", j.ID, what, int(elapsed.Seconds()), j.Path)
	if cut {
		fmt.Fprintf(&b, "\nOutput was cut at %s; the rest was not written.", size(js.logCap))
	}
	if lines := tailLines(j.Path, noticeLines, noticeLineCap); len(lines) > 0 {
		b.WriteString("\n" + strings.Join(lines, "\n"))
	}
	js.mu.Lock()
	js.notices = append(js.notices, Notice{ID: j.ID, Session: j.Session, Text: b.String()})
	js.mu.Unlock()
	close(j.done)
	first, _, _ := strings.Cut(b.String(), "\n")
	js.emit(JobEvent{ID: j.ID, Session: j.Session, Done: true, Text: first})
}

func size(n int64) string {
	if n >= 1<<20 && n%(1<<20) == 0 {
		return strconv.FormatInt(n>>20, 10) + " MiB"
	}
	return strconv.FormatInt(n, 10) + " bytes"
}

// stop asks a running job to end: SIGTERM to its group, SIGKILL after the
// grace period. reason becomes its state.
func (js *Jobs) stop(j *Job, reason string) {
	j.mu.Lock()
	if j.state != StateRunning || j.reason != "" {
		j.mu.Unlock()
		return
	}
	j.reason = reason
	j.killTimer = time.AfterFunc(js.killAfter, func() {
		j.mu.Lock()
		defer j.mu.Unlock()
		if j.state == StateRunning {
			syscall.Kill(-j.Pid, syscall.SIGKILL)
		}
	})
	syscall.Kill(-j.Pid, syscall.SIGTERM) // still running: the lock is held
	j.mu.Unlock()
}

// Stop stops the job with that id.
func (js *Jobs) Stop(session, id string) error {
	j, ok := js.Get(session, id)
	if !ok {
		return fmt.Errorf("unknown shell ID %q", id)
	}
	js.stop(j, StateStopped)
	return nil
}

// StopAll stops every running job and waits for them (SIGTERM, SIGKILL after
// the grace period), then removes the log folder if it made it.
func (js *Jobs) StopAll() {
	js.mu.Lock()
	jobs := append([]*Job(nil), js.jobs...)
	js.mu.Unlock()
	for _, j := range jobs {
		js.stop(j, StateStopped)
	}
	for _, j := range jobs {
		select {
		case <-j.done:
		case <-time.After(js.killAfter + 2*time.Second):
		}
	}
}

// Cleanup removes the log folder StopAll leaves, when the manager made it.
func (js *Jobs) Cleanup() {
	js.mu.Lock()
	defer js.mu.Unlock()
	if js.ownRoot && js.root != "" {
		os.RemoveAll(js.root)
		js.root, js.ownRoot = "", false
	}
}

// Get returns the job of that session with that id.
func (js *Jobs) Get(session, id string) (*Job, bool) {
	js.mu.Lock()
	defer js.mu.Unlock()
	for _, j := range js.jobs {
		if j.ID == id && j.Session == session {
			return j, true
		}
	}
	return nil, false
}

// Running is how many jobs have not ended.
func (js *Jobs) Running() int {
	js.mu.Lock()
	jobs := append([]*Job(nil), js.jobs...)
	js.mu.Unlock()
	n := 0
	for _, j := range jobs {
		if j.Running() {
			n++
		}
	}
	return n
}

// List is every job, running ones first, then the others newest first.
func (js *Jobs) List() []JobInfo {
	js.mu.Lock()
	jobs := append([]*Job(nil), js.jobs...)
	js.mu.Unlock()
	now := js.now()
	var run, rest []JobInfo
	for i := len(jobs) - 1; i >= 0; i-- {
		in := jobs[i].info(now)
		if in.Running {
			run = append(run, in)
		} else {
			rest = append(rest, in)
		}
	}
	return append(run, rest...)
}

// Peek is the notices waiting, without taking them.
func (js *Jobs) Peek() []Notice {
	js.mu.Lock()
	defer js.mu.Unlock()
	return append([]Notice(nil), js.notices...)
}

// TakeNotices returns the notices of the session's jobs that ended since the last call;
// each comes once.
func (js *Jobs) TakeNotices(session string) []Notice {
	js.mu.Lock()
	defer js.mu.Unlock()
	var out, rest []Notice
	for _, n := range js.notices {
		if n.Session == session {
			out = append(out, n)
		} else {
			rest = append(rest, n)
		}
	}
	js.notices = rest
	return out
}

// IsLog reports whether path is the log file of a job this manager started.
func (js *Jobs) IsLog(path string) bool {
	path = filepath.Clean(path)
	js.mu.Lock()
	defer js.mu.Unlock()
	for _, j := range js.jobs {
		if j.Path == path {
			return true
		}
	}
	return false
}

// WithoutProperty is the JSON schema without one property of its top level
// "properties" object (and without it in "required"), the other keys in their
// order. A schema it cannot read comes back as it is.
func WithoutProperty(schema json.RawMessage, name string) json.RawMessage {
	top, ok := orderedObject(schema)
	if !ok {
		return schema
	}
	for i, kv := range top {
		switch kv.key {
		case "properties":
			props, ok := orderedObject(kv.val)
			if !ok {
				return schema
			}
			kept := props[:0:0]
			for _, p := range props {
				if p.key != name {
					kept = append(kept, p)
				}
			}
			top[i].val = encodeObject(kept)
		case "required":
			var req []string
			if json.Unmarshal(kv.val, &req) == nil {
				var kept []string
				for _, r := range req {
					if r != name {
						kept = append(kept, r)
					}
				}
				top[i].val, _ = json.Marshal(kept)
			}
		}
	}
	return encodeObject(top)
}

type keyVal struct {
	key string
	val json.RawMessage
}

func orderedObject(raw json.RawMessage) ([]keyVal, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, false
	}
	var out []keyVal
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			return nil, false
		}
		var v json.RawMessage
		if dec.Decode(&v) != nil {
			return nil, false
		}
		out = append(out, keyVal{k.(string), v})
	}
	return out, true
}

func encodeObject(kvs []keyVal) json.RawMessage {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, kv := range kvs {
		if i > 0 {
			b.WriteByte(',')
		}
		k, _ := json.Marshal(kv.key)
		b.Write(k)
		b.WriteByte(':')
		b.Write(kv.val)
	}
	b.WriteByte('}')
	return b.Bytes()
}
