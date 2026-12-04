package tg

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// PeerType is one of Telegram's three id spaces. An id alone does not name a
// peer: user 5, basic group 5 and channel 5 are different things.
type PeerType string

const (
	PeerUser    PeerType = "user"
	PeerChat    PeerType = "chat"    // basic group
	PeerChannel PeerType = "channel" // supergroup, forum or broadcast channel
)

// PeerID names a user, basic group or channel.
type PeerID struct {
	Type PeerType `json:"type"`
	ID   int64    `json:"id"`
}

func (p PeerID) IsZero() bool { return p.ID == 0 && p.Type == "" }

// String is "user:123", the form ParsePeerID and Resolve accept.
func (p PeerID) String() string {
	if p.IsZero() {
		return ""
	}
	return string(p.Type) + ":" + strconv.FormatInt(p.ID, 10)
}

// ParsePeerID parses the String form.
func ParsePeerID(s string) (PeerID, bool) {
	typ, num, ok := strings.Cut(s, ":")
	if !ok {
		return PeerID{}, false
	}
	id, err := strconv.ParseInt(num, 10, 64)
	if err != nil || id <= 0 {
		return PeerID{}, false
	}
	switch t := PeerType(typ); t {
	case PeerUser, PeerChat, PeerChannel:
		return PeerID{Type: t, ID: id}, true
	}
	return PeerID{}, false
}

// PeerKind is what a peer is to a person, finer than its id space.
type PeerKind string

const (
	KindUser       PeerKind = "user"
	KindBot        PeerKind = "bot"
	KindGroup      PeerKind = "group"      // basic group
	KindSupergroup PeerKind = "supergroup" // channel id space, members talk
	KindChannel    PeerKind = "channel"    // broadcast channel
	KindForum      PeerKind = "forum"      // supergroup with topics
)

// Peer is what is known about a user, group or channel. It is also the
// record kept in peers.json.
type Peer struct {
	PeerID
	Kind PeerKind `json:"kind,omitempty"`
	// AccessHash is what Telegram requires, with the id, to address a user
	// or channel. Zero when unknown; basic groups have none.
	AccessHash int64 `json:"access_hash,omitempty"`
	// Min is set while only a reduced record was seen: its access hash is
	// not usable to address the peer.
	Min       bool   `json:"min,omitempty"`
	FirstName string `json:"first_name,omitempty"`
	LastName  string `json:"last_name,omitempty"`
	// Title of a group or channel.
	Title    string `json:"title,omitempty"`
	Username string `json:"username,omitempty"`
	// Phone without the leading "+", when Telegram shows it to this account.
	Phone string `json:"phone,omitempty"`
	// Public is a group or channel anyone can open by its username.
	Public  bool `json:"public,omitempty"`
	Deleted bool `json:"deleted,omitempty"`
	// Contact is a user in the account's Telegram contacts, as of the last
	// full record seen.
	Contact bool `json:"contact,omitempty"`
}

// Name is the title of a group or channel, or a user's full name.
func (p Peer) Name() string {
	if p.Type != PeerUser {
		return p.Title
	}
	return strings.TrimSpace(p.FirstName + " " + p.LastName)
}

// Self is the signed-in account.
type Self struct {
	ID        int64  `json:"id"`
	FirstName string `json:"first_name,omitempty"`
	LastName  string `json:"last_name,omitempty"`
	Username  string `json:"username,omitempty"`
	Phone     string `json:"phone,omitempty"`
}

// Message is one message, regular or service, with everything Telegram
// Desktop's JSON export records for it.
type Message struct {
	ID int
	// Peer is the chat the message is in.
	Peer PeerID
	// From is the sender. In a broadcast channel it is the channel itself
	// unless the post is signed with a profile.
	From PeerID
	// Out is a message this account sent.
	Out      bool
	Date     time.Time
	EditDate time.Time // zero if never edited
	Text     string
	Entities []Entity
	ReplyTo  *Reply
	Forward  *Forward
	ViaBotID int64
	// PostAuthor is the signature on a channel post.
	PostAuthor string
	Reactions  []Reaction
	// GroupedID is shared by the messages of one album; zero outside one.
	GroupedID int64
	Media     *Media
	// TTLPeriod is the chat's auto-delete timer in seconds as it applies to
	// this message; zero if none. Self-destructing media has its own timer
	// in Media.TTLSeconds.
	TTLPeriod int
	// Buttons is the inline keyboard, row by row.
	Buttons [][]Button
	// Action is set for a service message ("X joined", "pinned a message").
	Action *Action
	Pinned bool
	// Post is a message of a broadcast channel.
	Post bool
}

// SelfDestructing reports whether the message carries view-once or timed
// media, which is never downloaded or saved.
func (m *Message) SelfDestructing() bool {
	return m.Media != nil && m.Media.SelfDestruct
}

