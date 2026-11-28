package wa

import (
	"sort"
	"strings"
	"time"

	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

type Media struct {
	Type          string
	Caption       string
	Filename      string
	DirectPath    string
	MediaKey      []byte
	FileSHA256    []byte
	FileEncSHA256 []byte
	FileLength    uint64
	PageCount     uint32
}

type Location struct {
	Latitude  float64
	Longitude float64
}

// Poll captures the question + option list extracted from an incoming
// PollCreationMessage (any of V1/V2/V3/V4/V5/V6).
type Poll struct {
	Question string
	Options  []string
}

type ParsedMessage struct {
	Chat          types.JID
	ID            string
	SenderJID     string
	Timestamp     time.Time
	FromMe        bool
	Text          string
	HasButtons    bool // business message with buttons or a list
	Media         *Media
	Location      *Location
	Poll          *Poll
	IsPollVote    bool   // a vote on a poll, not shown in exports
	IsPollAdd     bool   // an option added to a poll, not shown in exports
	IsAlbum       bool   // an album header: shown as an empty message
	VCard         *VCard // a shared contact card
	PushName      string
	MentionedJIDs []string
	ReactionToID  string
	ReactionEmoji string
	Edited        bool
	Revoked       bool
	TargetSender  string // an edit or delete of someone else's message: its sender
	AdminRevoke   bool   // deleted by a group admin, not its sender (history)
	Call          *ParsedCallEvent
	// ViewOnce marks a view-once message (photo, video, voice note, text).
	// Nothing of it is parsed but its media kind: no text, no caption and
	// no keys to download with, so nothing downstream can keep it.
	ViewOnce bool
	// Timer is the disappearing-messages timer the message was sent with (0:
	// none): WhatsApp removes it that long after Timestamp, unless it is Kept.
	Timer time.Duration
	Kept  bool // kept in the chat past its timer (history)
	// Expires, when set, is the earliest the phone removes the message by
	// its own account (history): later than Timestamp plus Timer when its
	// count started later.
	Expires time.Time
	// TimerSetAt is when the chat's timer was set to Timer, as the sender's
	// phone knows it (unix seconds; 0: not told).
	TimerSetAt int64
	// TimerExempt marks a kind the phone keeps whatever the chat's timer
	// (orders, payments): it has no timer and says nothing about the chat's.
	TimerExempt bool
	// ChatTimer is set by a notice that the chat's disappearing-messages
	// timer changed, to this (0: turned off).
	ChatTimer *time.Duration
	// KeepID names the disappearing message a "keep in chat" change is
	// about; Keep tells whether it keeps the message or undoes that.
	KeepID string
	Keep   bool
	// ephemeral: unwrapped from an EphemeralMessage envelope.
	ephemeral bool
	// UnhandledPayload names the populated waE2E.Message field when parsing
	// extracted no content at all. Empty when the message was understood.
	UnhandledPayload string
}

func ParseLiveMessage(evt *events.Message) ParsedMessage {
	msg := ParsedMessage{
		Chat: evt.Info.Chat,
		ID:   evt.Info.ID,
		// UTC, matching ParseHistoryMessage, so parsed messages don't depend
		// on the zone whatsmeow happened to use. The instant is unchanged.
		Timestamp: evt.Info.Timestamp.UTC(),
		FromMe:    evt.Info.IsFromMe,
		PushName:  evt.Info.PushName,
	}
	if s := evt.Info.Sender.String(); s != "" {
		msg.SenderJID = s
	}
	if evt.Info.DeviceSentMeta != nil {
		applyDeviceSentDestination(evt.Info.DeviceSentMeta.DestinationJID, &msg)
	}

	// whatsmeow unwraps these envelopes itself for live messages.
	msg.ViewOnce, msg.ephemeral = evt.IsViewOnce, evt.IsEphemeral
	leaf := extractWAProto(evt.Message, &msg)
	msg.settleVanishing()
	markUnhandledPayload(leaf, &msg)
	return msg
}

func ParseHistoryMessage(chatJID string, hist *waProto.WebMessageInfo) ParsedMessage {
	var chat types.JID
	if parsed, err := types.ParseJID(chatJID); err == nil {
		chat = parsed
	}

	pm := ParsedMessage{
		Chat:      chat,
		ID:        hist.GetKey().GetID(),
		Timestamp: time.Unix(int64(hist.GetMessageTimestamp()), 0).UTC(),
		FromMe:    hist.GetKey().GetFromMe(),
	}

	sender := strings.TrimSpace(hist.GetParticipant())
	if sender == "" {
		sender = strings.TrimSpace(hist.GetKey().GetParticipant())
	}
	if sender == "" {
		sender = strings.TrimSpace(hist.GetKey().GetRemoteJID())
	}
	pm.SenderJID = sender

	var leaf *waProto.Message
	if hist.GetMessage() != nil {
		leaf = extractWAProto(hist.GetMessage(), &pm)
	}
	if d := hist.GetEphemeralDuration(); pm.Timer == 0 && d > 0 {
		pm.Timer = time.Duration(d) * time.Second // also on a record whose body is gone (deleted)
	}
	pm.Kept = hist.GetKeepInChat().GetKeepType() == waE2E.KeepType_KEEP_FOR_ALL
	pm.settleVanishing()
	// The phone's own account of when it goes, after settling the timer:
	// never earlier than that, so wacli doesn't remove what the phone
	// still shows. Being late only keeps a message a little longer.
	if pm.Timer > 0 {
		if start := phoneTime(hist.GetEphemeralStartTimestamp()); !start.IsZero() {
			pm.Expires = start.Add(pm.Timer)
		}
	}
	if end := phoneTime(hist.GetEphemeralExpirationTimestamp()); end.After(pm.Expires) && !pm.TimerExempt {
		pm.Expires = end
	}
	markUnhandledPayload(leaf, &pm)
	return pm
}

// phoneTime reads WebMessageInfo's ephemeralStartTimestamp and
// ephemeralExpirationTimestamp (both uint64). Nothing in whatsmeow says
// their unit; message timestamps are seconds, and a value too large for
// seconds (past the year 5000) is taken as milliseconds.
func phoneTime(v uint64) time.Time {
	switch {
	case v == 0:
		return time.Time{}
	case v > 1e11:
		return time.UnixMilli(int64(v)).UTC()
	}
	return time.Unix(int64(v), 0).UTC()
}

// LongestTimer is the longest disappearing-messages timer WhatsApp offers
// (24 hours, 7 days or 90 days). A message sent as disappearing whose own
// timer can't be read is given this one: it is gone from the phone by then
// at the latest.
const LongestTimer = 90 * 24 * time.Hour

// settleVanishing applies what the envelopes and flags said once the
// message is read: a disappearing message has a timer, and a view-once
// message keeps nothing but its kind.
func (pm *ParsedMessage) settleVanishing() {
	if pm.ephemeral && pm.Timer == 0 {
		pm.Timer = LongestTimer
	}
	if pm.TimerExempt {
		pm.Timer, pm.TimerSetAt = 0, 0
	}
	if !pm.ViewOnce {
		return
	}
	pm.Text, pm.MentionedJIDs = "", nil
	if pm.Media != nil {
		pm.Media = &Media{Type: pm.Media.Type}
	}
}

// HasContent reports whether parsing produced anything to archive. A message
// without content becomes an empty entry, like a message type iOS can't show.
func (pm ParsedMessage) HasContent() bool {
	return strings.TrimSpace(pm.Text) != "" ||
		pm.Media != nil ||
		pm.Poll != nil ||
		pm.IsPollVote ||
		pm.IsPollAdd ||
		pm.IsAlbum ||
		pm.VCard != nil ||
		pm.Call != nil ||
		pm.Location != nil ||
		pm.Revoked ||
		pm.HasButtons ||
		strings.TrimSpace(pm.ReactionToID) != "" ||
		strings.TrimSpace(pm.ReactionEmoji) != ""
}

// markUnhandledPayload records which payload field was present when extraction
// yielded nothing, so an empty entry can be diagnosed instead of silently
// discarding content. Field names come from the protobuf descriptor, so new
// WhatsApp message types are reported without needing a code change here.
func markUnhandledPayload(m *waProto.Message, pm *ParsedMessage) {
	if m == nil || pm == nil || pm.HasContent() {
		return
	}
	var names []string
	m.ProtoReflect().Range(func(fd protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		switch fd.Name() {
		case "messageContextInfo":
			return true
		}
		names = append(names, string(fd.Name()))
		return true
	})
	if len(names) == 0 {
		return
	}
	sort.Strings(names)
	pm.UnhandledPayload = strings.Join(names, ",")
}

// extractWAProto returns the leaf message it ultimately extracted from, after
// unwrapping any device-sent, edited or protocol-edit wrappers. Callers use it
// to describe an unhandled payload: naming the wrapper instead of the leaf
// would report `protocolMessage` for every unhandled edit, which is exactly the
// case the diagnostic exists for.
func extractWAProto(m *waProto.Message, pm *ParsedMessage) *waProto.Message {
	if m == nil || pm == nil {
		return nil
	}

	if deviceSent := m.GetDeviceSentMessage(); deviceSent.GetMessage() != nil {
		applyDeviceSentDestination(deviceSent.GetDestinationJID(), pm)
		return extractWAProto(deviceSent.GetMessage(), pm)
	}
	if edited := m.GetEditedMessage().GetMessage(); edited != nil {
		if edited.MessageContextInfo == nil && m.MessageContextInfo != nil {
			edited.MessageContextInfo = m.MessageContextInfo
		}
		pm.Edited = true
		return extractWAProto(edited, pm)
	}
	if replacement, handled := extractProtocolMutation(m, pm); handled {
		if replacement != nil {
			return extractWAProto(replacement, pm)
		}
		return m
	}
	if inner := contentWrapper(m); inner != nil {
		noteVanishingWrapper(m, pm)
		return extractWAProto(inner, pm)
	}
	if comment := m.GetCommentMessage(); comment.GetMessage() != nil {
		return extractWAProto(comment.GetMessage(), pm)
	}
	extractReaction(m, pm)
	extractPlainText(m, pm)
	extractMedia(m, pm)
	extractLocation(m, pm)
	extractContactText(m, pm)
	extractBusinessText(m, pm)
	extractPoll(m, pm)
	extractPollAddOption(m, pm)
	extractPollUpdate(m, pm)
	extractCallLog(m, pm)
	extractAlbum(m, pm)
	extractKeepInChat(m, pm)
	noteVanishingContent(m, pm)

	if ctx := contextInfoForMessage(m); ctx != nil {
		pm.MentionedJIDs = append([]string(nil), ctx.GetMentionedJID()...)
	}
	return m
}

// applyDeviceSentDestination points one of your own messages, relayed from
// your phone, at the chat it was sent to. Anyone can wrap a message this
// way, so it is honoured only for messages from your own account.
func applyDeviceSentDestination(destination string, pm *ParsedMessage) {
	if pm == nil || !pm.FromMe {
		return
	}
	if chat, err := types.ParseJID(strings.TrimSpace(destination)); err == nil && !chat.IsEmpty() {
		pm.Chat = chat
	}
}

func extractProtocolMutation(m *waProto.Message, pm *ParsedMessage) (*waProto.Message, bool) {
	protocol := m.GetProtocolMessage()
	if protocol == nil {
		return nil, false
	}
	switch protocol.GetType() {
	case waProto.ProtocolMessage_EPHEMERAL_SETTING:
		timer := time.Duration(protocol.GetEphemeralExpiration()) * time.Second
		pm.ChatTimer, pm.TimerSetAt = &timer, protocol.GetEphemeralSettingTimestamp()
		return nil, false
	case waProto.ProtocolMessage_MESSAGE_EDIT:
		applyProtocolKey(protocol.GetKey(), pm)
		pm.Edited = true
		return protocol.GetEditedMessage(), true
	case waProto.ProtocolMessage_REVOKE:
		key := protocol.GetKey()
		if key == nil {
			return nil, false
		}
		applyProtocolKey(key, pm)
		pm.Text = ""
		pm.Media = nil
		pm.Revoked = true
		return nil, true
	default:
		return nil, false
	}
}

// applyProtocolKey points an edit or revoke at the message it changes. The
// key is written from the sender's side (in a DM RemoteJID is the recipient,
// and FromMe means "the sender's own message"), so only its ID is used; the
// chat and sender come from the envelope.
func applyProtocolKey(key *waProto.MessageKey, pm *ParsedMessage) {
	if key == nil || pm == nil {
		return
	}
	if id := strings.TrimSpace(key.GetID()); id != "" {
		pm.ID = id
	}
	if !key.GetFromMe() {
		// Someone else's message (an admin deleting it): its sender.
		pm.TargetSender = strings.TrimSpace(key.GetParticipant())
	}
}

func extractReaction(m *waProto.Message, pm *ParsedMessage) {
	if reaction := m.GetReactionMessage(); reaction != nil {
		pm.ReactionEmoji = reaction.GetText()
		if key := reaction.GetKey(); key != nil {
			pm.ReactionToID = key.GetID()
		}
	} else if encReaction := m.GetEncReactionMessage(); encReaction != nil {
		if key := encReaction.GetTargetMessageKey(); key != nil {
			pm.ReactionToID = key.GetID()
		}
	}
}

func extractPoll(m *waProto.Message, pm *ParsedMessage) {
	creation := pickPollCreation(m)
	if creation == nil {
		return
	}
	question := strings.TrimSpace(creation.GetName())
	options := make([]string, 0, len(creation.GetOptions()))
	for _, opt := range creation.GetOptions() {
		options = append(options, opt.GetOptionName())
	}
	pm.Poll = &Poll{
		Question: question,
		Options:  options,
	}
	if pm.Text == "" && question != "" {
		pm.Text = "Poll: " + question
	}
}

// pickPollCreation returns the inner PollCreationMessage from any of the
// known V1/V2/V3/V4/V5/V6 fields, including FutureProofMessage wrappers.
func pickPollCreation(m *waProto.Message) *waProto.PollCreationMessage {
	if m == nil {
		return nil
	}
	if c := m.GetPollCreationMessage(); c != nil {
		return c
	}
	if c := m.GetPollCreationMessageV2(); c != nil {
		return c
	}
	if c := m.GetPollCreationMessageV3(); c != nil {
		return c
	}
	if c := m.GetPollCreationMessageV5(); c != nil {
		return c
	}
	if c := m.GetPollCreationMessageV6(); c != nil {
		return c
	}
	if fp := m.GetPollCreationMessageV4(); fp != nil {
		if inner := fp.GetMessage(); inner != nil {
			if c := inner.GetPollCreationMessage(); c != nil {
				return c
			}
			if c := inner.GetPollCreationMessageV2(); c != nil {
				return c
			}
			if c := inner.GetPollCreationMessageV3(); c != nil {
				return c
			}
			if c := inner.GetPollCreationMessageV5(); c != nil {
				return c
			}
			if c := inner.GetPollCreationMessageV6(); c != nil {
				return c
			}
		}
	}
	return nil
}

func extractPollUpdate(m *waProto.Message, pm *ParsedMessage) {
	if m.GetPollUpdateMessage() != nil {
		pm.IsPollVote = true
	}
}

func extractPollAddOption(m *waProto.Message, pm *ParsedMessage) {
	secret := m.GetSecretEncryptedMessage()
	if m.GetPollAddOptionMessage() != nil || secret.GetSecretEncType() == waE2E.SecretEncryptedMessage_POLL_ADD_OPTION && secret != nil {
		pm.IsPollAdd = true
	}
}

func extractPlainText(m *waProto.Message, pm *ParsedMessage) {
	switch {
	case m.GetConversation() != "":
		pm.Text = m.GetConversation()
	case m.GetExtendedTextMessage() != nil:
		pm.Text = m.GetExtendedTextMessage().GetText()
	case m.GetGroupInviteMessage() != nil:
		pm.Text = groupInviteText(m.GetGroupInviteMessage())
	}
}

func clone(b []byte) []byte {
	if len(b) == 0 {
		return nil
	}
	out := make([]byte, len(b))
	copy(out, b)
	return out
}

func extractAlbum(m *waProto.Message, pm *ParsedMessage) {
	album := m.GetAlbumMessage()
	if album == nil {
		return
	}
	pm.IsAlbum = true // its photos and videos follow as messages of their own
}

// VCard is a shared contact: exports attach it as a .vcf file.
type VCard struct {
	Name string
	Data string
}

// These envelopes retain the outer identity while carrying ordinary content.
// whatsmeow unwraps some of them for live messages, but not in history
// syncs or inside edits.
func contentWrapper(m *waProto.Message) *waProto.Message {
	for _, w := range []*waE2E.FutureProofMessage{
		m.GetAssociatedChildMessage(),
		m.GetGroupStatusMentionMessage(),
		m.GetEphemeralMessage(),
		m.GetViewOnceMessage(),
		m.GetViewOnceMessageV2(),
		m.GetViewOnceMessageV2Extension(),
		m.GetDocumentWithCaptionMessage(),
		m.GetBotInvokeMessage(),
		m.GetLottieStickerMessage(),
		m.GetSpoilerMessage(),
		m.GetBotForwardedMessage(),
		m.GetAudioStickerMessage(),
	} {
		if inner := w.GetMessage(); inner != nil {
			return inner
		}
	}
	return nil
}

// noteVanishingWrapper records that m is a disappearing-message or view-once
// envelope (any of its three versions), wherever it sits: at the top, in
// history, inside an edit or another wrapper.
func noteVanishingWrapper(m *waProto.Message, pm *ParsedMessage) {
	if m.GetEphemeralMessage().GetMessage() != nil {
		pm.ephemeral = true
	}
	for _, w := range []*waE2E.FutureProofMessage{m.GetViewOnceMessage(), m.GetViewOnceMessageV2(), m.GetViewOnceMessageV2Extension()} {
		if w.GetMessage() != nil {
			pm.ViewOnce = true
		}
	}
}

// noteVanishingContent reads what the content itself says: its own
// view-once flag, and the disappearing timer, which every kind of message
// carries in its context info (ContextInfo.expiration, in seconds) when it
// was sent with one.
func noteVanishingContent(m *waProto.Message, pm *ParsedMessage) {
	if m.GetImageMessage().GetViewOnce() || m.GetVideoMessage().GetViewOnce() || m.GetPtvMessage().GetViewOnce() ||
		m.GetAudioMessage().GetViewOnce() || m.GetExtendedTextMessage().GetViewOnce() {
		pm.ViewOnce = true
	}
	m.ProtoReflect().Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		if fd.Message() == nil || fd.IsList() || fd.IsMap() {
			return true
		}
		content := v.Message()
		field := content.Descriptor().Fields().ByName("contextInfo")
		if field == nil || field.Message() == nil || field.IsList() || !content.Has(field) {
			return true
		}
		if ctx, ok := content.Get(field).Message().Interface().(*waE2E.ContextInfo); ok && ctx.GetExpiration() > 0 {
			pm.Timer = time.Duration(ctx.GetExpiration()) * time.Second
			pm.TimerSetAt = ctx.GetEphemeralSettingTimestamp()
		}
		return pm.Timer == 0
	})
	// Orders stay when a chat's messages disappear (the phone says so with
	// an ORDER_EPHEMERAL_EXEMPTION notice); invoices and payments are taken
	// to be records of the same kind. Kept wrongly costs less than removed
	// wrongly.
	m.ProtoReflect().Range(func(fd protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		name := string(fd.Name())
		pm.TimerExempt = name == "orderMessage" || name == "invoiceMessage" || strings.Contains(name, "ayment")
		return !pm.TimerExempt
	})
}

