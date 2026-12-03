package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/testutil"
)

// --print has no user to ask: the request lacks the question tool, and a
// call that is made anyway gets an error back instead of blocking.
func TestPrintHasNoQuestionTool(t *testing.T) {
	bin := build(t)
	call, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{
		"tool_calls": []any{map[string]any{"index": 0, "id": "c1", "type": "function",
			"function": map[string]any{"name": "question", "arguments": `{"questions":[{"question":"Which?","header":"H","options":[]}]}`}}}}}}})
	mock := testutil.NewMock(t,
		[]string{string(call), `{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`, "[DONE]"},
		[]string{`{"choices":[{"delta":{"content":"done"}}]}`, `{"choices":[{"delta":{},"finish_reason":"stop"}]}`, "[DONE]"},
	)
	cfg := todoCfg(t, mock.URL, ``, `{}`)
	done := make(chan int, 1)
	go func() {
		_, _, code := runSpring(t, bin, t.TempDir(), cfg, "--print", "go")
		done <- code
	}()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit %d", code)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("--print blocked on the question")
	}
	reqs := mock.Requests()
	if len(reqs) != 2 {
		t.Fatalf("%d requests", len(reqs))
	}
	if slices.Contains(toolNamesOf(t, reqs[0]), "question") {
		t.Error("question offered in --print")
	}
	if !strings.Contains(string(reqs[1]), "question is not available here: no user to ask. Decide yourself and say what you assumed.") {
		t.Errorf("second request lacks the error: %s", reqs[1])
	}
}
