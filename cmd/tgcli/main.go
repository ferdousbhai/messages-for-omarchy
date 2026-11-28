// Command tgcli keeps Telegram chats as folders shaped like Telegram
// Desktop's JSON export.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/pprof"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/config"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/skill"
	"github.com/ferdousbhai/messages-for-omarchy/skills"
	"github.com/spf13/cobra"
)

// version is released together with wacli's (cmd/wacli/main.go).
const version = "0.28.0"

type rootFlags struct {
	storeDir string
	dir      string
	asJSON   bool
	account  string // --account, on the commands that take it
}

// errUnlinked exits with exitUnlinked so a service manager stops restarting
// (systemd: RestartPreventExitStatus=3) until someone runs `tgcli auth`.
var errUnlinked = errors.New("this computer is not linked to Telegram (or its session was ended); run `tgcli auth`")

const exitUnlinked = 3

// errHalted exits with exitHalted: Telegram refuses the connection in a
// way a restart wouldn't fix (the app key, an outdated tgcli).
var errHalted = errors.New("sync stopped")

const exitHalted = 4

// agentSkill is the skill embedded in this build (see internal/skill).
var agentSkill = skill.Skill{Tool: "tgcli", Content: skills.Tgcli, Revision: skills.TgcliRevision}

func main() {
	agentSkill.Refresh()
	if err := newRoot().Execute(); err != nil {
		cli.PrintUnprinted(err, stderr)
		if errors.Is(err, errUnlinked) {
			os.Exit(exitUnlinked)
		}
		if errors.Is(err, errHalted) {
			os.Exit(exitHalted)
		}
		os.Exit(1)
	}
}

func newRoot() *cobra.Command {
	f := &rootFlags{}
	root := &cobra.Command{
		Use:   "tgcli",
		Short: "Keep Telegram chats as folders shaped like Telegram Desktop's export",
		Long: `tgcli links to Telegram as one more device of your account and keeps every
chat as a folder shaped like Telegram Desktop's "Export chat history" in
JSON, in a folder per linked account (named after its number until you
rename it):

  ~/Telegram/<account>/<chat name>/result.json  (+ photos/, files/, …)

Read the folders with any tool: jq, grep -r, an editor. It never marks
anything read and never shows you online or typing.`,
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
		// Absolute paths: the socket is named after the store, and a
		// running sync is handed paths as they are.
		PersistentPreRunE: func(*cobra.Command, []string) error {
			for _, p := range []*string{&f.storeDir, &f.dir} {
				if *p == "" {
					continue
				}
				abs, err := filepath.Abs(*p)
				if err != nil {
					return err
				}
				*p = abs
			}
			return nil
		},
	}
	root.PersistentFlags().StringVar(&f.storeDir, "store", config.StateDir("TGCLI_STORE_DIR", "tgcli"), "directory holding the Telegram sessions, one folder per account (env TGCLI_STORE_DIR)")
	root.PersistentFlags().StringVar(&f.dir, "dir", cli.EnvOr("TGCLI_DIR", defaultDir()), "the Telegram folder: one folder per account, each with its chat folders (env TGCLI_DIR)")
	root.PersistentFlags().BoolVar(&f.asJSON, "json", false, "print machine-readable JSON")

	root.AddCommand(
		newAuthCmd(f),
		newSyncCmd(f),
		newBackfillCmd(f),
		newChatsCmd(f),
		newSendCmd(f),
		newWatchCmd(f),
		newDoctorCmd(f),
		newLogoutCmd(f),
		agentSkill.Command(),
	)
	root.SetOut(stdout)
	root.SetErr(stderr)
	redactErrors(root)
	cli.WrapErrors(root, &f.asJSON, stderr)
	return root
}

func defaultDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "Telegram"
	}
	return filepath.Join(home, "Telegram")
}

// addAccountFlag adds --account, defaulting to TGCLI_ACCOUNT.
func addAccountFlag(cmd *cobra.Command, f *rootFlags, usage string) {
	cmd.PersistentFlags().StringVar(&f.account, "account", os.Getenv("TGCLI_ACCOUNT"), usage+" (number or account folder name; env TGCLI_ACCOUNT)")
}

const (
	oneAccountUsage = "the Telegram account to use, needed when several are linked"
	allAccountUsage = "only this Telegram account (default: all)"
)

// signalContext is what a command runs under (a variable for tests).
var signalContext = stopOnSignal

// stopDeadline is how long a command may take to stop after Ctrl+C or
// SIGTERM before it is ended; exit ends the process (variables for tests).
var (
	stopDeadline = 25 * time.Second
	exit         = os.Exit
)

// stopOnSignal returns a context that ends on Ctrl+C or SIGTERM, and makes
// sure the process ends after it, whatever the stop runs into:
//
//   - a second signal ends it at once;
//   - stopDeadline after the first, it says what it was waiting for (every
//     goroutine's stack, on stderr) and ends itself.
//
// Either way it exits with status 1, and nothing is lost: every change is
// on disk the moment it is made (the queue of downloads, the changes not
// yet in result.json and how far history got are logs and files synced as
// they are written), result.json is only ever replaced whole or added to
// under a journal, and a download cut off leaves a ".part" file the next
// start removes. What a forced end skips is only the tidying: writing the
// waiting changes into result.json and status.json's "stopped", both of
// which the next start does.
//
// The watch goes on after the returned cancel is called, if a signal came:
// the stop it guards happens in the callers' deferred calls.
func stopOnSignal() (context.Context, context.CancelFunc) {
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
		case <-time.After(stopDeadline):
			logf("stopping took longer than %s; ending now. It was waiting here:", stopDeadline)
			_ = pprof.Lookup("goroutine").WriteTo(stderr, 1)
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

// The app key's hash is a secret. Nothing prints it on purpose; everything
// that prints passes through redact all the same, so that an error or a log
// line from a library cannot carry it out either.
var secret struct {
	sync.Mutex
	hash string
}

func keepSecret(hash string) {
	secret.Lock()
	secret.hash = hash
	secret.Unlock()
}

func redact(s string) string {
	secret.Lock()
	defer secret.Unlock()
	if secret.hash == "" {
		return s
	}
	return strings.ReplaceAll(s, secret.hash, "[app key]")
}

// stdout and stderr are where the commands print. Tests point them
// elsewhere, once, before anything runs.
var stdout, stderr io.Writer = os.Stdout, os.Stderr

func logf(format string, args ...any) {
	fmt.Fprintln(stderr, plain(redact(fmt.Sprintf(format, args...))))
}

// plain is text made safe to print on a terminal: a chat's or a person's
// name is whatever its owner typed, control characters and escape
// sequences included. (--json prints the text as it is, escaped as JSON.)
func plain(s string) string { return out.SanitizeHuman(s) }

// redacted is an error whose message went through redact.
type redacted struct {
	err error
	msg string
}

func (r redacted) Error() string { return r.msg }
func (r redacted) Unwrap() error { return r.err }

// redactErrors passes every command's error through redact before it is
// printed.
func redactErrors(c *cobra.Command) {
	for _, sub := range c.Commands() {
		redactErrors(sub)
	}
	if c.RunE == nil {
		return
	}
	run := c.RunE
	c.RunE = func(cmd *cobra.Command, args []string) error {
		err := run(cmd, args)
		if err == nil {
			return nil
		}
		return redacted{err: err, msg: redact(err.Error())}
	}
}
