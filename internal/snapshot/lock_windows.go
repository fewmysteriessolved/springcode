//go:build windows

package snapshot

import (
	"context"
	"time"
)

// lockWait is how long a Take, Restore or Prune waits for another process.
var lockWait = 5 * time.Second

// lockFile does not lock on Windows: the tracker's own mutex still serialises
// one process, and git's own lock files protect the repository.
func (t *Tracker) lockFile(context.Context) (func(), error) { return func() {}, nil }
