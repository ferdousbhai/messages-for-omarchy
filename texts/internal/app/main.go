// Package app is the command line of gmsgcli and imsgcli, which package tool
// tells apart.
package app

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
	"github.com/ferdousbhai/messages-for-omarchy/texts/internal/smsaccounts"
	"github.com/ferdousbhai/messages-for-omarchy/texts/internal/tool"
)

type rootFlags struct {
	storeDir string
	dir      string
	mode     out.Mode
	asJSON   bool   // the result is for a program (mode, once the flags are read)
	account  string // --account, on the commands that take it
}

// The errors that name the tool; use sets them.
var (
	// errUnlinked exits with exitUnlinked so a service manager stops
	// restarting (systemd: RestartPreventExitStatus=3) until someone runs auth.
	errUnlinked   error
	errBusy       error
	errAuthBusy   error
	errNoSync     error
	errNoPassword error
)

var (
	// agentSkill is the skill embedded in this build (see internal/skill).
	agentSkill skill.Skill
	// version is released together with the other tools'.
	version string
)

// use makes this process the tool t.
func use(t tool.Tool, v string, s skill.Skill) {
	tool.Current, version, agentSkill = t, v, s
	agentSkill.Tool = t.Name
	smsaccounts.Use()
	start := tool.Text("Try: systemctl --user start {tool}-sync")
	stop := tool.Text("Try: systemctl --user stop {tool}-sync")
	errUnlinked = out.NotLinked(errors.New(tool.Text("this computer is not paired with the phone (or the phone ended it); run `{tool} auth`")), tool.Text("Try: {tool} auth"))
	if t == tool.IMessage {
		errUnlinked = out.NotLinked(errors.New(tool.Text("no iPhone is connected; run `{tool} auth`")), tool.Text("Try: {tool} auth"))
	}
	errBusy = out.WithHint(errors.New(tool.Text("another {tool} is running (the {tool}-sync service? `systemctl --user stop {tool}-sync` first)")), stop)
	errAuthBusy = out.WithHint(errors.New(tool.Text("a {tool} sync is running; stop it (systemctl --user stop {tool}-sync), run `{tool} auth`, then start it again (systemctl --user start {tool}-sync) to serve the new phone too")), stop)
	errNoSync = out.NoSync(errors.New(tool.Text("no `{tool} sync --follow` is running to watch (start it: systemctl --user start {tool}-sync)")), start)
	errNoPassword = out.WithHint(errors.New(tool.Text("the backup is encrypted: its password is asked at a terminal, or taken from {TOOL}_BACKUP_PASSWORD")), tool.Text("Run `{tool} import` in a terminal"))
}

// Main runs the tool t, of version v and with the agent skill s.
func Main(t tool.Tool, v string, s skill.Skill) {
	use(t, v, s)
	err := takeOver()
	if err != nil {
		out.WriteError(stderr, !out.Terminal(stderr), err)
		os.Exit(out.ExitStatus(err))
	}
	agentSkill.Refresh()
	if err := newRoot().Execute(); err != nil {
		cli.PrintUnprinted(err, stdout, stderr)
		os.Exit(out.ExitStatus(err))
	}
}

const longAndroid = `{tool} pairs with Google Messages on an Android phone, as its web page does,
and keeps the phone's texts (SMS, MMS and RCS) as folders shaped like an
iPhone's "Export chat", one folder per phone:

  ~/Google Messages/<account>/<chat>/_chat.txt   every message, one after another
  ~/Google Messages/<account>/<chat>/…           its photos and files

Read them with any tool: grep, an editor. Pair as many phones as you like;
a phone with two SIMs is one account, and a chat goes on from the SIM it is
on. The messages come from the phone and are sent by it, so it has to be on
and online. Saving never marks anything read: only ` + "`{tool} mark-read`" + `
does, and a message is sent only when you run ` + "`{tool} send`" + `.`

const longIPhone = `{tool} keeps an iPhone's messages (iMessage, and the SMS and RCS the same app
has) as folders shaped like its "Export chat", one folder per iPhone:

  ~/iMessage/<account>/<chat>/_chat.txt   every message, one after another
  ~/iMessage/<account>/<chat>/…           its photos and files

Read them with any tool: grep, an editor. On a Mac they come from its Messages
app, live, and go out through it. On Linux the history comes from a backup of
the iPhone (` + "`{tool} import`" + `), and new messages over Bluetooth while it is
near. Saving never marks anything read, and a message is sent only when you
run ` + "`{tool} send`" + `.`

func newRoot() *subcmd.Command {
	f := &rootFlags{}
	short, long := "Keep the texts of your Android phones as chat folders, and send from them", longAndroid
	if tool.Current == tool.IMessage {
		short, long = "Keep your iPhone's messages as chat folders, and send from them", longIPhone
	}
	root := &subcmd.Command{
		Use:     tool.Current.Name,
		Short:   short,
		Long:    long,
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
	root.PersistentFlags().StringVar(&f.storeDir, "store", config.StateDir(tool.Env("STORE_DIR"), tool.Current.Name), tool.Text("directory holding the pairings, one folder per account (env {TOOL}_STORE_DIR)"))
	root.PersistentFlags().StringVar(&f.dir, "dir", cli.EnvOr(tool.Env("DIR"), defaultDir()), tool.Text("the {messenger} folder: one folder per phone (env {TOOL}_DIR)"))
	f.mode.Flags(root.PersistentFlags())

	root.AddCommand(
		newAuthCmd(f),
		newSyncCmd(f),
		newChatsCmd(f),
		newMessagesCmd(f),
		newSearchCmd(f),
		newSendCmd(f),
		newDraftCmd(f),
		newOpenCmd(f),
		newScreenerCmd(f),
		newWatchCmd(f),
		newMarkReadCmd(f),
		newDoctorCmd(f),
		agentSkill.Command(),
	)
	if tool.Current == tool.IMessage {
		root.AddCommand(newImportCmd(f))
	} else { // nothing an iPhone lets another computer do
		root.AddCommand(newReactCmd(f), newDeleteChatCmd(f), newReportSpamCmd(f))
	}
	name(root)
	cli.Help(root, &f.mode, stdout, examples())
	root.SetOut(stdout)
	cli.WrapErrors(root, &f.mode, stdout, stderr)
	return root
}

// name puts the tool's name into the texts of c and what is below it.
func name(c *subcmd.Command) {
	c.Short, c.Long = tool.Text(c.Short), tool.Text(c.Long)
	usage := func(f *subcmd.Flag) { f.Usage = tool.Text(f.Usage) }
	c.Flags().VisitAll(usage)
	c.PersistentFlags().VisitAll(usage)
	for _, sub := range c.Commands() {
		name(sub)
	}
}

func defaultDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return tool.Current.Messenger
	}
	return filepath.Join(home, tool.Current.Messenger)
}

// addAccountFlag adds --account, defaulting to the tool's variable for it.
func addAccountFlag(cmd *subcmd.Command, f *rootFlags, usage string) {
	cmd.PersistentFlags().StringVar(&f.account, "account", os.Getenv(tool.Env("ACCOUNT")), usage+" (the phone's folder name; env {TOOL}_ACCOUNT)")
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
