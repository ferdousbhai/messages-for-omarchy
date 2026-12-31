package sigarchiver

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/backuppb"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sig"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigexport"
)

// visible reports whether a message has content of its own to show.
func visible(m *sig.Message) bool {
	return m.Body != "" || len(m.Attachments) > 0 || (m.Sticker != nil && m.Sticker.Data != nil) || len(m.Contacts) > 0 ||
		m.Poll != nil || m.Payment || len(m.GiftBadge) > 0 || m.ViewOnce || m.Withheld
}

// targeted reports whether a message is about an earlier one.
func targeted(m *sig.Message) bool {
	return m.Reaction != nil || m.DeleteTarget != 0 || m.AdminDelete != nil || m.EditTarget != 0 || m.PollVote != nil || m.PollEnd != 0
}

// save saves a message: one Signal delivered (fromSignal), or one this
// device sent itself.
func (a *Archiver) save(m *sig.Message, fromSignal bool) error {
	if m.StoryReply {
		return nil // stories and replies to them are in no export
	}
	fromMe := strings.EqualFold(m.SenderACI, a.self.ACI)
	if targeted(m) {
		// A change to an earlier message counts only in the chat that
		// message is in: whoever sends it must be able to see it there.
		// What the sender may change beyond that is checked per kind.
		chat, ok := a.findChat(m.Chat)
		if !ok || m.Withheld {
			return nil // a chat the file has nothing of holds nothing to change
		}
		author := a.store.SelfID()
		if !fromMe {
			if author, ok = a.byACI[strings.ToLower(m.SenderACI)]; !ok && m.Reaction == nil && m.PollVote == nil && m.AdminDelete == nil {
				return nil // their own message is named, and they have none
			}
		}
		// Only now is someone new given a place in the file: they are
		// about to be named by a line of this chat.
		needAuthor := func() (err error) {
			if !fromMe && author == 0 {
				author, err = a.contactID(m.SenderACI)
			}
			return err
		}
		switch {
		case m.Reaction != nil:
			k, ok := a.key(m.Reaction.Target)
			if !ok || !a.inChat(k, chat) {
				return nil
			}
			if err := needAuthor(); err != nil {
				return err
			}
			return a.react(chat, author, k, m)
		case m.DeleteTarget != 0: // only ever the sender's own message
			return a.remoteDelete(chat, sigexport.ItemKey{Author: author, Sent: m.DeleteTarget}, func(it *backuppb.ChatItem) {
				it.Item = &backuppb.ChatItem_RemoteDeletedMessage{RemoteDeletedMessage: &backuppb.RemoteDeletedMessage{}}
			}, m)
		case m.AdminDelete != nil:
			k, ok := a.key(*m.AdminDelete)
			if !ok || !a.inChat(k, chat) {
				return nil
			}
			if !m.Chat.IsGroup() || !a.isAdmin(m.Chat, m.SenderACI) {
				a.logf("ignoring a delete of someone else's message by %s, who is not an administrator of that chat's group", m.SenderACI)
				return nil
			}
			if err := needAuthor(); err != nil {
				return err
			}
			return a.remoteDelete(chat, k, func(it *backuppb.ChatItem) {
				it.Item = &backuppb.ChatItem_AdminDeletedMessage{AdminDeletedMessage: &backuppb.AdminDeletedMessage{AdminId: author}}
			}, m)
		case m.EditTarget != 0: // only ever the sender's own message
			return a.edit(chat, author, m)
		case m.PollVote != nil:
			k, ok := a.key(m.PollVote.Target)
			if !ok || !a.inChat(k, chat) {
				return nil
			}
			if err := needAuthor(); err != nil {
				return err
			}
			return a.pollVote(chat, author, k, m.PollVote)
		default: // closing a poll: only ever the sender's own
			_, err := a.store.UpdateItem(sigexport.ItemKey{Author: author, Sent: m.PollEnd}, func(it *backuppb.ChatItem) (*backuppb.ChatItem, error) {
				p := it.GetPoll()
				if p == nil || it.ChatId != chat || p.HasEnded {
					return nil, sigexport.ErrUnchanged
				}
				p.HasEnded = true
				return it, nil
			})
			return err
		}
	}
	author := a.store.SelfID()
	if !fromMe {
		var err error
		if author, err = a.contactID(m.SenderACI); err != nil {
			return err
		}
	}

	chat, created, err := a.chatID(m.Chat)
	if err != nil {
		return err
	}
	// The Screener: a message of the account's own, from any device, lets
	// its chat in; a chat that someone else's message just made may have to
	// wait. (What a phone's history brings never comes this way.)
	switch {
	case fromMe:
		a.answered(chat)
	case created:
		a.arrived(chat, m)
	}
	// What reports it as spam, should it be (`report-spam`): kept beside
	// the file, whether or not the message is stored, for the chat's
	// newest few from others.
	if !fromMe && fromSignal && m.ServerGUID != "" && visible(m) {
		a.tokens.note(chat, reportToken{ACI: strings.ToLower(m.SenderACI), GUID: m.ServerGUID, Token: m.ReportingToken, Sent: m.Timestamp})
	}
	it := &backuppb.ChatItem{ChatId: chat, AuthorId: author, DateSent: m.Timestamp}
	timerMs := uint64(m.ExpireTimer) * 1000
	// What a one-to-one chat's timer is, is learned from two things only: a
	// message with something to show, and a message that says the timer
	// changed. Anything else that travels as a data message (a profile key,
	// a session reset, a call's signalling) may carry no timer at all, and
	// taking that for "off" would let a message be sent without the chat's
	// timer. (A group's timer is part of the group.)
	if !m.Chat.IsGroup() && (m.TimerChange || visible(m)) {
		if err := a.setTimer(chat, timerMs, m.ExpireTimerVersion); err != nil {
			return err
		}
		if fromSignal {
			a.unread.timerSeen(chat) // from now on sigcli knows what to send with
		}
	}
	if m.Withheld {
		// A disappearing message that waited in the spool: only that it
		// came, and its chat's timer, were kept of it.
		if fromMe {
			a.unread.read(chat, m.Timestamp)
		} else {
			a.unread.incoming(chat, m.Timestamp)
		}
		return nil
	}
	update := a.updateOf(m)
	switch {
	case update != nil:
		// A line that says something happened: never with a timer.
		it.DirectionalDetails = &backuppb.ChatItem_Directionless{Directionless: &backuppb.ChatItem_DirectionlessMessageDetails{}}
		it.Item = &backuppb.ChatItem_UpdateMessage{UpdateMessage: update}
	default:
		if !a.content(it, m) {
			return nil // nothing an export shows (a profile key, a group call ringing)
		}
		if timerMs > 0 {
			// A disappearing message. The item says so, and libsignal's
			// exporter then writes no line: it is never stored.
			it.ExpiresInMs = &timerMs
		}
		if fromMe {
			out := &backuppb.ChatItem_OutgoingMessageDetails{DateReceived: m.ReceivedAt}
			if rid, err := a.chatRecipient(m.Chat); err == nil && !m.Chat.IsGroup() && rid != author {
				out.SendStatus = []*backuppb.SendStatus{{RecipientId: rid, Timestamp: m.Timestamp, DeliveryStatus: &backuppb.SendStatus_Sent_{Sent: &backuppb.SendStatus_Sent{}}}}
			}
			it.DirectionalDetails = &backuppb.ChatItem_Outgoing{Outgoing: out}
		} else {
			in := &backuppb.ChatItem_IncomingMessageDetails{DateReceived: m.ReceivedAt}
			if m.ServerTimestamp != 0 {
				in.DateServerSent = &m.ServerTimestamp
			}
			it.DirectionalDetails = &backuppb.ChatItem_Incoming{Incoming: in}
		}
	}
	if m.GroupChange != nil && m.Chat.IsGroup() {
		a.refreshGroup(m.Chat)
	}
	written, err := a.store.Append(it)
	if err != nil {
		return err
	}
	// Read state follows what the account does, stored or not: a message
	// of its own reads the chat, someone else's makes it unread.
	if fromMe {
		a.unread.read(chat, m.Timestamp)
	} else if update == nil {
		a.unread.incoming(chat, m.Timestamp)
	}
	if !written {
		return nil
	}
	a.added.Add(1)
	a.touch()
	downloading := false
	if it.GetViewOnceMessage() == nil { // view-once media is never fetched
		for _, p := range pointers(it) {
			if att := attachmentOf(p.fp); att.CDNKey != "" && len(att.Key) > 0 && len(att.PlaintextHash) == 0 {
				a.media.add(job{Author: author, Sent: m.Timestamp, Att: att})
				downloading = true
			}
		}
	}
	if downloading {
		a.media.save()
		a.media.wake()
	}
	a.notifyNew(it, downloading)
	return nil
}

