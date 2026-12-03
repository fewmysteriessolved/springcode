package main

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/agents"
	"github.com/fewmysteriessolved/springcode/internal/config"
	"github.com/fewmysteriessolved/springcode/internal/lmstudio"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/tokens"
	"github.com/fewmysteriessolved/springcode/internal/usage"
)

// summarizerCheck bounds the look at LM Studio before a summary.
const summarizerCheck = 2 * time.Second

// printWindowWait is the longest --print waits for a window lookup.
const printWindowWait = 2 * time.Second

// compactionSummarizer is where summaries are asked for: the model of the
// agent named `compaction` (a config block or a file; hidden counts), else
// nil, which is the current model. A model that cannot be used (unknown or
// not supported) gives the current model with one note; one that LM Studio
// has not loaded, or that cannot be checked in 2 s, gives it silently. It
// never loads a model. The second function is the window of the model the
// first returned, 0 when unknown.
func compactionSummarizer(cfg *config.Config, ulog *usage.Log, defs []agents.Def, parent *agent.Agent, wins *tokens.Windows, note func(string)) (func() (provider.Provider, string), func(model string) int) {
	var d *agents.Def
	for i := range defs {
		if defs[i].Name == "compaction" {
			d = &defs[i]
		}
	}
	if d == nil || d.Model == "" {
		return nil, nil
	}
	var once sync.Once
	sum := func() (provider.Provider, string) {
		p, m, ok, err := sideModel(cfg, d.Model)
		if err != nil {
			once.Do(func() {
				msg := d.ModelError(err).Error()
				if !strings.HasPrefix(msg, "agent ") {
					msg = "agent compaction: " + msg
				}
				note(msg + "; summaries use the current model")
			})
			return nil, ""
		}
		if !ok {
			return nil, ""
		}
		wins.Get(d.Model, m, p.BaseURL, p.APIKey) // starts the lookup of its window
		return ulog.Wrap(provider.NewModelClient(p.BaseURL, p.APIKey, nil, m.RefusesImages), cfg.BaseRef(d.Model), parent.UsageMeta("compact")), m.ModelID
	}
	// The window of the model a call returned: no state is shared between
	// calls.
	return sum, func(model string) int {
		p, m, err := cfg.Resolve(d.Model)
		if err != nil || m.ModelID != model {
			return 0
		}
		return wins.Get(d.Model, m, p.BaseURL, p.APIKey)
	}
}

// sideModel is ref, a provider/model, for a request of springcode's own
// (a summary, a title), without ever loading a model. err says the model is
// unknown or not supported. ok is false when it must not be used though
// nothing is wrong: LM Studio has not loaded it, or could not say within 2 s.
func sideModel(cfg *config.Config, ref string) (p config.Provider, m config.Model, ok bool, err error) {
	p, m, err = cfg.Resolve(ref)
	if err == nil && !p.Supported {
		err = &unsupported{p.ID}
	}
	if err != nil {
		return p, m, false, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), summarizerCheck)
	defer cancel()
	isLM, err := lmstudio.Detect(ctx, p.BaseURL, p.APIKey)
	if err != nil {
		return p, m, false, nil
	}
	if isLM {
		loaded, err := lmstudio.Loaded(ctx, p.BaseURL, p.APIKey)
		if err != nil || !loaded[m.ModelID] {
			return p, m, false, nil
		}
	}
	return p, m, true, nil
}

// titleModel is where session titles are asked for: the model of the agent
// named `title`, else `small_model`, else nil, which is the current model.
// A model that cannot be used gives the current model, silently (nothing is
// worth a note here). It never loads a model.
func titleModel(cfg *config.Config, ulog *usage.Log, defs []agents.Def) func() (provider.Provider, string) {
	ref := cfg.SmallModel
	for i := range defs {
		if defs[i].Name == "title" && defs[i].Model != "" {
			ref = defs[i].Model
		}
	}
	if ref == "" {
		return nil
	}
	return func() (provider.Provider, string) {
		p, m, ok, err := sideModel(cfg, ref)
		if err != nil || !ok {
			return nil, ""
		}
		return ulog.Wrap(provider.NewModelClient(p.BaseURL, p.APIKey, nil, m.RefusesImages), cfg.BaseRef(ref), nil), m.ModelID // the request brings its own meta (usage.WithMeta)
	}
}

type unsupported struct{ id string }

func (u *unsupported) Error() string { return "provider " + u.id + " is not supported yet" }

// waitWindow starts the lookup of the window of ref, if it is not
// configured, and waits for it, at most printWindowWait.
func waitWindow(cfg *config.Config, wins *tokens.Windows, ref string) {
	p, m, err := cfg.Resolve(ref)
	if err != nil || m.Context > 0 {
		return
	}
	done := make(chan struct{})
	go func() {
		wins.Lookup(ref, m, p.BaseURL, p.APIKey)
		close(done)
	}()
	t := time.NewTimer(printWindowWait)
	defer t.Stop()
	select {
	case <-done:
	case <-t.C:
	}
}

// stallModel is where the stall check is asked: stall_check.model, else nil,
// which is the current model. A model that cannot be used (unknown, not
// supported, not loaded in LM Studio) gives the current model, with one note
// when it is unknown or not supported. It never loads a model.
func stallModel(cfg *config.Config, ulog *usage.Log, note func(string)) func() (provider.Provider, string) {
	ref := cfg.Stall.Model
	if ref == "" {
		return nil
	}
	var once sync.Once
	return func() (provider.Provider, string) {
		p, m, ok, err := sideModel(cfg, ref)
		if err != nil {
			once.Do(func() { note("stall check: " + err.Error() + "; using the current model") })
			return nil, ""
		}
		if !ok {
			return nil, ""
		}
		return ulog.Wrap(provider.NewModelClient(p.BaseURL, p.APIKey, nil, m.RefusesImages), cfg.BaseRef(ref), nil), m.ModelID // the request brings its own meta (usage.WithMeta)
	}
}
