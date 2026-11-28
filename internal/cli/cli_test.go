package cli

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

type logged struct {
	mu   sync.Mutex
	text strings.Builder
}

func (l *logged) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	fmt.Fprintf(&l.text, format+"\n", args...)
}

func (l *logged) take() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := l.text.String()
	l.text.Reset()
	return s
}

// What StopOnSignal promises: the first signal ends the context; a second
// ends the process at once; a stop that takes too long is ended, with what
// it was waiting for said; and a command that ends by itself is left alone.
func TestStopOnSignal(t *testing.T) {
	exited := make(chan int, 4)
	old := exit
	exit = func(code int) { exited <- code }
	defer func() { exit = old }()
	var said logged
	signalSelf := func() {
		t.Helper()
		if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
	}
	wait := func(what string, ch <-chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s did not happen", what)
		}
	}
	code := func(what string) int {
		t.Helper()
		select {
		case c := <-exited:
			return c
		case <-time.After(5 * time.Second):
			t.Fatalf("%s did not end the process", what)
			return 0
		}
	}

	// A second signal while stopping.
	ctx, cancel := StopOnSignal(time.Hour, said.logf)
	signalSelf()
	wait("the first signal ending the context", ctx.Done())
	cancel() // as a command's deferred call does, before its session closes
	select {
	case c := <-exited:
		t.Fatalf("one signal ended the process (%d)", c)
	case <-time.After(30 * time.Millisecond):
	}
	signalSelf()
	if c := code("a second signal"); c != 1 {
		t.Errorf("exit status %d", c)
	}
	if got := said.take(); !strings.Contains(got, "asked twice") {
		t.Errorf("said %q", got)
	}

	// A stop that hangs.
	ctx, cancel = StopOnSignal(30*time.Millisecond, said.logf)
	defer cancel()
	signalSelf()
	wait("the signal ending the context", ctx.Done())
	if c := code("the deadline"); c != 1 {
		t.Errorf("exit status %d", c)
	}
	if got := said.take(); !strings.Contains(got, "stopping took longer") || !strings.Contains(got, "goroutine profile:") || !strings.Contains(got, "TestStopOnSignal") {
		t.Errorf("did not say what it was waiting for: %.300q", got)
	}

	// No signal: nothing ends the process, then or later.
	ctx, cancel = StopOnSignal(10*time.Millisecond, said.logf)
	cancel()
	wait("cancel ending the context", ctx.Done())
	select {
	case c := <-exited:
		t.Fatalf("a command that ended by itself was ended (%d)", c)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestWithin(t *testing.T) {
	if !Within(time.Second, func() {}) {
		t.Error("a step that returned at once was not within a second")
	}
	stuck := make(chan struct{})
	defer close(stuck)
	began := time.Now()
	if Within(20*time.Millisecond, func() { <-stuck }) {
		t.Error("a step that hangs was within its time")
	}
	if took := time.Since(began); took > time.Second {
		t.Errorf("waited %s for it", took)
	}
}
