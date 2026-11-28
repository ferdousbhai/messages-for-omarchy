// Package cli is what the commands of every tool here share: settings from
// the environment, Ctrl+C, and printing a command's error once.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"syscall"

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

// SignalContext ends on Ctrl+C or SIGTERM.
func SignalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

// Logf prints progress and warnings, to stderr.
func Logf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
}

// PrintedError is a command error WrapErrors already printed.
type PrintedError struct{ error }

func (e PrintedError) Unwrap() error { return e.error }

// WrapErrors prints command errors once, to w, as JSON when asked.
func WrapErrors(c *cobra.Command, asJSON *bool, w io.Writer) {
	for _, sub := range c.Commands() {
		WrapErrors(sub, asJSON, w)
	}
	if c.RunE == nil {
		return
	}
	run := c.RunE
	c.RunE = func(cmd *cobra.Command, args []string) error {
		err := run(cmd, args)
		if err != nil {
			_ = out.WriteError(w, *asJSON, err)
			return PrintedError{err}
		}
		return nil
	}
}

// PrintUnprinted prints an error Execute returned unless WrapErrors did:
// cobra's own, for an unknown command, a bad flag or argument.
func PrintUnprinted(err error, w io.Writer) {
	if !errors.As(err, new(PrintedError)) {
		_ = out.WriteError(w, slices.Contains(os.Args[1:], "--json") || slices.Contains(os.Args[1:], "--json=true"), err)
	}
}
