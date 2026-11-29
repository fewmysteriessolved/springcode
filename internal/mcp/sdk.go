package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/fewmysteriessolved/springcode/internal/config"
)

// version is reported to servers in the initialize handshake.
const version = "0.1"

// stopGrace is how long a closing local server gets after stdin closes, and
// again after SIGTERM, before it is killed.
const stopGrace = time.Second

// dial opens one connection to cfg and returns its Session. The context
// bounds the whole connect: process start (stdio) or HTTP round trips
// (remote) plus the initialize handshake. A local server's stderr goes to
// stderr.
func dial(ctx context.Context, name string, cfg config.MCPServer, stderr io.Writer) (Session, error) {
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "springcode", Version: version}, nil)
	var t mcpsdk.Transport
	if kindOf(cfg) == "remote" {
		if cfg.URL == "" {
			return nil, fmt.Errorf("server %q has no url", name)
		}
		t = &mcpsdk.StreamableClientTransport{Endpoint: cfg.URL, HTTPClient: headerClient(cfg.Headers)}
	} else {
		if len(cfg.Command) == 0 {
			return nil, fmt.Errorf("server %q has no command", name)
		}
		cmd := exec.Command(cfg.Command[0], cfg.Command[1:]...)
		if cfg.Cwd != "" {
			cmd.Dir = cfg.Cwd
		}
		env := os.Environ()
		for k, v := range cfg.Environment {
			env = append(env, k+"="+v)
		}
		cmd.Env = env
		cmd.Stderr = stderr
		cmd.WaitDelay = stopGrace // a grandchild holding stderr must not stall Close
		t = &mcpsdk.CommandTransport{Command: cmd, TerminateDuration: stopGrace}
	}
	cs, err := client.Connect(ctx, t, nil)
	if err != nil {
		return nil, err
	}
	return &sdkSession{cs: cs}, nil
}

// headerClient returns an http.Client that adds the configured headers to
// every request; nil when there are none.
func headerClient(headers map[string]string) *http.Client {
	if len(headers) == 0 {
		return nil
	}
	return &http.Client{Transport: headerRoundTripper{headers: headers}}
}

type headerRoundTripper struct{ headers map[string]string }

func (h headerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	for k, v := range h.headers {
		req.Header.Set(k, v)
	}
	return http.DefaultTransport.RoundTrip(req)
}

// sdkSession adapts an SDK client session to Session.
type sdkSession struct {
	cs *mcpsdk.ClientSession
}

func (s *sdkSession) ListTools(ctx context.Context) ([]ToolInfo, error) {
	var out []ToolInfo
	cursor := ""
	for {
		res, err := s.cs.ListTools(ctx, &mcpsdk.ListToolsParams{Cursor: cursor})
		if err != nil {
			return nil, err
		}
		for _, t := range res.Tools {
			out = append(out, ToolInfo{Name: t.Name, Description: t.Description, Schema: schemaJSON(t.InputSchema)})
		}
		if res.NextCursor == "" {
			return out, nil
		}
		cursor = res.NextCursor
	}
}

// schemaJSON marshals the server's input schema to JSON; {} when it sent none.
func schemaJSON(v any) json.RawMessage {
	if v == nil {
		return json.RawMessage("{}")
	}
	b, err := json.Marshal(v)
	if err != nil || len(b) == 0 || string(b) == "null" {
		return json.RawMessage("{}")
	}
	return b
}

func (s *sdkSession) CallTool(ctx context.Context, name string, args map[string]any) (string, bool, error) {
	res, err := s.cs.CallTool(ctx, &mcpsdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		if errors.Is(err, mcpsdk.ErrConnectionClosed) || errors.Is(err, io.EOF) {
			err = fmt.Errorf("%w: %v", ErrConnectionLost, err)
		}
		return "", false, err
	}
	var b strings.Builder
	skipped := 0
	for _, c := range res.Content {
		if tc, ok := c.(*mcpsdk.TextContent); ok {
			b.WriteString(tc.Text)
		} else {
			skipped++ // images and resources: no display support yet
		}
	}
	if skipped > 0 {
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "[%d non-text result(s) omitted]", skipped)
	}
	return b.String(), res.IsError, nil
}

func (s *sdkSession) Close() error { return s.cs.Close() }

// Wait returns when the connection ends, by either side.
func (s *sdkSession) Wait() error { return s.cs.Wait() }
