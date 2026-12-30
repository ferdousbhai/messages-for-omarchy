package archiver

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/chatfile"
	"github.com/ferdousbhai/messages-for-omarchy/internal/screen"
	"github.com/ferdousbhai/messages-for-omarchy/internal/wa"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"

	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// Deleting a chat (AGENTS.md, "Deleting a chat and reporting spam"): `wacli
// delete-chat` deletes it on WhatsApp for every device, as "Delete chat" on
// a phone does, and then its saved copy here; `report-spam` blocks the
// person first. A chat deleted on another device while the account is
// linked is deleted here too, up to the time of that delete.

// Undeletable says why the chat can't be deleted with wacli, or nil: the
// account's own chat, and what wacli never saves (status updates,
// broadcast lists, channels).
func (a *Archiver) Undeletable(chat string) error {
	jid, err := types.ParseJID(chat)
	if err != nil {
		return err
	}
	switch {
	case jid.Server == types.BroadcastServer:
		return errors.New("status updates and broadcast lists aren't chats wacli saves, and can't be deleted with it")
	case jid.Server == types.NewsletterServer:
		return errors.New("wacli doesn't save WhatsApp channels; unfollow a channel on your phone")
	case a.names.isOwn(jid):
		return errors.New("your own chat (messages to yourself) can't be deleted with wacli")
	}
	return nil
}

// DeleteChat deletes the chat on WhatsApp, on the phone and every other
// device, media included, and then its saved copy here (see deleteSaved).
// A group the account is still in is left first, as a phone has you exit a
// group before deleting it: left says so. WhatsApp wants the chat's newest
// message named, so the newest one saved is, and the delete goes no further
// than it: a message that came in meanwhile stays, here as on the phone.
// Nothing here changes unless WhatsApp took the delete.
func (a *Archiver) DeleteChat(ctx context.Context, chat string) (left bool, err error) {
	jid, err := types.ParseJID(chat)
	if err != nil {
		return false, err
	}
	if err := a.Undeletable(chat); err != nil {
		return false, err
	}
	if _, ok := a.ar.Info(chat); !ok {
		return false, ErrUnknownChat
	}
	c, err := a.ar.Chat(chat)
	if err != nil {
		return false, err
	}
	last := lastMessage(c)
	if jid.Server == types.GroupServer {
		if left, err = a.leaveGroup(ctx, jid); err != nil {
			return false, fmt.Errorf("leaving the group: %w", err)
		}
	}
	if err := a.sendDelete(ctx, jid, last); err != nil {
		if left {
			return true, fmt.Errorf("left the group, but WhatsApp did not take the delete: %w", err)
		}
		return false, err
	}
	// Event handlers wait meanwhile: none is writing to the chat as it goes.
	a.handling.Lock()
	defer a.handling.Unlock()
	var upTo time.Time // all of it, with the group's "You left" line
	if last != nil && a.messageAfter(chat, last.At) {
		upTo = last.At
	}
	if err := a.deleteSaved(ctx, chat, upTo); err != nil {
		return left, fmt.Errorf("deleted on WhatsApp, but here: %w", err)
	}
	return left, nil
}

// ReportSpam blocks the person a one-to-one chat is with and deletes the
// chat as DeleteChat does; a group is left, and nobody is blocked.
// WhatsApp is not told it was spam: whatsmeow has no report, and one made
// up by hand could get the number flagged.
func (a *Archiver) ReportSpam(ctx context.Context, chat string) (blocked, left bool, err error) {
	jid, err := types.ParseJID(chat)
	if err != nil {
		return false, false, err
	}
	if err := a.Undeletable(chat); err != nil {
		return false, false, err
	}
	if _, ok := a.ar.Info(chat); !ok {
		return false, false, ErrUnknownChat
	}
	if jid.Server != types.GroupServer {
		if err := a.block(ctx, jid); err != nil {
			return false, false, fmt.Errorf("blocking: %w", err)
		}
		blocked = true
	}
	left, err = a.DeleteChat(ctx, chat)
	if err != nil && blocked {
		err = fmt.Errorf("blocked, but the chat was not deleted: %w", err)
	}
	return blocked, left, err
}

// isSyntheticID reports whether id is empty or generated locally by wacli
// (system lines like "wacli:leave:...", imported or repaired rows) rather
// than a real WhatsApp message ID.
func isSyntheticID(id string) bool {
	return id == "" || strings.Contains(id, ":")
}

// messageAfter reports whether a message (not a system line) of the chat
// was sent after at.
func (a *Archiver) messageAfter(chat string, at time.Time) bool {
	c, err := a.ar.Chat(chat)
	return err == nil && slices.ContainsFunc(c.Rows(), func(r archive.Row) bool { return !isSyntheticID(r.ID) && r.TS > at.Unix() })
}

// lastMessage names the chat's newest saved message, as WhatsApp wants it
// with an archive or a delete; nil for a chat of system lines only.
func lastMessage(c *archive.Chat) *wa.LastMessage {
	rows := c.Rows()
	for i := len(rows) - 1; i >= 0; i-- {
		r := rows[i]
		if isSyntheticID(r.ID) {
			continue // a system or locally synthesized line
		}
		sender, _ := types.ParseJID(r.Sender)
		return &wa.LastMessage{ID: types.MessageID(r.ID), At: time.Unix(r.TS, 0), FromMe: r.FromMe, Sender: sender}
	}
	return nil
}