// setTimer records a chat's disappearing-message timer when it changed.
func (a *Archiver) setTimer(chat, ms uint64, version uint32) error {
	return a.store.UpdateChat(chat, func(c *backuppb.Chat) bool {
		if c.GetExpirationTimerMs() == ms || version < c.ExpireTimerVersion {
			return false
		}
		c.ExpirationTimerMs = nil
		if ms > 0 {
			c.ExpirationTimerMs = &ms
		}
		c.ExpireTimerVersion = max(version, c.ExpireTimerVersion, 1)
		return true
	})
}

// refreshGroup brings a group's frame up to date after a change.
func (a *Archiver) refreshGroup(chat sig.Chat) {
	id, ok := a.byGroup[chat.GroupID]
	if !ok {
		return
	}
	lctx, cancel := a.lookupCtx()
	g, err := a.conn.Group(lctx, chat)
	cancel()
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			a.queueGroupResolve(id, chat)
		}
		return
	}
	_ = a.store.UpdateRecipient(id, func(r *backuppb.Recipient) bool { fillGroup(r.GetGroup(), g); return true })
}

func aciBytes(aci string) []byte {
	if u, err := uuid.Parse(aci); err == nil {
		return u[:]
	}
	return nil
}

// updateOf is the update line a message stands for, if it is one: a timer
// change, a group change, a session reset, or a message this version of
// the protocol cannot read.
func (a *Archiver) updateOf(m *sig.Message) *backuppb.ChatUpdateMessage {
	simple := func(t backuppb.SimpleChatUpdate_Type) *backuppb.ChatUpdateMessage {
		return &backuppb.ChatUpdateMessage{Update: &backuppb.ChatUpdateMessage_SimpleUpdate{SimpleUpdate: &backuppb.SimpleChatUpdate{Type: t}}}
	}
	switch {
	case m.GroupChange != nil:
		return &backuppb.ChatUpdateMessage{Update: &backuppb.ChatUpdateMessage_GroupChange{GroupChange: &backuppb.GroupChangeChatUpdate{Updates: groupUpdates(m.GroupChange)}}}
	case m.TimerChange:
		return &backuppb.ChatUpdateMessage{Update: &backuppb.ChatUpdateMessage_ExpirationTimerChange{
			ExpirationTimerChange: &backuppb.ExpirationTimerChatUpdate{ExpiresInMs: uint64(m.ExpireTimer) * 1000},
		}}
	case m.EndSession:
		return simple(backuppb.SimpleChatUpdate_END_SESSION)
	case m.Unsupported:
		return simple(backuppb.SimpleChatUpdate_UNSUPPORTED_PROTOCOL_MESSAGE)
	}
	return nil
}

