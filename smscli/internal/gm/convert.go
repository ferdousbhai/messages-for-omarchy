package gm

import (
	"cmp"
	"strings"
	"time"

	"go.mau.fi/mautrix-gmessages/pkg/libgm"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"
)

func person(p *gmproto.Participant) Person {
	number := strings.TrimSpace(p.GetID().GetNumber())
	name := strings.TrimSpace(cmp.Or(p.GetFullName(), p.GetFirstName(), p.GetFormattedNumber(), number))
	return Person{
		ID: p.GetID().GetParticipantID(), Name: name, Number: number, Me: p.GetIsMe(),
		Contact: p.GetContactID() != "" && p.GetFullName() != "" && p.GetFullName() != p.GetFormattedNumber() && p.GetFullName() != number,
	}
}

func chat(c *gmproto.Conversation) Chat {
	out := Chat{
		ID: c.GetConversationID(), Name: strings.TrimSpace(c.GetName()), Group: c.GetIsGroupChat(),
		RCS: c.GetType() == gmproto.ConversationType_RCS, Unread: c.GetUnread(), ReadOnly: c.GetReadOnly(),
		Outgoing: c.GetDefaultOutgoingID(), LatestID: c.GetLatestMessageID(), Last: time.UnixMicro(c.GetLastMessageTimestamp()),
	}
	switch c.GetStatus() {
	case gmproto.ConversationStatus_ARCHIVED, gmproto.ConversationStatus_KEEP_ARCHIVED:
		out.Archived = true
	case gmproto.ConversationStatus_SPAM_FOLDER, gmproto.ConversationStatus_BLOCKED_FOLDER:
		out.Spam = true
	case gmproto.ConversationStatus_DELETED, gmproto.ConversationStatus_TRASH_FOLDER:
		out.Deleted = true
	}
	for _, p := range c.GetParticipants() {
		out.People = append(out.People, person(p))
	}
	return out
}

// state sorts the phone's many statuses. A status this version doesn't know
// is told by the range it is in.
func state(s gmproto.MessageStatusType) (State, string) {
	switch s {
	case gmproto.MessageStatusType_OUTGOING_COMPLETE, gmproto.MessageStatusType_OUTGOING_DELIVERED,
		gmproto.MessageStatusType_OUTGOING_DISPLAYED, gmproto.MessageStatusType_OUTGOING_NOT_DELIVERED_YET:
		return Sent, ""
	case gmproto.MessageStatusType_OUTGOING_FAILED_TOO_LARGE:
		return Failed, "the file is too large for this chat"
	case gmproto.MessageStatusType_OUTGOING_CANCELED:
		return Failed, "it was cancelled on the phone"
	case gmproto.MessageStatusType_OUTGOING_FAILED_EMERGENCY_NUMBER:
		return Failed, "it is an emergency number"
	case gmproto.MessageStatusType_OUTGOING_FAILED_RECIPIENT_LOST_RCS, gmproto.MessageStatusType_OUTGOING_FAILED_RECIPIENT_LOST_ENCRYPTION:
		return Failed, "the other phone no longer takes RCS messages"
	case gmproto.MessageStatusType_OUTGOING_FAILED_GENERIC, gmproto.MessageStatusType_OUTGOING_FAILED_NO_RETRY_NO_FALLBACK,
		gmproto.MessageStatusType_OUTGOING_FAILED_RECIPIENT_DID_NOT_DECRYPT,
		gmproto.MessageStatusType_OUTGOING_FAILED_RECIPIENT_DID_NOT_DECRYPT_NO_MORE_RETRY,
		gmproto.MessageStatusType_OUTGOING_FAILED_RECIPIENT_NEGATIVE_DELIVERY,
		gmproto.MessageStatusType_OUTGOING_RESTRICTED, gmproto.MessageStatusType_OUTGOING_FAILED_TO_ENCRYPT:
		return Failed, "the phone could not send it (no signal, credit or SIM?)"
	case gmproto.MessageStatusType_OUTGOING_DELETED, gmproto.MessageStatusType_INCOMING_DELETED:
		return Retracted, ""
	case gmproto.MessageStatusType_OUTGOING_DRAFT, gmproto.MessageStatusType_OUTGOING_SCHEDULED:
		return Unknown, ""
	case gmproto.MessageStatusType_INCOMING_COMPLETE, gmproto.MessageStatusType_INCOMING_DELIVERED, gmproto.MessageStatusType_INCOMING_DISPLAYED:
		return Received, ""
	case gmproto.MessageStatusType_INCOMING_YET_TO_MANUAL_DOWNLOAD, gmproto.MessageStatusType_INCOMING_RETRYING_MANUAL_DOWNLOAD,
		gmproto.MessageStatusType_INCOMING_MANUAL_DOWNLOADING, gmproto.MessageStatusType_INCOMING_RETRYING_AUTO_DOWNLOAD,
		gmproto.MessageStatusType_INCOMING_AUTO_DOWNLOADING, gmproto.MessageStatusType_INCOMING_AWAITING_AUTO_DOWNLOAD:
		return Waiting, ""
	case gmproto.MessageStatusType_MESSAGE_DELETED:
		return Deleted, ""
	}
	switch {
	case s > 0 && s < 100:
		return Sending, ""
	case s >= 100 && s < 200:
		return Unreadable, ""
	case s >= 200 && s < 300:
		return System, ""
	}
	return Unknown, ""
}

