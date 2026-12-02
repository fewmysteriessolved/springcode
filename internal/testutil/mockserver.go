// Package testutil holds helpers shared by tests across packages.
package testutil

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// MockServer is an httptest.Server that replays scripted SSE responses and
// records the request bodies it receives.
type MockServer struct {
	*httptest.Server
	mu   sync.Mutex
	reqs [][]byte
}

// Requests returns a copy of the request bodies received so far, in order.
func (m *MockServer) Requests() [][]byte {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([][]byte(nil), m.reqs...)
}

// NewMock starts a server. Only POST requests count. Each script is the list of SSE `data:` payloads
// served for one request, in order. Requests beyond the scripts get a 500.
// The server is closed when the test ends.
func NewMock(t *testing.T, script ...[]string) *MockServer {
	t.Helper()
	m := &MockServer{}
	n := 0
	m.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			// Not a model request: the window lookup of LM Studio's models
			// endpoint, for one. It is neither counted nor answered.
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		m.mu.Lock()
		m.reqs = append(m.reqs, body)
		i := n
		n++
		m.mu.Unlock()
		// Authorization is deliberately not recorded in the body; tests that
		// need headers can use their own server.
		if i >= len(script) {
			http.Error(w, "no script for request", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		for _, p := range script[i] {
			fmt.Fprintf(w, "data: %s\n\n", p)
			if fl != nil {
				fl.Flush()
			}
		}
	}))
	t.Cleanup(m.Server.Close)
	return m
}
