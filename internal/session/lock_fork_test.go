package session

import (
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A flock belongs to the open file description. A child forked while the
// lock is held keeps a copy of it until its exec, so closing the lock's
// descriptor alone left the journal "locked" for a moment and a mutation
// that does not wait (Commit, BeginStep) failed with EAGAIN. Releasing must
// unlock explicitly.
func TestLockReleasedWhileChildrenFork(t *testing.T) {
	truth, err := exec.LookPath("true")
	if err != nil {
		t.Skip("no true(1)")
	}
	path := filepath.Join(t.TempDir(), "s.jsonl")
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					exec.Command(truth).Run()
				}
			}
		}()
	}
	var fails atomic.Int32
	end := time.Now().Add(time.Second)
	for time.Now().Before(end) {
		a, err := lockSession(path)
		if err != nil {
			fails.Add(1)
			continue
		}
		a.Close()
		b, err := lockSession(path)
		if err != nil {
			fails.Add(1)
			continue
		}
		b.Close()
	}
	close(stop)
	wg.Wait()
	if n := fails.Load(); n > 0 {
		t.Fatalf("%d lock attempts failed right after a release", n)
	}
}
