package session

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/provider"
)

func testMsgs() []provider.Message {
	return []provider.Message{
		{Role: provider.User, Content: "hi"},
		{Role: provider.Assistant, ToolCalls: []provider.ToolCall{{ID: "c1", Name: "read", Args: `{"path":"a"}`}}},
		{Role: provider.ToolRole, Content: "result", ToolCallID: "c1"},
	}
}

func TestRoundTrip(t *testing.T) {
	st := Store{Root: filepath.Join(t.TempDir(), "sessions")}
	x, err := st.New("/proj", "m1")
	if err != nil {
		t.Fatal(err)
	}
	want := testMsgs()
	image := provider.Image{MIME: "image/png", Data: []byte("session image payload"), Width: 2, Height: 3}
	want[0].Images = []provider.Image{image}
	want[2].Images = []provider.Image{image}
	for _, m := range want {
		if err := x.Append(m); err != nil {
			t.Fatal(err)
		}
	}
	y, err := st.Open(x.Meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(y.Messages, want) {
		t.Fatalf("got %+v want %+v", y.Messages, want)
	}
	if y.Meta.Dir != "/proj" || y.Meta.Model != "m1" {
		t.Fatalf("meta %+v", y.Meta)
	}
}

func TestListFiltersDir(t *testing.T) {
	st := Store{Root: t.TempDir()}
	a, _ := st.New("/a", "m")
	b, _ := st.New("/b", "m")
	if err := a.SetTitle(strings.Repeat("é", 100)); err != nil {
		t.Fatal(err)
	}
	if len([]rune(a.Meta.Title)) != 60 {
		t.Fatalf("title len %d", len([]rune(a.Meta.Title)))
	}
	os.WriteFile(filepath.Join(st.Root, "junk.jsonl"), []byte("not json\n"), 0o644)
	later := time.Now().Add(time.Hour)
	os.Chtimes(filepath.Join(st.Root, b.Meta.ID+".jsonl"), later, later)
	got, err := st.List("/a")
	if err != nil || len(got) != 1 || got[0].ID != a.Meta.ID || got[0].Title != a.Meta.Title {
		t.Fatalf("got %+v err %v", got, err)
	}
	all, _ := st.List("")
	_ = all
	// messages appended after SetTitle survive the rewrite
	if err := a.Append(provider.Message{Role: provider.User, Content: "x"}); err != nil {
		t.Fatal(err)
	}
	if err := a.SetTitle("new"); err != nil {
		t.Fatal(err)
	}
	y, err := st.Open(a.Meta.ID)
	if err != nil || len(y.Messages) != 1 || y.Meta.Title != "new" {
		t.Fatalf("%+v %v", y, err)
	}
}

func TestTornLastLine(t *testing.T) {
	st := Store{Root: t.TempDir()}
	x, _ := st.New("/p", "m")
	for _, m := range testMsgs()[:2] {
		x.Append(m)
	}
	p := filepath.Join(st.Root, x.Meta.ID+".jsonl")
	f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"msg":{"role":"user","con`)
	f.Close()
	y, err := st.Open(x.Meta.ID)
	if err != nil || len(y.Messages) != 2 {
		t.Fatalf("%+v %v", y, err)
	}
	// appending after a torn line must produce a clean file
	if err := y.Append(testMsgs()[2]); err != nil {
		t.Fatal(err)
	}
	z, err := st.Open(x.Meta.ID)
	if err != nil || !reflect.DeepEqual(z.Messages, testMsgs()) {
		t.Fatalf("%+v %v", z, err)
	}
}

func TestNewChildParentNotListed(t *testing.T) {
	st := Store{Root: t.TempDir()}
	p, _ := st.New("/a", "m")
	c, err := st.NewChild("/a", "small", p.Meta.ID, "fix typo")
	if err != nil {
		t.Fatal(err)
	}
	y, err := st.Open(c.Meta.ID)
	if err != nil || y.Meta.Parent != p.Meta.ID || y.Meta.Title != "fix typo" || y.Meta.Model != "small" {
		t.Fatalf("child meta = %+v, %v", y.Meta, err)
	}
	got, err := st.List("/a")
	if err != nil || len(got) != 1 || got[0].ID != p.Meta.ID {
		t.Fatalf("list = %+v, %v", got, err)
	}
}

func TestDeleteTreeRemovesImages(t *testing.T) {
	st := Store{Root: filepath.Join(t.TempDir(), "sessions")}
	withImage := func(x *Session, tag string) {
		t.Helper()
		m := provider.Message{Role: provider.User, Content: tag, Images: []provider.Image{{MIME: "image/png", Data: []byte(tag), Width: 1, Height: 1}}}
		if err := x.Append(m); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(st.file(x.Meta.ID) + ".images"); err != nil {
			t.Fatalf("images dir missing for %s: %v", tag, err)
		}
	}
	root, err := st.New("/proj", "m")
	if err != nil {
		t.Fatal(err)
	}
	child, err := st.NewChildOf("/proj", "m", root.Meta.ID, "child", 1)
	if err != nil {
		t.Fatal(err)
	}
	same, err := st.New("/proj", "m")
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.New("/other", "m")
	if err != nil {
		t.Fatal(err)
	}
	for tag, x := range map[string]*Session{"root": root, "child": child, "same": same, "other": other} {
		withImage(x, tag)
	}
	if err := st.DeleteTree("/proj", root.Meta.ID); err != nil {
		t.Fatal(err)
	}
	for _, x := range []*Session{root, child} {
		for _, p := range []string{st.file(x.Meta.ID), st.file(x.Meta.ID) + ".images"} {
			if _, err := os.Stat(p); !os.IsNotExist(err) {
				t.Fatalf("%s survived: %v", p, err)
			}
		}
	}
	for _, x := range []*Session{same, other} {
		for _, p := range []string{st.file(x.Meta.ID), st.file(x.Meta.ID) + ".images"} {
			if _, err := os.Stat(p); err != nil {
				t.Fatalf("%s lost: %v", p, err)
			}
		}
	}
}

// TestImageStoredBesideSessionLoadsAfterReopen: the bytes live in a folder next
// to the session file, not in it, and come back when the session is opened.
func TestImageStoredBesideSessionLoadsAfterReopen(t *testing.T) {
	st := Store{Root: t.TempDir()}
	x, err := st.New("/proj", "m")
	if err != nil {
		t.Fatal(err)
	}
	img := provider.Image{MIME: "image/png", Data: []byte("pixels-123"), Width: 7, Height: 9}
	if err := x.Append(provider.Message{Role: provider.User, Content: "see", Images: []provider.Image{img}}); err != nil {
		t.Fatal(err)
	}
	file := st.file(x.Meta.ID)
	if entries, err := os.ReadDir(file + ".images"); err != nil || len(entries) != 1 {
		t.Fatalf("images beside the session: %v %v", entries, err)
	}
	if raw, _ := os.ReadFile(file); bytes.Contains(raw, []byte("pixels-123")) || bytes.Contains(raw, []byte("cGl4ZWxz")) {
		t.Fatal("image bytes were written into the session file")
	}
	y, err := st.Open(x.Meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	h := y.View()
	if len(h) != 1 || len(h[0].Images) != 1 || !reflect.DeepEqual(h[0].Images[0], img) {
		t.Fatalf("after reopening: %+v", h)
	}
}

// TestMissingOrCorruptImageDoesNotLockSession: a restored session without its
// image folder still opens, shows a placeholder and accepts appends.
func TestMissingOrCorruptImageDoesNotLockSession(t *testing.T) {
	for _, mode := range []string{"deleted", "corrupt"} {
		t.Run(mode, func(t *testing.T) {
			st := Store{Root: t.TempDir()}
			x, err := st.New("/proj", "m")
			if err != nil {
				t.Fatal(err)
			}
			img := provider.Image{MIME: "image/png", Data: []byte("pixels-123"), Width: 7, Height: 9}
			if err := x.Append(provider.Message{Role: provider.User, Content: "see", Images: []provider.Image{img}}); err != nil {
				t.Fatal(err)
			}
			dir := st.file(x.Meta.ID) + ".images"
			if mode == "deleted" {
				if err := os.RemoveAll(dir); err != nil {
					t.Fatal(err)
				}
			} else {
				entries, _ := os.ReadDir(dir)
				if err := os.WriteFile(filepath.Join(dir, entries[0].Name()), []byte("junk"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			y, err := st.Open(x.Meta.ID)
			if err != nil {
				t.Fatalf("open: %v", err)
			}
			h := y.View()
			if len(h) != 1 || len(h[0].Images) != 0 || !strings.Contains(h[0].Content, "[image unavailable]") {
				t.Fatalf("view: %+v", h)
			}
			if err := y.Append(provider.Message{Role: provider.User, Content: "more"}); err != nil {
				t.Fatalf("append: %v", err)
			}
			// the first handle refreshes over the damaged record too
			if err := x.Append(provider.Message{Role: provider.User, Content: "again"}); err != nil {
				t.Fatalf("append on the other handle: %v", err)
			}
		})
	}
}

func TestDeleteTreeRemovesLockSidecars(t *testing.T) {
	st := Store{Root: t.TempDir()}
	x, _ := st.New("/proj", "m")
	if err := x.Append(provider.Message{Role: provider.User, Content: "hi"}); err != nil {
		t.Fatal(err)
	}
	if rl, err := x.LockRecovery(); err != nil {
		t.Fatal(err)
	} else {
		rl.Close()
	}
	p := st.file(x.Meta.ID)
	for _, side := range []string{".lock", ".recovery.lock"} {
		if _, err := os.Stat(p + side); err != nil {
			t.Fatalf("test setup: %s missing: %v", side, err)
		}
	}
	if err := st.DeleteTree("/proj", x.Meta.ID); err != nil {
		t.Fatal(err)
	}
	for _, side := range []string{"", ".lock", ".recovery.lock", ".images"} {
		if _, err := os.Stat(p + side); !os.IsNotExist(err) {
			t.Fatalf("%s survived: %v", side, err)
		}
	}
}

func TestDeleteTreeRefusesLockedSession(t *testing.T) {
	st := Store{Root: t.TempDir()}
	x, _ := st.New("/proj", "m")
	child, _ := st.NewChildOf("/proj", "m", x.Meta.ID, "c", 1)
	l, err := lockSession(st.file(child.Meta.ID)) // another process mid-write
	if err != nil {
		t.Fatal(err)
	}
	err = st.DeleteTree("/proj", x.Meta.ID)
	l.Close()
	if err == nil || !strings.Contains(err.Error(), "in use") {
		t.Fatalf("err = %v", err)
	}
	for _, id := range []string{x.Meta.ID, child.Meta.ID} {
		if _, e := os.Stat(st.file(id)); e != nil {
			t.Fatalf("%s was deleted: %v", id, e)
		}
	}
	if err := st.DeleteTree("/proj", x.Meta.ID); err != nil {
		t.Fatalf("after unlock: %v", err)
	}
}

func TestRemoveDeletesImagesAndLocks(t *testing.T) {
	st := Store{Root: t.TempDir()}
	x, _ := st.New("/proj", "m")
	x.Append(provider.Message{Role: provider.User, Content: "i", Images: []provider.Image{{MIME: "image/png", Data: []byte("d"), Width: 1, Height: 1}}})
	p := st.file(x.Meta.ID)
	st.Remove(x.Meta.ID)
	for _, side := range []string{"", ".images", ".lock"} {
		if _, err := os.Stat(p + side); !os.IsNotExist(err) {
			t.Fatalf("%s survived: %v", side, err)
		}
	}
}
