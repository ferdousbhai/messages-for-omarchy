package main

import (
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/lock"
)

// Connections that will not end do not keep a command from closing: after
// closeWait it lets go of the store and goes on to its exit.
func TestCloseDoesNotWaitForEver(t *testing.T) {
	oldWait, oldShutdown := closeWait, shutdown
	stuck := make(chan struct{})
	closeWait, shutdown = 30*time.Millisecond, func(*session) { <-stuck }
	defer func() { close(stuck); closeWait, shutdown = oldWait, oldShutdown }()

	dir := t.TempDir()
	l, err := lock.Acquire(dir)
	if err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	(&session{lock: l}).close()
	if took := time.Since(began); took > 5*time.Second {
		t.Fatalf("closing took %s", took)
	}
	again, err := lock.Acquire(dir)
	if err != nil {
		t.Fatalf("the store was not let go: %v", err)
	}
	again.Release()
}

// And when they end as they should, closing is what it was: everything
// shut down, then the store let go.
func TestCloseShutsDownThenLetsGo(t *testing.T) {
	oldShutdown := shutdown
	done := false
	shutdown = func(s *session) { done = true }
	defer func() { shutdown = oldShutdown }()
	dir := t.TempDir()
	l, err := lock.Acquire(dir)
	if err != nil {
		t.Fatal(err)
	}
	(&session{lock: l}).close()
	if !done {
		t.Error("nothing was shut down")
	}
	if again, err := lock.Acquire(dir); err != nil {
		t.Errorf("the store was not let go: %v", err)
	} else {
		again.Release()
	}
}
