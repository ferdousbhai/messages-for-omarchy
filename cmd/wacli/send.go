package main

import (
	"context"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/archiver"
	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/draft"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
	"github.com/ferdousbhai/messages-for-omarchy/internal/wa"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

func newSendCmd(f *rootFlags) *subcmd.Command {
	cmd := &subcmd.Command{Use: "send", Short: "Send a message; it is saved like any other"}
	addAccountFlag(cmd, f, "the WhatsApp account to send from, needed when several are linked")

	var to, message string
	var escapes bool
	text := &subcmd.Command{
		Use:   "text",
		Short: "Send a text message",
		RunE: func(cmd *subcmd.Command, _ []string) error {
			if escapes {
				message = strings.NewReplacer(`\n`, "\n", `\r`, "\r", `\t`, "\t").Replace(message)
			}
			res, err := execute(f, request{Op: "send", Account: f.account, To: to, Text: message})
			return cli.PrintSent(os.Stdout, os.Stderr, &f.mode, f.asJSON, res, err)
		},
	}
	text.Flags().StringVar(&to, "to", "", "phone number (+14155551212), JID, or chat name")
	text.Flags().StringVar(&message, "message", "", "message text")
	text.Flags().BoolVar(&escapes, "message-escapes", false, `interpret \n, \r and \t in --message`)
	_ = text.MarkFlagRequired("to")
	_ = text.MarkFlagRequired("message")

	var fileTo, path, caption string
	file := &subcmd.Command{
		Use:   "file",
		Short: "Send an image, video, audio file or document",
		RunE: func(cmd *subcmd.Command, _ []string) error {
			abs, err := filepath.Abs(path)
			if err != nil {
				return err
			}
			res, err := execute(f, request{Op: "send", Account: f.account, To: fileTo, File: abs, Caption: caption})
			return cli.PrintSent(os.Stdout, os.Stderr, &f.mode, f.asJSON, res, err)
		},
	}
	file.Flags().StringVar(&fileTo, "to", "", "phone number (+14155551212), JID, or chat name")
	file.Flags().StringVar(&path, "file", "", "file to send")
	file.Flags().StringVar(&caption, "caption", "", "caption")
	_ = file.MarkFlagRequired("to")
	_ = file.MarkFlagRequired("file")

	mdDraft := draft.SendFileCommand{
		Tool: "wacli", Account: &f.account, JSON: &f.asJSON, Mode: &f.mode, Out: os.Stdout, Warn: os.Stderr,
		Resolve: func(sel, to string) (draft.Resolved, error) {
			return resolveDraftTarget(f, sel, to)
		},
		Send: func(account string, fd draft.FileDraft) (any, error) {
			r := request{Op: "send", Account: account, To: fd.To, Text: fd.Text}
			if fd.File != "" {
				r.Text, r.File, r.Caption = "", fd.File, fd.Text
			}
			return sendDraft(f, r)
		},
	}.Cmd()

	cmd.AddCommand(text, file, mdDraft)
	return cmd
}

func resolveDraftTarget(f *rootFlags, sel, to string) (draft.Resolved, error) {
	reg, err := readRegistry(f)
	if err != nil {
		return draft.Resolved{}, err
	}
	a, err := selectAccount(reg, sel)
	if err != nil {
		return draft.Resolved{}, err
	}
	ar, err := f.openArchive(reg, a, true)
	if err != nil {
		return draft.Resolved{}, fmt.Errorf("%s: %w", a.Label(), err)
	}
	jid, err := resolveChat(ar, to, nil)
	if err != nil {
		return draft.Resolved{}, err
	}
	name := ""
	if info, ok := ar.Info(jid.String()); ok {
		name = info.Name
	}
	return draft.Resolved{Account: a.Folder, Chat: jid.String(), Name: name}, nil
}

// refuseUnknownTimer decides what `wacli send` does in a one-to-one chat
// whose disappearing-messages timer wacli hasn't seen: true, it doesn't send
// (a message without the chat's timer stays on the other phone for good);
// false, it sends without a timer and says so.
//
// False: an account linked before wacli kept timers knows none, and a chat
// that never had a timer never tells one, so refusing would end sending to
// most one-to-one chats for good. Where a chat does have a timer wacli has
// not seen, the cost is one message that stays; the warning says so.
const refuseUnknownTimer = false

// sendVia is what sending needs of an account (or of a test).
type sendVia struct {
	ready   func(context.Context) error // logged in, also in a sync that is reconnecting
	resolve func(to string) (types.JID, error)
	timer   func(context.Context, types.JID) (time.Duration, int64, error)
	upload  func(context.Context, []byte, whatsmeow.MediaType) (whatsmeow.UploadResponse, error)
	send    func(context.Context, types.JID, *waE2E.Message) (types.MessageID, error)
	record  func(context.Context, types.JID, types.MessageID, *waE2E.Message, []byte)
}

func doSend(ctx context.Context, s *account, r request) (any, error) {
	return sendMessage(ctx, sendVia{
		ready:   s.waitLoggedIn,
		resolve: func(to string) (types.JID, error) { return resolveChat(s.ar, to, s.lidOf(ctx)) },
		timer:   s.arc.SendTimer,
		upload:  s.wa.Upload,
		send:    s.wa.SendProtoMessage,
		record:  s.arc.RecordSent,
	}, r, refuseUnknownTimer)
}

// sendMessage sends r's text or file with the chat's disappearing-messages
// timer on it and has it saved. Nothing is uploaded or sent before the
// timer is settled.
func sendMessage(ctx context.Context, via sendVia, r request, refuseUnknown bool) (any, error) {
	if err := via.ready(ctx); err != nil {
		return nil, err
	}
	to, err := via.resolve(r.To)
	if err != nil {
		return nil, err
	}
	res := map[string]any{"chat": to.String()}
	timer, timerSet, err := via.timer(ctx, to)
	switch {
	case errors.Is(err, archiver.ErrTimerUnknown) && !refuseUnknown:
		// The one branch the rule lives in (see refuseUnknownTimer).
		timer, timerSet = 0, 0
		res["warning"] = "sent without a disappearing-messages timer: " + err.Error()
	case err != nil:
		return nil, fmt.Errorf("not sent: %w", err)
	}
	var msg *waE2E.Message
	var data []byte
	if r.File == "" {
		msg = &waE2E.Message{Conversation: proto.String(r.Text)}
	} else if msg, data, err = mediaMessage(ctx, via, r.File, r.Caption); err != nil {
		return nil, err
	}
	msg = wa.WithTimer(msg, timer, timerSet)
	id, err := via.send(ctx, to, msg)
	if err != nil {
		return nil, err
	}
	via.record(ctx, to, id, msg, data)
	res["id"] = id
	return res, nil
}

// mediaMessage uploads the file and returns the message to send, and the
// file's bytes for the archive.
func mediaMessage(ctx context.Context, via sendVia, path, caption string) (*waE2E.Message, []byte, error) {
	// Read in the sync, which must not block on a pipe or fill its memory.
	if st, err := os.Stat(path); err != nil {
		return nil, nil, err
	} else if !st.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("%s is not a regular file", path)
	} else if st.Size() > wa.MaxMediaDownloadSize {
		return nil, nil, fmt.Errorf("%s is larger than WhatsApp allows (2 GB)", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	mimeType := mime.TypeByExtension(strings.ToLower(filepath.Ext(path)))
	if mimeType == "" {
		mimeType = http.DetectContentType(data)
	}
	kind := whatsmeow.MediaDocument
	switch {
	case strings.HasPrefix(mimeType, "image/") && mimeType != "image/svg+xml":
		kind = whatsmeow.MediaImage
	case strings.HasPrefix(mimeType, "video/"):
		kind = whatsmeow.MediaVideo
	case strings.HasPrefix(mimeType, "audio/"):
		kind = whatsmeow.MediaAudio
	}
	up, err := via.upload(ctx, data, kind)
	if err != nil {
		return nil, nil, err
	}
	size := proto.Uint64(uint64(len(data)))
	switch kind {
	case whatsmeow.MediaImage:
		return &waE2E.Message{ImageMessage: &waE2E.ImageMessage{
			URL: &up.URL, DirectPath: &up.DirectPath, MediaKey: up.MediaKey, Mimetype: &mimeType,
			FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256, FileLength: size, Caption: optional(caption),
		}}, data, nil
	case whatsmeow.MediaVideo:
		return &waE2E.Message{VideoMessage: &waE2E.VideoMessage{
			URL: &up.URL, DirectPath: &up.DirectPath, MediaKey: up.MediaKey, Mimetype: &mimeType,
			FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256, FileLength: size, Caption: optional(caption),
		}}, data, nil
	case whatsmeow.MediaAudio:
		return &waE2E.Message{AudioMessage: &waE2E.AudioMessage{
			URL: &up.URL, DirectPath: &up.DirectPath, MediaKey: up.MediaKey, Mimetype: &mimeType,
			FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256, FileLength: size,
		}}, data, nil
	}
	name := filepath.Base(path)
	return &waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{
		URL: &up.URL, DirectPath: &up.DirectPath, MediaKey: up.MediaKey, Mimetype: &mimeType,
		FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256, FileLength: size,
		FileName: &name, Title: &name, Caption: optional(caption),
	}}, data, nil
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// resolveChat accepts a phone number, a JID, or the name of an archived chat.
// lidOf, when given, maps a number to the hidden ID a chat may still be
// archived under.
func resolveChat(ar *archive.Archive, to string, lidOf func(types.JID) types.JID) (types.JID, error) {
	to = strings.TrimSpace(to)
	if to == "" {
		return types.JID{}, fmt.Errorf("recipient is required")
	}
	if strings.Contains(to, "@") {
		jid, err := types.ParseJID(to)
		if err == nil && lidOf != nil && jid.Server == types.DefaultUserServer {
			if _, ok := ar.Info(jid.String()); !ok {
				if lid := lidOf(jid); lid != jid {
					if _, ok := ar.Info(lid.String()); ok {
						return lid, nil
					}
				}
			}
		}
		return jid, err
	}
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, to)
	var number types.JID
	if digits != "" && strings.Trim(to, "+0123456789 -()") == "" {
		number = types.NewJID(digits, types.DefaultUserServer)
		if _, ok := ar.Info(number.String()); ok {
			return number, nil
		}
		if lidOf != nil {
			if lid := lidOf(number); lid != number {
				if _, ok := ar.Info(lid.String()); ok {
					return lid, nil
				}
			}
		}
		// Not an archived number: it may be the name of a group ("2024").
	}
	var matches []archive.ChatInfo
	for _, c := range ar.Chats() {
		if strings.EqualFold(c.Name, to) || strings.EqualFold(c.Folder, to) || strings.EqualFold(c.Folder, "WhatsApp Chat - "+to) {
			matches = append(matches, c)
		}
	}
	switch len(matches) {
	case 0:
		if !number.IsEmpty() {
			return number, nil // a number not archived yet
		}
		return types.JID{}, out.NotFound(fmt.Errorf("no chat named %q; use a phone number or JID (see `wacli chats`)", to))
	case 1:
		return types.ParseJID(matches[0].JID)
	}
	var opts []string
	for _, m := range matches {
		opts = append(opts, fmt.Sprintf("%s (%s)", m.Folder, m.JID))
	}
	return types.JID{}, fmt.Errorf("%q %w: %s", to, errAmbiguousChat, strings.Join(opts, "; "))
}

// errAmbiguousChat is resolveChat's answer for a name that several saved
// chats have.
var errAmbiguousChat = out.Ambiguous(errors.New("matches several chats"))