// groupUpdates says a group change in the format's words where sigcli can
// tell what changed (name, description, timer, members added, left or
// removed), and as a change of an unnamed kind where it cannot.
func groupUpdates(gc *sig.GroupChange) []*backuppb.GroupChangeChatUpdate_Update {
	updater := aciBytes(gc.UpdaterACI)
	var out []*backuppb.GroupChangeChatUpdate_Update
	add := func(u *backuppb.GroupChangeChatUpdate_Update) { out = append(out, u) }
	if gc.Title != nil {
		add(&backuppb.GroupChangeChatUpdate_Update{Update: &backuppb.GroupChangeChatUpdate_Update_GroupNameUpdate{
			GroupNameUpdate: &backuppb.GroupNameUpdate{UpdaterAci: updater, NewGroupName: gc.Title},
		}})
	}
	if gc.Description != nil {
		add(&backuppb.GroupChangeChatUpdate_Update{Update: &backuppb.GroupChangeChatUpdate_Update_GroupDescriptionUpdate{
			GroupDescriptionUpdate: &backuppb.GroupDescriptionUpdate{UpdaterAci: updater, NewDescription: gc.Description},
		}})
	}
	if gc.AvatarSet {
		add(&backuppb.GroupChangeChatUpdate_Update{Update: &backuppb.GroupChangeChatUpdate_Update_GroupAvatarUpdate{
			GroupAvatarUpdate: &backuppb.GroupAvatarUpdate{UpdaterAci: updater},
		}})
	}
	if gc.Timer != nil {
		add(&backuppb.GroupChangeChatUpdate_Update{Update: &backuppb.GroupChangeChatUpdate_Update_GroupExpirationTimerUpdate{
			GroupExpirationTimerUpdate: &backuppb.GroupExpirationTimerUpdate{UpdaterAci: updater, ExpiresInMs: uint64(*gc.Timer) * 1000},
		}})
	}
	for _, aci := range gc.Added {
		if id := aciBytes(aci); id != nil {
			add(&backuppb.GroupChangeChatUpdate_Update{Update: &backuppb.GroupChangeChatUpdate_Update_GroupMemberAddedUpdate{
				GroupMemberAddedUpdate: &backuppb.GroupMemberAddedUpdate{UpdaterAci: updater, NewMemberAci: id},
			}})
		}
	}
	for _, aci := range gc.Removed {
		id := aciBytes(aci)
		switch {
		case id == nil:
		case strings.EqualFold(aci, gc.UpdaterACI):
			add(&backuppb.GroupChangeChatUpdate_Update{Update: &backuppb.GroupChangeChatUpdate_Update_GroupMemberLeftUpdate{
				GroupMemberLeftUpdate: &backuppb.GroupMemberLeftUpdate{Aci: id},
			}})
		default:
			add(&backuppb.GroupChangeChatUpdate_Update{Update: &backuppb.GroupChangeChatUpdate_Update_GroupMemberRemovedUpdate{
				GroupMemberRemovedUpdate: &backuppb.GroupMemberRemovedUpdate{RemoverAci: updater, RemovedAci: id},
			}})
		}
	}
	if gc.Other || len(out) == 0 {
		add(&backuppb.GroupChangeChatUpdate_Update{Update: &backuppb.GroupChangeChatUpdate_Update_GenericGroupUpdate{
			GenericGroupUpdate: &backuppb.GenericGroupUpdate{UpdaterAci: updater},
		}})
	}
	return out
}

var styles = map[string]backuppb.BodyRange_Style{
	"bold": backuppb.BodyRange_BOLD, "italic": backuppb.BodyRange_ITALIC, "spoiler": backuppb.BodyRange_SPOILER,
	"strikethrough": backuppb.BodyRange_STRIKETHROUGH, "monospace": backuppb.BodyRange_MONOSPACE,
}

func textOf(body string, ranges []sig.Range) *backuppb.Text {
	t := &backuppb.Text{Body: body}
	for _, r := range ranges {
		br := &backuppb.BodyRange{Start: r.Start, Length: r.Length}
		if id := aciBytes(r.MentionACI); id != nil {
			br.AssociatedValue = &backuppb.BodyRange_MentionAci{MentionAci: id}
		} else if s, ok := styles[r.Style]; ok {
			br.AssociatedValue = &backuppb.BodyRange_Style_{Style: s}
		} else {
			continue
		}
		t.BodyRanges = append(t.BodyRanges, br)
	}
	return t
}

func opt[T comparable](v T) *T {
	var zero T
	if v == zero {
		return nil
	}
	return &v
}

