package session

import (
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
