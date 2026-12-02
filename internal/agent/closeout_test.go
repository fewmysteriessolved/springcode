package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/agents"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/testutil"
)

func TestCloseoutOverflowPartial(t *testing.T) {
	for _, keep := range []bool{false, true} {
		t.Run(map[bool]string{false: "replace", true: "print"}[keep], func(t *testing.T) {
			a, fp := compactAgent(t, 6, routed(func(n int, _ provider.Request) []provider.Event {
				if n == 0 {
					return append([]provider.Event{{Kind: provider.TextDelta, Text: "partial answer"}}, overflowEvents()...)
				}
				return textReply("replacement answer")
			}))
			a.Window = nil
			a.KeepPartial = keep
			evs := drain(t, run(context.Background(), a, "next"))
			d := lastDone(t, evs)
			if keep {
				if d.Err == nil || !d.Interrupted || summaryRequests(fp) != 0 {
					t.Fatalf("print retried: %+v", d)
				}
			} else {
				if d.Err != nil || summaryRequests(fp) == 0 || len(retries(evs)) != 1 {
					t.Fatalf("replacement failed: %+v", d)
				}
			}
			ms := a.Session.View()
			last := ms[len(ms)-1].Content
			if keep && !strings.Contains(last, "partial answer") {
				t.Fatal(last)
			}
			if !keep && last != "replacement answer" {
				t.Fatal(last)
			}
		})
	}
}

func TestCloseoutSnapshotRecordFailure(t *testing.T) {
	a, dir := newAgent(t, testutil.NewMock(t), nil)
	step, e := a.Session.BeginStep("go", "")
	if e != nil {
		t.Fatal(e)
	}
	a.turnStep.Store(int64(step))
	sn := &snapper{}
	a.Snap = func(ctx context.Context) (string, error) {
		tree, e := sn.take(ctx)
		if sn.calls() == 1 {
			// The snapshot succeeds, but its journal has disappeared before AddSnap.
			if e := os.Remove(filepath.Join(dir, ".sessions", a.Session.Metadata().ID+".jsonl")); e != nil {
				t.Fatal(e)
			}
		}
		return tree, e
	}
	e = (&stepSnap{a: a, before: "before"}).finish()
	if e == nil || !strings.Contains(e.Error(), "record recovery snapshots") {
		t.Fatalf("lost snapshot record: %v", e)
	}
}

func TestCloseoutShutdownDuringFailedAdmission(t *testing.T) {
	a, dir := newAgent(t, testutil.NewMock(t), nil)
	r := newRunner(t, a, []agents.Def{museDef()}, map[string]provider.Provider{"local/muse": seqProv(textReply("done"))}, 3, nil)
	entered, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, e := r.StartWith(context.Background(), "muse", "d", "p", "", false, func() (int, error) { close(entered); <-release; return 0, errors.New("admission failed") })
		done <- e
	}()
	<-entered
	// begin runs after the child journal exists. Close must wait for rollback.
	closed := r.CloseWithin(20 * time.Millisecond)
	close(release)
	if e := <-done; e == nil {
		t.Fatal("failed admission accepted")
	}
	r.Close()
	if closed {
		t.Fatal("shutdown passed an in-flight admission")
	}
	files, e := filepath.Glob(filepath.Join(dir, ".sessions", "*.jsonl"))
	if e != nil {
		t.Fatal(e)
	}
	count := 0
	for range files {
		count++
	}
	if count != 1 {
		t.Fatalf("orphan journals: %v", files)
	}
	for range a.Session.Steps() {
		t.Fatal("orphan parent step")
	}
}
