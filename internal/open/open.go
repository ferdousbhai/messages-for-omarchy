// Package open is the `open` command every tool shares: it shows one chat
// in the Messages app's window (the `messages` package), named by the id a
// command of the tool printed and said where GHOST_SOURCES names a file
// (internal/sources): a chat's, a draft's (which is its chat's) or a search
// hit's. Ghost's bar runs it for a click on a card, as `<tool> open <id>`.
//
// The app is started the way the bar widget's plugin/open.sh starts it,
// with a link (`messages:chat/<messenger>/<account>/<chat>`, read by
// app/src/main.rs), and a hit's link ends with its message. The app is one
// process: started again it shows the window it has.
package open

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
)

// App is the Messages app's command.
const App = "messages"

// maxPart is the longest account folder, chat id or message id a link
// takes, in bytes (plugin/open.sh's limit).
const maxPart = 256

// Target is what an id names: a chat, and a message in it for a search
// hit's id.
type Target struct {
	Account string // the account's folder
	Chat    string // the chat's id, as the tool's `chats` lists it
	Message string // a hit's message id (its time in unix ms where it has none); "" for a chat or a draft
}

// Parse reads an id as the tool's commands print it and say it to
// GHOST_SOURCES: `<account folder>/<chat id>` for a chat and for its draft,
// `<account folder>/<chat id>#<message id>` for a search hit. A folder's
// name has no "/" and no chat's id has a "/" or a "#", so the first "/"
// ends the account and what is before the last "#" is the chat.
func Parse(id string) (Target, error) {
	bad := func(why string) (Target, error) {
		return Target{}, out.Usage(fmt.Errorf("%q is not an id (%s): pass <account folder>/<chat id>, or a search hit's <account folder>/<chat id>#<message id>", id, why))
	}
	account, rest, ok := strings.Cut(id, "/")
	if !ok {
		return bad("it names no account folder")
	}
	t := Target{Account: account, Chat: rest}
	if i := strings.LastIndex(rest, "#"); i >= 0 {
		t.Chat, t.Message = rest[:i], rest[i+1:]
		if t.Message == "" {
			return bad("nothing follows its #")
		}
	}
	if t.Account == "" || t.Chat == "" {
		return bad("its account folder or its chat id is empty")
	}
	if strings.ContainsAny(t.Chat, "/#") {
		return bad("no chat id has a / or a #")
	}
	for _, part := range []string{t.Account, t.Chat, t.Message} {
		if len(part) > maxPart || strings.ContainsFunc(part, unicode.IsControl) {
			return bad("no tool prints one like it")
		}
	}
	return t, nil
}

// Link is the link that has the Messages app show t, for the messenger
// whose fixed word is source ("whatsapp", "telegram", "signal").
func Link(source string, t Target) string {
	link := App + ":chat/" + source + "/" + encoded(t.Account) + "/" + encoded(t.Chat)
	if t.Message != "" {
		link += "/" + encoded(t.Message)
	}
	return link
}

