package lsp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

// TestMain turns the test binary into a fake language server when
// FAKE_LSP is set: the manager's tests start it as the server command, so no
// real language server is ever needed.
func TestMain(m *testing.M) {
	if os.Getenv("FAKE_LSP") != "" {
		fakeServer()
		return
	}
	os.Exit(m.Run())
}

// fakeServer publishes, for every line of an opened or changed document, an
// error at the first "ERROR" and a warning at the first "WARN" (the message
// is the rest of the line). FAKE_LSP_MODE: silent (publishes nothing for
// files named quiet*), crash
// (exits on the first didOpen), early (publishes an empty list first), stale
// (follows each change with an empty publish for the previous version), stuck
// (stops reading its input after the handshake), deaf (ignores shutdown).
// FAKE_LSP_LOG gets one line per message received.
func fakeServer() {
	mode := os.Getenv("FAKE_LSP_MODE")
	logf, _ := os.OpenFile(os.Getenv("FAKE_LSP_LOG"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	logLine := func(f string, a ...any) {
		if logf != nil {
			fmt.Fprintf(logf, f+"\n", a...)
		}
	}
	logLine("pid %d", os.Getpid())
	r := bufio.NewReader(os.Stdin)
	send := func(v any) {
		b, _ := json.Marshal(v)
		fmt.Fprintf(os.Stdout, "Content-Length: %d\r\n\r\n%s", len(b), b)
	}
	publish := func(uri string, version int, text string, empty bool) {
		diags := []any{}
		if !empty {
			for i, line := range strings.Split(text, "\n") {
				for marker, sev := range map[string]int{"ERROR": 1, "WARN": 2} {
					if at := strings.Index(line, marker); at >= 0 {
						col := len(utf16.Encode([]rune(line[:at])))
						diags = append(diags, map[string]any{
							"range":    map[string]any{"start": map[string]any{"line": i, "character": col}, "end": map[string]any{"line": i, "character": col + 1}},
							"severity": sev,
							"message":  "problem:" + strings.TrimSpace(line[at+len(marker):]),
						})
					}
				}
			}
		}
		send(map[string]any{"jsonrpc": "2.0", "method": "textDocument/publishDiagnostics", "params": map[string]any{"uri": uri, "version": version, "diagnostics": diags}})
	}
	for {
		body, err := readFrame(r)
		if err != nil {
			return
		}
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(body, &m)
		if m.Method == "" {
			logLine("response")
			continue
		}
		logLine("%s", m.Method)
		switch m.Method {
		case "initialize":
			var p struct {
				RootURI string         `json:"rootUri"`
				Init    map[string]any `json:"initializationOptions"`
			}
			_ = json.Unmarshal(m.Params, &p)
			ib, _ := json.Marshal(p.Init)
			logLine("root %s", p.RootURI)
			logLine("init %s", ib)
			send(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{"capabilities": map[string]any{"textDocumentSync": 1}}})
		case "initialized":
			if mode == "stuck" {
				// Stops reading its input for good.
				send(map[string]any{"jsonrpc": "2.0", "id": 100, "method": "window/workDoneProgress/create", "params": map[string]any{}})
				time.Sleep(time.Hour)
			}
			send(map[string]any{"jsonrpc": "2.0", "id": 100, "method": "workspace/configuration", "params": map[string]any{"items": []any{map[string]any{}}}})
			send(map[string]any{"jsonrpc": "2.0", "id": 101, "method": "window/workDoneProgress/create", "params": map[string]any{"token": "t"}})
		case "textDocument/didOpen", "textDocument/didChange":
			switch mode {
			case "silent":
				if strings.Contains(p0(m.Params), "quiet") {
					continue
				}
			case "crash":
				os.Exit(3)
			}
			var p struct {
				TextDocument struct {
					URI     string `json:"uri"`
					Version int    `json:"version"`
					Text    string `json:"text"`
				} `json:"textDocument"`
				ContentChanges []struct {
					Text string `json:"text"`
				} `json:"contentChanges"`
			}
			_ = json.Unmarshal(m.Params, &p)
			text := p.TextDocument.Text
			if len(p.ContentChanges) > 0 {
				text = p.ContentChanges[0].Text
			}
			if mode == "early" {
				publish(p.TextDocument.URI, p.TextDocument.Version, text, true)
				time.Sleep(100 * time.Millisecond)
			}
			publish(p.TextDocument.URI, p.TextDocument.Version, text, false)
			if mode == "stale" && p.TextDocument.Version > 1 {
				// A late publish about the text before this one.
				publish(p.TextDocument.URI, p.TextDocument.Version-1, "", true)
			}
		case "shutdown":
			if mode == "deaf" {
				continue
			}
			send(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": nil})
		case "exit":
			if mode == "deaf" {
				continue
			}
			return
		}
	}
}

// p0 is the params as text, to look for a file name in.
func p0(b json.RawMessage) string { return string(b) }
