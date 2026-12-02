package tokens

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/config"
)

func TestWindowsConfigWins(t *testing.T) {
	w := &Windows{Fetch: func(config.Model, string, string) int { t.Fatal("no lookup with a configured window"); return 0 }}
	if n := w.Get("p/m", config.Model{Context: 8000}, "http://x", ""); n != 8000 {
		t.Fatalf("got %d", n)
	}
}

func TestWindowsLookupOncePerRef(t *testing.T) {
	var calls atomic.Int32
	w := &Windows{Fetch: func(config.Model, string, string) int { calls.Add(1); return 4096 }}
	m := config.Model{ModelID: "x"}
	if n := w.Lookup("p/x", m, "u", ""); n != 4096 {
		t.Fatalf("got %d", n)
	}
	w.Lookup("p/x", m, "u", "")
	if n := w.Get("p/x", m, "u", ""); n != 4096 || calls.Load() != 1 {
		t.Fatalf("window %d after %d lookups", n, calls.Load())
	}
}

func TestWindowsGetIsUnknownUntilItAnswers(t *testing.T) {
	release := make(chan struct{})
	var calls atomic.Int32
	w := &Windows{Fetch: func(config.Model, string, string) int { calls.Add(1); <-release; return 2048 }}
	m := config.Model{ModelID: "x"}
	if n := w.Get("p/x", m, "u", ""); n != 0 {
		t.Fatalf("got %d before the answer", n)
	}
	w.Get("p/x", m, "u", "") // still in flight: no second lookup
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for w.Get("p/x", m, "u", "") != 2048 {
		if time.Now().After(deadline) {
			t.Fatal("never answered")
		}
		time.Sleep(time.Millisecond)
	}
	if calls.Load() != 1 {
		t.Fatalf("%d lookups", calls.Load())
	}
}

func TestWindowsFailureRemembered60s(t *testing.T) {
	now := time.Unix(1000, 0)
	var calls atomic.Int32
	w := &Windows{Now: func() time.Time { return now }, Fetch: func(config.Model, string, string) int { calls.Add(1); return 0 }}
	m := config.Model{ModelID: "x"}
	w.Lookup("p/x", m, "u", "")
	w.Lookup("p/x", m, "u", "")
	if calls.Load() != 1 {
		t.Fatalf("%d lookups within 60 s", calls.Load())
	}
	now = now.Add(61 * time.Second)
	w.Lookup("p/x", m, "u", "")
	if calls.Load() != 2 {
		t.Fatalf("%d lookups after 60 s", calls.Load())
	}
}

func TestCompactLabel(t *testing.T) {
	for _, c := range []struct {
		before, after int
		est           bool
		want          string
	}{
		{91000, 18000, false, "compacted · 91k → ~18k tok"},
		{91000, 18000, true, "compacted · ~91k → ~18k tok"},
		{900, 120, false, "compacted · 900 → ~120 tok"},
		{2100, 1500, false, "compacted · 2.1k → ~1.5k tok"},
	} {
		if got := CompactLabel(c.before, c.after, c.est); got != c.want {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
}
