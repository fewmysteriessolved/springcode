package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/testutil"
)

func collect(t *testing.T, ch <-chan Event) []Event {
	t.Helper()
	var out []Event
	timeout := time.After(2 * time.Second)
	for {
		select {
		case e, ok := <-ch:
			if !ok {
				return out
			}
			out = append(out, e)
		case <-timeout:
			t.Fatal("timed out waiting for channel close")
		}
	}
}

func delta(s string) string {
	return `{"choices":[{"delta":{"content":"` + s + `"}}]}`
}

func TestStreamText(t *testing.T) {
	m := testutil.NewMock(t, []string{
		delta("Hel"), delta("lo"), delta("!"),
		`{"choices":[{"delta":{},"finish_reason":"stop"}]}`,
		`{"choices":[],"usage":{"prompt_tokens":120,"completion_tokens":3}}`,
		"[DONE]",
	})
	p := NewOpenAI(m.URL, "k1", nil)
	ch, err := p.Stream(context.Background(), Request{Model: "m", Messages: []Message{{Role: User, Content: "hi"}}})
	if err != nil {
		t.Fatal(err)
	}
	evs := collect(t, ch)
	var text string
	var usage []Event
	for _, e := range evs {
		switch e.Kind {
		case TextDelta:
			text += e.Text
		case Usage:
			usage = append(usage, e)
		}
	}
	if text != "Hello!" {
		t.Fatalf("text = %q", text)
	}
	if len(usage) != 1 || usage[0].PromptTokens != 120 || usage[0].CompletionTokens != 3 {
		t.Fatalf("usage = %+v", usage)
	}
	last := evs[len(evs)-1]
	if last.Kind != Done || last.Err != nil {
		t.Fatalf("last = %+v", last)
	}
}

func TestStreamToolCall(t *testing.T) {
	m := testutil.NewMock(t, []string{
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"read","arguments":"{\"pa"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"th\":\"a."}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"go\"}"}}]}}]}`,
		`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		"[DONE]",
	})
	ch, err := NewOpenAI(m.URL, "k", nil).Stream(context.Background(), Request{Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	var calls []ToolCall
	for _, e := range collect(t, ch) {
		if e.Kind == ToolCallDone {
			calls = append(calls, e.Call)
		}
	}
	if len(calls) != 1 {
		t.Fatalf("calls = %+v", calls)
	}
	if c := calls[0]; c.ID != "c1" || c.Name != "read" || c.Args != `{"path":"a.go"}` {
		t.Fatalf("call = %+v", c)
	}
}

func TestRequestBody(t *testing.T) {
	var auth string
	var body strings.Builder
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		b := make([]byte, 1<<16)
		n, _ := r.Body.Read(b)
		body.Write(b[:n])
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()
	req := Request{Model: "m", Messages: []Message{
		{Role: User, Content: "hi"},
		{Role: Assistant, ToolCalls: []ToolCall{{ID: "c1", Name: "read", Args: "{}"}}},
		{Role: ToolRole, ToolCallID: "c1", Content: "ok"},
	}, Tools: []ToolDef{{Name: "read", Description: "d", Schema: []byte(`{"type":"object"}`)}}}
	ch, err := NewOpenAI(srv.URL, "k1", nil).Stream(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	collect(t, ch)
	if auth != "Bearer k1" {
		t.Fatalf("auth = %q", auth)
	}
	for _, want := range []string{`"stream":true`, `"include_usage":true`, `"name":"read"`, `"tool_call_id":"c1"`, `"tool_calls"`} {
		if !strings.Contains(body.String(), want) {
			t.Errorf("body missing %s: %s", want, body.String())
		}
	}
}

func TestHTTP530(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(530)
		w.Write([]byte("<!DOCTYPE html><html><head><title>Error 1033</title></head><body>x</body></html>"))
	}))
	defer srv.Close()
	_, err := NewOpenAI(srv.URL, "k", nil).Stream(context.Background(), Request{Model: "m"})
	if err == nil || err.Error() != "Cloudflare tunnel error (530): server unreachable" {
		t.Fatalf("err = %v", err)
	}
}

func TestOneLine(t *testing.T) {
	cases := []struct {
		code int
		body string
		want string
	}{
		{502, "<html><head><title>Bad Gateway</title></head></html>", "HTTP 502: Bad Gateway"},
		{401, `{"error":{"message":"bad key"}}`, "HTTP 401: bad key"},
		{500, "first\nsecond", "HTTP 500: first"},
		{500, strings.Repeat("a", 300), "HTTP 500: " + strings.Repeat("a", 200)},
	}
	for _, c := range cases {
		if got := OneLine(c.code, []byte(c.body)); got != c.want {
			t.Errorf("OneLine(%d) = %q, want %q", c.code, got, c.want)
		}
	}
}