// filePointer is an attachment as a frame holds it: what it is, and where
// Signal's servers have it. Before its file is fetched it is named by the
// digest of its encrypted form; after, by the hash of its content.
func filePointer(at *sig.Attachment) *backuppb.FilePointer {
	if at == nil {
		return nil
	}
	loc := &backuppb.FilePointer_LocatorInfo{Key: at.Key, Size: at.Size}
	switch {
	case len(at.PlaintextHash) > 0:
		loc.IntegrityCheck = &backuppb.FilePointer_LocatorInfo_PlaintextHash{PlaintextHash: at.PlaintextHash}
	case len(at.Digest) > 0:
		loc.IntegrityCheck = &backuppb.FilePointer_LocatorInfo_EncryptedDigest{EncryptedDigest: at.Digest}
	}
	if at.CDNKey != "" {
		loc.TransitCdnKey, loc.TransitCdnNumber = &at.CDNKey, &at.CDNNumber
		loc.TransitTierUploadTimestamp = opt(at.UploadTimestamp)
	}
	return &backuppb.FilePointer{
		ContentType: opt(at.ContentType), FileName: opt(at.FileName), Width: opt(at.Width), Height: opt(at.Height),
		Caption: opt(at.Caption), BlurHash: opt(at.BlurHash), IncrementalMac: at.IncrementalMAC,
		IncrementalMacChunkSize: opt(at.ChunkSize), LocatorInfo: loc,
	}
}

func messageAttachment(at *sig.Attachment) *backuppb.MessageAttachment {
	ma := &backuppb.MessageAttachment{Pointer: filePointer(at), ClientUuid: at.ClientUUID, WasDownloaded: len(at.PlaintextHash) > 0}
	switch {
	case at.Voice:
		ma.Flag = backuppb.MessageAttachment_VOICE_MESSAGE
	case at.Borderless:
		ma.Flag = backuppb.MessageAttachment_BORDERLESS
	case at.GIF:
		ma.Flag = backuppb.MessageAttachment_GIF
	}
	return ma
}

// longTextType is the content type of a message body too long to travel
// as one: it comes as a text file, which the format keeps apart from the
// message's attachments.
const longTextType = "text/x-signal-plain"

func enumOf[E ~int32](values map[string]int32, name string) E {
	return E(values[strings.ToUpper(name)]) // 0, UNKNOWN, for none
}

// content sets the item's content from a message; false when the message
// has nothing an export shows.
func (a *Archiver) content(it *backuppb.ChatItem, m *sig.Message) bool {
	switch {
	case m.ViewOnce:
		// Recorded as sent, as Signal's export has it; its media never.
		it.Item = &backuppb.ChatItem_ViewOnceMessage{ViewOnceMessage: &backuppb.ViewOnceMessage{}}
	case m.Sticker != nil && m.Sticker.Data != nil:
		it.Item = &backuppb.ChatItem_StickerMessage{StickerMessage: &backuppb.StickerMessage{Sticker: &backuppb.Sticker{
			PackId: m.Sticker.PackID, PackKey: m.Sticker.PackKey, StickerId: m.Sticker.ID, Emoji: opt(m.Sticker.Emoji), Data: filePointer(m.Sticker.Data),
		}}}
	case len(m.Contacts) > 0:
		it.Item = &backuppb.ChatItem_ContactMessage{ContactMessage: &backuppb.ContactMessage{Contact: card(m.Contacts[0])}}
	case m.Poll != nil:
		p := &backuppb.Poll{Question: m.Poll.Question, AllowMultiple: m.Poll.AllowMultiple}
		for _, o := range m.Poll.Options {
			p.Options = append(p.Options, &backuppb.Poll_PollOption{Option: o})
		}
		it.Item = &backuppb.ChatItem_Poll{Poll: p}
	case m.Payment:
		// That a payment was made, and its note; the rest stays on the phone.
		it.Item = &backuppb.ChatItem_PaymentNotification{PaymentNotification: &backuppb.PaymentNotification{Note: opt(m.PaymentNote)}}
	case len(m.GiftBadge) > 0:
		it.Item = &backuppb.ChatItem_GiftBadge{GiftBadge: &backuppb.GiftBadge{ReceiptCredentialPresentation: m.GiftBadge}}
	default:
		std := a.standard(m)
		if std == nil {
			return false
		}
		it.Item = &backuppb.ChatItem_StandardMessage{StandardMessage: std}
	}
	return true
}

// standard is an ordinary message: text, files, a quote, link previews.
func (a *Archiver) standard(m *sig.Message) *backuppb.StandardMessage {
	std := &backuppb.StandardMessage{}
	if m.Body != "" {
		std.Text = textOf(m.Body, m.Ranges)
	}
	for i := range m.Attachments {
		at := &m.Attachments[i]
		if at.ContentType == longTextType && std.Text != nil && std.LongText == nil {
			std.LongText = filePointer(at)
			continue
		}
		std.Attachments = append(std.Attachments, messageAttachment(at))
	}
	if std.Text == nil && len(std.Attachments) == 0 {
		return nil
	}
	if std.Text != nil || len(std.Attachments) > 1 {
		// A voice message is its recording and nothing else; with more, it
		// is an ordinary message with an audio file.
		for _, at := range std.Attachments {
			if at.Flag == backuppb.MessageAttachment_VOICE_MESSAGE {
				at.Flag = backuppb.MessageAttachment_NONE
			}
		}
	}
	if q := m.Quote; q != nil {
		quote := &backuppb.Quote{TargetSentTimestamp: opt(q.Target.Sent), Type: backuppb.Quote_NORMAL}
		switch q.Kind {
		case "gift-badge":
			quote.Type = backuppb.Quote_GIFT_BADGE
		case "poll":
			quote.Type = backuppb.Quote_POLL
		}
		// The quoted author must be someone the file knows.
		if id, err := a.contactID(q.Target.AuthorACI); err == nil {
			quote.AuthorId = id
			if q.Text != "" {
				quote.Text = textOf(q.Text, q.Ranges)
			}
			for _, qa := range q.Attachments {
				x := &backuppb.Quote_QuotedAttachment{ContentType: opt(qa.ContentType), FileName: opt(qa.FileName)}
				if qa.Thumbnail != nil {
					x.Thumbnail = messageAttachment(qa.Thumbnail)
				}
				quote.Attachments = append(quote.Attachments, x)
			}
			std.Quote = quote
		}
	}
	for _, p := range m.Previews {
		std.LinkPreview = append(std.LinkPreview, &backuppb.LinkPreview{
			Url: p.URL, Title: opt(p.Title), Description: opt(p.Description), Date: opt(p.Date), Image: filePointer(p.Image),
		})
	}
	return std
}