// deletedElsewhere deletes here a chat deleted on another device: what was
// saved up to the time of the delete goes, and a message that came after
// it stays. What a full sync replays (the app state at linking) is not
// acted on, so a chat saved or imported before stays; so is a chat that
// isn't saved. A chat cleared on another device (events.ClearChat) is not
// acted on either.
func (a *Archiver) deletedElsewhere(ctx context.Context, v *events.DeleteChat) {
	if v.FromFullSync || v.JID.IsEmpty() || skipChat(v.JID) {
		return
	}
	upTo := v.Timestamp
	if upTo.Unix() <= 0 { // no time on the change itself: its newest message's
		ts := v.Action.GetMessageRange().GetLastMessageTimestamp()
		if ts <= 0 {
			a.logf("warning: %s was deleted on another device, but at no time given; it stays here", v.JID)
			return
		}
		upTo = time.Unix(ts, 0)
	}
	key := a.chatKey(ctx, v.JID).String()
	if _, ok := a.ar.Info(key); !ok {
		return
	}
	if err := a.deleteSaved(ctx, key, upTo); err != nil {
		a.logf("warning: deleting %s, deleted on another device: %v", key, err)
	}
}

// saved reports whether the chat chatID names is saved.
func (a *Archiver) saved(ctx context.Context, chatID string) bool {
	jid, err := types.ParseJID(chatID)
	if err != nil || jid.IsEmpty() {
		return false
	}
	_, ok := a.ar.Info(a.chatKey(ctx, jid).String())
	return ok
}

// deleteSaved deletes the saved copy of the chat key: all of it, or with
// upTo what was sent up to then, if anything was sent after; else all of
// it too. Event handlers must be kept out meanwhile (handling).
//
// All of it is its folder, its index, its line in chats.json
// (archive.DeleteChat), the files it still waited for, what refetch knew of
// its lines, its disappearing messages (gone, so a copy arriving later
// writes nothing), its Screener entry, its draft and its unread state;
// `watch` says it is gone, and the bar stops naming it at its next line.
func (a *Archiver) deleteSaved(ctx context.Context, key string, upTo time.Time) error {
	if _, ok := a.ar.Info(key); !ok {
		return nil
	}
	c, err := a.ar.Chat(key)
	if err == nil && !upTo.IsZero() && slices.ContainsFunc(c.Rows(), func(r archive.Row) bool { return r.TS > upTo.Unix() }) {
		return a.cutSaved(key, c, upTo.Unix())
	}
	info, ok, err := a.ar.DeleteChat(key)
	if !ok {
		return err
	}
	now := a.now()
	a.media.forgetChat(key, nil)
	a.media.flush()
	a.checked.forget(key, nil)
	a.checked.save(a.ar.TmpDir(), a.logf)
	a.expiry.forget(key, nil, now)
	if ferr := a.expiry.flush(); ferr != nil {
		err = errors.Join(err, ferr)
	}
	a.unread.set(key, false, time.Time{})
	a.unread.save()
	a.saveQuiet(ctx)
	a.saveArchived(ctx)
	if serr := a.screen.Set(key, screen.In); serr != nil {
		a.logf("warning: screener: %v", serr)
	}
	if _, derr := OpenDrafts(a.ar.Root()).Delete(key); derr != nil {
		a.logf("warning: drafts: %v", derr)
	}
	a.mu.Lock()
	delete(a.namesWanted, key)
	a.mu.Unlock()
	a.touch()
	a.watch.Send(watch.Gone(filepath.Base(a.ar.Root()), key, info.Name, filepath.Join(a.ar.Root(), info.Folder, archive.ChatFile), now))
	a.logf("chat deleted: %s", info.Folder)
	return err
}

// cutSaved takes out of the chat what was sent up to upTo (unix seconds),
// with what is kept beside each of those messages; `watch` says each was
// deleted.
func (a *Archiver) cutSaved(key string, c *archive.Chat, upTo int64) error {
	var shown []Message
	if a.watch.Watched() {
		for _, r := range c.Rows() {
			if m, ok := chatfile.Of(c, r.ID); ok && r.TS <= upTo && m.Kind != "delete" && m.Kind != "" {
				shown = append(shown, m)
			}
		}
	}
	gone, err := c.Cut(upTo)
	if len(gone) == 0 {
		return err
	}
	now := a.now()
	ids := make(map[string]bool, len(gone))
	for _, r := range gone {
		ids[r.ID] = true
	}
	a.media.forgetChat(key, ids)
	a.media.flush()
	a.checked.forget(key, ids)
	a.checked.save(a.ar.TmpDir(), a.logf)
	a.expiry.forget(key, ids, now)
	if ferr := a.expiry.flush(); ferr != nil {
		err = errors.Join(err, ferr)
	}
	a.touch()
	for _, m := range shown {
		a.watch.Send(chatfile.AsChange(m, "delete", now))
	}
	a.logf("%s was deleted on another device: %d messages up to then deleted here, %d after it kept", c.Name(), len(gone), c.Len())
	return err
}