// WithTimer returns msg as it must be sent into a chat whose messages
// disappear after timer: the timer goes in the content's own context info
// (ContextInfo.expiration, with ephemeralSettingTimestamp when setAt is
// known), which a plain text has no place for, so that one is sent as an
// extended text. With no timer msg is returned as it is. It covers what
// wacli sends: text, image, video, audio, document.
func WithTimer(msg *waProto.Message, timer time.Duration, setAt int64) *waProto.Message {
	if timer <= 0 {
		return msg
	}
	ctx := &waE2E.ContextInfo{Expiration: proto.Uint32(uint32(timer / time.Second))}
	if setAt > 0 {
		ctx.EphemeralSettingTimestamp = proto.Int64(setAt)
	}
	switch {
	case msg.Conversation != nil:
		return &waProto.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: msg.Conversation, ContextInfo: ctx}}
	case msg.ImageMessage != nil:
		msg.ImageMessage.ContextInfo = ctx
	case msg.VideoMessage != nil:
		msg.VideoMessage.ContextInfo = ctx
	case msg.AudioMessage != nil:
		msg.AudioMessage.ContextInfo = ctx
	case msg.DocumentMessage != nil:
		msg.DocumentMessage.ContextInfo = ctx
	}
	return msg
}

// extractKeepInChat reads a "keep in chat" change: someone kept a
// disappearing message past its timer, or undid that. Only the ID of its
// key is used (see applyProtocolKey).
func extractKeepInChat(m *waProto.Message, pm *ParsedMessage) {
	keep := m.GetKeepInChatMessage()
	if id := strings.TrimSpace(keep.GetKey().GetID()); id != "" && keep.GetKeepType() != waE2E.KeepType_UNKNOWN_KEEP_TYPE {
		pm.KeepID, pm.Keep = id, keep.GetKeepType() == waE2E.KeepType_KEEP_FOR_ALL
	}
}

func groupInviteText(invite *waE2E.GroupInviteMessage) string {
	if caption := invite.GetCaption(); strings.TrimSpace(caption) != "" {
		return caption
	}
	if name := strings.TrimSpace(invite.GetGroupName()); name != "" {
		return "Group invite: " + name
	}
	return "[Group invite]"
}
