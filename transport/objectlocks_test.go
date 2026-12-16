package main

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestObjectLocks(t *testing.T) {
	synctest.Test(t, testObjectLocks)
}

func testObjectLocks(t *testing.T) {
	var locks objectLocks
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	release, err := locks.acquire(ctx, "parent/abc")
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"parent/abd", "other/abc"} {
		unlock, err := locks.acquire(ctx, key)
		if err != nil {
			release()
			t.Fatal(err)
		}
		unlock()
	}

	waiterCtx, cancelWaiter := context.WithCancel(ctx)
	defer cancelWaiter()
	result := make(chan error, 1)
	go func() {
		unlock, err := locks.acquire(waiterCtx, "parent/abc")
		if err == nil {
			unlock()
			result <- errors.New("second writer acquired a held lock")
			return
		}
		result <- err
	}()
	synctest.Wait()
	select {
	case err := <-result:
		release()
		t.Fatalf("waiting writer completed before cancellation: %v", err)
	default:
	}
	cancelWaiter()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	case <-ctx.Done():
		release()
		t.Fatal("waiting writer did not return after cancellation")
	}
	release()
	unlock, err := locks.acquire(ctx, "parent/abc")
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	if len(locks.entries) != 0 {
		t.Fatal("unused locks were retained")
	}
}
