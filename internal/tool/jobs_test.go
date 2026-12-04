package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/project"
)

func newJobs(t *testing.T) *Jobs {
	t.Helper()
	j := NewJobs(t.TempDir())
	t.Cleanup(func() { j.StopAll() })
	return j
}

func bg(t *testing.T, j *Jobs, args m) (Result, error) {
	t.Helper()
	args["background"] = true
	b, _ := json.Marshal(args)
	return shellTool{}.Run(Context{Dir: t.TempDir(), Ctx: context.Background(), Jobs: j}, b)
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func gone(pid int) bool { return syscall.Kill(-pid, 0) != nil }

func TestBackgroundStartResult(t *testing.T) {
	j := newJobs(t)
	res, err := bg(t, j, m{"command": "sleep 30"})
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`^Command started in the background \(shell ID: sh1, pid (\d+)\)\. Output: (\S+)\. You will be notified when it exits\. Do not start another copy and do not poll\.$`)
	mm := re.FindStringSubmatch(res.Output)
	if mm == nil {
		t.Fatalf("result text: %q", res.Output)
	}
	if want := filepath.Join(j.Root(), "shell", "sh1.log"); mm[2] != want {
		t.Errorf("path %q, want %q", mm[2], want)
	}
	res2, _ := bg(t, j, m{"command": "sleep 30"})
	if !strings.Contains(res2.Output, "shell ID: sh2") {
		t.Errorf("second id: %q", res2.Output)
	}
}

func TestBackgroundLogMode0600AndOutput(t *testing.T) {
	j := newJobs(t)
	if _, err := bg(t, j, m{"command": "echo out; echo err >&2"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "exit", func() bool { return j.Running() == 0 })
	p := filepath.Join(j.Root(), "shell", "sh1.log")
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode().Perm())
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), "out") || !strings.Contains(string(b), "err") {
		t.Errorf("log %q", b)
	}
}

