package main

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/agents"
	"github.com/fewmysteriessolved/springcode/internal/config"
)

// lmsCounting is an LM Studio server where "small" is loaded and "big" is
// not; it counts every request that would load a model or generate text.
func lmsCounting(t *testing.T, bad *atomic.Int32) *config.Config {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/models":
			w.Write([]byte(`{"models":[{"key":"big","loaded_instances":[]},{"key":"small","loaded_instances":[{"id":"small"}]}]}`))
		default:
			bad.Add(1)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return &config.Config{Titles: true, Providers: map[string]config.Provider{
		"lms": {ID: "lms", Name: "LM Studio", BaseURL: srv.URL + "/v1", Supported: true,
			Models: map[string]config.Model{"big": {ModelID: "big"}, "small": {ModelID: "small"}}},
		"nope": {ID: "nope", BaseURL: srv.URL + "/v1", Supported: false,
			Models: map[string]config.Model{"x": {ModelID: "x"}}},
	}}
}

func titleDefs(model string) []agents.Def {
	return []agents.Def{{Name: "title", Hidden: true, Model: model}}
}

func TestTitleModelChain(t *testing.T) {
	var bad atomic.Int32
	cfg := lmsCounting(t, &bad)
	model := func(c *config.Config, defs []agents.Def) string {
		sel := titleModel(c, nil, defs)
		if sel == nil {
			return "<current>"
		}
		p, m := sel()
		if p == nil {
			return "<current>"
		}
		return m
	}
	if got := model(cfg, nil); got != "<current>" {
		t.Errorf("nothing configured: %s", got)
	}
	cfg.SmallModel = "lms/small"
	if got := model(cfg, nil); got != "small" {
		t.Errorf("small_model: %s", got)
	}
	cfg.SmallModel = "lms/big"
	if got := model(cfg, titleDefs("lms/small")); got != "small" {
		t.Errorf("the title agent wins over small_model: %s", got)
	}
	if got := model(cfg, []agents.Def{{Name: "title", Hidden: true}}); got != "<current>" {
		t.Errorf("a title agent without a model leaves small_model, which is not loaded: %s", got)
	}
	// Not loaded, unknown, unsupported: the current model.
	for _, ref := range []string{"lms/big", "lms/missing", "ghost/x", "nope/x"} {
		cfg.SmallModel = ""
		if got := model(cfg, titleDefs(ref)); got != "<current>" {
			t.Errorf("%s: %s", ref, got)
		}
	}
	if bad.Load() != 0 {
		t.Fatalf("%d requests to load or generate", bad.Load())
	}
}

func TestTitleModelUnreachable(t *testing.T) {
	cfg := &config.Config{Providers: map[string]config.Provider{
		"lms": {ID: "lms", BaseURL: "http://127.0.0.1:1/v1", Supported: true, Models: map[string]config.Model{"a": {ModelID: "a"}}},
	}}
	sel := titleModel(cfg, nil, titleDefs("lms/a"))
	if p, _ := sel(); p != nil {
		t.Fatal("a server that cannot be checked gives the current model")
	}
}
