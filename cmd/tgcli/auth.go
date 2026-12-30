package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/qr"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgaccounts"
	"golang.org/x/term"
)

// addChannelsFlag adds --include-channels; the choice it returns is nil
// when neither the flag nor TGCLI_INCLUDE_CHANNELS makes one, and the
// account's recorded choice then stands.
func addChannelsFlag(cmd *subcmd.Command) func() (*bool, error) {
	var include bool
	cmd.Flags().BoolVar(&include, "include-channels", false, "also save public groups and broadcast channels; the choice is kept for the account (env TGCLI_INCLUDE_CHANNELS=1)")
	return func() (*bool, error) {
		if cmd.Flags().Changed("include-channels") {
			return &include, nil
		}
		switch v := strings.ToLower(strings.TrimSpace(os.Getenv("TGCLI_INCLUDE_CHANNELS"))); v {
		case "":
			return nil, nil
		case "1", "true", "yes":
			include = true
		case "0", "false", "no":
			include = false
		default:
			return nil, fmt.Errorf("TGCLI_INCLUDE_CHANNELS=%q: use 1 or 0", v)
		}
		return &include, nil
	}
}

func newAuthCmd(f *rootFlags) *subcmd.Command {
	var phone string
	var byQR bool
	var idle time.Duration
	cmd := &subcmd.Command{
		Use:   "auth",
		Short: "Link a Telegram account to this computer and save its history",
		Long: `Asks for your phone number and the login code Telegram then sends to your
Telegram apps (or, with --qr, shows a QR code to scan in Telegram → Settings →
Devices → Link Desktop Device; each code works for about half a minute), asks
for your two-step verification password if you have one, and then saves the
account's chats with their files into a folder named after its number.
Accounts linked before keep working: run it once per account.

Older history is paged gently and can take hours for a big account; Ctrl+C
stops it and the sync carries on from there. Stop a running sync first
(systemctl --user stop tgcli-sync) and start it again afterwards, so it
serves the new account too.`,
		Args: subcmd.NoArgs,
	}
	channels := addChannelsFlag(cmd)
	cmd.RunE = func(*subcmd.Command, []string) error {
		choice, err := channels()
		if err != nil {
			return err
		}
		ctx, cancel := signalContext()
		defer cancel()
		if byQR && phone != "" {
			return out.WithHint(out.Usage(errors.New("--qr and --phone are two ways to sign in: give one")), "Try: tgcli auth --qr (or tgcli auth --phone +15551234567)")
		}
		return runAuth(ctx, f, loginBy{qr: byQR, phone: phone}, idle, choice)
	}
	cmd.Flags().StringVar(&phone, "phone", "", "the phone number to sign in with, with its country code (asked for when not given)")
	cmd.Flags().BoolVar(&byQR, "qr", false, "sign in by scanning a QR code with the phone instead of a login code")
	cmd.Flags().DurationVar(&idle, "idle-exit", 3*time.Minute, "finish after this long with nothing new saved")
	cmd.AddCommand(newLogoutCmd(f))
	return cmd
}

var errAuthBusy = out.WithHint(errors.New("a tgcli sync is running; stop it (systemctl --user stop tgcli-sync), run `tgcli auth`, then start it again (systemctl --user start tgcli-sync) to serve the new account too"), "Try: systemctl --user stop tgcli-sync")

var errAlreadyLinked = errors.New("this account is linked already")

func runAuth(ctx context.Context, f *rootFlags, by loginBy, idle time.Duration, channels *bool) error {
	s, err := openSession(f, nil, channels)
	if errors.Is(err, errBusy) {
		return errAuthBusy
	}
	if err != nil {
		return err
	}
	defer s.close()
	if s.key, err = lookupAPIKey(); err != nil {
		return err
	}
	// The account, and so its folder, is only known once signed in: until
	// then the session lives in pending/.
	pending := filepath.Join(f.storeDir, tgaccounts.Pending)
	if err := fsutil.EnsurePrivateDir(pending); err != nil {
		return err
	}
	c, err := newClient(clientOptions(s.key, pending, logf))
	if err != nil {
		return err
	}
	if !c.IsAuthed() { // else: signed in before, but stopped before it was recorded
		if err := login(ctx, c, by); err != nil {
			return err
		}
	}
	self, ok := c.Self()
	if !ok {
		return errors.New("Telegram didn't confirm the link; run `tgcli auth` again")
	}
	a, err := s.adopt(ctx, c, self, pending)
	if err != nil {
		return err
	}
	acct, err := s.open(a)
	if err != nil {
		return err
	}
	fmt.Fprintf(stderr, "Linked %s. Saving its chats into %s; Ctrl+C to stop (the sync carries on from there)…\n", a.Key, acct.store.Root())
	acct.start(ctx)
	if _, err := runUntilIdle(ctx, []*account{acct}, idle); err != nil {
		return err
	}
	return report(f, acct.summary())
}

