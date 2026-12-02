package permission

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func openSaved(t *testing.T, data, root string) *Saved {
	t.Helper()
	s, err := OpenSaved(data, root)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func shellAllow(resources ...string) []Rule {
	var out []Rule
	for _, r := range resources {
		out = append(out, rule("shell", r, Allow))
	}
	return out
}

func wantSaved(t *testing.T, s *Saved, resources ...string) {
	t.Helper()
	if got := s.Rules(); len(got)+len(resources) > 0 && !reflect.DeepEqual(got, shellAllow(resources...)) {
		t.Errorf("rules %v, want %v", got, resources)
	}
}

// savedFile is the one answers file under data.
func savedFile(t *testing.T, data string) string {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(data, "permissions", "*.json"))
	if len(files) != 1 {
		t.Fatalf("files %v", files)
	}
	return files[0]
}

func TestSavedRoundTrip(t *testing.T) {
	data := filepath.Join(t.TempDir(), "new", "data")
	s := openSaved(t, data, "/p")
	wantSaved(t, s)
	if err := s.Add(shellAllow("git commit *", "ls *", "ls *")); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(shellAllow("ls *", "go test *")); err != nil {
		t.Fatal(err)
	}
	wantSaved(t, s, "git commit *", "ls *", "go test *")
	wantSaved(t, openSaved(t, data, "/p"), "git commit *", "ls *", "go test *")
	file := savedFile(t, data)
	// sha1("/p"), its first 12 hex digits.
	if filepath.Base(file) != "ca85a389d362.json" {
		t.Errorf("file %s", file)
	}
	if st, err := os.Stat(file); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("%v %v", st.Mode(), err)
	}
	got := s.Rules()
	got[0].Resource = "rm *"
	wantSaved(t, s, "git commit *", "ls *", "go test *") // Rules is a copy
	if err := s.Remove(shellAllow("ls *")[0]); err != nil {
		t.Fatal(err)
	}
	wantSaved(t, s, "git commit *", "go test *")
	wantSaved(t, openSaved(t, data, "/p"), "git commit *", "go test *")
	if left, _ := filepath.Glob(filepath.Join(data, "permissions", "*tmp*")); len(left) > 0 {
		t.Errorf("left %v", left)
	}
}

func TestSavedTwoProcesses(t *testing.T) {
	data := t.TempDir()
	a, b := openSaved(t, data, "/p"), openSaved(t, data, "/p")
	for _, step := range []struct {
		s *Saved
		p string
	}{{a, "a1 *"}, {b, "b1 *"}, {a, "a2 *"}, {b, "b2 *"}} {
		if err := step.s.Add(shellAllow(step.p)); err != nil {
			t.Fatal(err)
		}
	}
	wantSaved(t, openSaved(t, data, "/p"), "a1 *", "b1 *", "a2 *", "b2 *")
	wantSaved(t, b, "a1 *", "b1 *", "a2 *", "b2 *")
	if err := a.Remove(shellAllow("b2 *")[0]); err != nil { // not seen by a yet
		t.Fatal(err)
	}
	wantSaved(t, a, "a1 *", "b1 *", "a2 *")

	var wg sync.WaitGroup
	for i, s := range []*Saved{a, b, a, b} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := range 10 {
				add := func() error { return s.Add(shellAllow(fmt.Sprintf("c%d-%d *", i, n))) }
				err := add()
				for try := 0; errors.Is(err, syscall.EWOULDBLOCK) && try < 20; try++ {
					err = add() // the others held the lock for too long
				}
				if err != nil {
					t.Error(err)
				}
				s.Rules()
			}
		}()
	}
	wg.Wait()
	if n := len(openSaved(t, data, "/p").Rules()); n != 43 {
		t.Errorf("%d rules, want 43", n)
	}
}

