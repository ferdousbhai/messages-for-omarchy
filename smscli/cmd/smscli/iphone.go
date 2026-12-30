package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
	"github.com/ferdousbhai/messages-for-omarchy/smscli/internal/iphone"
	"github.com/ferdousbhai/messages-for-omarchy/smscli/internal/smsaccounts"
)

// What reaches a real iPhone, or asks at the terminal: variables for the
// tests.
var (
	bluetoothPhones = iphone.Devices
	tryPhone        = iphone.Try
	backUpPhone     = iphone.BackUp
	onMac           = runtime.GOOS == "darwin"
	askPassword     = func(ctx context.Context) (string, error) {
		if !out.Terminal(stderr) {
			return "", errNoPassword
		}
		// bash puts the terminal back as it was, also after Ctrl+C.
		cmd := exec.CommandContext(ctx, "bash", "-c", `IFS= read -rsp "Password of the iPhone's backups: " p </dev/tty && echo >&2 && printf %s "$p"`)
		cmd.Stderr = os.Stderr
		b, err := cmd.Output()
		return string(b), err
	}
	allowEvery = 4 * time.Second
	allowWait  = 5 * time.Minute
)

var errNoPassword = out.WithHint(errors.New("the backup is encrypted: its password is asked at a terminal, or taken from SMSCLI_BACKUP_PASSWORD"), "Run `smscli import` in a terminal")

// isIPhone is whether the store folder dir is an iPhone's.
func isIPhone(dir string) bool { _, ok := iphone.Load(dir); return ok }

// newIPhone records an iPhone called name.
func (s *session) newIPhone(name string, p iphone.Phone) (smsaccounts.Account, error) {
	if name == "" {
		name = "iphone"
		for n := 2; s.named(name); n++ {
			name = fmt.Sprintf("iphone-%d", n)
		}
	}
	a := *s.reg.Add(p.ID, name)
	if err := p.Save(s.reg.SessionDir(a)); err != nil {
		return a, err
	}
	return a, s.reg.Save()
}

// iphones is the iPhones among the accounts that is holds for.
func (s *session) iphones(is func(iphone.Phone) bool) []smsaccounts.Account {
	var list []smsaccounts.Account
	for _, a := range s.reg.Accounts {
		if p, ok := iphone.Load(s.reg.SessionDir(a)); ok && is(p) {
			list = append(list, a)
		}
	}
	return list
}

// authIPhone connects an iPhone over Bluetooth: again's, else the account
// that has this phone, or has it from a backup alone, else a new one.
func (s *session) authIPhone(ctx context.Context, name string, phone int, again *smsaccounts.Account) (smsaccounts.Account, error) {
	none := smsaccounts.Account{}
	list, err := bluetoothPhones(ctx)
	if err != nil {
		return none, err
	}
	var paired []iphone.Device
	for _, d := range list {
		if d.Paired {
			paired = append(paired, d)
		}
	}
	if len(paired) == 0 {
		return none, out.WithHint(errors.New("Bluetooth has no iPhone paired with this computer: pair it first, in the Bluetooth menu or on the phone under Settings → Bluetooth"), "Then: smscli auth --iphone")
	}
	if phone > len(paired) || len(paired) > 1 && phone == 0 {
		var names []string
		for i, d := range paired {
			names = append(names, fmt.Sprintf("--phone %d is %s", i+1, out.SanitizeHuman(d.Name)))
		}
		return none, out.Usage(fmt.Errorf("which iPhone? %s", strings.Join(names, ", ")))
	}
	d := paired[max(phone, 1)-1]

	fmt.Fprintf(stderr, "Connecting to %s…\n", out.SanitizeHuman(d.Name))
	wait, cancel := context.WithTimeout(ctx, allowWait)
	defer cancel()
	for told := false; ; {
		err := tryPhone(wait, d.Address)
		if err == nil {
			break
		}
		if !errors.Is(err, iphone.ErrForbidden) {
			return none, err
		}
		if !told {
			told = true
			fmt.Fprint(stderr, "\nOn the iPhone: Settings → Bluetooth → ⓘ beside this computer, and turn on Show Notifications.\nWithout that switch there, see \"iPhone\" in docs/sms.md. Waiting for it…\n\n")
		}
		select {
		case <-wait.Done():
			return none, err
		case <-time.After(allowEvery):
		}
	}

	if again == nil {
		have := s.iphones(func(p iphone.Phone) bool { return p.Address == d.Address })
		if len(have) == 0 && name == "" {
			if have = s.iphones(func(p iphone.Phone) bool { return p.Address == "" }); len(have) > 1 {
				return none, out.Usage(errors.New("several iPhones are known from backups; say which this is with --account, or --name a new one"))
			}
		}
		if len(have) > 0 {
			again = &have[0]
		}
	}
	if again == nil {
		p := iphone.NewPhone()
		p.Address = d.Address
		return s.newIPhone(name, p)
	}
	p, ok := iphone.Load(s.reg.SessionDir(*again))
	if !ok {
		return none, out.Usage(fmt.Errorf("%s is an Android phone; leave --iphone out, or give the iPhone a --name", again.Label()))
	}
	p.Address = d.Address
	return *again, p.Save(s.reg.SessionDir(*again))
}