// loginBy is how to sign in: with the phone number (asked for when empty)
// and the code Telegram sends, or by QR code.
type loginBy struct {
	qr    bool
	phone string
}

// login links this computer as a new device. The login code is the
// default: it stays good for minutes, where a QR code has to be scanned
// within the half minute Telegram gives each one.
func login(ctx context.Context, c client, by loginBy) error {
	if by.qr {
		return c.LoginQR(ctx, tg.QRLogin{Show: showQR, Password: askPassword})
	}
	return c.LoginPhone(ctx, tg.PhoneLogin{
		Phone: func(context.Context) (string, error) {
			if by.phone != "" {
				return by.phone, nil
			}
			return ask("Your Telegram phone number, with its country code (like +15551234567): ")
		},
		Code: func(_ context.Context, info tg.CodeInfo) (string, error) {
			if info.Wrong {
				fmt.Fprintln(stderr, "That code was not accepted.")
			}
			where := "Telegram sent a login code"
			switch info.Via {
			case "app":
				where += " to your other Telegram apps"
			case "sms":
				where += " by SMS"
			}
			return ask(where + ". Enter it: ")
		},
		Password: askPassword,
	})
}

// showQR draws a login code; Telegram replaces it every half minute or so,
// and it is drawn again. Beside the other progress, not on stdout, which
// holds only the summary (--json). On a terminal the window is cleared
// first, so only the code that still works is on show: a stale one left
// above the new one gets scanned.
func showQR(_ context.Context, code tg.QRCode) error {
	heading := "Scan this in Telegram → Settings → Devices → Link Desktop Device."
	if left := time.Until(code.Expires).Round(time.Second); left > 0 {
		heading += fmt.Sprintf("\nThis code works for about %s; a new one replaces it here.", left)
	}
	qr.Show(stderr, heading, code.URL)
	return nil
}

// ask reads a line typed at the terminal. A variable, for tests.
var ask = func(prompt string) (string, error) {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return "", out.WithHint(out.Usage(errors.New("interactive sign-in requires a terminal")), "Try: run `tgcli auth` in a terminal (or `tgcli auth --qr`)")
	}
	fmt.Fprint(stderr, prompt)
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return "", fmt.Errorf("nothing to read the answer from: %w", err)
	}
	return strings.TrimSpace(line), nil
}

// askPassword asks for the two-step verification password, typed without
// echo. It is handed to Telegram's check and kept nowhere.
var askPassword tg.PasswordFunc = func(_ context.Context, wrong bool) (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return "", out.WithHint(out.Usage(errors.New("this account has two-step verification: run `tgcli auth` in a terminal, to type the password")), "Try: run `tgcli auth` in a terminal")
	}
	if wrong {
		fmt.Fprintln(stderr, "That password was not accepted.")
	}
	fmt.Fprint(stderr, "Two-step verification password: ")
	pw, err := term.ReadPassword(fd)
	fmt.Fprintln(stderr)
	return string(pw), err
}

// adopt records the account a new link signed in to and moves its session
// from pending/ to the account's own store folder.
func (s *session) adopt(ctx context.Context, c client, self tg.Self, pending string) (tgaccounts.Account, error) {
	reg := s.reg
	a, known := reg.Find(self.ID)
	if known && isLinked(reg.SessionDir(*a)) {
		// Or its session was ended from another device while no sync ran
		// to hear of it.
		err := fmt.Errorf("%w as %s, so this extra link is removed; if you ended this computer's session in Telegram → Devices, run `tgcli auth logout --account %s` first, then `tgcli auth` again", errAlreadyLinked, a.Label(), a.Key)
		lctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if lerr := c.Logout(lctx); lerr != nil {
			logf("couldn't remove the extra link (%v): remove it in Telegram → Settings → Devices", lerr)
		}
		_ = os.RemoveAll(pending)
		return tgaccounts.Account{}, err
	}
	if !known {
		a = reg.Add(self.ID, tgaccounts.Key(self.ID, self.Phone))
	}
	if err := reg.Save(); err != nil {
		return tgaccounts.Account{}, err
	}
	// File by file over what a logged-out link left there: its peers and
	// update state are still right for the same account. Stopped part way,
	// the next `tgcli auth` finds the rest in pending/ and finishes.
	target := reg.SessionDir(*a)
	if err := fsutil.EnsurePrivateDir(target); err != nil {
		return tgaccounts.Account{}, err
	}
	entries, err := os.ReadDir(pending)
	if err != nil {
		return tgaccounts.Account{}, err
	}
	for _, e := range entries {
		if err := os.Rename(filepath.Join(pending, e.Name()), filepath.Join(target, e.Name())); err != nil {
			return tgaccounts.Account{}, fmt.Errorf("moving the session into %s: %w (run `tgcli auth` again to finish)", target, err)
		}
	}
	_ = os.Remove(pending)
	return *a, nil
}
