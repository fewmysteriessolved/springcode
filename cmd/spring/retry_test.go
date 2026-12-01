package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/project"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/session"
	"github.com/fewmysteriessolved/springcode/internal/tool"
)

func TestPrintRetryLine(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			http.Error(w, "busy", 503)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"ok"}}]}`+"\n\n"+`data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	dir := t.TempDir()
	s, err := session.Store{Root: filepath.Join(dir, ".sessions")}.New(dir, "m")
	if err != nil {
		t.Fatal(err)
	}
	ag := &agent.Agent{
		Provider: provider.NewOpenAI(srv.URL, "", nil), Model: "m", Tools: tool.NewRegistry(), Session: s, Dir: dir,
		Project: project.Find(dir), Rules: permission.NewRules(new(permission.Mode), permission.Set{}, nil),
		KeepPartial: true,
		Sleep:       func(context.Context, time.Duration) error { return nil },
	}
	var out, errb bytes.Buffer
	if code := printTurn(context.Background(), ag, "hi", &out, &errb); code != exitOK {
		t.Fatalf("code %d: %s", code, errb.String())
	}
	if !strings.Contains(errb.String(), "retrying in") || !strings.Contains(errb.String(), "(1/10): HTTP 503: busy") || strings.TrimSpace(out.String()) != "ok" {
		t.Fatalf("stdout %q stderr %q", out.String(), errb.String())
	}
}
