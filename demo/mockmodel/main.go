// Command mockmodel is a scripted OpenAI-compatible server for the README
// demo. It replays the same conversation on every run, streamed with small
// delays so it looks like a real model, which keeps the GIF reproducible.
//
// The Nth request of a session gets the Nth reply below; a request whose
// last message is from the user starts the script again.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
)

type chunk struct {
	data  string
	delay time.Duration
}

type reply []chunk

// words streams s a few words at a time into the content (or reasoning) field.
func words(field, s string, per time.Duration) reply {
	var r reply
	parts := strings.SplitAfter(s, " ")
	for i := 0; i < len(parts); i += 2 {
		end := min(i+2, len(parts))
		b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{
			"delta": map[string]string{field: strings.Join(parts[i:end], "")}}}})
		r = append(r, chunk{string(b), per})
	}
	return r
}

type call struct {
	id, name string
	args     any
}

func tools(calls ...call) reply {
	var tc []any
	for i, c := range calls {
		a, _ := json.Marshal(c.args)
		tc = append(tc, map[string]any{"index": i, "id": c.id, "type": "function",
			"function": map[string]string{"name": c.name, "arguments": string(a)}})
	}
	b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": tc}}}})
	return reply{{string(b), 150 * time.Millisecond}}
}

func end(reason string, prompt, completion int) reply {
	f, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{}, "finish_reason": reason}}})
	u, _ := json.Marshal(map[string]any{"choices": []any{}, "usage": map[string]int{"prompt_tokens": prompt, "completion_tokens": completion}})
	return reply{{string(f), 0}, {string(u), 0}, {"[DONE]", 0}}
}

func cat(rs ...reply) reply {
	var out reply
	for _, r := range rs {
		out = append(out, r...)
	}
	return out
}

const think = 60 * time.Millisecond
const speak = 45 * time.Millisecond

var script = []reply{
	cat(words("reasoning_content", "The tests fail. Let me read the greeting code and its test to see what they expect. ", think),
		tools(call{"c1", "read", map[string]string{"path": "greet.go"}},
			call{"c2", "read", map[string]string{"path": "greet_test.go"}}),
		end("tool_calls", 4210, 48)),
	cat(words("reasoning_content", "The test wants \"Hello, Ada!\" but Greeting returns \"Hello Ada!\". The comma is missing. ", think),
		tools(call{"c3", "edit", map[string]string{"path": "greet.go",
			"oldString": `return "Hello " + name + "!"`, "newString": `return "Hello, " + name + "!"`}}),
		end("tool_calls", 4890, 71)),
	cat(words("reasoning_content", "Now run the tests to confirm. ", think),
		tools(call{"c4", "shell", map[string]string{"command": "go test ./..."}}),
		end("tool_calls", 5120, 22)),
	cat(words("content", "Fixed. The test expects `Hello, Ada!`, but `Greeting` left out the comma. "+
		"It now reads:\n\n"+
		"```go\n"+
		"func Greeting(name string) string {\n"+
		"\tname = strings.TrimSpace(name)\n"+
		"\tif name == \"\" {\n"+
		"\t\tname = \"world\"\n"+
		"\t}\n"+
		"\treturn \"Hello, \" + name + \"!\"\n"+
		"}\n"+
		"```\n\n"+
		"- **Cause:** `\"Hello \"` was missing its comma\n"+
		"- **Fix:** one-line edit in `greet.go`\n"+
		"- **Check:** `go test ./...` passes", speak),
		end("stop", 5260, 41)),
}

func main() {
	addr := flag.String("addr", "127.0.0.1:7357", "listen address")
	flag.Parse()
	var mu sync.Mutex
	n := 0
	http.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Messages []struct{ Role string } `json:"messages"`
		}
		json.Unmarshal(body, &req)
		mu.Lock()
		if k := len(req.Messages); k > 0 && req.Messages[k-1].Role == "user" {
			n = 0
		}
		i := n
		n++
		mu.Unlock()
		if i >= len(script) {
			i = len(script) - 1
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		time.Sleep(400 * time.Millisecond) // time to first token
		for _, c := range script[i] {
			time.Sleep(c.delay)
			fmt.Fprintf(w, "data: %s\n\n", c.data)
			if fl != nil {
				fl.Flush()
			}
		}
	})
	log.Printf("mockmodel listening on %s", *addr)
	log.Fatal(http.ListenAndServe(*addr, nil))
}
