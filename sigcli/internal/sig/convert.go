package sig

import (
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.mau.fi/mautrix-signal/pkg/libsignalgo"
	"go.mau.fi/mautrix-signal/pkg/signalmeow"
	"go.mau.fi/mautrix-signal/pkg/signalmeow/events"
	"go.mau.fi/mautrix-signal/pkg/signalmeow/protobuf/signalpb"
	"go.mau.fi/mautrix-signal/pkg/signalmeow/types"
)

// now is the clock that stamps ReceivedAt; tests set it.
var now = time.Now

// aciOf is an ACI as text from either of the two ways Signal's messages
// carry one: a string, or 16 bytes.
func aciOf(text string, binary []byte) string {
	if len(binary) == 16 {
		if u, err := uuid.FromBytes(binary); err == nil {
			return u.String()
		}
	}
	return strings.ToLower(text)
}

// chatOf is the conversation a message's info names: signalmeow gives a
// group's identifier in base64, or the other party's service id.
func chatOf(info events.MessageInfo, group *signalpb.GroupContextV2) Chat {
	if isGroupID(info.ChatID) {
		return Chat{GroupID: info.ChatID, GroupMasterKey: group.GetMasterKey()}
	}
	return Chat{ACI: strings.ToLower(info.ChatID)}
}