// Entity is one formatting span of Text. Offset and Length count UTF-16 code
// units, as Telegram does: convert before slicing a Go string.
type Entity struct {
	// Kind is Telegram's name in snake case: "bold", "italic", "code",
	// "pre", "text_url", "url", "mention", "mention_name", "hashtag",
	// "spoiler", "blockquote", "custom_emoji", "strike", "underline", …
	Kind   string
	Offset int
	Length int
	// URL of a "text_url".
	URL string
	// UserID of a "mention_name".
	UserID int64
	// Language of a "pre" block.
	Language string
	// CustomEmojiID of a "custom_emoji".
	CustomEmojiID int64
}

// Reply is what a message replies to.
type Reply struct {
	MessageID int
	// Peer is set when the replied-to message is in another chat.
	Peer PeerID
	// TopID is the thread or forum topic the message belongs to.
	TopID      int
	ForumTopic bool
	// QuoteText is the quoted part, if the reply quotes one.
	QuoteText string
	// StoryPeer and StoryID are set for a reply to a story.
	StoryPeer PeerID
	StoryID   int
}

// Forward is where a forwarded message came from.
type Forward struct {
	From PeerID
	// FromName is all there is when the original sender hides their account.
	FromName string
	Date     time.Time
	// ChannelPost is the original message id in the channel From.
	ChannelPost int
	PostAuthor  string
	// SavedFrom and SavedFromMsgID are set in Saved Messages.
	SavedFrom      PeerID
	SavedFromMsgID int
	// Imported is a message imported from another messenger.
	Imported bool
}

// Reaction is one reaction and how many chose it.
type Reaction struct {
	Emoji         string
	CustomEmojiID int64
	// Paid is the paid "star" reaction.
	Paid  bool
	Count int
	// Chosen is set when this account chose it.
	Chosen bool
}

// Button is one inline keyboard button.
type Button struct {
	Text string
	// Kind is "url", "callback", "switch_inline", "game", "buy", "url_auth",
	// "user_profile", "web_view", "copy", …
	Kind string
	URL  string
	Data []byte
	// UserID of a "user_profile" button.
	UserID int64
	// CopyText of a "copy" button; the query of a "switch_inline" button.
	CopyText string
}

// Media kinds. Anything else arrives as Telegram's own name in snake case
// ("giveaway", "story", "paid_media", …) with no further fields.
const (
	MediaPhoto       = "photo"
	MediaDocument    = "document"
	MediaContact     = "contact"
	MediaGeo         = "geo"
	MediaGeoLive     = "geo_live"
	MediaVenue       = "venue"
	MediaPoll        = "poll"
	MediaGame        = "game"
	MediaInvoice     = "invoice"
	MediaWebPage     = "web_page"
	MediaDice        = "dice"
	MediaUnsupported = "unsupported"
)

// Media is what a message carries besides text.
type Media struct {
	Kind string
	// SelfDestruct is view-once or timed media. Its file is never fetched:
	// Photo and Document then describe it but carry no File.
	SelfDestruct bool
	// TTLSeconds is the timer of self-destructing media.
	TTLSeconds int
	Spoiler    bool

	Photo    *Photo
	Document *Document
	Contact  *Contact
	// Geo is set for "geo", "geo_live" and "venue".
	Geo   *Geo
	Venue *Venue
	Poll  *Poll
	// Title and Description of a game or invoice; Title, Description and
	// URL of a web page preview.
	Title       string
	Description string
	URL         string
	// Currency and TotalAmount (in the currency's smallest unit) of an
	// invoice.
	Currency    string
	TotalAmount int64
	// Emoji and Value of a dice throw.
	Emoji string
	Value int
}

// FileRef is where a file is on Telegram's servers. It is plain data, so a
// caller can keep it in a retry queue; FileReference expires after some
// hours, and DownloadMedia then fails with ErrFileReferenceExpired until
// the message is fetched again.
type FileRef struct {
	// Photo is true for a photo, false for a document.
	Photo         bool   `json:"photo,omitempty"`
	ID            int64  `json:"id"`
	AccessHash    int64  `json:"access_hash"`
	FileReference []byte `json:"file_reference"`
	DC            int    `json:"dc,omitempty"`
	// Size is the photo size to fetch (its type letter); empty for the
	// document itself.
	Size string `json:"size,omitempty"`
}

func (f FileRef) IsZero() bool { return f.ID == 0 }

// Photo is a photo, described by its largest size.
type Photo struct {
	ID     int64
	Date   time.Time
	Width  int
	Height int
	// Size in bytes of the largest size.
	Size int64
	File FileRef
}