func TestBackgroundNoticeTextAndTail(t *testing.T) {
	j := newJobs(t)
	if _, err := bg(t, j, m{"command": "seq 1 30; exit 3"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "notice", func() bool { return len(j.Peek()) > 0 })
	ns := j.TakeNotices("")
	if len(ns) != 1 || ns[0].ID != "sh1" {
		t.Fatalf("notices: %+v", ns)
	}
	txt := ns[0].Text
	path := filepath.Join(j.Root(), "shell", "sh1.log")
	if !strings.HasPrefix(txt, "Background shell sh1 finished: exit 3 after ") || !strings.Contains(txt, " s. Output: "+path) {
		t.Errorf("head: %q", txt)
	}
	lines := strings.Split(strings.TrimSpace(txt), "\n")
	if len(lines) != 21 || lines[1] != "11" || lines[20] != "30" {
		t.Errorf("tail lines: %q", lines)
	}
	if again := j.TakeNotices(""); len(again) != 0 {
		t.Errorf("delivered twice: %+v", again)
	}
}

func TestNoticeTailLinesCapped(t *testing.T) {
	j := newJobs(t)
	bg(t, j, m{"command": "head -c 2000 /dev/zero | tr '\\0' x; echo"})
	waitFor(t, "notice", func() bool { return len(j.Peek()) > 0 })
	txt := j.TakeNotices("")[0].Text
	lines := strings.Split(txt, "\n")
	if len(lines[1]) != 500 {
		t.Errorf("line length %d", len(lines[1]))
	}
}

func TestBackgroundLimitOfEight(t *testing.T) {
	j := newJobs(t)
	for i := 0; i < 8; i++ {
		if _, err := bg(t, j, m{"command": "sleep 30"}); err != nil {
			t.Fatalf("job %d: %v", i+1, err)
		}
	}
	_, err := bg(t, j, m{"command": "sleep 30"})
	if err == nil || !strings.Contains(err.Error(), "8") {
		t.Fatalf("ninth job: %v", err)
	}
}

func TestBackgroundTimeoutStops(t *testing.T) {
	j := newJobs(t)
	if _, err := bg(t, j, m{"command": "sleep 30", "timeout": 100}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "timeout", func() bool { return j.Running() == 0 })
	info := j.List()
	if len(info) != 1 || info[0].State != "timed out" {
		t.Fatalf("state: %+v", info)
	}
	if n := j.TakeNotices(""); len(n) != 1 || !strings.Contains(n[0].Text, "timed out") {
		t.Errorf("notice: %+v", n)
	}
}

func TestStopEscalatesToKill(t *testing.T) {
	j := newJobs(t)
	j.killAfter = 200 * time.Millisecond
	res, err := bg(t, j, m{"command": "trap '' TERM; sleep 30; sleep 30"})
	if err != nil {
		t.Fatal(err)
	}
	_ = res
	job, _ := j.Get("", "sh1")
	time.Sleep(100 * time.Millisecond) // let the shell install its trap
	start := time.Now()
	if err := j.Stop("", "sh1"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "stop", func() bool { return j.Running() == 0 })
	if d := time.Since(start); d < 150*time.Millisecond {
		t.Errorf("died after %v: SIGTERM should have been ignored", d)
	}
	if info := j.List(); info[0].State != "stopped" {
		t.Errorf("state %q", info[0].State)
	}
	waitFor(t, "group gone", func() bool { return gone(job.Pid) })
}

func TestStopAllLeavesNoProcess(t *testing.T) {
	j := newJobs(t)
	j.killAfter = 200 * time.Millisecond
	var pids []int
	for i := 0; i < 3; i++ {
		bg(t, j, m{"command": "sleep 30 & sleep 30"})
	}
	for _, in := range j.List() {
		pids = append(pids, in.Pid)
	}
	j.StopAll()
	// SIGKILL is sent before StopAll returns, but init reaps the orphaned
	// children on its own time: until then the group still answers kill 0.
	for _, p := range pids {
		waitFor(t, fmt.Sprintf("process group %d gone", p), func() bool { return gone(p) })
	}
	if j.Running() != 0 {
		t.Error("jobs still running")
	}
}

func TestOutputCutAtCap(t *testing.T) {
	j := newJobs(t)
	j.logCap = 1000
	bg(t, j, m{"command": "head -c 5000 /dev/zero | tr '\\0' y; echo; echo done"})
	waitFor(t, "notice", func() bool { return len(j.Peek()) > 0 })
	st, _ := os.Stat(filepath.Join(j.Root(), "shell", "sh1.log"))
	if st.Size() > 1000 {
		t.Errorf("log %d bytes", st.Size())
	}
	if txt := j.TakeNotices("")[0].Text; !strings.Contains(txt, "Output was cut") {
		t.Errorf("notice: %q", txt)
	}
}

func TestTailPolledAtMostEvery500ms(t *testing.T) {
	j := newJobs(t)
	now := time.Unix(1000, 0)
	j.now = func() time.Time { return now }
	bg(t, j, m{"command": "echo one; sleep 30"})
	job, _ := j.Get("", "sh1")
	waitFor(t, "first line", func() bool {
		now = now.Add(600 * time.Millisecond)
		return strings.Contains(strings.Join(job.Tail(10), "\n"), "one")
	})
	f, _ := os.OpenFile(job.Path, os.O_APPEND|os.O_WRONLY, 0o600)
	f.WriteString("two\n")
	f.Close()
	if got := job.Tail(10); len(got) != 1 {
		t.Errorf("re-read within 500ms: %q", got)
	}
	now = now.Add(600 * time.Millisecond)
	if got := job.Tail(10); len(got) != 2 || got[1] != "two" {
		t.Errorf("after 600ms: %q", got)
	}
}

func TestBackgroundWithoutJobsIsError(t *testing.T) {
	b, _ := json.Marshal(m{"command": "true", "background": true})
	_, err := shellTool{}.Run(Context{Dir: t.TempDir(), Ctx: context.Background()}, b)
	if err == nil {
		t.Fatal("want an error")
	}
}

func TestWithoutProperty(t *testing.T) {
	got := string(WithoutProperty(def("shell").Schema, "background"))
	if strings.Contains(got, `"background"`) {
		t.Errorf("still there: %s", got)
	}
	if !strings.Contains(got, `"command"`) || strings.Index(got, `"command"`) > strings.Index(got, `"timeout"`) {
		t.Errorf("order or content lost: %s", got)
	}
	var v any
	if json.Unmarshal([]byte(got), &v) != nil {
		t.Errorf("invalid json: %s", got)
	}
}

func TestLogReadNeedsNoExternalDirectory(t *testing.T) {
	j := newJobs(t)
	proj := t.TempDir()
	c := Context{Dir: proj, Project: project.Find(proj), Jobs: j, Ctx: context.Background()}
	res, err := bg(t, j, m{"command": "echo hi"})
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(j.Root(), "shell", "sh1.log")
	if !strings.Contains(res.Output, log) {
		t.Fatal(res.Output)
	}
	other := filepath.Join(j.Root(), "other.txt")
	os.WriteFile(other, []byte("x"), 0o600)
	read := func(p string) []string {
		b, _ := json.Marshal(m{"path": p})
		reqs, err := readTool{}.Requests(c, b)
		if err != nil {
			t.Fatal(err)
		}
		var acts []string
		for _, q := range reqs {
			acts = append(acts, q.Action)
		}
		return acts
	}
	if got := read(log); len(got) != 1 || got[0] != "read" {
		t.Errorf("log requests %v", got)
	}
	if got := read(other); len(got) != 2 || got[0] != "external_directory" {
		t.Errorf("other file requests %v", got)
	}
	// write and edit are not exempt
	b, _ := json.Marshal(m{"path": log, "content": "x"})
	reqs, _ := writeTool{}.Requests(c, b)
	if len(reqs) == 0 || reqs[0].Action != "external_directory" {
		t.Errorf("write of the log: %+v", reqs)
	}
}

func TestOrphansDieWithTheJob(t *testing.T) {
	j := newJobs(t)
	dir := t.TempDir()
	b, _ := json.Marshal(m{"command": "sleep 30 & echo $! > orphan; exit 0", "workdir": dir, "background": true})
	if _, err := (shellTool{}).Run(Context{Dir: dir, Ctx: context.Background(), Jobs: j}, b); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "exit", func() bool { return j.Running() == 0 })
	data, _ := os.ReadFile(filepath.Join(dir, "orphan"))
	pid, _ := strconv.Atoi(strings.TrimSpace(string(data)))
	if pid == 0 {
		t.Fatalf("pid file %q", data)
	}
	waitFor(t, "orphan gone", func() bool { return syscall.Kill(pid, 0) != nil })
	if st := j.List()[0].State; st != "exited 0" {
		t.Errorf("state %q, want exited 0", st)
	}
}

