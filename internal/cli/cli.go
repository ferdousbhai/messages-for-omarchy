// Package cli is what the commands of every tool here share: settings from
// the environment, Ctrl+C, and printing a command's error once.
package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime/pprof"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/spf13/cobra"
)

// EnvOr is the environment variable key, or fallback when it is unset or
// empty.
func EnvOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// StopOnSignal returns a context that ends on Ctrl+C or SIGTERM, and makes
// sure the process ends after it, whatever the stop runs into:
//
//   - a second signal ends it at once;
//   - deadline after the first, it says through logf what it was waiting
//     for (every goroutine's stack) and ends itself.
//
// Either way it exits with status 1. The watch goes on after the returned
// cancel is called, if a signal came: the stop it guards happens in the
// callers' deferred calls. (signal.NotifyContext, by contrast, goes on
// swallowing signals after the first, so that a stop that hangs can only
// be killed.)
func StopOnSignal(deadline time.Duration, logf func(format string, args ...any)) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan os.Signal, 2)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
	done := make(chan struct{})
	go func() {
		select {
		case <-ch:
		case <-done:
			signal.Stop(ch)
			return
		}
		cancel()
		select {
		case <-ch:
			logf("stopped at once, as asked twice; what was not finished is picked up at the next start")
		case <-time.After(deadline):
			var stacks bytes.Buffer
			_ = pprof.Lookup("goroutine").WriteTo(&stacks, 1)
			logf("stopping took longer than %s; ending now. It was waiting here:\n%s", deadline, stacks.String())
		}
		exit(1)
	}()
	var once sync.Once
	return ctx, func() {
		once.Do(func() {
			if ctx.Err() == nil { // no signal came: nothing to guard
				close(done)
			}
			cancel()
		})
	}
}

// exit ends the process (a variable for tests).
var exit = os.Exit

// Within runs f and reports whether it returned within d. If not, f is
// left running: for a shutdown step that must not hold the process for
// ever.
func Within(d time.Duration, f func()) bool {
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	select {
	case <-done:
		return true
	case <-time.After(d):
		return false
	}
}

// Logf prints progress and warnings, to stderr.
func Logf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
}

// PrintedError is a command error WrapErrors already printed.
type PrintedError struct{ error }

func (e PrintedError) Unwrap() error { return e.error }

// WrapErrors prints command errors once, to stderr: as JSON when the
// command's result is for a program (m, on stdout), else as text.
func WrapErrors(c *cobra.Command, m *out.Mode, stdout, stderr io.Writer) {
	for _, sub := range c.Commands() {
		WrapErrors(sub, m, stdout, stderr)
	}
	if c.RunE == nil {
		return
	}
	run := c.RunE
	c.RunE = func(cmd *cobra.Command, args []string) error {
		err := run(cmd, args)
		if err != nil {
			out.WriteError(stderr, m.Machine(cmd, stdout), err)
			return PrintedError{err}
		}
		return nil
	}
}

// PrintUnprinted prints an error Execute returned unless WrapErrors did:
// cobra's own, for an unknown command, a bad flag or argument, which is a
// usage error. The flags were not read, so the arguments say what form was
// asked for.
func PrintUnprinted(err error, stdout, stderr io.Writer) {
	if errors.As(err, new(PrintedError)) {
		return
	}
	asked := func(flags ...string) bool {
		return slices.ContainsFunc(os.Args[1:], func(a string) bool {
			return slices.Contains(flags, a) || slices.Contains(flags, strings.TrimSuffix(a, "=true"))
		})
	}
	machine := asked("--json", "--quiet", "--ids-only", "--count") || !asked("--styled") && !out.Terminal(stdout)
	if out.Describe(err).Code == "error" {
		err = out.Usage(err)
	}
	out.WriteError(stderr, machine, err)
}
