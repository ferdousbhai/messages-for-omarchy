// Command sigcli keeps a Signal account's messages as a folder in the
// format of Signal's own plaintext export.
package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/config"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/skill"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
	sigskill "github.com/ferdousbhai/messages-for-omarchy/sigcli/skill"
)

// version is released together with wacli's and tgcli's.
const version = "0.38.0"

type rootFlags struct {
	storeDir string
	dir      string
	mode     out.Mode
	asJSON   bool   // the result is for a program (mode, once the flags are read)
	account  string // --account, on the commands that take it
}

// errUnlinked exits with exitUnlinked so a service manager stops restarting
// (systemd: RestartPreventExitStatus=3) until someone runs `sigcli auth`.
var errUnlinked = out.NotLinked(errors.New("this computer is not linked to Signal (or was removed from the account's linked devices); run `sigcli auth`"), "run `sigcli auth`")

// errHalted exits with exitHalted: Signal refuses the connection in a way
// a restart wouldn't fix (this sigcli is too old for its servers).
var errHalted = out.Halted(errors.New("sync stopped"), "`sigcli doctor` says why")

// agentSkill is the skill embedded in this build (see internal/skill).
var agentSkill = skill.Skill{Tool: "sigcli", Content: sigskill.Content, References: sigskill.References, Revision: sigskill.Revision}

func main() {
	agentSkill.Refresh()
	if err := newRoot().Execute(); err != nil {
		cli.PrintUnprinted(err, stdout, stderr)
		os.Exit(out.ExitCode(err))
	}
}

func newRoot() *subcmd.Command {
	f := &rootFlags{}
	root := &subcmd.Command{
		Use:   "sigcli",
		Short: "Keep Signal messages as a folder shaped like Signal's own export",
		Long: `sigcli links to Signal as one more device of your account and keeps its
messages in the format of Signal's own plaintext export, in a folder per
linked account (named after its number until you rename it):

  ~/Signal/<account>/chats/<chat>/_chat.txt  key-free per-chat readable mirror
  ~/Signal/<account>/main.jsonl              every chat, Signal plaintext export
  ~/Signal/<account>/files/…                 attachments, named by their content

Read it with any tool: jq, grep, an editor. Saving never marks anything
read and sends no read receipts and no typing indicators: a chat is marked
read only when you run ` + "`sigcli mark-read`" + `, and a message is sent only
when you run ` + "`sigcli send`" + `. Disappearing messages and view-once media
are never stored, as in Signal's own export.`,
		Version: version,
		// Absolute paths: the socket is named after the store, and a
		// running sync is handed paths as they are.
		PersistentPreRunE: func(cmd *subcmd.Command, _ []string) (err error) {
			if f.asJSON, err = f.mode.Resolve(cmd, stdout); err != nil {
				return err
			}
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
	root.PersistentFlags().StringVar(&f.storeDir, "store", config.StateDir("SIGCLI_STORE_DIR", "sigcli"), "directory holding the Signal sessions, one folder per account (env SIGCLI_STORE_DIR)")
	root.PersistentFlags().StringVar(&f.dir, "dir", cli.EnvOr("SIGCLI_DIR", defaultDir()), "the Signal folder: one folder per account (env SIGCLI_DIR)")
	f.mode.Flags(root.PersistentFlags())

	root.AddCommand(
		newAuthCmd(f),
		newSyncCmd(f),
		newChatsCmd(f),
		newMessagesCmd(f),
		newSearchCmd(f),
		newSendCmd(f),
		newEditCmd(f),
		newReactCmd(f),
		newDraftCmd(f),
		newOpenCmd(f),
		newMarkReadCmd(f),
		newDeleteChatCmd(f),
		newReportSpamCmd(f),
		newScreenerCmd(f),
		newWatchCmd(f),
		newDoctorCmd(f),
		newLogoutCmd(f),
		agentSkill.Command(),
	)
	cli.Help(root, &f.mode, stdout, examples)
	root.SetOut(stdout)
	cli.WrapErrors(root, &f.mode, stdout, stderr)
	return root
}

func defaultDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "Signal"
	}
	return filepath.Join(home, "Signal")
}

// addAccountFlag adds --account, defaulting to SIGCLI_ACCOUNT.
func addAccountFlag(cmd *subcmd.Command, f *rootFlags, usage string) {
	cmd.PersistentFlags().StringVar(&f.account, "account", os.Getenv("SIGCLI_ACCOUNT"), usage+" (number or account folder name; env SIGCLI_ACCOUNT)")
}

const allAccountUsage = "only this Signal account (default: all)"

// signalContext is what a command runs under: it ends on Ctrl+C or SIGTERM,
// a second signal ends the process at once, and a stop that takes longer
// than stopDeadline is ended (see cli.StopOnSignal). A variable for tests.
var signalContext = func() (context.Context, context.CancelFunc) {
	return cli.StopOnSignal(stopDeadline, logf)
}

// stopDeadline leaves a stop the time to fold what is queued into main.jsonl.
const stopDeadline = 45 * time.Second

// stdout and stderr are where the commands print. Tests point them
// elsewhere, once, before anything runs.
var stdout, stderr io.Writer = os.Stdout, os.Stderr

func logf(format string, args ...any) { cli.Flogf(stderr, format, args...) }

// deviceName is what the phone lists this computer as, under Settings →
// Linked devices.
func deviceName() string {
	return "sigcli (Omarchy " + cli.Machine() + ")"
}