// A child that keeps the output open must not hide the shell's own exit code.
func TestLingeringChildKeepsExitCode(t *testing.T) {
	j := newJobs(t)
	dir := t.TempDir()
	b, _ := json.Marshal(m{"command": "sleep 30 & exit 3", "workdir": dir, "background": true})
	if _, err := (shellTool{}).Run(Context{Dir: dir, Ctx: context.Background(), Jobs: j}, b); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "exit", func() bool { return j.Running() == 0 })
	if st := j.List()[0].State; st != "exited 3" {
		t.Errorf("state %q, want exited 3", st)
	}
}

func TestFailedStartKeepsIDAndLimitHolds(t *testing.T) {
	j := newJobs(t)
	if _, err := j.Start("", "true", filepath.Join(t.TempDir(), "missing"), 0); err == nil {
		t.Fatal("start in a missing folder worked")
	}
	job, err := j.Start("", "sleep 30", t.TempDir(), 0)
	if err != nil || job.ID != "sh1" {
		t.Fatalf("id %v, %v", job, err)
	}
	var wg sync.WaitGroup
	var ok atomic.Int32
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := j.Start("", "sleep 30", t.TempDir(), 0); err == nil {
				ok.Add(1)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != MaxJobs-1 || j.Running() != MaxJobs {
		t.Errorf("%d more started, %d running", ok.Load(), j.Running())
	}
}

func TestJobsBelongToSessions(t *testing.T) {
	j := newJobs(t)
	a, _ := j.Start("A", "echo a", t.TempDir(), 0)
	b, _ := j.Start("B", "echo b", t.TempDir(), 0)
	if a.ID != "sh1" || b.ID != "sh1" || a.Path == b.Path {
		t.Fatalf("ids %s %s, paths %s %s", a.ID, b.ID, a.Path, b.Path)
	}
	waitFor(t, "both", func() bool { return len(j.Peek()) == 2 })
	if n := j.TakeNotices("B"); len(n) != 1 || n[0].Session != "B" || !strings.Contains(n[0].Text, "b") {
		t.Errorf("B notices %+v", n)
	}
	if n := j.TakeNotices("B"); len(n) != 0 {
		t.Errorf("B twice %+v", n)
	}
	if g, ok := j.Get("A", "sh1"); !ok || g != a {
		t.Error("Get(A)")
	}
	if len(j.TakeNotices("A")) != 1 {
		t.Error("A's notice lost")
	}
}
