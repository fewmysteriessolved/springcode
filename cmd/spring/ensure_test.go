package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/config"
	"github.com/fewmysteriessolved/springcode/internal/ui"
)

// lmsServer is an LM Studio with model "big" not loaded until a load
// request; loads counts load requests.
func lmsServer(t *testing.T, loads *atomic.Int32) *config.Config {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/models":
			big := `[]`
			if loads.Load() > 0 {
				big = `[{"id":"big"}]`
			}
			w.Write([]byte(`{"models":[{"key":"big","loaded_instances":` + big + `},{"key":"small","loaded_instances":[{"id":"small"}]}]}`))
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

// Three sub-agents start on the same unloaded model at once: one prompt,
// one load; the others wait for it and then go on (ruling A16).
func TestEnsureModelSerialisedPerModel(t *testing.T) {
	var loads, asks atomic.Int32
	cfg := lmsServer(t, &loads)
	yes := func(context.Context, string, string) error {
		asks.Add(1)
		time.Sleep(50 * time.Millisecond) // the user takes a moment to answer
		return nil
	}
	ensure := ensureModel(cfg, yes)
	var wg sync.WaitGroup
	errs := make(chan error, 3)
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- ensure(context.Background(), "lms/big")
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	if asks.Load() != 1 || loads.Load() != 1 {
		t.Errorf("asks %d, loads %d; want 1 and 1", asks.Load(), loads.Load())
	}
}

// A sub-agent waiting for another's load stops waiting when it is cancelled.
func TestEnsureModelWaitHonoursCancel(t *testing.T) {
	var loads atomic.Int32
	cfg := lmsServer(t, &loads)
	release := make(chan struct{})
	started := make(chan struct{})
	slow := func(context.Context, string, string) error { close(started); <-release; return nil }
	ensure := ensureModel(cfg, slow)
	go ensure(context.Background(), "lms/big")
	<-started
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := ensure(ctx, "lms/big"); err == nil {
		t.Error("cancelled wait returned nil")
	}
	close(release)
}
