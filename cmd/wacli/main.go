// Command wacli keeps WhatsApp chats as iPhone-style export folders.
package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/config"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/spf13/cobra"
)

const version = "0.35.0"

type rootFlags struct {
	storeDir   string
	archiveDir string
	dateFormat string
	typedDate  bool // --date-format was given, not just WACLI_DATE_FORMAT
	mode       out.Mode
	asJSON     bool   // the result is for a program (mode, once the flags are read)
	account    string // --account, on the commands that take it
}

// errUnlinked exits with exitUnlinked so a service manager stops restarting
// (systemd: RestartPreventExitStatus=3) until someone runs `wacli auth`.
var errUnlinked = out.NotLinked(errors.New("this computer is not linked to WhatsApp (or was unlinked); run `wacli auth`"), "run `wacli auth`")

// errHalted exits with exitHalted: WhatsApp ended the connection in a way a
// restart wouldn't fix (another client took over, a ban, an outdated client).
var errHalted = out.Halted(errors.New("sync stopped"), "`wacli doctor` says why")

func main() {
	agentSkill.Refresh()
	if err := newRoot().Execute(); err != nil {
		cli.PrintUnprinted(err, os.Stdout, os.Stderr)
		os.Exit(out.ExitCode(err))
	}
}

func newRoot() *cobra.Command {
	f := &rootFlags{}
	root := &cobra.Command{
		Use:   "wacli",
		Short: "Keep WhatsApp chats as iPhone-style export folders",
		Long: `wacli links to WhatsApp as a companion device and keeps every chat as a
folder shaped like an iPhone "Export chat → Attach Media" export, in a
folder per linked account (named after its number until you rename it):

  ~/WhatsApp/<account>/WhatsApp Chat - <name>/_chat.txt  (+ media files)

Read the folders with any tool: cat, grep -r, tail -F, an editor.`,
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
		// Absolute paths: the session store is opened by URI, which a
		// relative path breaks, and IPC names its socket after the store.
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) (err error) {
			if f.asJSON, err = f.mode.Resolve(cmd, os.Stdout); err != nil {
				return err
			}
			f.typedDate = cmd.Flags().Changed("date-format")
			if f.typedDate { // before any work is handed to a running sync
				if err := archive.ValidDateFormat(f.dateFormat); err != nil {
					return err
				}
			}
			for _, p := range []*string{&f.storeDir, &f.archiveDir} {
				if *p == "" {
					continue // left to the "required" error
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
	root.PersistentFlags().StringVar(&f.storeDir, "store", config.DefaultStoreDir(), "directory holding the WhatsApp sessions (one folder per account)")
	dir := envOr("WACLI_DIR", envOr("WACLI_ARCHIVE_DIR", defaultArchiveDir()))
	root.PersistentFlags().StringVar(&f.archiveDir, "dir", dir, "the WhatsApp folder: one folder per account, each with its chat folders (env WACLI_DIR)")
	root.PersistentFlags().StringVar(&f.archiveDir, "archive", dir, "old name of --dir")
	_ = root.PersistentFlags().MarkHidden("archive")
	root.PersistentFlags().StringVar(&f.dateFormat, "date-format", os.Getenv("WACLI_DATE_FORMAT"), "Go time layout for entry timestamps, matching your phone's region; a WhatsApp folder keeps the one it was started with (default "+strconv.Quote(archive.DefaultDateFormat)+")")
	f.mode.Flags(root.PersistentFlags())

	root.AddCommand(
		newAuthCmd(f),
		newSyncCmd(f),
		newBackfillCmd(f),
		newRefetchCmd(f),
		newChatsCmd(f),
		newImportCmd(f),
		newMessagesCmd(f),
		newSearchCmd(f),
		newSendCmd(f),
		newEditCmd(f),
		newReactCmd(f),
		newDraftCmd(f),
		newOpenCmd(f),
		newMarkReadCmd(f),
		newArchiveCmd(f, false),
		newArchiveCmd(f, true),
		newDeleteChatCmd(f),
		newReportSpamCmd(f),
		newScreenerCmd(f),
		newWatchCmd(f),
		newDoctorCmd(f),
		newLogoutCmd(f),
		agentSkill.Command(),
	)
	cli.Help(root, &f.mode, os.Stdout, examples)
	cli.WrapErrors(root, &f.mode, os.Stdout, os.Stderr)
	return root
}

// Shared with the other tools (internal/cli).
var (
	envOr = cli.EnvOr
	logf  = cli.Logf
)

// signalContext is what a command runs under: it ends on Ctrl+C or SIGTERM,
// a second signal ends the process at once, and a stop that takes longer
// than stopDeadline is ended (see cli.StopOnSignal).
func signalContext() (context.Context, context.CancelFunc) {
	return cli.StopOnSignal(stopDeadline, logf)
}

// stopDeadline leaves a stop the time to write a large history chunk that
// is in memory, and is still inside the 90 seconds systemd gives a unit.
const stopDeadline = 60 * time.Second

func defaultArchiveDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "WhatsApp"
	}
	return filepath.Join(home, "WhatsApp")
}
