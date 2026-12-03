package tokens

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/config"
	"github.com/fewmysteriessolved/springcode/internal/provider"
)

func TestEstimate(t *testing.T) {
	if got := Estimate("abcdefgh"); got != 2 {
		t.Fatalf("got %d", got)
	}
	if got := Estimate("abcde"); got != 2 {
		t.Fatalf("got %d", got)
	}
	if got := Estimate(""); got != 0 {
		t.Fatalf("got %d", got)
	}
}

func TestMeasureScales(t *testing.T) {
	b := Breakdown{System: 100, Tools: 300, Chat: 600, ToolsBy: map[string]int{"builtin": 300}}
	scale(&b, 2000)
	if b.System != 200 || b.Tools != 600 || b.Chat != 1200 || b.Total != 2000 || b.ToolsBy["builtin"] != 600 {
		t.Fatalf("%+v", b)
	}
	// Rounding error lands in Chat so the parts always sum to the server count.
	r := Breakdown{System: 1, Tools: 1, Chat: 1}
	scale(&r, 10)
	if r.System+r.Tools+r.Chat != 10 || r.Total != 10 {
		t.Fatalf("%+v", r)
	}
	// Through Measure.
	m := Measure("abcdefgh", "", nil, nil, []provider.Message{{Content: "abcdefgh"}}, 100)
	if m.Total != 100 || m.System+m.Tools+m.Chat != 100 {
		t.Fatalf("%+v", m)
	}
}

func TestMeasureNoServer(t *testing.T) {
	b := Measure("abcd", "", nil, nil, []provider.Message{
		{Role: provider.Assistant, Content: "abcdefgh", ToolCalls: []provider.ToolCall{{ID: "1", Name: "bash", Args: `{"c":1}`}}},
	}, 0)
	if b.Total != b.System+b.Tools+b.Chat || b.System != 1 || b.Chat < 2+2 {
		t.Fatalf("%+v", b)
	}
}

func TestMeasureToolsBy(t *testing.T) {
	tools := []provider.ToolDef{
		{Name: "read", Description: "r", Schema: json.RawMessage(`{"type":"object"}`)},
		{Name: "srv_x", Description: "x", Schema: json.RawMessage(`{"type":"object"}`)},
	}
	src := func(n string) string {
		if n == "read" {
			return "builtin"
		}
		return "srv"
	}
	b := Measure("", "", tools, src, nil, 0)
	if b.ToolsBy["builtin"] == 0 || b.ToolsBy["srv"] == 0 || b.ToolsBy["builtin"]+b.ToolsBy["srv"] != b.Tools {
		t.Fatalf("%+v", b)
	}
}

type failRT struct{ t *testing.T }

func (f failRT) RoundTrip(*http.Request) (*http.Response, error) {
	f.t.Error("unexpected HTTP call")
	return nil, io.EOF
}

func TestWindowConfig(t *testing.T) {
	hc := &http.Client{Transport: failRT{t}}
	if got := Window(config.Model{Context: 32768}, "http://x/v1", "", hc); got != 32768 {
		t.Fatalf("got %d", got)
	}
}

func TestWindowLMStudio(t *testing.T) {
	loaded := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/models" || r.Header.Get("Authorization") != "Bearer k" {
			http.Error(w, "bad", 400)
			return
		}
		inst := `[{"id":"meta/muse-glimmer","config":{"context_length":16384}}]`
		if !loaded {
			inst = `[]`
		}
		io.WriteString(w, `{"models":[
 {"key":"other","max_context_length":2048,"loaded_instances":[]},
 {"key":"meta/muse-glimmer","type":"llm","max_context_length":131072,"loaded_instances":`+inst+`}]}`)
	}))
	defer srv.Close()
	m := config.Model{ModelID: "meta/muse-glimmer"}
	if got := Window(m, srv.URL+"/v1", "k", nil); got != 16384 {
		t.Fatalf("loaded: %d", got)
	}
	loaded = false
	if got := Window(m, srv.URL+"/v1/", "k", srv.Client()); got != 131072 {
		t.Fatalf("unloaded: %d", got)
	}
	if got := Window(config.Model{ModelID: "nope"}, srv.URL+"/v1", "k", nil); got != 0 {
		t.Fatalf("missing: %d", got)
	}
}

func TestWindowUnknown(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	if got := Window(config.Model{ModelID: "m"}, srv.URL+"/v1", "", nil); got != 0 {
		t.Fatalf("got %d", got)
	}
	if p, ok := Percent(18400, 0); p != 0 || ok {
		t.Fatalf("%d %v", p, ok)
	}
	if p, ok := Percent(18400, 32768); p != 56 || !ok {
		t.Fatalf("%d %v", p, ok)
	}
}

func TestFmt(t *testing.T) {
	for n, want := range map[int]string{950: "950", 1100: "1.1k", 18400: "18.4k", 32768: "32.8k", 0: "0"} {
		if got := Fmt(n); got != want {
			t.Errorf("Fmt(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestMeasureInstructions(t *testing.T) {
	chat := []provider.Message{{Content: "abcdefghijkl"}}
	b := Measure("abcdefgh", "abcdefghijklmnop", nil, nil, chat, 0)
	if b.System != 2 || b.Instructions != 4 || b.Chat != 3 || b.Total != 9 {
		t.Fatalf("estimate %+v", b)
	}
	// Scaled to the server's count, the parts still sum to it.
	for _, server := range []int{9, 10, 37, 1000, 5} {
		s := Measure("abcdefgh", "abcdefghijklmnop", nil, nil, chat, server)
		if s.Total != server || s.System+s.Instructions+s.Tools+s.Chat != server {
			t.Fatalf("server %d: %+v", server, s)
		}
	}
	s := Measure("abcdefgh", "abcdefghijklmnop", nil, nil, chat, 900)
	if s.Instructions != 400 || s.System != 200 {
		t.Fatalf("%+v", s)
	}
	// Without instructions nothing changes.
	if n := Measure("abcdefgh", "", nil, nil, chat, 0); n.Instructions != 0 || n.Total != 5 {
		t.Fatalf("%+v", n)
	}
}

func TestScaleNeverNegative(t *testing.T) {
	for s := 0; s <= 6; s++ {
		for i := 0; i <= 6; i++ {
			for tl := 0; tl <= 6; tl++ {
				for c := 0; c <= 6; c++ {
					for server := 1; server <= 12; server++ {
						b := Breakdown{System: s, Instructions: i, Tools: tl, Chat: c, ToolsBy: map[string]int{"builtin": tl}}
						scale(&b, server)
						if b.System < 0 || b.Instructions < 0 || b.Tools < 0 || b.Chat < 0 || b.ToolsBy["builtin"] < 0 ||
							b.System+b.Instructions+b.Tools+b.Chat != server || b.Total != server {
							t.Fatalf("%d/%d/%d/%d to %d: %+v", s, i, tl, c, server, b)
						}
					}
				}
			}
		}
	}
}

func TestMeasureCountsImages(t *testing.T) {
	plain := []provider.Message{{Role: provider.User, Content: "look"}}
	with := []provider.Message{{Role: provider.User, Content: "look", Images: []provider.Image{{Width: 1000, Height: 1000}}}}
	a := Measure("", "", nil, nil, plain, 0)
	b := Measure("", "", nil, nil, with, 0)
	if b.Chat-a.Chat != 765 || b.Total-a.Total != 765 {
		t.Fatalf("image added chat %d total %d, want 765", b.Chat-a.Chat, b.Total-a.Total)
	}
}