func TestSavedCorruptKept(t *testing.T) {
	for _, content := range []string{"{not json", "", "null", `{"rules":[]}`} {
		data := t.TempDir()
		s := openSaved(t, data, "/p")
		if err := s.Add(shellAllow("ls *")); err != nil {
			t.Fatal(err)
		}
		file := savedFile(t, data)
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := OpenSaved(data, "/p")
		if err == nil || !strings.Contains(err.Error(), file) {
			t.Errorf("%q: err %v", content, err)
		}
		wantSaved(t, s)
		if s.Add(shellAllow("cat *")) == nil || s.Remove(shellAllow("ls *")[0]) == nil {
			t.Errorf("%q: changed", content)
		}
		wantSaved(t, s)
		if b, _ := os.ReadFile(file); string(b) != content {
			t.Errorf("%q overwritten: %q", content, b)
		}
	}
}

func TestSavedPerRoot(t *testing.T) {
	data := t.TempDir()
	a, b := openSaved(t, data, "/p"), openSaved(t, data, "/q")
	if err := a.Add(shellAllow("ls *")); err != nil {
		t.Fatal(err)
	}
	wantSaved(t, a, "ls *")
	wantSaved(t, b)
	wantSaved(t, openSaved(t, data, "/q"))
}

// Only answers as springcode saves them count; what else is in the file stays
// there.
func TestSavedIgnoresOthers(t *testing.T) {
	data := t.TempDir()
	openSaved(t, data, "/p")
	dir := filepath.Join(data, "permissions")
	if err := openSaved(t, data, "/p").Add(shellAllow("x *")); err != nil {
		t.Fatal(err)
	}
	file := savedFile(t, data)
	bad := []string{
		`{"action":"edit","resource":"a *","effect":"allow"}`,
		`{"action":"bash","resource":"b *","effect":"allow"}`,
		`{"action":"*","resource":"c *","effect":"allow"}`,
		`{"action":"shell","resource":"d *","effect":"deny"}`,
		`{"action":"shell","resource":"e *","effect":""}`,
		`{"action":"shell","resource":"","effect":"allow"}`,
		`{"action":"shell","resource":"*","effect":"allow"}`,
		`{"action":"shell","resource":"** *","effect":"allow"}`,
		`{"action":"shell","resource":" *","effect":"allow"}`,
		`{"action":"shell","resource":"* f","effect":"allow"}`,
		`{"action":"shell","resource":"g* x","effect":"allow"}`,
		`{"action":"shell","resource":"?? *","effect":"allow"}`,
		`{"action":"shell","resource":"h\u001b[8m *","effect":"allow"}`,
		`7`,
	}
	content := `[{"action":"shell","resource":"git *","effect":"allow","note":"mine"},` + strings.Join(bad, ",") + `]`
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := OpenSaved(data, "/p")
	if err == nil {
		t.Fatal("no note")
	}
	for _, want := range []string{"edit", `"a *"`, `"g* x"`, `"d *"`, "7"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("note lacks %s: %v", want, err)
		}
	}
	if strings.ContainsAny(err.Error(), "\n\x1b") || strings.Contains(err.Error(), "git *") {
		t.Errorf("note %q", err)
	}
	wantSaved(t, s, "git *")
	if b, _ := os.ReadFile(file); string(b) != content {
		t.Error("loading changed the file")
	}
	if err := s.Add(shellAllow("ls *")); err != nil {
		t.Fatal(err)
	}
	wantSaved(t, s, "git *", "ls *")
	b, _ := os.ReadFile(file)
	for _, want := range []string{`"a *"`, `"d *"`, `"mine"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("%s is gone:\n%s", want, b)
		}
	}
	if fs, _ := os.ReadDir(dir); len(fs) != 2 { // the file and its lock
		t.Errorf("%v", fs)
	}
}

// A refused rule keeps the whole answer from being saved.
func TestSavedRefuses(t *testing.T) {
	data := t.TempDir()
	s := openSaved(t, data, "/p")
	for _, r := range []Rule{
		rule("edit", "a *", Allow), rule("shell", "a *", Ask), rule("shell", "", Allow), rule("shell", "*", Allow),
		rule("shell", "* x", Allow), rule("shell", "a\x1b[8m *", Allow), rule("shell", "a\nb *", Allow),
		rule("shell", "a​ *", Allow), rule("shell", "a‮ *", Allow), rule("shell", "a\xff *", Allow),
	} {
		if err := s.Add([]Rule{rule("shell", "ls *", Allow), r}); err == nil {
			t.Errorf("saved %+v", r)
		}
	}
	wantSaved(t, s)
	wantSaved(t, openSaved(t, data, "/p"))
}

func TestSavedNoDataDir(t *testing.T) {
	data := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(data, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := OpenSaved(data, "/p")
	if err == nil || s == nil {
		t.Fatalf("%v %v", s, err)
	}
	wantSaved(t, s)
	if s.Add(shellAllow("ls *")) == nil {
		t.Error("saved nowhere")
	}
	wantSaved(t, s)
}

// Add and Remove run on the UI goroutine: they give up on a held lock soon.
func TestSavedLockHeld(t *testing.T) {
	old := openWait
	openWait = 30 * time.Millisecond
	t.Cleanup(func() { openWait = old })
	data := t.TempDir()
	s := openSaved(t, data, "/p")
	if err := s.Add(shellAllow("ls *")); err != nil {
		t.Fatal(err)
	}
	unlock, err := openSaved(t, data, "/p").lock(openWait)
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func() error{
		"add":    func() error { return s.Add(shellAllow("cat *")) },
		"remove": func() error { return s.Remove(shellAllow("ls *")[0]) },
	} {
		start := time.Now()
		err := change()
		took := time.Since(start)
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			t.Errorf("%s: err %v", name, err)
		}
		// The wait is 250 ms; the rest is for a slow machine.
		if took < 200*time.Millisecond || took > time.Second {
			t.Errorf("%s took %v", name, took)
		}
	}
	wantSaved(t, s, "ls *")
	other, err := OpenSaved(data, "/p")
	if err == nil {
		t.Error("no note")
	}
	wantSaved(t, other)
	unlock()
	if err := s.Add(shellAllow("cat *")); err != nil {
		t.Fatal(err)
	}
	wantSaved(t, s, "ls *", "cat *")
}

func TestCanAlways(t *testing.T) {
	shell := func(save []string, resources ...string) Request {
		return Request{Action: "shell", Resources: resources, Save: save}
	}
	for _, c := range []struct {
		q    Request
		want bool
	}{
		{req("edit", "a"), true},
		{req("external_directory", "/x/*"), true},
		{Request{Action: "srv_do", NoAlways: true}, false},
		{Request{Action: "edit", Inner: true}, false},
		{shell([]string{"git commit *", "ls *"}, "git commit -m x", "ls"), true},
		{shell([]string{"ls *"}, "ls", "sudo rm x"), false},
		{shell([]string{"ls *"}, "ls", "A=1"), false},
		{shell([]string{}, "sudo rm x"), false},
		{shell(nil, "ls"), false},
		{Request{Action: "bash", Resources: []string{"ls"}}, false},
		{shell([]string{"ls *"}), false},
	} {
		if got := c.q.CanAlways(); got != c.want {
			t.Errorf("%+v: %v", c.q, got)
		}
	}
}

func TestClearGrants(t *testing.T) {
	s := &fakeSaver{}
	m := new(Mode)
	m.SetManual(true)
	r := NewRules(m, Set{}, s)
	r.SetSwitch("read", Deny)
	child := r.With(nil)
	for _, x := range []*Rules{&r, &child} {
		if err := x.Always([]Request{req("edit", "a")}); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Always([]Request{{Action: "shell", Resources: []string{"ls"}, Save: []string{"ls *"}}}); err != nil {
		t.Fatal(err)
	}
	r.ClearGrants()
	check(t, r, "edit", "a", Ask)
	check(t, r, "shell", "ls x", Allow)
	check(t, r, "read", "a", Deny)
	check(t, child, "edit", "a", Allow)
	if !r.Mode().Manual() {
		t.Error("mode changed")
	}
	new(Rules).ClearGrants()
}
