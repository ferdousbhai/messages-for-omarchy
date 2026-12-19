// Package cli is what the commands of every tool here share: settings from
// the environment, Ctrl+C, and printing a command's error once.
package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"os/signal"
	"runtime"
	"runtime/pprof"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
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
	var mu sync.Mutex
	var signaled, stopped bool
	go func() {
		defer signal.Stop(ch)
		select {
		case <-ch:
			mu.Lock()
			if stopped {
				mu.Unlock()
				return
			}
			signaled = true
			mu.Unlock()
		case <-done:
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
	return ctx, func() {
		mu.Lock()
		if !stopped {
			stopped = true
			if !signaled {
				close(done)
			}
		}
		mu.Unlock()
		cancel()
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

// Jitter spreads d across [0.75*d, 1.25*d] so multiple accounts waking from
// sleep or a network drop do not reconnect in lockstep.
func Jitter(d time.Duration) time.Duration {
	if d <= 0 {
		return 0
	}
	quarter := d / 4
	if quarter <= 0 {
		return d
	}
	return d - quarter + time.Duration(rand.Int64N(int64(2*quarter+1)))
}

// PrintSent writes what a `send` answered to w: the result as it is for a
// program (asJSON, or a piped output), and one line for a person, with the
// warning the send left, if any, on warn. The chat's name is somebody
// else's words, so it is made safe for a terminal.
func PrintSent(w, warn io.Writer, mode *out.Mode, asJSON bool, res any, err error) error {
	if err != nil {
		return err
	}
	m, isMap := res.(map[string]any)
	if asJSON || !isMap {
		summary := "sent"
		if isMap {
			summary = fmt.Sprintf("sent %v to %v", m["id"], m["chat"])
		}
		return mode.Write(w, out.Result{Data: res, Summary: summary})
	}
	if warning, ok := m["warning"]; ok {
		fmt.Fprintf(warn, "warning: %s\n", out.SanitizeHuman(fmt.Sprint(warning)))
	}
	_, err = fmt.Fprintf(w, "Sent %v to %s\n", m["id"], out.SanitizeHuman(fmt.Sprint(m["chat"])))
	return err
}

// PrintEdited writes what an `edit` answered to w: the JSON envelope for a
// program, and one terminal-safe line for a person.
func PrintEdited(w io.Writer, mode *out.Mode, asJSON bool, res any, err error) error {
	if err != nil {
		return err
	}
	m, isMap := res.(map[string]any)
	if asJSON || !isMap {
		summary := "edited"
		if isMap {
			summary = fmt.Sprintf("edited %v in %v", m["id"], m["chat"])
		}
		return mode.Write(w, out.Result{Data: res, Summary: summary})
	}
	_, err = fmt.Fprintf(w, "Edited %v in %s\n", m["id"], out.SanitizeHuman(fmt.Sprint(m["chat"])))
	return err
}

// UnescapeMessage interprets \n, \r and \t when --message-escapes is set.
func UnescapeMessage(s string) string {
	return strings.NewReplacer(`\n`, "\n", `\r`, "\r", `\t`, "\t").Replace(s)
}

// Machine is the computer's architecture as `uname -m` names it.
func Machine() string {
	switch runtime.GOARCH {
	case "arm64":
		return "aarch64"
	case "amd64":
		return "x86_64"
	}
	return runtime.GOARCH
}

// MaxFileBytes is the largest file a tool downloads: 64 MB unless the
// environment variable env, megabytes, says otherwise (0: no limit). A
// value that is no number is said with logf and not used.
func MaxFileBytes(env string, logf func(format string, args ...any)) int64 {
	const fallback = 64
	mb := int64(fallback)
	if v := strings.TrimSpace(os.Getenv(env)); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			logf("note: ignoring %s=%q: it is megabytes, 0 for no limit; using %d", env, v, fallback)
		} else {
			mb = n
		}
	}
	return mb << 20
}

// Logf prints progress and warnings, to stderr.
func Logf(format string, args ...any) { Flogf(os.Stderr, format, args...) }

// Flogf prints a line of progress to w, made safe for a terminal: it may
// name a chat or a person, and a name is whatever its owner typed, escape
// sequences included. What has several lines (a stack) keeps them, and
// how far each is indented.
func Flogf(w io.Writer, format string, args ...any) {
	for line := range strings.SplitSeq(fmt.Sprintf(format, args...), "\n") {
		text := strings.TrimLeft(line, "\t ")
		_, _ = fmt.Fprintln(w, line[:len(line)-len(text)]+out.SanitizeHuman(text))
	}
}

// PrintedError is a command error WrapErrors already printed.
type PrintedError struct{ error }

func (e PrintedError) Unwrap() error { return e.error }

// WrapErrors prints command errors once, to stderr: as JSON when the
// command's result is for a program (m, on stdout), else as text.
func WrapErrors(c *subcmd.Command, m *out.Mode, stdout, stderr io.Writer) {
	for _, sub := range c.Commands() {
		WrapErrors(sub, m, stdout, stderr)
	}
	if c.RunE == nil {
		return
	}
	run := c.RunE
	c.RunE = func(cmd *subcmd.Command, args []string) error {
		err := run(cmd, args)
		if err != nil {
			out.WriteError(stderr, m.Machine(cmd, stdout), err)
			return PrintedError{err}
		}
		return nil
	}
}

// PrintUnprinted prints an error Execute returned unless WrapErrors did:
// the parser's own, for an unknown command, a bad flag or argument, which is a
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