// encoded is one part of a link: letters, digits and . _ ~ - as they are,
// every other byte as %XX, so nothing in it is a second part.
func encoded(part string) string {
	var b strings.Builder
	for i := range len(part) {
		c := part[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', strings.IndexByte("._~-", c) >= 0:
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// ErrNotInstalled is the Messages app not being on this computer.
var ErrNotInstalled = errors.New("the Messages app is not installed (the `" + App + "` command was not found)")

// Start starts the Messages app with a link, or with none (the window as it
// was). It is a variable for the tools' tests, which never start an app.
var Start = start

var address = regexp.MustCompile(`^0x[0-9a-f]+$`)

func start(link string) error {
	app, err := exec.LookPath(App)
	if err != nil {
		return &out.Error{Code: "not_installed", Kind: "unavailable", Exit: out.ExitError, Err: ErrNotInstalled,
			Hint: "install the messages package, which the tools' installer offers"}
	}
	// A window that is open already is brought forward first: the
	// compositor does not let a program take the focus by itself.
	if hyprctl, err := exec.LookPath("hyprctl"); err == nil {
		focus(hyprctl)
	}
	args := []string{}
	if link != "" {
		args = append(args, link)
	}
	cmd := exec.Command(app, args...)
	if uwsm, err := exec.LookPath("uwsm-app"); err == nil {
		cmd = exec.Command(uwsm, append([]string{"--", App}, args...)...)
	}
	// A session of its own: where this starts the app, it outlives the tool
	// and whatever ran it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start the Messages app: %w", err)
	}
	return cmd.Process.Release()
}

// focus brings the window whose app id is exactly "messages" forward, as
// Omarchy's own launch-or-focus does. Nothing it cannot do is an error.
func focus(hyprctl string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	raw, err := exec.CommandContext(ctx, hyprctl, "clients", "-j").Output()
	if err != nil {
		return
	}
	var clients []struct{ Class, Address string }
	if json.Unmarshal(raw, &clients) != nil {
		return
	}
	for _, c := range clients {
		if c.Class != App || !address.MatchString(c.Address) {
			continue
		}
		if exec.CommandContext(ctx, hyprctl, "dispatch", `hl.dsp.focus({ window = "address:`+c.Address+`" })`).Run() != nil {
			_ = exec.CommandContext(ctx, hyprctl, "dispatch", "focuswindow", "address:"+c.Address).Run()
		}
		return
	}
}

// Command is a tool's `open` command.
type Command struct {
	Tool   string // "wacli"
	Source string // the messenger's fixed word in a link: "whatsapp"
	// Find is the saved chat whose id is chat in the account whose folder
	// is account: the folder and the id as `chats` lists them, and its name.
	Find func(account, chat string) (folder, id, name string, err error)
	JSON *bool     // the result is for a program
	Mode *out.Mode // how it is written then
	Out  io.Writer
}

// opened is what `open` answers.
type opened struct {
	ID      string `json:"id"`
	Account string `json:"account"`
	Chat    string `json:"chat"`
	Message string `json:"message"`
	Name    string `json:"name"`
	Link    string `json:"link"`
}

// Cmd is the command.
func (c Command) Cmd() *subcmd.Command {
	t := c.Tool
	return &subcmd.Command{
		Use:   "open [id]",
		Short: "Show a chat in the Messages app's window",
		Long: `Shows one chat in the Messages app's window: the app is started if it is
not running, and its window is brought forward if it is. The id is the
account's folder, a "/" and the chat's id, both as ` + "`" + t + ` chats` + "`" + ` lists them,
which is also a draft's id; a message of ` + "`" + t + ` search` + "`" + ` is named by its
"account", "thread" and "id":

  <account folder>/<chat id>                 the chat (its draft, where it has
                                             one, is in its message box)
  <account folder>/<chat id>#<message id>    the chat at that message; where
                                             the message is too far back to
                                             be shown, at its newest

Without an id the app opens as it was. As when a chat is opened in the app
by hand, a chat that was let in is marked read by being shown, and one that
waits in the Screener is not.

An id that names no saved chat opens nothing. It needs the Messages app
(the ` + "`" + App + "`" + ` package).`,
		Args: subcmd.MaximumNArgs(1),
		RunE: func(_ *subcmd.Command, args []string) error {
			if len(args) == 0 {
				return c.done(opened{}, "Opened Messages.", "opened Messages")
			}
			target, err := Parse(args[0])
			if err != nil {
				return out.WithHint(err, fmt.Sprintf("Try: %s open \"<account>/<chat id>\" (see `%s chats --json`)", t, t))
			}
			folder, id, name, err := c.Find(target.Account, target.Chat)
			if err != nil {
				return err
			}
			// A name that happens to read like the id is not the chat.
			if folder != target.Account || id != target.Chat {
				return out.WithHint(out.NotFound(fmt.Errorf("no saved chat is %q (see `%s chats`)", target.Account+"/"+target.Chat, t)), "Try: "+t+" chats --json")
			}
			o := opened{ID: args[0], Account: folder, Chat: id, Message: target.Message, Name: name, Link: Link(c.Source, target)}
			return c.done(o, "Opened "+out.SanitizeHuman(name)+" in Messages.", "opened "+name+" in Messages")
		},
	}
}

func (c Command) done(o opened, said, summary string) error {
	// What is answered is made first: a result that cannot be written as it
	// was asked for (--count, --ids-only) opens nothing.
	var answer bytes.Buffer
	if *c.JSON {
		if err := c.Mode.Write(&answer, out.Result{Data: o, Summary: summary}); err != nil {
			return err
		}
	} else {
		fmt.Fprintln(&answer, said)
	}
	if err := Start(o.Link); err != nil {
		return err
	}
	if _, err := c.Out.Write(answer.Bytes()); err != nil && !errors.Is(err, syscall.EPIPE) {
		return err
	}
	return nil
}