func card(c sig.SharedContact) *backuppb.ContactAttachment {
	out := &backuppb.ContactAttachment{Organization: c.Organization, Avatar: filePointer(c.Avatar)}
	if c.Given+c.Family+c.Prefix+c.Suffix+c.Middle+c.Nickname != "" {
		out.Name = &backuppb.ContactAttachment_Name{
			GivenName: c.Given, FamilyName: c.Family, Prefix: c.Prefix, Suffix: c.Suffix, MiddleName: c.Middle, Nickname: c.Nickname,
		}
	}
	for _, p := range c.Phones {
		out.Number = append(out.Number, &backuppb.ContactAttachment_Phone{
			Value: p.Value, Label: p.Label, Type: enumOf[backuppb.ContactAttachment_Phone_Type](backuppb.ContactAttachment_Phone_Type_value, p.Type),
		})
	}
	for _, e := range c.Emails {
		out.Email = append(out.Email, &backuppb.ContactAttachment_Email{
			Value: e.Value, Label: e.Label, Type: enumOf[backuppb.ContactAttachment_Email_Type](backuppb.ContactAttachment_Email_Type_value, e.Type),
		})
	}
	for _, ad := range c.Addresses {
		out.Address = append(out.Address, &backuppb.ContactAttachment_PostalAddress{
			Type:  enumOf[backuppb.ContactAttachment_PostalAddress_Type](backuppb.ContactAttachment_PostalAddress_Type_value, ad.Type),
			Label: ad.Label, Street: ad.Street, Pobox: ad.POBox, Neighborhood: ad.Neighborhood, City: ad.City,
			Region: ad.Region, Postcode: ad.Postcode, Country: ad.Country,
		})
	}
	return out
}

// Reactions is where an item keeps its reactions, if its kind has any: a
// message that can be reacted to.
func Reactions(it *backuppb.ChatItem) *[]*backuppb.Reaction {
	switch c := it.Item.(type) {
	case *backuppb.ChatItem_StandardMessage:
		return &c.StandardMessage.Reactions
	case *backuppb.ChatItem_ContactMessage:
		return &c.ContactMessage.Reactions
	case *backuppb.ChatItem_StickerMessage:
		return &c.StickerMessage.Reactions
	case *backuppb.ChatItem_ViewOnceMessage:
		return &c.ViewOnceMessage.Reactions
	case *backuppb.ChatItem_Poll:
		return &c.Poll.Reactions
	case *backuppb.ChatItem_DirectStoryReplyMessage:
		return &c.DirectStoryReplyMessage.Reactions
	}
	return nil
}

// react sets, replaces or takes away the author's reaction on a message.
// One the file does not hold (a disappearing message, or one from before
// linking) has nowhere to take it.
func (a *Archiver) react(chat, author uint64, k sigexport.ItemKey, m *sig.Message) error {
	var changed *backuppb.ChatItem
	_, err := a.store.UpdateItem(k, func(it *backuppb.ChatItem) (*backuppb.ChatItem, error) {
		list := Reactions(it)
		if list == nil || it.ChatId != chat {
			return nil, sigexport.ErrUnchanged
		}
		kept := (*list)[:0]
		var order uint64
		for _, r := range *list {
			order = max(order, r.SortOrder)
			if r.AuthorId != author {
				kept = append(kept, r)
			}
		}
		if !m.Reaction.Remove {
			kept = append(kept, &backuppb.Reaction{Emoji: m.Reaction.Emoji, AuthorId: author, SentTimestamp: m.Timestamp, SortOrder: order + 1})
		}
		*list = kept
		changed = it
		return it, nil
	})
	if err != nil || changed == nil {
		return err
	}
	a.notifyChange(changed, "react", time.UnixMilli(int64(m.Timestamp)))
	return nil
}

// inChat reports whether the file holds the message and it is in the chat.
func (a *Archiver) inChat(k sigexport.ItemKey, chat uint64) bool {
	it, ok, err := a.store.Item(k)
	return err == nil && ok && it.ChatId == chat
}

// isAdmin reports whether someone is an administrator of a group right
// now. Signal's servers are asked, afresh, since what the file has of the
// group may be old; only if they cannot be reached does the file's snapshot
// decide. Unknown is
// no: a delete that cannot be shown to come from an administrator is not
// carried out, because content removed on a false claim cannot be put back.
func (a *Archiver) isAdmin(chat sig.Chat, aci string) bool {
	id, ok := a.byGroup[chat.GroupID]
	if !ok {
		return false
	}
	lctx, cancel := a.lookupCtx()
	g, err := a.conn.FreshGroup(lctx, chat)
	cancel()
	switch {
	case err == nil:
		_ = a.store.UpdateRecipient(id, func(r *backuppb.Recipient) bool { fillGroup(r.GetGroup(), g); return true })
	case !errors.Is(err, sig.ErrUnreachable):
		// Signal answered, and the answer was no (the account is no
		// longer in the group, or there is no such group): what the file
		// remembers of its administrators proves nothing now.
		a.logf("group %s could not be read (%v): a delete by an administrator is not carried out", chat.GroupID, err)
		return false
	}
	r, _ := a.store.Recipient(id)
	want := aciBytes(aci)
	for _, m := range r.GetGroup().GetSnapshot().GetMembers() {
		if want != nil && bytes.Equal(m.UserId, want) {
			return m.Role == backuppb.Group_Member_ADMINISTRATOR
		}
	}
	return false
}