func message(m *gmproto.Message) Message {
	st, why := state(m.GetMessageStatus().GetStatus())
	out := Message{
		ID: m.GetMessageID(), ChatID: m.GetConversationID(), TmpID: m.GetTmpID(),
		At: time.UnixMicro(m.GetTimestamp()), State: st, Why: why, RCS: m.GetType() == 4,
		ReplyTo: m.GetReplyMessage().GetMessageID(),
	}
	if p := m.GetSenderParticipant(); p != nil {
		out.From = person(p)
	}
	out.From.ID = cmp.Or(out.From.ID, m.GetParticipantID())
	code := m.GetMessageStatus().GetStatus()
	out.FromMe = code > 0 && code < 100 || out.From.Me
	var texts []string
	if s := strings.TrimSpace(m.GetSubject()); s != "" {
		texts = append(texts, s)
	}
	for _, info := range m.GetMessageInfo() {
		if t := info.GetMessageContent().GetContent(); t != "" {
			texts = append(texts, t)
		}
		mc := info.GetMediaContent()
		if mc == nil {
			mc = info.GetLocationContent().GetMediaContent()
			if t := info.GetLocationContent().GetMessageContent().GetContent(); t != "" {
				texts = append(texts, t)
			}
		}
		if mc == nil {
			continue
		}
		media := Media{Part: info.GetActionMessageID(), ID: mc.GetMediaID(), Key: mc.GetDecryptionKey(), Name: mc.GetMediaName(), Size: mc.GetSize()}
		media.Mime = cmp.Or(libgm.FormatToMediaType[mc.GetFormat()].Format, mc.GetMimeType())
		if !strings.Contains(media.Mime, "/") { // a format without a type of its own
			media.Mime = mc.GetMimeType()
		}
		if media.ID == "" && mc.GetThumbnailMediaID() != "" {
			media.ID, media.Key, media.Thumb = mc.GetThumbnailMediaID(), mc.GetThumbnailDecryptionKey(), true
		}
		out.Media = append(out.Media, media)
	}
	out.Text = strings.Join(texts, "\n")
	for _, r := range m.GetReactions() {
		emoji := cmp.Or(r.GetData().GetUnicode(), r.GetData().GetType().Unicode())
		if emoji != "" && len(r.GetParticipantIDs()) > 0 {
			out.Reactions = append(out.Reactions, Reaction{Emoji: emoji, People: r.GetParticipantIDs()})
		}
	}
	return out
}
