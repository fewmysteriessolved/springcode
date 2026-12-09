package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"
)

type openAI struct {
	refusesImages   bool
	baseURL, apiKey string
	hc              *http.Client
}

// NewOpenAI returns a streaming OpenAI chat-completions client. A nil hc
// means a client with no overall timeout; cancel streams through ctx.
func NewOpenAI(baseURL, apiKey string, hc *http.Client) Provider {
	return NewModelClient(baseURL, apiKey, hc, false)
}

func NewModelClient(baseURL, apiKey string, hc *http.Client, refusesImages bool) Provider {
	if hc == nil {
		hc = &http.Client{}
	}
	return &openAI{baseURL: strings.TrimRight(baseURL, "/"), apiKey: apiKey, hc: hc, refusesImages: refusesImages}
}

type wireToolCall struct {
	Index    int    `json:"index"`
	ID       string `json:"id,omitempty"`
	Type     string `json:"type,omitempty"`
	Function struct {
		Name      string `json:"name,omitempty"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type wireMessage struct {
	Role       string         `json:"role"`
	Content    any            `json:"content"`
	ToolCalls  []wireToolCall `json:"tool_calls,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
}

func imageParts(text string, images []Image) []map[string]any {
	var parts []map[string]any
	if text != "" {
		parts = append(parts, map[string]any{"type": "text", "text": text})
	}
	for _, im := range images {
		url := "data:" + im.MIME + ";base64," + base64.StdEncoding.EncodeToString(im.Data)
		parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]string{"url": url}})
	}
	return parts
}

func buildBody(req Request) ([]byte, error) {
	msgs := make([]wireMessage, 0, len(req.Messages))
	var pending []Image
	for i, m := range req.Messages {
		wm := wireMessage{Role: string(m.Role), ToolCallID: m.ToolCallID}
		if m.Content != "" || len(m.ToolCalls) == 0 {
			c := m.Content
			wm.Content = &c
		}
		for i, tc := range m.ToolCalls {
			w := wireToolCall{Index: i, ID: tc.ID, Type: "function"}
			w.Function.Name = tc.Name
			w.Function.Arguments = tc.Args
			wm.ToolCalls = append(wm.ToolCalls, w)
		}
		if m.Role == ToolRole {
			pending = append(pending, m.Images...)
		} else if len(m.Images) > 0 {
			wm.Content = imageParts(m.Content, m.Images)
		}
		msgs = append(msgs, wm)
		if len(pending) > 0 && (i+1 == len(req.Messages) || req.Messages[i+1].Role != ToolRole) {
			msgs = append(msgs, wireMessage{Role: string(User), Content: imageParts("", pending)})
			pending = nil
		}
	}
	type fn struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  json.RawMessage `json:"parameters,omitempty"`
	}
	type tool struct {
		Type     string `json:"type"`
		Function fn     `json:"function"`
	}
	var tools []tool
	for _, t := range req.Tools {
		tools = append(tools, tool{"function", fn{t.Name, t.Description, t.Schema}})
	}
	return json.Marshal(struct {
		Model         string          `json:"model"`
		Messages      []wireMessage   `json:"messages"`
		Tools         []tool          `json:"tools,omitempty"`
		Temperature   *float64        `json:"temperature,omitempty"`
		Effort        string          `json:"reasoning_effort,omitempty"`
		Stream        bool            `json:"stream"`
		StreamOptions map[string]bool `json:"stream_options"`
	}{req.Model, msgs, tools, req.Temperature, req.ReasoningEffort, true, map[string]bool{"include_usage": true}})
}

func (o *openAI) Stream(ctx context.Context, req Request) (<-chan Event, error) {
	if o.refusesImages {
		// Images already in the history become a text note, so a model
		// switch cannot wedge the session; the newest message must not
		// carry any.
		msgs := slices.Clone(req.Messages)
		for i := range msgs {
			if len(msgs[i].Images) == 0 {
				continue
			}
			if i == len(msgs)-1 {
				return nil, fmt.Errorf("model %s does not accept images", req.Model)
			}
			n := len(msgs[i].Images)
			msgs[i].Images = nil
			for ; n > 0; n-- {
				msgs[i].Content = strings.TrimRight(msgs[i].Content, "\n") + "\n[image omitted: model takes no images]"
			}
		}
		req.Messages = msgs
	}
	body, err := buildBody(req)
	if err != nil {
		return nil, err
	}
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, o.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, streamBroke(err, o.apiKey)
	}
	hr.Header.Set("Content-Type", "application/json")
	hr.Header.Set("Accept", "text/event-stream")
	if o.apiKey != "" {
		hr.Header.Set("Authorization", "Bearer "+o.apiKey)
	}
	resp, err := o.hc.Do(hr)
	if err != nil {
		return nil, streamBroke(err, o.apiKey) // the URL or a header may carry the key
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		return nil, newHTTPError(resp.StatusCode, resp.Header, b, o.apiKey, time.Now())
	}
	ch := make(chan Event, 16)
	go func() {
		defer close(ch)
		defer resp.Body.Close()
		send := func(e Event) bool {
			select {
			case ch <- e:
				return true
			case <-ctx.Done():
				return false
			}
		}
		err := streamBroke(o.readStream(resp.Body, send), o.apiKey)
		if ctx.Err() != nil {
			return
		}
		send(Event{Kind: Done, Err: err})
	}()
	return ch, nil
}