// timerOn reports whether a chat's messages disappear.
func (a *Archiver) timerOn(chat uint64) bool {
	c, ok := a.store.Chat(chat)
	if !ok {
		return false
	}
	r, _ := a.store.Recipient(c.RecipientId)
	return c.GetExpirationTimerMs() > 0 || r.GetGroup().GetSnapshot().GetDisappearingMessagesTimer().GetDisappearingMessagesDuration() > 0
}

// remoteDelete is "delete for everyone": the message's content goes, and
// what stays is what Signal's export keeps of it, a line that says a
// message was deleted. Its files go too.
func (a *Archiver) remoteDelete(chat uint64, k sigexport.ItemKey, tombstone func(*backuppb.ChatItem), m *sig.Message) error {
	var hashes [][]byte
	var revs []uint64
	var orig uint64
	var gone *backuppb.ChatItem
	_, err := a.store.UpdateItem(k, func(it *backuppb.ChatItem) (*backuppb.ChatItem, error) {
		if it.GetUpdateMessage() != nil || it.ChatId != chat || it.GetRemoteDeletedMessage() != nil || it.GetAdminDeletedMessage() != nil {
			return nil, sigexport.ErrUnchanged
		}
		hashes = mediaHashes(it)
		orig = OrigSent(it)
		revs = revs[:0]
		revs = append(revs, it.DateSent)
		for _, r := range it.Revisions {
			revs = append(revs, r.DateSent)
		}
		it.Revisions = nil // only an ordinary message may have them
		tombstone(it)
		gone = it
		return it, nil
	})
	if err != nil || gone == nil {
		return err
	}
	for _, sent := range revs {
		a.media.drop(gone.AuthorId, sent)
	}
	a.media.save()
	a.notifyChangeID(gone, strconv.FormatUint(orig, 10)+"-"+strconv.FormatUint(gone.AuthorId, 10), "delete", time.UnixMilli(int64(m.Timestamp)))
	return a.dropMedia(hashes)
}

// edit makes the message its new revision: the content before goes to the
// end of `revisions` (oldest first), and the item takes the edit's time.
func (a *Archiver) edit(chat, author uint64, m *sig.Message) error {
	// An edit that carries a timer, or comes into a chat whose messages
	// disappear, is disappearing content: never stored, whatever it edits.
	if m.ExpireTimer > 0 || a.timerOn(chat) {
		return nil
	}
	std := a.standard(m)
	if std == nil {
		return nil
	}
	var edited *backuppb.ChatItem
	_, err := a.store.UpdateItem(sigexport.ItemKey{Author: author, Sent: m.EditTarget}, func(it *backuppb.ChatItem) (*backuppb.ChatItem, error) {
		old := it.GetStandardMessage()
		if old == nil || it.DateSent >= m.Timestamp || it.ChatId != chat {
			return nil, sigexport.ErrUnchanged // not a message that can be edited, or an edit already applied
		}
		before := &backuppb.ChatItem{
			ChatId: it.ChatId, AuthorId: it.AuthorId, DateSent: it.DateSent, DirectionalDetails: it.DirectionalDetails,
			Item: &backuppb.ChatItem_StandardMessage{StandardMessage: old},
		}
		std.Reactions, old.Reactions = old.Reactions, nil
		if std.Quote == nil {
			std.Quote = old.Quote // an edit does not repeat what it answers
		}
		it.Revisions = append(it.Revisions, before)
		it.DateSent = m.Timestamp
		if in := it.GetIncoming(); in != nil {
			cp := proto.Clone(in).(*backuppb.ChatItem_IncomingMessageDetails)
			cp.DateReceived, cp.Read = m.ReceivedAt, false
			cp.DateServerSent = opt(m.ServerTimestamp)
			it.DirectionalDetails = &backuppb.ChatItem_Incoming{Incoming: cp}
		}
		it.Item = &backuppb.ChatItem_StandardMessage{StandardMessage: std}
		edited = it
		return it, nil
	})
	if err != nil || edited == nil {
		return err
	}
	for _, p := range pointers(edited) {
		if att := attachmentOf(p.fp); att.CDNKey != "" && len(att.Key) > 0 && len(att.PlaintextHash) == 0 {
			a.media.add(job{Author: author, Sent: m.Timestamp, Att: att})
		}
	}
	a.media.save()
	a.media.wake()
	a.touch()
	a.notifyChange(edited, "edit", time.UnixMilli(int64(m.Timestamp)))
	return nil
}

