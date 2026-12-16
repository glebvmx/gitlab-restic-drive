package main

import (
	"context"
	"sync"
)

// objectLocks serializes mutations of the same Drive object.
type objectLocks struct {
	mu      sync.Mutex
	entries map[string]*objectLock
}

type objectLock struct {
	held chan struct{}
	refs int
}

func (locks *objectLocks) acquire(ctx context.Context, key string) (func(), error) {
	locks.mu.Lock()
	entry := locks.entries[key]
	if entry == nil {
		entry = &objectLock{held: make(chan struct{}, 1)}
		if locks.entries == nil {
			locks.entries = make(map[string]*objectLock)
		}
		locks.entries[key] = entry
	}
	entry.refs++
	locks.mu.Unlock()

	releaseReference := func() {
		locks.mu.Lock()
		defer locks.mu.Unlock()
		entry.refs--
		if entry.refs == 0 {
			delete(locks.entries, key)
		}
	}
	select {
	case entry.held <- struct{}{}:
		unlock := func() {
			<-entry.held
			releaseReference()
		}
		if err := ctx.Err(); err != nil {
			unlock()
			return nil, err
		}
		return unlock, nil
	case <-ctx.Done():
		releaseReference()
		return nil, ctx.Err()
	}
}