// Document kinds, as Telegram Desktop's export tells them apart.
const (
	DocFile      = "file"
	DocSticker   = "sticker"
	DocVoice     = "voice_message"
	DocRound     = "video_message"
	DocAnimation = "animation"
	DocVideo     = "video_file"
	DocAudio     = "audio_file"
)

// Document is any file that is not a photo.
type Document struct {
	ID   int64
	Date time.Time
	Kind string
	// FileName as the sender named it; often empty for voice and stickers.
	FileName string
	MimeType string
	Size     int64
	// Duration in seconds of audio and video.
	Duration float64
	Width    int
	Height   int
	// Performer and Title of an audio file.
	Performer string
	Title     string
	// StickerEmoji is the emoji a sticker stands for.
	StickerEmoji string
	File         FileRef
	// Thumb is the largest thumbnail, zero if the document has none.
	Thumb FileRef
}

// Contact is a shared contact card.
type Contact struct {
	Phone     string
	FirstName string
	LastName  string
	VCard     string
	UserID    int64
}

// Geo is a point on the map.
type Geo struct {
	Lat  float64
	Long float64
	// AccuracyRadius in meters, zero if unknown.
	AccuracyRadius int
	// LivePeriod in seconds and Heading in degrees, for a live location.
	LivePeriod int
	Heading    int
}

// Venue is a named place; its position is in Media.Geo.
type Venue struct {
	Title    string
	Address  string
	Provider string
	VenueID  string
	Type     string
}

// Poll is a poll and its results as far as this account may see them.
type Poll struct {
	ID             int64
	Question       string
	Closed         bool
	Quiz           bool
	MultipleChoice bool
	PublicVoters   bool
	TotalVoters    int
	Answers        []PollAnswer
}

// PollAnswer is one option of a poll.
type PollAnswer struct {
	Text   string
	Voters int
	// Chosen is set when this account voted for it.
	Chosen  bool
	Correct bool
}

// Action is what a service message says. Kind is Telegram's name in snake
// case without the "messageAction" prefix: "chat_create", "chat_add_user",
// "chat_delete_user", "chat_edit_title", "chat_joined_by_link",
// "channel_create", "chat_migrate_to", "channel_migrate_from",
// "pin_message", "history_clear", "phone_call", "set_messages_ttl",
// "topic_create", "group_call", "contact_sign_up", … An action this package
// has no fields for still arrives with its Kind.
type Action struct {
	Kind string
	// Title: the new group, channel or topic title.
	Title string
	// UserIDs: the users added, the user removed, the members a group was
	// created with, the users invited to a call.
	UserIDs []int64
	// InviterID of a join by invite link.
	InviterID int64
	// ChannelID a basic group migrated to; ChatID a supergroup came from.
	ChannelID int64
	ChatID    int64
	// Photo: the new group photo, or a suggested profile photo.
	Photo *Photo
	// Duration in seconds of a call; Video and DiscardReason ("missed",
	// "busy", "hangup", "disconnect") of a phone call.
	Duration      int
	Video         bool
	DiscardReason string
	// Period: the new auto-delete timer in seconds, zero when turned off.
	Period int
	// ScheduleDate of a scheduled group call.
	ScheduleDate time.Time
	// GameID and Score of a game score.
	GameID int64
	Score  int
	// Currency and Amount of a payment or gift; Months, Days and Stars of a
	// gift.
	Currency string
	Amount   int64
	Months   int
	Days     int
	Stars    int64
	// Text: a custom action's message, the domain a bot was allowed on,
	// web view data, a gift's message.
	Text string
	// From, To and Distance of a proximity alert.
	From     PeerID
	To       PeerID
	Distance int
	// Peers shared through a "requested_peer" button.
	Peers []PeerID
	// Boosts applied by a "boost_apply".
	Boosts int
	// Closed and Hidden of a "topic_edit", nil when not changed.
	Closed *bool
	Hidden *bool
}

// Dialog is one chat of the chat list.
type Dialog struct {
	Peer Peer
	// TopMessage is the id of the newest message.
	TopMessage int
	// Last is the newest message, when Telegram sent it along.
	Last        *Message
	UnreadCount int
	// UnreadMark is the manual "mark as unread" flag.
	UnreadMark      bool
	ReadInboxMaxID  int
	ReadOutboxMaxID int
	// MuteUntil is when notifications resume; zero when not muted. A chat
	// muted forever has a date far in the future.
	MuteUntil time.Time
	// FolderID is 0 for the main list and 1 for the archive.
	FolderID int
	Archived bool
	Pinned   bool
	// Draft is the text of the chat's draft on Telegram, "" for none, and
	// DraftDate when it was written.
	Draft     string
	DraftDate time.Time
}

