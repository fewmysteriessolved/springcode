package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/agents"
	"github.com/fewmysteriessolved/springcode/internal/compact"
	"github.com/fewmysteriessolved/springcode/internal/config"
	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/project"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/session"
	"github.com/fewmysteriessolved/springcode/internal/tokens"
	"github.com/fewmysteriessolved/springcode/internal/tool"
	"github.com/fewmysteriessolved/springcode/prompts"
)

func compactionDef(model string) []agents.Def {
	return []agents.Def{{Name: "compaction", Hidden: true, Model: model}}
}

func TestSummarizerNotLoaded(t *testing.T) {
	var loads atomic.Int32
	cfg := lmsServer(t, &loads)
	var notes []string
	parent := &agent.Agent{}
	prov, _ := compactionSummarizer(cfg, nil, compactionDef("lms/big"), parent, &tokens.Windows{}, func(n string) { notes = append(notes, n) })
	if p, m := prov(); p != nil || m != "" {
		t.Fatalf("a model that is not loaded is not used: %v %q", p, m)
	}
	if loads.Load() != 0 || len(notes) != 0 {
		t.Fatalf("%d load requests, notes %v", loads.Load(), notes)
	}
}

func TestSummarizerDiscoveryFailure(t *testing.T) {
	var status atomic.Int32
	status.Store(http.StatusServiceUnavailable)
	var completions atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/models":
			w.WriteHeader(int(status.Load()))
		case "/v1/chat/completions":
			completions.Add(1)
			fmt.Fprint(w, "data: [DONE]\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	cfg := &config.Config{Providers: map[string]config.Provider{
		"alt": {ID: "alt", BaseURL: srv.URL + "/v1", Supported: true,
			Models: map[string]config.Model{"big": {ModelID: "big", Context: 4096}}},
	}}
	selectModel, _ := compactionSummarizer(cfg, nil, compactionDef("alt/big"), &agent.Agent{}, &tokens.Windows{}, func(s string) { t.Errorf("unexpected note: %s", s) })
	if p, model := selectModel(); p != nil || model != "" || completions.Load() != 0 {
		t.Fatalf("failed probe: provider %v, model %q, completions %d", p, model, completions.Load())
	}
	status.Store(http.StatusNotFound)
	if p, model := selectModel(); p == nil || model != "big" {
		t.Fatalf("known non-LM endpoint after retry: provider %v, model %q", p, model)
	}
}

func TestSummarizerLoaded(t *testing.T) {
	var loads atomic.Int32
	cfg := lmsServer(t, &loads)
	prov, win := compactionSummarizer(cfg, nil, compactionDef("lms/small"), &agent.Agent{}, &tokens.Windows{Fetch: func(_ config.Model, _, _ string) int { return 4096 }}, func(string) {})
	p, m := prov()
	if p == nil || m != "small" {
		t.Fatalf("%v %q", p, m)
	}
	// The window is looked up in the background and known once it answers.
	deadline := time.Now().Add(2 * time.Second)
	for win(m) != 4096 {
		if time.Now().After(deadline) {
			t.Fatalf("window %d", win(m))
		}
		time.Sleep(time.Millisecond)
	}
	if win("other") != 0 {
		t.Error("the window of a model the summarizer did not return is unknown")
	}
}

func TestSummarizerUnknownModelOneNote(t *testing.T) {
	cfg := &config.Config{Providers: map[string]config.Provider{}}
	var notes []string
	prov, _ := compactionSummarizer(cfg, nil, compactionDef("nope/x"), &agent.Agent{}, &tokens.Windows{}, func(n string) { notes = append(notes, n) })
	for i := 0; i < 3; i++ {
		if p, _ := prov(); p != nil {
			t.Fatal("the current model is used")
		}
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "compaction") {
		t.Fatalf("notes %v", notes)
	}
}

func TestNoCompactionAgentIsOwnModel(t *testing.T) {
	prov, _ := compactionSummarizer(&config.Config{}, nil, nil, &agent.Agent{}, &tokens.Windows{}, func(string) {})
	if prov != nil {
		t.Fatal("no agent named compaction: the summarizer is nil")
	}
}

func TestPrintCompacts(t *testing.T) {
	var summaries atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct{ Content string } `json:"messages"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		last := body.Messages[len(body.Messages)-1].Content
		text := "ok"
		if last == prompts.Compact() || last == prompts.CompactUpdate() {
			summaries.Add(1)
			text = "## Objective\\n- x"
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"`+text+`"}}]}`+"\n\n"+`data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	dir := t.TempDir()
	s, err := session.Store{Root: filepath.Join(dir, ".sessions")}.New(dir, "m")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		n, _ := s.BeginStep("q", "")
		s.AppendStep(provider.Message{Role: provider.User, Content: strings.Repeat("u", 4000)}, n)
		s.AppendStep(provider.Message{Role: provider.Assistant, Content: strings.Repeat("a", 4000)}, n)
	}
	ag := &agent.Agent{
		Provider: provider.NewOpenAI(srv.URL, "", nil), Model: "m", Tools: tool.NewRegistry(), Session: s, Dir: dir,
		Project: project.Find(dir), Rules: permission.NewRules(new(permission.Mode), permission.Set{}, nil),
		KeepPartial: true,
		Window:      func() int { return 10000 },
		Compaction:  compact.Settings{Auto: true, Buffer: "50%", Keep: 1000},
	}
	var out, errb bytes.Buffer
	if code := printTurn(context.Background(), ag, "hi", &out, &errb); code != exitOK {
		t.Fatalf("code %d: %s", code, errb.String())
	}
	if summaries.Load() != 1 || !strings.Contains(errb.String(), "compacted · ") || strings.TrimSpace(out.String()) != "ok" {
		t.Fatalf("summaries %d, stdout %q stderr %q", summaries.Load(), out.String(), errb.String())
	}
}
