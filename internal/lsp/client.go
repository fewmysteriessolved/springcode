package lsp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"
)

// maxFrame bounds one message; a larger Content-Length is a protocol error.
const maxFrame = 64 << 20

// Client is one JSON-RPC connection over a pair of streams, with
// Content-Length framing. Requests the server sends are answered here; its
// notifications go to the handler.
type Client struct {
	w      io.Writer
	out    chan []byte   // frames to write; the writer goroutine owns w
	quit   chan struct{} // closed by Close
	stuck  chan struct{} // closed when a write took longer than writeTimeout or failed
	stuckO sync.Once
	closeO sync.Once
	notify func(method string, params json.RawMessage)

	mu      sync.Mutex
	nextID  int64
	pending map[int64]chan rpcMessage
	err     error
	done    chan struct{}
}

type rpcMessage struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// NewClient starts reading r. notify may be nil. Done closes when r ends.
func NewClient(r io.Reader, w io.Writer, notify func(method string, params json.RawMessage)) *Client {
	c := &Client{w: w, notify: notify, pending: map[int64]chan rpcMessage{}, done: make(chan struct{}),
		out: make(chan []byte, 256), quit: make(chan struct{}), stuck: make(chan struct{})}
	go c.read(bufio.NewReader(r))
	go c.write()
	return c
}

// writeTimeout is how long one write to the server may take before the
// connection counts as stuck (a server that stopped reading its input).
var writeTimeout = 2 * time.Second

// Stalled is closed when a write to the server took longer than
// writeTimeout, or failed.
func (c *Client) Stalled() <-chan struct{} { return c.stuck }

// Close stops the writer. A write still blocked ends when the server's input
// closes, which is the caller's to do.
func (c *Client) Close() { c.closeO.Do(func() { close(c.quit) }) }

func (c *Client) markStuck() { c.stuckO.Do(func() { close(c.stuck) }) }

// write is the only goroutine that writes to the server, so no caller, and
// not the reader, ever waits on the server's input.
func (c *Client) write() {
	for {
		select {
		case b := <-c.out:
			t := time.AfterFunc(writeTimeout, c.markStuck)
			_, err := c.w.Write(b)
			t.Stop()
			if err != nil {
				c.markStuck()
				return
			}
		case <-c.quit:
			return
		case <-c.done:
			return
		}
	}
}

// Done is closed when the connection ended (the server exited or broke the
// protocol).
func (c *Client) Done() <-chan struct{} { return c.done }

func (c *Client) read(r *bufio.Reader) {
	var err error
	for {
		var body []byte
		if body, err = readFrame(r); err != nil {
			break
		}
		var m rpcMessage
		if json.Unmarshal(body, &m) != nil {
			continue
		}
		switch {
		case m.Method != "" && len(m.ID) > 0:
			c.answer(m)
		case m.Method != "":
			if c.notify != nil {
				c.notify(m.Method, m.Params)
			}
		case len(m.ID) > 0:
			id, perr := strconv.ParseInt(string(m.ID), 10, 64)
			if perr != nil {
				continue
			}
			c.mu.Lock()
			ch := c.pending[id]
			delete(c.pending, id)
			c.mu.Unlock()
			if ch != nil {
				ch <- m
			}
		}
	}
	c.mu.Lock()
	c.err = err
	close(c.done)
	c.mu.Unlock()
}

// answer replies to a request of the server with an empty result: null, or
// for workspace/configuration an array of nulls, one per item.
func (c *Client) answer(m rpcMessage) {
	var result any
	if m.Method == "workspace/configuration" {
		var p struct {
			Items []json.RawMessage `json:"items"`
		}
		_ = json.Unmarshal(m.Params, &p)
		result = make([]any, len(p.Items))
	}
	resp := struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Result  any             `json:"result"`
	}{"2.0", m.ID, result}
	_ = c.send(resp)
}

func readFrame(r *bufio.Reader) ([]byte, error) {
	n := -1
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		if k, v, ok := strings.Cut(line, ":"); ok && strings.EqualFold(strings.TrimSpace(k), "content-length") {
			x, perr := strconv.Atoi(strings.TrimSpace(v))
			if perr != nil || x < 0 || x > maxFrame {
				return nil, errors.New("bad Content-Length")
			}
			n = x
		}
	}
	if n < 0 {
		return nil, errors.New("missing Content-Length")
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	return body, nil
}

func (c *Client) send(v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "Content-Length: %d\r\n\r\n", len(body))
	buf.Write(body)
	select {
	case c.out <- buf.Bytes():
		return nil
	default:
		return errors.New("language server input is backed up")
	}
}

// Notify sends a notification.
func (c *Client) Notify(method string, params any) error {
	return c.send(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

// Call sends a request and waits for its response, ctx, or the end of the
// connection.
func (c *Client) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	ch := make(chan rpcMessage, 1)
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	c.pending[id] = ch
	c.mu.Unlock()
	forget := func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}
	if err := c.send(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		forget()
		return nil, err
	}
	select {
	case m := <-ch:
		if m.Error != nil {
			return nil, fmt.Errorf("%s: %s", method, m.Error.Message)
		}
		return m.Result, nil
	case <-ctx.Done():
		forget()
		return nil, ctx.Err()
	case <-c.done:
		forget()
		return nil, errors.New("language server closed")
	}
}