func (a *Archiver) pollVote(chat, voter uint64, k sigexport.ItemKey, v *sig.PollVote) error {
	_, err := a.store.UpdateItem(k, func(it *backuppb.ChatItem) (*backuppb.ChatItem, error) {
		p := it.GetPoll()
		if p == nil || it.ChatId != chat {
			return nil, sigexport.ErrUnchanged
		}
		chosen := map[int]bool{}
		for _, i := range v.Options {
			chosen[int(i)] = true
		}
		for i, o := range p.Options {
			kept := o.Votes[:0]
			for _, vote := range o.Votes {
				if vote.VoterId != voter {
					kept = append(kept, vote)
				}
			}
			if chosen[i] {
				kept = append(kept, &backuppb.Poll_PollOption_PollVote{VoterId: voter, VoteCount: max(v.Count, 1)})
			}
			o.Votes = kept
		}
		return it, nil
	})
	return err
}

// pointer is one file an item points to; att is set for a message's own
// attachments, which also say whether they were fetched.
type pointer struct {
	fp  *backuppb.FilePointer
	att *backuppb.MessageAttachment
}

// pointers lists the files of an item's current content: its attachments
// first, then its long text, link preview images, sticker, contact avatar.
func pointers(it *backuppb.ChatItem) []pointer {
	var out []pointer
	add := func(fp *backuppb.FilePointer) {
		if fp != nil {
			out = append(out, pointer{fp: fp})
		}
	}
	switch c := it.Item.(type) {
	case *backuppb.ChatItem_StandardMessage:
		for _, at := range c.StandardMessage.Attachments {
			if at.Pointer != nil {
				out = append(out, pointer{fp: at.Pointer, att: at})
			}
		}
		add(c.StandardMessage.LongText)
		for _, p := range c.StandardMessage.LinkPreview {
			add(p.Image)
		}
	case *backuppb.ChatItem_StickerMessage:
		add(c.StickerMessage.GetSticker().GetData())
	case *backuppb.ChatItem_ContactMessage:
		add(c.ContactMessage.GetContact().GetAvatar())
	}
	return out
}

// mediaHashes is the content hashes of every file of an item, its earlier
// revisions' too.
func mediaHashes(it *backuppb.ChatItem) [][]byte {
	var out [][]byte
	for _, x := range append([]*backuppb.ChatItem{it}, it.Revisions...) {
		for _, p := range pointers(x) {
			if h := p.fp.GetLocatorInfo().GetPlaintextHash(); len(h) == 32 {
				out = append(out, h)
			}
		}
	}
	return out
}

// attachmentOf is what fetching a frame's file needs.
func attachmentOf(fp *backuppb.FilePointer) sig.Attachment {
	loc := fp.GetLocatorInfo()
	return sig.Attachment{
		ContentType: fp.GetContentType(), FileName: fp.GetFileName(), Size: loc.GetSize(),
		CDNKey: loc.GetTransitCdnKey(), CDNNumber: loc.GetTransitCdnNumber(), Key: loc.GetKey(),
		Digest: loc.GetEncryptedDigest(), PlaintextHash: loc.GetPlaintextHash(), UploadTimestamp: loc.GetTransitTierUploadTimestamp(),
	}
}

// mergeHistory adds a transferred backup to a file the folder already has:
// the account was linked before, and its history comes again. Recipients
// and chats the file knows keep the file's ids, new ones get new ids, and
// only messages the file lacks are added. The phone's account settings,
// folders and sticker packs are left as the file has them.
func (a *Archiver) mergeHistory(next func() ([]byte, error)) ([]job, error) {
	recips, chats := map[uint64]uint64{}, map[uint64]uint64{} // the backup's id → the file's
	a.carried = map[uint64]bool{}
	defer func() {
		for _, id := range chats {
			a.carried[id] = true
		}
	}()
	var importedJobs []job
	err := a.store.Bulk(func() error {
		for {
			raw, err := next()
			if errors.Is(err, io.EOF) {
				return nil
			}
			if err != nil {
				return err
			}
			f := &backuppb.Frame{}
			if err := proto.Unmarshal(raw, f); err != nil {
				return err
			}
			switch it := f.Item.(type) {
			case *backuppb.Frame_Recipient:
				id, err := a.mergeRecipient(it.Recipient)
				if err != nil {
					return err
				}
				recips[it.Recipient.Id] = id
			case *backuppb.Frame_Chat:
				rid, ok := recips[it.Chat.RecipientId]
				if !ok || rid == 0 {
					continue
				}
				if c, ok := a.store.ChatOf(rid); ok {
					chats[it.Chat.Id] = c.Id
					// At link time the phone is the authority on a chat's
					// state: its timer above all (what the file had may be
					// from before a change this folder never saw), and
					// what the unread count goes by.
					phone := it.Chat
					if err := a.store.UpdateChat(c.Id, func(c *backuppb.Chat) bool {
						c.ExpirationTimerMs, c.ExpireTimerVersion = phone.ExpirationTimerMs, phone.ExpireTimerVersion
						c.MuteUntilMs, c.Archived, c.MarkedUnread, c.PinnedOrder = phone.MuteUntilMs, phone.Archived, phone.MarkedUnread, phone.PinnedOrder
						return true
					}); err != nil {
						return err
					}
					continue
				}
				old := it.Chat.Id
				it.Chat.RecipientId = rid
				id, err := a.store.AddChat(it.Chat)
				if err != nil {
					return err
				}
				chats[old] = id
			case *backuppb.Frame_ChatItem:
				if !remap(it.ChatItem, recips, chats) {
					continue // it refers to something left out
				}
				if written, err := a.store.Append(it.ChatItem); err != nil {
					return err
				} else if written {
					a.added.Add(1)
					importedJobs = append(importedJobs, pendingJobsOf(it.ChatItem)...)
				}
			}
		}
	})
	return importedJobs, err
}

