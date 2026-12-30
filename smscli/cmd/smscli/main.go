// Command smscli keeps the text messages (SMS, MMS and RCS) of your phones as
// chat folders, and sends from them.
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
	smsskill "github.com/ferdousbhai/messages-for-omarchy/smscli/skill"
)

// version is released together with the other tools'.
const version = "0.40.0"

type rootFlags struct {
	storeDir string
	dir      string
	mode     out.Mode
	asJSON   bool   // the result is for a program (mode, once the flags are read)
	account  string // --account, on the commands that take it
}

// errUnlinked exits with exitUnlinked so a service manager stops restarting
// (systemd: RestartPreventExitStatus=3) until someone runs `smscli auth`.
var errUnlinked = out.NotLinked(errors.New("this computer is not paired with the phone (or the phone ended it); run `smscli auth`"), "Try: smscli auth")

// agentSkill is the skill embedded in this build (see internal/skill).
var agentSkill = skill.Skill{Tool: "smscli", Content: smsskill.Content, References: smsskill.References, Revision: smsskill.Revision}

func main() {
	agentSkill.Refresh()
	if err := newRoot().Execute(); err != nil {
		cli.PrintUnprinted(err, stdout, stderr)
		os.Exit(out.ExitStatus(err))
	}
}

func newRoot() *subcmd.Command {
	f := &rootFlags{}
	root := &subcmd.Command{
		Use:   "smscli",
		Short: "Keep your phones' text messages as chat folders, and send from them",
		Long: `smscli pairs with Google Messages on an Android phone, as its web page does,
and keeps the phone's texts (SMS, MMS and RCS) as folders shaped like an
iPhone's "Export chat", one folder per phone. An iPhone's texts and iMessages
come from a backup of it and over Bluetooth, or on a Mac from the Messages app:

  ~/SMS/<account>/<chat>/_chat.txt   every message of the chat, one after another
  ~/SMS/<account>/<chat>/…           its photos and files

Read them with any tool: grep, an editor. Pair as many phones as you like;
a phone with two SIMs is one account, and a chat goes on from the SIM it is
on. The messages come from the phone and are sent by it, so it has to be on
and online. Saving never marks anything read: only ` + "`smscli mark-read`" + `
does, and a message is sent only when you run ` + "`smscli send`" + `.`,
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
	root.PersistentFlags().StringVar(&f.storeDir, "store", config.StateDir("SMSCLI_STORE_DIR", "smscli"), "directory holding the pairings, one folder per account (env SMSCLI_STORE_DIR)")
	root.PersistentFlags().StringVar(&f.dir, "dir", cli.EnvOr("SMSCLI_DIR", defaultDir()), "the SMS folder: one folder per phone (env SMSCLI_DIR)")
	f.mode.Flags(root.PersistentFlags())

	root.AddCommand(
		newAuthCmd(f),
		newSyncCmd(f),
		newImportCmd(f),
		newChatsCmd(f),
		newMessagesCmd(f),
		newSearchCmd(f),
		newSendCmd(f),
		newReactCmd(f),
		newDraftCmd(f),
		newOpenCmd(f),
		newMarkReadCmd(f),
		newDeleteChatCmd(f),
		newReportSpamCmd(f),
		newScreenerCmd(f),
		newWatchCmd(f),
		newDoctorCmd(f),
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
		return "SMS"
	}
	return filepath.Join(home, "SMS")
}

// addAccountFlag adds --account, defaulting to SMSCLI_ACCOUNT.
func addAccountFlag(cmd *subcmd.Command, f *rootFlags, usage string) {
	cmd.PersistentFlags().StringVar(&f.account, "account", os.Getenv("SMSCLI_ACCOUNT"), usage+" (the phone's folder name; env SMSCLI_ACCOUNT)")
}

const allAccountUsage = "only this phone (default: all)"

// signalContext is what a command runs under: it ends on Ctrl+C or SIGTERM,
// a second signal ends the process at once, and a stop that takes longer
// than stopDeadline is ended (see cli.StopOnSignal). A variable for tests.
var signalContext = func() (context.Context, context.CancelFunc) {
	return cli.StopOnSignal(stopDeadline, logf)
}

// stopDeadline leaves a stop the time to fold what is queued into the folders.
const stopDeadline = 45 * time.Second

// stdout and stderr are where the commands print. Tests point them
// elsewhere, once, before anything runs.
var stdout, stderr io.Writer = os.Stdout, os.Stderr

func logf(format string, args ...any) { cli.Flogf(stderr, format, args...) }