// authMac takes up the Messages app of this Mac: again's account, else the
// one that has it, or an iPhone known from a backup alone, else a new one.
func (s *session) authMac(ctx context.Context, name string, again *smsaccounts.Account) (smsaccounts.Account, error) {
	none := smsaccounts.Account{}
	if err := iphone.TryMac(ctx); errors.Is(err, iphone.ErrNoAccess) {
		return none, out.WithHint(err, "Allow your terminal, and for the sync "+filepath.Join("~", ".local", "bin", "smscli")+", under System Settings → Privacy & Security → Full Disk Access, then run it again")
	} else if err != nil {
		return none, err
	}
	have := s.iphones(func(p iphone.Phone) bool { return p.Mac })
	if len(have) > 0 && (name != "" || again != nil && again.ID != have[0].ID) {
		return none, out.Usage(fmt.Errorf("this Mac's Messages are already saved as %s", have[0].Label()))
	}
	if again == nil && len(have) == 0 && name == "" {
		if have = s.iphones(func(p iphone.Phone) bool { return !p.Linked() }); len(have) > 1 {
			return none, out.Usage(errors.New("several iPhones are known from backups; say which one this Mac has the messages of with --account, or --name a new one"))
		}
	}
	if again == nil && len(have) > 0 {
		again = &have[0]
	}
	if again == nil {
		p := iphone.NewPhone()
		p.Mac = true
		return s.newIPhone(name, p)
	}
	p, ok := iphone.Load(s.reg.SessionDir(*again))
	if !ok {
		return none, out.Usage(fmt.Errorf("%s is an Android phone; leave --iphone out, or give the iPhone a --name", again.Label()))
	}
	p.Mac = true
	return *again, p.Save(s.reg.SessionDir(*again))
}

// ---- import ----

