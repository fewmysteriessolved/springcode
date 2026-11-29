package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/config"
	"github.com/fewmysteriessolved/springcode/internal/ui"
)

// lmsServer is an LM Studio with model "big" not loaded; loads counts
// load requests.
func lmsServer(t *testing.T, loads *atomic.Int32) *config.Config {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/models":
			w.Write([]byte(`{"models":[{"key":"big","loaded_instances":[]},{"key":"small","loaded_instances":[{"id":"small"}]}]}`))
		case "/api/v1/models/load":
			loads.Add(1)
			w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return &config.Config{Providers: map[string]config.Provider{
		"lms": {ID: "lms", Name: "LM Studio", BaseURL: srv.URL + "/v1", Supported: true,
			Models: map[string]config.Model{"big": {ModelID: "big"}, "small": {ModelID: "small"}}},
	}}
}

func TestEnsureModelAsksThenLoads(t *testing.T) {
	var loads atomic.Int32
	cfg := lmsServer(t, &loads)
	var asked string
	yes := func(_ context.Context, model, prov string) error { asked = "load " + model + " on " + prov; return nil }
	if err := ensureModel(cfg, yes)(context.Background(), "lms/big"); err != nil {
		t.Fatal(err)
	}
	if asked != "load big on LM Studio" || loads.Load() != 1 {
		t.Errorf("asked %q, loads %d", asked, loads.Load())
	}
	asked = ""
	if err := ensureModel(cfg, yes)(context.Background(), "lms/small"); err != nil || asked != "" {
		t.Errorf("loaded model: err=%v asked=%q", err, asked)
	}
}

func TestEnsureModelDeclined(t *testing.T) {
	var loads atomic.Int32
	cfg := lmsServer(t, &loads)
	no := func(context.Context, string, string) error { return ui.ErrNotLoaded }
	if err := ensureModel(cfg, no)(context.Background(), "lms/big"); err != ui.ErrNotLoaded || loads.Load() != 0 {
		t.Errorf("err=%v loads=%d", err, loads.Load())
	}
}
