// Package lmstudio checks and loads models on an LM Studio server. It never
// unloads anything.
package lmstudio

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/provider"
)

const (
	checkTimeout = 10 * time.Second
	loadTimeout  = 15 * time.Minute
)

var (
	cacheMu sync.Mutex
	cache   = map[string]bool{}
)

// Root returns the server root for a provider base URL: trailing slashes and
// a trailing "/v1" removed.
func Root(baseURL string) string {
	return strings.TrimSuffix(strings.TrimRight(baseURL, "/"), "/v1")
}

func do(ctx context.Context, timeout time.Duration, method, baseURL, path, apiKey string, body []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, Root(baseURL)+path, rd)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, &statusError{code: resp.StatusCode, msg: provider.OneLine(resp.StatusCode, b)}
	}
	return b, nil
}

type statusError struct {
	code int
	msg  string
}

func (e *statusError) Error() string { return e.msg }

var errShape = errors.New("not an LM Studio models response")

type modelList struct {
	Models []struct {
		Key       string            `json:"key"`
		Instances []json.RawMessage `json:"loaded_instances"`
	} `json:"models"`
}

func list(ctx context.Context, baseURL, apiKey string) (*modelList, error) {
	b, err := do(ctx, checkTimeout, http.MethodGet, baseURL, "/api/v1/models", apiKey, nil)
	if err != nil {
		return nil, err
	}
	var l modelList
	if err := json.Unmarshal(b, &l); err != nil || l.Models == nil {
		return nil, errShape
	}
	return &l, nil
}

// Loaded returns the keys of models that currently have a loaded instance.
func Loaded(ctx context.Context, baseURL, apiKey string) (map[string]bool, error) {
	l, err := list(ctx, baseURL, apiKey)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, m := range l.Models {
		if len(m.Instances) > 0 {
			out[m.Key] = true
		}
	}
	return out, nil
}

// Load loads modelID, keeping already-loaded models. It can take minutes.
func Load(ctx context.Context, baseURL, apiKey, modelID string) error {
	body, err := json.Marshal(map[string]string{"model": modelID})
	if err != nil {
		return err
	}
	_, err = do(ctx, loadTimeout, http.MethodPost, baseURL, "/api/v1/models/load", apiKey, body)
	return err
}

// IsLMStudio reports whether the server answers /api/v1/models in LM Studio's
// shape. Only definitive answers are cached per base URL: a matching 2xx
// (true), a 2xx of another shape or a 404 (false). Network errors, timeouts
// and other statuses (5xx such as a 530 tunnel error) return false uncached,
// so the next call asks again.
func IsLMStudio(ctx context.Context, baseURL, apiKey string) bool {
	isLM, _ := Detect(ctx, baseURL, apiKey)
	return isLM
}

// Detect distinguishes a recognized non-LM endpoint from a failed probe.
func Detect(ctx context.Context, baseURL, apiKey string) (bool, error) {
	key := Root(baseURL)
	cacheMu.Lock()
	v, ok := cache[key]
	cacheMu.Unlock()
	if ok {
		return v, nil
	}
	_, err := list(ctx, baseURL, apiKey)
	var se *statusError
	switch {
	case err == nil:
		v = true
	case errors.Is(err, errShape), errors.As(err, &se) && se.code == http.StatusNotFound:
		v = false
	default:
		return false, err
	}
	cacheMu.Lock()
	cache[key] = v
	cacheMu.Unlock()
	return v, nil
}