func isGroupID(s string) bool {
	if _, err := uuid.Parse(strings.TrimPrefix(s, "PNI:")); err == nil {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(s)
	return err == nil && len(raw) == 32
}

// convertChat turns a ChatEvent into a Message; nil for what sigcli has no
// use for (typing).
func convertChat(ev *events.ChatEvent) *Message {
	var dm *signalpb.DataMessage
	var edit uint64
	switch c := ev.Event.(type) {
	case *signalpb.DataMessage:
		dm = c
	case *signalpb.EditMessage:
		dm, edit = c.GetDataMessage(), c.GetTargetSentTimestamp()
	}
	if dm == nil {
		return nil
	}
	m := convertData(dm)
	m.EditTarget = edit
	m.Chat = chatOf(ev.Info, dm.GetGroupV2())
	m.SenderACI = ev.Info.Sender.String()
	m.ServerTimestamp = ev.Info.ServerTimestamp
	m.ServerGUID, m.ReportingToken = ev.Info.ServerGUID, ev.Info.ReportingToken
	m.GroupRevision = ev.Info.GroupRevision
	m.ReceivedAt = uint64(now().UnixMilli())
	return m
}

// convertData is the content of a data message in plain types.
func convertData(dm *signalpb.DataMessage) *Message {
	m := &Message{
		Timestamp: dm.GetTimestamp(), Body: dm.GetBody(), Ranges: convertRanges(dm.GetBodyRanges()),
		ExpireTimer: dm.GetExpireTimer(), ExpireTimerVersion: dm.GetExpireTimerVersion(),
		ViewOnce:    dm.GetIsViewOnce(),
		TimerChange: dm.GetFlags()&uint32(signalpb.DataMessage_EXPIRATION_TIMER_UPDATE) != 0,
		EndSession:  dm.GetFlags()&1 != 0, // END_SESSION, which today's protocol file no longer names
		StoryReply:  dm.GetStoryContext() != nil,
		Unsupported: dm.GetRequiredProtocolVersion() > uint32(signalpb.DataMessage_CURRENT),
	}
	for _, a := range dm.GetAttachments() {
		m.Attachments = append(m.Attachments, *convertAttachment(a))
	}
	if q := dm.GetQuote(); q != nil {
		quote := &Quote{
			Target: Target{AuthorACI: aciOf(q.GetAuthorAci(), q.GetAuthorAciBinary()), Sent: q.GetId()},
			Text:   q.GetText(), Ranges: convertRanges(q.GetBodyRanges()),
		}
		switch q.GetType() {
		case signalpb.DataMessage_Quote_GIFT_BADGE:
			quote.Kind = "gift-badge"
		case signalpb.DataMessage_Quote_POLL:
			quote.Kind = "poll"
		}
		for _, qa := range q.GetAttachments() {
			quote.Attachments = append(quote.Attachments, QuotedAttachment{
				ContentType: qa.GetContentType(), FileName: qa.GetFileName(), Thumbnail: convertAttachment(qa.GetThumbnail()),
			})
		}
		m.Quote = quote
	}
	for _, p := range dm.GetPreview() {
		m.Previews = append(m.Previews, Preview{
			URL: p.GetUrl(), Title: p.GetTitle(), Description: p.GetDescription(), Date: p.GetDate(), Image: convertAttachment(p.GetImage()),
		})
	}
	if s := dm.GetSticker(); s != nil {
		m.Sticker = &Sticker{PackID: s.GetPackId(), PackKey: s.GetPackKey(), ID: s.GetStickerId(), Emoji: s.GetEmoji(), Data: convertAttachment(s.GetData())}
	}
	for _, c := range dm.GetContact() {
		m.Contacts = append(m.Contacts, convertCard(c))
	}
	if r := dm.GetReaction(); r != nil {
		m.Reaction = &Reaction{
			Emoji: r.GetEmoji(), Remove: r.GetRemove(),
			Target: Target{AuthorACI: aciOf(r.GetTargetAuthorAci(), r.GetTargetAuthorAciBinary()), Sent: r.GetTargetSentTimestamp()},
		}
	}
	m.DeleteTarget = dm.GetDelete().GetTargetSentTimestamp()
	if a := dm.GetAdminDelete(); a != nil {
		m.AdminDelete = &Target{AuthorACI: aciOf("", a.GetTargetAuthorAciBinary()), Sent: a.GetTargetSentTimestamp()}
	}
	if p := dm.GetPayment(); p != nil {
		m.Payment, m.PaymentNote = true, p.GetNotification().GetNote()
	}
	m.GiftBadge = dm.GetGiftBadge().GetReceiptCredentialPresentation()
	if p := dm.GetPollCreate(); p != nil {
		m.Poll = &Poll{Question: p.GetQuestion(), Options: p.GetOptions(), AllowMultiple: p.GetAllowMultiple()}
	}
	if v := dm.GetPollVote(); v != nil {
		m.PollVote = &PollVote{
			Target:  Target{AuthorACI: aciOf("", v.GetTargetAuthorAciBinary()), Sent: v.GetTargetSentTimestamp()},
			Options: v.GetOptionIndexes(), Count: v.GetVoteCount(),
		}
	}
	m.PollEnd = dm.GetPollTerminate().GetTargetSentTimestamp()
	return m
}

var styles = map[signalpb.BodyRange_Style]string{
	signalpb.BodyRange_BOLD: "bold", signalpb.BodyRange_ITALIC: "italic", signalpb.BodyRange_SPOILER: "spoiler",
	signalpb.BodyRange_STRIKETHROUGH: "strikethrough", signalpb.BodyRange_MONOSPACE: "monospace",
}

func convertRanges(in []*signalpb.BodyRange) []Range {
	var out []Range
	for _, r := range in {
		x := Range{Start: r.GetStart(), Length: r.GetLength()}
		if aci := aciOf(r.GetMentionAci(), r.GetMentionAciBinary()); aci != "" {
			x.MentionACI = aci
		} else if x.Style = styles[r.GetStyle()]; x.Style == "" {
			continue
		}
		out = append(out, x)
	}
	return out
}

func convertAttachment(a *signalpb.AttachmentPointer) *Attachment {
	if a == nil {
		return nil
	}
	key := a.GetCdnKey()
	if key == "" && a.GetCdnId() != 0 {
		key = strconv.FormatUint(a.GetCdnId(), 10) // the older way of naming the same thing
	}
	flags := a.GetFlags()
	return &Attachment{
		ContentType: a.GetContentType(), FileName: a.GetFileName(), Size: a.GetSize(),
		Width: a.GetWidth(), Height: a.GetHeight(), Caption: a.GetCaption(), BlurHash: a.GetBlurHash(),
		Voice:      flags&uint32(signalpb.AttachmentPointer_VOICE_MESSAGE) != 0,
		Borderless: flags&uint32(signalpb.AttachmentPointer_BORDERLESS) != 0,
		GIF:        flags&uint32(signalpb.AttachmentPointer_GIF) != 0,
		ClientUUID: a.GetClientUuid(), CDNKey: key, CDNNumber: a.GetCdnNumber(),
		Key: a.GetKey(), Digest: a.GetDigest(), UploadTimestamp: a.GetUploadTimestamp(),
		IncrementalMAC: a.GetIncrementalMac(), ChunkSize: a.GetChunkSize(),
	}
}

func valueType(name string) string {
	switch t := strings.ToLower(name); t {
	case "home", "mobile", "work", "custom":
		return t
	}
	return ""
}

func convertCard(c *signalpb.DataMessage_Contact) SharedContact {
	n := c.GetName()
	out := SharedContact{
		Given: n.GetGivenName(), Family: n.GetFamilyName(), Prefix: n.GetPrefix(), Suffix: n.GetSuffix(),
		Middle: n.GetMiddleName(), Nickname: n.GetNickname(), Organization: c.GetOrganization(),
		Avatar: convertAttachment(c.GetAvatar().GetAvatar()),
	}
	for _, p := range c.GetNumber() {
		out.Phones = append(out.Phones, ContactValue{Value: p.GetValue(), Label: p.GetLabel(), Type: valueType(p.GetType().String())})
	}
	for _, e := range c.GetEmail() {
		out.Emails = append(out.Emails, ContactValue{Value: e.GetValue(), Label: e.GetLabel(), Type: valueType(e.GetType().String())})
	}
	for _, a := range c.GetAddress() {
		out.Addresses = append(out.Addresses, ContactAddress{
			Type: valueType(a.GetType().String()), Label: a.GetLabel(), Street: a.GetStreet(), POBox: a.GetPobox(),
			Neighborhood: a.GetNeighborhood(), City: a.GetCity(), Region: a.GetRegion(), Postcode: a.GetPostcode(), Country: a.GetCountry(),
		})
	}
	return out
}

// convertGroupChange tells what a decrypted group change did.
func convertGroupChange(gc *signalmeow.GroupChange) *GroupChange {
	out := &GroupChange{Revision: gc.Revision, Title: gc.ModifyTitle, Description: gc.ModifyDescription, Timer: gc.ModifyDisappearingMessagesDuration, AvatarSet: gc.ModifyAvatar != nil}
	if gc.SourceServiceID.Type == libsignalgo.ServiceIDTypeACI {
		out.UpdaterACI = gc.SourceServiceID.UUID.String()
	}
	for _, m := range gc.AddMembers {
		out.Added = append(out.Added, m.ACI.String())
	}
	for _, m := range gc.PromotePendingMembers {
		out.Added = append(out.Added, m.ACI.String())
	}
	for _, m := range gc.PromotePendingPniAciMembers {
		out.Added = append(out.Added, m.ACI.String())
	}
	for _, m := range gc.PromoteRequestingMembers {
		out.Added = append(out.Added, m.ACI.String())
	}
	for _, m := range gc.DeleteMembers {
		out.Removed = append(out.Removed, m.String())
	}
	for _, m := range gc.AddPendingMembers {
		out.Invited = append(out.Invited, serviceIDString(m.ServiceID))
	}
	out.Other = len(gc.ModifyMemberRoles)+len(gc.AddPendingMembers)+len(gc.DeletePendingMembers)+len(gc.AddRequestingMembers)+
		len(gc.DeleteRequestingMembers)+len(gc.AddBannedMembers)+len(gc.DeleteBannedMembers) > 0 ||
		gc.ModifyAttributesAccess != nil || gc.ModifyMemberAccess != nil || gc.ModifyAddFromInviteLinkAccess != nil ||
		gc.ModifyAnnouncementsOnly != nil || gc.ModifyInviteLinkPassword != nil || gc.TerminateGroup
	return out
}

func convertRead(ev *events.ReadSelf) *Read {
	out := &Read{}
	for _, r := range ev.Messages {
		out.Messages = append(out.Messages, Target{AuthorACI: aciOf(r.GetSenderAci(), r.GetSenderAciBinary()), Sent: r.GetTimestamp()})
	}
	return out
}

// serviceIDText is a service id from its text or binary form; "" for a PNI
// or nothing.
func serviceIDText(text string, binary []byte) string {
	if len(binary) == 16 {
		return aciOf("", binary)
	}
	if _, err := uuid.Parse(text); err == nil {
		return strings.ToLower(text)
	}
	return ""
}

func convertConversation(c *signalpb.ConversationIdentifier) (Chat, bool) {
	if g := c.GetThreadGroupId(); len(g) == 32 {
		return Chat{GroupID: base64.StdEncoding.EncodeToString(g)}, true
	}
	if aci := serviceIDText(c.GetThreadServiceId(), c.GetThreadServiceIdBinary()); aci != "" {
		return Chat{ACI: aci}, true
	}
	return Chat{}, false
}

func convertDeleteForMe(ev *events.DeleteForMe) *DeleteForMe {
	out := &DeleteForMe{}
	for _, d := range ev.GetMessageDeletes() {
		chat, ok := convertConversation(d.GetConversation())
		if !ok {
			continue
		}
		for _, m := range d.GetMessages() {
			if author := serviceIDText(m.GetAuthorServiceId(), m.GetAuthorServiceIdBinary()); author != "" {
				out.Messages = append(out.Messages, ChatTarget{Chat: chat, Target: Target{AuthorACI: author, Sent: m.GetSentTimestamp()}})
			}
		}
	}
	// A chat goes up to the newest of the messages the deleting device
	// named as its last (those that disappear, and those that do not: this
	// device has only the second), and what came after them stays. One it
	// named none of (it had only lines of its own, such as group changes)
	// goes up to the moment it was deleted.
	for _, d := range ev.GetConversationDeletes() {
		chat, ok := convertConversation(d.GetConversation())
		if !ok {
			continue
		}
		upTo := uint64(0)
		for _, m := range append(d.GetMostRecentMessages(), d.GetMostRecentNonExpiringMessages()...) {
			upTo = max(upTo, m.GetSentTimestamp())
		}
		if upTo == 0 {
			upTo = ev.Timestamp
		}
		out.Conversations = append(out.Conversations, ConversationDelete{Chat: chat, UpTo: upTo, Full: d.GetIsFullDelete()})
	}
	for _, d := range ev.GetLocalOnlyConversationDeletes() {
		if chat, ok := convertConversation(d.GetConversation()); ok {
			out.Conversations = append(out.Conversations, ConversationDelete{Chat: chat, UpTo: ev.Timestamp, Full: true})
		}
	}
	return out
}

// requestDeleted is a message request answered on another of the account's
// devices with delete, block and delete, or spam, as the chat deleted up to
// that moment (sent, unix ms): the phone deletes it too. Nil for any other
// answer.
func requestDeleted(t signalpb.SyncMessage_MessageRequestResponse_Type, chat Chat, sent uint64) *DeleteForMe {
	switch t {
	case signalpb.SyncMessage_MessageRequestResponse_DELETE, signalpb.SyncMessage_MessageRequestResponse_BLOCK_AND_DELETE,
		signalpb.SyncMessage_MessageRequestResponse_SPAM, signalpb.SyncMessage_MessageRequestResponse_BLOCK_AND_SPAM:
		return &DeleteForMe{Conversations: []ConversationDelete{{Chat: chat, UpTo: sent, Full: true}}}
	}
	return nil
}

func uuidText(u uuid.UUID) string {
	if u == uuid.Nil {
		return ""
	}
	return u.String()
}

// splitName divides a profile name into given and family names. Signal's
// profile holds them NUL-separated; signalmeow keeps them joined by the
// first space it put there, which is where this divides them again (a
// given name of two words is then told wrong, the full name never).
func splitName(name string) (given, family string) {
	if g, f, ok := strings.Cut(name, "\x00"); ok {
		return g, f
	}
	given, family, _ = strings.Cut(strings.TrimSpace(name), " ")
	return given, family
}

func convertPerson(r *types.Recipient) Person {
	p := Person{
		ACI: uuidText(r.ACI), PNI: uuidText(r.PNI), Number: r.E164, Nickname: r.Nickname,
		Blocked: r.Blocked, Accepted: r.Whitelisted == nil || *r.Whitelisted,
	}
	p.ProfileGiven, p.ProfileFamily = splitName(r.Profile.Name)
	p.ContactGiven, p.ContactFamily = splitName(r.ContactName)
	var zero libsignalgo.ProfileKey
	if r.Profile.Key != zero {
		p.ProfileKey = r.Profile.Key[:]
	}
	return p
}

var access = map[signalmeow.AccessControl]string{
	signalmeow.AccessControl_ANY: "any", signalmeow.AccessControl_MEMBER: "member",
	signalmeow.AccessControl_ADMINISTRATOR: "administrator", signalmeow.AccessControl_UNSATISFIABLE: "unsatisfiable",
}

func serviceIDString(s libsignalgo.ServiceID) string {
	if s.Type == libsignalgo.ServiceIDTypeACI {
		return s.UUID.String()
	}
	return s.String()
}

func convertGroup(g *signalmeow.Group) Group {
	out := Group{
		ID: string(g.GroupIdentifier), Title: g.Title, Description: g.Description, AvatarURL: g.AvatarPath,
		Revision: g.Revision, Timer: g.DisappearingMessagesDuration, AnnouncementsOnly: g.AnnouncementsOnly,
	}
	out.MasterKey, _ = base64.StdEncoding.DecodeString(string(g.GroupMasterKey))
	if g.InviteLinkPassword != nil {
		out.InviteLinkPass, _ = base64.URLEncoding.DecodeString(string(*g.InviteLinkPassword))
	}
	if ac := g.AccessControl; ac != nil {
		out.AccessAttributes, out.AccessMembers, out.AccessInviteLink = access[ac.Attributes], access[ac.Members], access[ac.AddFromInviteLink]
	}
	for _, m := range g.Members {
		out.Members = append(out.Members, GroupMember{ServiceID: m.ACI.String(), Admin: m.Role == signalmeow.GroupMember_ADMINISTRATOR, JoinedAt: m.JoinedAtRevision})
	}
	for _, m := range g.PendingMembers {
		out.Pending = append(out.Pending, GroupMember{
			ServiceID: serviceIDString(m.ServiceID), Admin: m.Role == signalmeow.GroupMember_ADMINISTRATOR,
			AddedByACI: uuidText(m.AddedByUserID), Timestamp: m.Timestamp,
		})
	}
	for _, m := range g.RequestingMembers {
		out.Requesting = append(out.Requesting, GroupMember{ServiceID: m.ACI.String(), Timestamp: m.Timestamp})
	}
	for _, m := range g.BannedMembers {
		out.Banned = append(out.Banned, GroupMember{ServiceID: serviceIDString(m.ServiceID), Timestamp: m.Timestamp})
	}
	return out
}

// GroupID is the identifier (base64) of the group with this master key:
// what Chat.GroupID holds. An export names a group by its master key only.
func GroupID(masterKey []byte) (string, error) {
	if len(masterKey) != 32 {
		return "", fmt.Errorf("a group master key of %d bytes", len(masterKey))
	}
	id, err := libsignalgo.GroupMasterKey(masterKey).GroupIdentifier()
	if err != nil {
		return "", err
	}
	return id.String(), nil
}
