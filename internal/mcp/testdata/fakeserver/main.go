// Command fakeserver is a minimal MCP server over stdio, used by the mcp
// package's integration tests to exercise springcode's client against a real
// subprocess. It speaks just enough of the protocol: initialize, tools/list
// and tools/call for three tools (echo, boom, env).
//
// Environment knobs: FAKE_STDERR is written to stderr at start; FAKE_DIE is
// written to stderr and the process exits 1 at once; FAKE_EXIT_AFTER=N exits
// after answering N tool calls.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
)

var exitAfter, calls int

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
}

var out = bufio.NewWriter(os.Stdout)

func respond(id json.RawMessage, result any, err *rpcError) {
	m := map[string]any{"jsonrpc": "2.0"}
	if len(id) > 0 {
		m["id"] = id
	}
	if err != nil {
		m["error"] = err
	} else {
		m["result"] = result
	}
	b, _ := json.Marshal(m)
	out.Write(append(b, '\n'))
	_ = out.Flush()
}

func main() {
	if s := os.Getenv("FAKE_STDERR"); s != "" {
		fmt.Fprintln(os.Stderr, s)
	}
	if s := os.Getenv("FAKE_DIE"); s != "" {
		fmt.Fprintln(os.Stderr, s)
		os.Exit(1)
	}
	exitAfter, _ = strconv.Atoi(os.Getenv("FAKE_EXIT_AFTER"))
	in := bufio.NewReader(os.Stdin)
	for {
		line, rerr := in.ReadString('\n')
		if len(line) > 0 {
			handle(line)
		}
		if rerr != nil {
			return
		}
	}
}

func handle(line string) {
	var req request
	if json.Unmarshal([]byte(line), &req) != nil {
		return
	}
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		json.Unmarshal(req.Params, &p)
		respond(req.ID, map[string]any{
			// Echo the client's choice: the fake supports whatever was asked.
			"protocolVersion": p.ProtocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "fakeserver", "version": "0.1"},
		}, nil)
	case "notifications/initialized":
		// A notification: no response.
	case "ping":
		respond(req.ID, map[string]any{}, nil)
	case "tools/list":
		respond(req.ID, map[string]any{"tools": []map[string]any{
			{"name": "echo", "description": "Echo the input back.",
				"inputSchema": map[string]any{"type": "object",
					"properties": map[string]any{"text": map[string]any{"type": "string"}}}},
			{"name": "boom", "description": "Always fails.",
				"inputSchema": map[string]any{"type": "object"}},
			{"name": "env", "description": "Return the FAKE_ECHO environment variable.",
				"inputSchema": map[string]any{"type": "object"}},
		}}, nil)
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		json.Unmarshal(req.Params, &p)
		switch p.Name {
		case "echo":
			text, _ := p.Arguments["text"].(string)
			respond(req.ID, map[string]any{"content": []map[string]any{{"type": "text", "text": text}}}, nil)
		case "boom":
			respond(req.ID, map[string]any{
				"content": []map[string]any{{"type": "text", "text": "it broke"}},
				"isError": true,
			}, nil)
		case "env":
			respond(req.ID, map[string]any{"content": []map[string]any{{"type": "text", "text": os.Getenv("FAKE_ECHO")}}}, nil)
		default:
			respond(req.ID, nil, &rpcError{Code: -32602, Message: "unknown tool"})
		}
		calls++
		if exitAfter > 0 && calls >= exitAfter {
			os.Exit(0)
		}
	default:
		if len(req.ID) > 0 {
			respond(req.ID, nil, &rpcError{Code: -32601, Message: "method not found"})
		}
	}
}