func TestStreamDropMidway(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: " + delta("Hel") + "\n\n"))
		w.(http.Flusher).Flush()
		conn, _, _ := w.(http.Hijacker).Hijack()
		conn.Close()
	}))
	defer srv.Close()
	ch, err := NewOpenAI(srv.URL, "k", nil).Stream(context.Background(), Request{Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	evs := collect(t, ch)
	if len(evs) != 2 || evs[0].Kind != TextDelta || evs[0].Text != "Hel" || evs[1].Kind != Done || evs[1].Err == nil {
		t.Fatalf("events = %+v", evs)
	}
}

func TestStreamCancel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("data: " + delta("a") + "\n\n"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := NewOpenAI(srv.URL, "k", nil).Stream(ctx, Request{Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	<-ch
	cancel()
	collect(t, ch) // must close within 2s
}

func TestStreamReasoning(t *testing.T) {
	m := testutil.NewMock(t, []string{
		`{"choices":[{"delta":{"reasoning_content":"think "}}]}`,
		`{"choices":[{"delta":{"reasoning":"more","reasoning_details":[{"type":"reasoning.summary","summary":"Checking"}]}}]}`,
		`{"choices":[{"delta":{"reasoning_details":[{"type":"reasoning.summary","summary":" inputs"}]}}]}`,
		delta("ok"),
		`{"choices":[{"delta":{},"finish_reason":"stop"}]}`,
		"[DONE]",
	})
	ch, err := NewOpenAI(m.URL, "k", nil).Stream(context.Background(), Request{Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	var reasoning, summary, text string
	for _, e := range collect(t, ch) {
		switch e.Kind {
		case ReasoningDelta:
			reasoning += e.Text
			summary += e.Summary
		case TextDelta:
			text += e.Text
		}
	}
	if summary != "Checking inputs" {
		t.Fatalf("summary=%q", summary)
	}
	if reasoning != "think more" || text != "ok" {
		t.Fatalf("reasoning=%q text=%q", reasoning, text)
	}
}

func TestStreamToolCallDelta(t *testing.T) {
	m := testutil.NewMock(t, []string{
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"read","arguments":""}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"a\":1}"}}]}}]}`,
		`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		"[DONE]",
	})
	ch, err := NewOpenAI(m.URL, "k", nil).Stream(context.Background(), Request{Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	var kinds []EventKind
	var args string
	for _, e := range collect(t, ch) {
		switch e.Kind {
		case ToolCallDelta:
			kinds = append(kinds, e.Kind)
			args += e.Text
		case ToolCallDone:
			kinds = append(kinds, e.Kind)
			if e.Call.Args != `{"a":1}` {
				t.Fatalf("call = %+v", e.Call)
			}
		}
	}
	if args != `{"a":1}` || len(kinds) != 3 || kinds[0] != ToolCallDelta || kinds[2] != ToolCallDone {
		t.Fatalf("args=%q kinds=%v", args, kinds)
	}
}

func sentBody(t *testing.T, req Request) map[string]any {
	t.Helper()
	m := testutil.NewMock(t, []string{"[DONE]"})
	ch, err := NewOpenAI(m.URL, "k", nil).Stream(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	collect(t, ch)
	reqs := m.Requests()
	if len(reqs) != 1 {
		t.Fatalf("%d requests", len(reqs))
	}
	var body map[string]any
	if err := json.Unmarshal(reqs[0], &body); err != nil {
		t.Fatal(err)
	}
	return body
}

func TestTemperatureSent(t *testing.T) {
	for _, v := range []float64{0, 0.7} {
		body := sentBody(t, Request{Model: "m", Temperature: &v, Messages: []Message{{Role: User, Content: "hi"}}})
		if got, ok := body["temperature"]; !ok || got != v {
			t.Errorf("temperature %v: body has %v (%v)", v, got, ok)
		}
	}
}

func TestTemperatureOmitted(t *testing.T) {
	body := sentBody(t, Request{Model: "m", Messages: []Message{{Role: User, Content: "hi"}}})
	if _, ok := body["temperature"]; ok {
		t.Errorf("temperature sent: %v", body)
	}
}

func TestUsageDetails(t *testing.T) {
	m := testutil.NewMock(t, []string{
		`{"choices":[{"delta":{"content":"x"}}]}`, `{"choices":[{"delta":{},"finish_reason":"stop"}]}`,
		`{"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":4,"prompt_tokens_details":{"cached_tokens":6},"completion_tokens_details":{"reasoning_tokens":3}}}`, "[DONE]"})
	ch, err := NewOpenAI(m.URL, "", nil).Stream(context.Background(), Request{Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	for ev := range ch {
		if ev.Kind == Usage && (ev.PromptTokens != 10 || ev.CompletionTokens != 4 || ev.CachedTokens != 6 || ev.ReasoningTokens != 3) {
			t.Fatalf("usage event = %+v", ev)
		}
	}
}

func TestTextOnlyModelOmitsHistoryImages(t *testing.T) {
	m := testutil.NewMock(t, []string{delta("ok"), `{"choices":[{"delta":{},"finish_reason":"stop"}]}`, "[DONE]"})
	p := NewModelClient(m.URL, "k", nil, true)
	img := Image{MIME: "image/png", Data: []byte("px"), Width: 1, Height: 1}
	hist := []Message{
		{Role: User, Content: "look", Images: []Image{img}},
		{Role: Assistant, Content: "seen"},
		{Role: User, Content: "and now?"},
	}
	ch, err := p.Stream(context.Background(), Request{Model: "txt", Messages: hist})
	if err != nil {
		t.Fatalf("history images must not fail the request: %v", err)
	}
	collect(t, ch)
	reqs := m.Requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %d", len(reqs))
	}
	body := string(reqs[0])
	if strings.Contains(body, "image_url") || !strings.Contains(body, "[image omitted: model takes no images]") {
		t.Fatalf("body: %s", body)
	}
	// An image in the new message is still refused.
	hist[2].Images = []Image{img}
	if _, err := p.Stream(context.Background(), Request{Model: "txt", Messages: hist}); err == nil || !strings.Contains(err.Error(), "does not accept images") {
		t.Fatalf("new image: %v", err)
	}
}