// mergeRecipient returns the file's id for a recipient of the backup,
// adding it if the file has none like it; 0 for kinds that are left out
// (story lists, call links).
func (a *Archiver) mergeRecipient(r *backuppb.Recipient) (uint64, error) {
	switch d := r.Destination.(type) {
	case *backuppb.Recipient_Self:
		return a.store.SelfID(), nil
	case *backuppb.Recipient_Contact:
		if u, err := uuid.FromBytes(d.Contact.GetAci()); err == nil {
			if id, ok := a.byACI[u.String()]; ok {
				if id == a.store.SelfID() {
					return id, nil
				}
				// The phone's names for them, as of now.
				phone := d.Contact
				return id, a.store.UpdateRecipient(id, func(r *backuppb.Recipient) bool {
					c := r.GetContact()
					if c == nil {
						return false
					}
					c.ProfileGivenName, c.ProfileFamilyName, c.Nickname = phone.ProfileGivenName, phone.ProfileFamilyName, phone.Nickname
					c.SystemGivenName, c.SystemFamilyName, c.Blocked = phone.SystemGivenName, phone.SystemFamilyName, phone.Blocked
					return true
				})
			}
			// Merge into an existing PNI/E164-only contact (no ACI yet) so we never
			// produce duplicate e164/pni fields that Signal's validator rejects.
			var p sig.Person
			if e164 := d.Contact.GetE164(); e164 != 0 {
				p.Number = "+" + strconv.FormatUint(e164, 10)
			}
			if pni, err := uuid.FromBytes(d.Contact.GetPni()); err == nil {
				p.PNI = pni.String()
			}
			if id, ok := a.knownByNumber(p); ok {
				phone := d.Contact
				err := a.store.UpdateRecipient(id, func(r *backuppb.Recipient) bool {
					c := r.GetContact()
					if c == nil {
						return false
					}
					c.Aci = u[:]
					c.ProfileGivenName, c.ProfileFamilyName, c.Nickname = phone.ProfileGivenName, phone.ProfileFamilyName, phone.Nickname
					c.SystemGivenName, c.SystemFamilyName, c.Blocked = phone.SystemGivenName, phone.SystemFamilyName, phone.Blocked
					return true
				})
				if err == nil {
					a.renote(id)
				}
				return id, err
			}
			// Never add a second recipient with a number or PNI already claimed by
			// another contact in the file.
			if d.Contact.GetE164() != 0 {
				if _, taken := a.byNumber[d.Contact.GetE164()]; taken {
					d.Contact.E164 = nil
				}
			}
			if p.PNI != "" {
				if _, taken := a.byPNI[p.PNI]; taken {
					d.Contact.Pni = nil
				}
			}
		} else {
			return 0, nil // someone without an ACI: nothing to know them by again
		}
	case *backuppb.Recipient_Group:
		if gid, err := sig.GroupID(d.Group.GetMasterKey()); err == nil {
			if id, ok := a.byGroup[gid]; ok {
				if err := a.keys.setGroup(id, d.Group.GetMasterKey()); err != nil {
					return 0, err
				}
				phone := d.Group
				return id, a.store.UpdateRecipient(id, func(r *backuppb.Recipient) bool {
					if phone.Snapshot != nil {
						r.GetGroup().Snapshot = phone.Snapshot // the group as the phone has it now
					}
					return true
				})
			}
		}
	case *backuppb.Recipient_ReleaseNotes:
		for _, have := range a.store.Recipients() {
			if have.GetReleaseNotes() != nil {
				return have.Id, nil
			}
		}
	default:
		return 0, nil
	}
	id, err := a.store.AddRecipient(r)
	if err == nil {
		if mk := r.GetGroup().GetMasterKey(); len(mk) == 32 {
			err = a.keys.setGroup(id, mk)
		}
		a.note(r)
	}
	return id, err
}

// remap rewrites every id an item holds from the backup's to the file's;
// false if one of them has no counterpart.
func remap(it *backuppb.ChatItem, recips, chats map[uint64]uint64) bool {
	ok := true
	rid := func(id *uint64) {
		if n, found := recips[*id]; found && n != 0 {
			*id = n
		} else {
			ok = false
		}
	}
	var chat uint64
	if n, found := chats[it.ChatId]; found {
		chat = n
	} else {
		return false
	}
	var walk func(x *backuppb.ChatItem)
	walk = func(x *backuppb.ChatItem) {
		x.ChatId = chat
		rid(&x.AuthorId)
		for _, s := range x.GetOutgoing().GetSendStatus() {
			rid(&s.RecipientId)
		}
		if list := Reactions(x); list != nil {
			for _, r := range *list {
				rid(&r.AuthorId)
			}
		}
		if q := x.GetStandardMessage().GetQuote(); q != nil {
			rid(&q.AuthorId)
		}
		if d := x.GetAdminDeletedMessage(); d != nil {
			rid(&d.AdminId)
		}
		for _, o := range x.GetPoll().GetOptions() {
			for _, v := range o.Votes {
				rid(&v.VoterId)
			}
		}
		if u := x.GetUpdateMessage(); u != nil {
			if c := u.GetGroupCall(); c != nil {
				if c.RingerRecipientId != nil {
					rid(c.RingerRecipientId)
				}
				if c.StartedCallRecipientId != nil {
					rid(c.StartedCallRecipientId)
				}
			}
			if p := u.GetPinMessage(); p != nil {
				rid(&p.AuthorId)
			}
		}
		for _, r := range x.Revisions {
			walk(r)
		}
	}
	walk(it)
	return ok
}
