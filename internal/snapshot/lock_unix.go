//go:build !windows

package snapshot

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// lockWait is how long a Take, Restore or Prune waits for another process (or
// tracker) that holds the shadow repo.
var lockWait = 5 * time.Second

// lockFile takes the shadow repo's lock file, so two springcode processes on
// one project do not write at once. The returned func releases it.
func (t *Tracker) lockFile(ctx context.Context) (func(), error) {
	f, err := os.OpenFile(filepath.Join(t.gitDir, "springcode.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(lockWait)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			f.Close()
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			f.Close()
			return nil, err
		}
		if time.Now().After(deadline) {
			f.Close()
			return nil, fmt.Errorf("snapshot repository is locked by another springcode (waited %v)", lockWait)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