// Page is a batch of messages with the peers needed to name their senders.
type Page struct {
	// Messages are newest first, as Telegram returns history.
	Messages []Message
	Peers    []Peer
	// Total is the number of messages in the chat when Telegram says so.
	Total int
}

// Event is something that happened on the account: one of the types below.
type Event interface{ event() }

// NewMessage is a message that arrived, or one this account sent, here or
// from another device.
type NewMessage struct {
	Message Message
	Peers   []Peer
}

// EditedMessage is a message whose content changed. Telegram also sends it
// for changes that are not text edits (reactions in small groups, a poll's
// results): compare with what is saved.
type EditedMessage struct {
	Message Message
	Peers   []Peer
}

// DeletedMessages are messages removed for this account. ChannelID is set
// when Telegram gives one; when it is zero the ids are in the account-wide
// id space shared by all private chats and basic groups, and Telegram does
// not say which chat they were in.
type DeletedMessages struct {
	ChannelID int64
	IDs       []int
}

// MessagesUnavailable: the messages of Channel up to and including
// AvailableMinID are no longer there for this account (the history was
// cleared for it, or its visible part was cut short): a caller that saved
// them removes them.
type MessagesUnavailable struct {
	Channel        PeerID
	AvailableMinID int
}

// ReadInbox: this account read Peer up to MaxID on some device.
// StillUnread is the unread count Telegram reports after it.
type ReadInbox struct {
	Peer        PeerID
	MaxID       int
	StillUnread int
}

// ReadOutbox: the other side read this account's messages up to MaxID.
type ReadOutbox struct {
	Peer  PeerID
	MaxID int
}

// DialogUnreadMark: a chat was manually marked unread, or the mark removed.
type DialogUnreadMark struct {
	Peer   PeerID
	Unread bool
}

// NotifySettingsChanged: a chat was muted until MuteUntil, or unmuted (zero).
type NotifySettingsChanged struct {
	Peer      PeerID
	MuteUntil time.Time
}

// FolderChanged: a chat moved to the archive (FolderID 1) or out of it (0).
type FolderChanged struct {
	Peer     PeerID
	FolderID int
	Archived bool
}

// ReactionsChanged: the reactions of a message changed.
type ReactionsChanged struct {
	Peer      PeerID
	MessageID int
	Reactions []Reaction
}

// DraftChanged: a chat's draft on Telegram was written, on another device,
// or taken away (Text ""): by hand there, or by sending it. Date is when,
// where Telegram says.
type DraftChanged struct {
	Peer PeerID
	Text string
	Date time.Time
}

// PeerChanged: a known user, group or channel changed its name, title or
// username. Old is the record before the change.
type PeerChanged struct {
	Old  Peer
	Peer Peer
}

// ConnState is the state of the connection to Telegram.
type ConnState string

const (
	Connected    ConnState = "connected"
	Disconnected ConnState = "disconnected" // reconnecting on its own
	// LoggedOut: the session was terminated from another device, or the
	// account is gone. Run returns after it; a new login is needed.
	LoggedOut ConnState = "logged_out"
)

// ConnectionState reports connects, disconnects and the loss of the session.
type ConnectionState struct {
	State ConnState
	// Err says why, for Disconnected and LoggedOut, when known.
	Err error
}

// ChannelGap: too much happened in a channel while this client was away for
// Telegram to replay it. The caller should page the channel's history back
// from TopMessage until it meets messages it already has.
type ChannelGap struct {
	Channel PeerID
	// FromPts and ToPts are the channel's update counter before and after
	// the gap.
	FromPts int
	ToPts   int
	// TopMessage is the newest message id, zero if Telegram did not say.
	TopMessage int
	// Messages are the newest messages Telegram sent with the gap; some may
	// have been delivered before.
	Messages []Message
	Peers    []Peer
}

// AccountGap: the account-wide update sequence could not be replayed (the
// client was away too long, or its saved state was lost). Updates in
// between are gone; the caller should list dialogs and page what it misses.
type AccountGap struct{}

func (NewMessage) event()            {}
func (EditedMessage) event()         {}
func (DeletedMessages) event()       {}
func (MessagesUnavailable) event()   {}
func (ReadInbox) event()             {}
func (ReadOutbox) event()            {}
func (DialogUnreadMark) event()      {}
func (NotifySettingsChanged) event() {}
func (FolderChanged) event()         {}
func (ReactionsChanged) event()      {}
func (DraftChanged) event()          {}
func (PeerChanged) event()           {}
func (ConnectionState) event()       {}
func (ChannelGap) event()            {}
func (AccountGap) event()            {}

func (s ConnectionState) String() string {
	if s.Err != nil {
		return fmt.Sprintf("%s: %v", s.State, s.Err)
	}
	return string(s.State)
}