type chunk struct {
	Choices []struct {
		Delta struct {
			Content          string `json:"content"`
			Reasoning        string `json:"reasoning_content"`
			Think            string `json:"reasoning"`
			ReasoningDetails []struct {
				Type    string `json:"type"`
				Summary string `json:"summary"`
			} `json:"reasoning_details"`
			ToolCalls []wireToolCall `json:"tool_calls"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	// Error is the server's failure in the middle of a stream: an object
	// with message, code and type, or a string.
	Error json.RawMessage `json:"error"`
	Usage *struct {
		PromptTokens     *int `json:"prompt_tokens"`
		CompletionTokens *int `json:"completion_tokens"`
		PromptDetails    struct {
			Cached int `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
		CompletionDetails struct {
			Reasoning int `json:"reasoning_tokens"`
		} `json:"completion_tokens_details"`
	} `json:"usage"`
}

// readStream parses SSE lines, sending events (except the final Done). It
// returns nil on a clean end and an error if the stream broke.
func (o *openAI) readStream(r io.Reader, send func(Event) bool) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	calls := map[int]*ToolCall{}
	flush := func() bool {
		idx := make([]int, 0, len(calls))
		for i := range calls {
			idx = append(idx, i)
		}
		sort.Ints(idx)
		for _, i := range idx {
			if !send(Event{Kind: ToolCallDone, Call: *calls[i]}) {
				return false
			}
		}
		calls = map[int]*ToolCall{}
		return true
	}
	finished := false
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			flush()
			return nil
		}
		var c chunk
		if err := json.Unmarshal([]byte(data), &c); err != nil {
			if finished { // the answer is complete: what follows is noise
				flush()
				return nil
			}
			return &Error{Msg: redact(fmt.Sprintf("bad stream chunk: %v", err), o.apiKey), Class: Retryable, Err: err}
		}
		if e := chunkError(c, o.apiKey); e != nil {
			if finished {
				flush()
				return nil
			}
			return e // with or without choices: an error
		}
		for _, ch := range c.Choices {
			r := ch.Delta.Reasoning
			if r == "" {
				r = ch.Delta.Think
			}
			var summary strings.Builder
			for _, detail := range ch.Delta.ReasoningDetails {
				if detail.Type == "reasoning.summary" {
					summary.WriteString(detail.Summary)
				}
			}
			if (r != "" || summary.Len() > 0) && !send(Event{Kind: ReasoningDelta, Text: r, Summary: summary.String()}) {
				return nil
			}
			if ch.Delta.Content != "" && !send(Event{Kind: TextDelta, Text: ch.Delta.Content}) {
				return nil
			}
			for _, tc := range ch.Delta.ToolCalls {
				cur := calls[tc.Index]
				first := cur == nil
				if first {
					cur = &ToolCall{}
					calls[tc.Index] = cur
				}
				if (first || tc.Function.Arguments != "") && !send(Event{Kind: ToolCallDelta, Text: tc.Function.Arguments}) {
					return nil
				}
				if tc.ID != "" {
					cur.ID = tc.ID
				}
				if tc.Function.Name != "" {
					cur.Name = tc.Function.Name
				}
				cur.Args += tc.Function.Arguments
			}
			if ch.FinishReason != nil && *ch.FinishReason != "" {
				finished = true
				if !flush() {
					return nil
				}
			}
		}
		if u := c.Usage; u != nil {
			ev := Event{Kind: Usage, CachedTokens: u.PromptDetails.Cached, ReasoningTokens: u.CompletionDetails.Reasoning}
			if u.PromptTokens != nil {
				ev.PromptTokens, ev.HasPromptTokens = *u.PromptTokens, true
			}
			if u.CompletionTokens != nil {
				ev.CompletionTokens, ev.HasCompletionTokens = *u.CompletionTokens, true
			}
			if !send(ev) {
				return nil
			}
		}
	}
	if err := sc.Err(); err != nil && !finished {
		return err
	}
	if !finished {
		return &Error{Msg: "stream ended unexpectedly", Class: Retryable, Err: io.ErrUnexpectedEOF}
	}
	flush()
	return nil
}