func newImportCmd(f *rootFlags) *subcmd.Command {
	var name string
	var keep bool
	cmd := &subcmd.Command{
		Use:   "import [backup folder]",
		Short: "Save an iPhone's whole history from a backup",
		Long: `Reads the messages of an iPhone out of a backup of it: iMessage, SMS and RCS
with their photos and files, groups, reactions, quotes and the names in its
address book. What Bluetooth brought meanwhile is not saved twice, and a
group's message it could only put with its sender moves to the group.

Without a folder it makes the backup: plug the iPhone in, unlock it and tap
Trust. The backup holds everything on the phone and takes about as much room,
so it is deleted once it was read; --keep leaves it for the next import, which
is then quicker. With a folder it reads that backup and leaves it alone.

The password of an encrypted backup is asked for, or taken from
SMSCLI_BACKUP_PASSWORD. Messages the phone keeps in iCloud alone are not in a
backup. Stop a running sync first (systemctl --user stop smscli-sync).
Importing again adds what is new.`,
		Args: subcmd.MaximumNArgs(1),
		RunE: func(_ *subcmd.Command, args []string) error {
			ctx, cancel := signalContext()
			defer cancel()
			dir := ""
			if len(args) == 1 {
				var err error
				if dir, err = filepath.Abs(args[0]); err != nil {
					return err
				}
			}
			return runImport(ctx, f, dir, name, keep)
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "what to call an iPhone not saved before: its folder's name (default iphone)")
	cmd.Flags().BoolVar(&keep, "keep", false, "keep the backup this makes, for the next one to add to")
	addAccountFlag(cmd, f, "the iPhone this is a backup of")
	return cmd
}

func runImport(ctx context.Context, f *rootFlags, dir, name string, keep bool) (err error) {
	s, err := openSession(f, nil)
	if errors.Is(err, errBusy) {
		return errBusy
	}
	if err != nil {
		return err
	}
	defer s.close()
	var into *smsaccounts.Account
	if name != "" {
		if name, err = s.freeName(name); err != nil {
			return err
		}
	} else if f.account != "" {
		list, err := s.reg.Filter(f.account)
		if err != nil {
			return err
		}
		if into = &list[0]; !isIPhone(s.reg.SessionDir(*into)) {
			return out.Usage(fmt.Errorf("%s is an Android phone; its history came with `smscli auth`", into.Label()))
		}
	}

	if dir == "" {
		made := filepath.Join(f.storeDir, "backup")
		if err := fsutil.EnsurePrivateDir(made); err != nil {
			return err
		}
		_, kept := iphone.FindBackup(made)
		defer func() {
			if !keep && (err == nil || kept != nil) { // one kept before outlives a failure
				err = errors.Join(err, os.RemoveAll(made))
			}
		}()
		if dir, err = backUpPhone(ctx, made, func(line string) { fmt.Fprintln(stderr, line) }, stderr); err != nil {
			return err
		}
	} else if dir, err = iphone.FindBackup(dir); err != nil {
		return out.WithHint(err, "Name the folder that holds Manifest.db, or leave it out to back up the iPhone on the cable")
	}
	password := ""
	if iphone.Encrypted(dir) {
		if password = os.Getenv("SMSCLI_BACKUP_PASSWORD"); password == "" {
			if password, err = askPassword(ctx); err != nil {
				return err
			}
		}
	}
	// What is unpacked of it is the messages in the clear: beside the
	// pairings, private, and gone at the end.
	tmp, err := os.MkdirTemp(f.storeDir, "import-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(tmp)) }()
	fmt.Fprintln(stderr, "Reading the backup…")
	b, err := iphone.OpenBackup(dir, tmp, password)
	if err != nil {
		return err
	}
	h, err := iphone.ReadHistory(ctx, b)
	if err != nil {
		return err
	}
	chats, messages := h.Count()
	fmt.Fprintf(stderr, "It has %s and %s.\n", out.Plural(chats, "chat"), out.Plural(messages, "message"))

	udid := filepath.Base(dir)
	if into == nil && name == "" {
		have := s.iphones(func(p iphone.Phone) bool { return p.UDID == udid })
		if len(have) == 0 {
			have = s.iphones(func(p iphone.Phone) bool { return p.UDID == "" })
		}
		if len(have) > 1 || len(have) == 0 && len(s.iphones(func(iphone.Phone) bool { return true })) > 0 {
			return out.Usage(errors.New("which iPhone is this a backup of? Say it with --account, or --name a new one"))
		}
		if len(have) == 1 {
			into = &have[0]
		}
	}
	if into == nil {
		p := iphone.NewPhone()
		p.UDID = udid
		a, err := s.newIPhone(name, p)
		if err != nil {
			return err
		}
		into = &a
	} else if p, _ := iphone.Load(s.reg.SessionDir(*into)); p.UDID != udid { // a new phone takes the old one's place
		p.UDID = udid
		if err := p.Save(s.reg.SessionDir(*into)); err != nil {
			return err
		}
	}
	acct, err := s.openHistory(*into, h)
	if err != nil {
		return err
	}
	moved, err := h.Meet(acct.arc.Archive())
	if err != nil {
		return err
	}
	if moved > 0 {
		fmt.Fprintf(stderr, "%s from Bluetooth moved into the groups they are of.\n", out.Plural(moved, "message"))
	}
	if err := h.Remember(s.reg.SessionDir(*into)); err != nil {
		return err
	}
	acct.start(ctx)
	if _, err := runUntilIdle(ctx, []*account{acct}, 2*tick); err != nil {
		return err
	}
	// The files are in the backup, which is about to go.
	for ctx.Err() == nil && acct.arc.PendingMedia() > 0 && acct.arc.Idle() < fileStall {
		time.Sleep(tick / 10)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return report(f, acct.summary())
}

// fileStall is how long an import waits for a file that does not come.
var fileStall = 15 * time.Second
