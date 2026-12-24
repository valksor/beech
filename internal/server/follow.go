package server

import (
	"context"
	"time"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/follow"
	"github.com/valksor/beech/internal/store"
)

// A test shortens these. A source is due one hour after its check, and each look finds that.
var checkDelay, checkInterval = 10 * time.Second, time.Minute

// keepFollowed checks the followed sources until ctx ends. The watcher of the server sees what it changes.
func keepFollowed(ctx context.Context, caller catalog.Caller) {
	home, err := store.Open()
	if err != nil {
		return // reason: each answer of the tools reports it
	}
	var directory string
	if caller.DirErr == nil {
		directory = caller.Dir
	}
	timer := time.NewTimer(checkDelay)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		// reason: the server has no log, and what concerns a source is in state.json
		_ = follow.Check(ctx, home, directory)
		timer.Reset(checkInterval)
	}
}
