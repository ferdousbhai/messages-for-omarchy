// Package sig is sigcli's connection to Signal: signalmeow (the Go Signal
// client of mautrix/signal) and libsignal behind plain Go types. Nothing
// outside this package imports signalmeow or its protobufs.
//
// A Client is one account's device: Link makes it a linked device of a
// Signal account (QR code), Run connects it and hands every event to a
// handler, and the rest fetches what the events only point to (attachment
// files, names, groups, the history a phone transfers at link time) or
// sends.
package sig

import (
	"errors"
	"time"
)

const (
	// EditWindow is how long after sending Signal allows editing a message
	// (Note to Self has no time limit).
	EditWindow = 24 * time.Hour
	// MaxEdits is the most edits Signal allows to one message
	// (Note to Self has no edit limit).
	MaxEdits = 10
)

var (
	// ErrLoggedOut: Signal no longer accepts this device (it was removed
	// from the account's linked devices, or was never linked). Link again.
	ErrLoggedOut = errors.New("this device is not linked to Signal")
	// ErrOutdated: Signal's servers refuse this client version. No restart
	// helps; a newer sigcli does.
	ErrOutdated = errors.New("Signal's servers refuse this version of sigcli: it is too old; update sigcli")
	// ErrNotConnected: there is no connection to Signal right now.
	ErrNotConnected = errors.New("not connected to Signal")
	// ErrGone: the attachment is no longer on Signal's servers (they keep
	// one for about 45 days).
	ErrGone = errors.New("the attachment is no longer on Signal's servers")
	// ErrTooLarge: what Signal's servers have is larger than the message
	// says its attachment is. It is the same at every try.
	ErrTooLarge = errors.New("the attachment is larger than its message says")
	// ErrKeysCleared: signalmeow deleted this device's pre-keys and
	// sessions after Signal's server rejected a key upload. The device can
	// still connect, but can decrypt nothing sent to it, so it must not run:
	// only a new link (logout, then auth) makes it work again.
	ErrKeysCleared = errors.New("this device's keys were cleared by Signal's library after the server rejected a key upload")
	// ErrBadArchive: the history the phone transferred was obtained but
	// cannot be used (it fails its check, is of a version this sigcli does
	// not read, could not be written), or the phone answered that the
	// device must be linked again. Asking again will not change it.
	ErrBadArchive = errors.New("the transferred message history cannot be used")
	// ErrUnreachable: Signal's servers could not be asked (no connection,
	// a network failure). Not an answer.
	ErrUnreachable = errors.New("Signal's servers could not be reached")
	// ErrNoTransfer: the phone sent no history (it was not asked to, it
	// declined, or the wait ran out).
	ErrNoTransfer = errors.New("the phone transferred no message history")
	// ErrDisappearing: disappearing messages are on for the chat, so an edit
	// would not be stored here.
	ErrDisappearing = errors.New("disappearing messages are on for this chat; edit on your phone")
)

// Self is the linked account.
type Self struct {
	ACI      string // the account's id, a UUID
	PNI      string
	Number   string // "+15551234567"; "" for an account that shows none
	DeviceID int

	ProfileKey         []byte // 32 bytes
	MediaRootBackupKey []byte // 32 bytes: line 1 of an export carries it
	GivenName          string // from the account's own record, when known
	FamilyName         string
}

// Chat names a conversation as Signal does: the other person's ACI (the
// account's own for Note to Self), or a group.
type Chat struct {
	ACI            string // the other person, a UUID; "" for a group
	GroupID        string // the group's identifier, base64 (32 bytes); "" for a person
	GroupMasterKey []byte // 32 bytes, when known (a group message carries it)
}

// IsGroup reports whether the chat is a group.
func (c Chat) IsGroup() bool { return c.GroupID != "" }

// Event is something Signal told this device. The handler given to Run
// gets each one; an event is acknowledged to Signal only when the handler
// returns nil, and is delivered again otherwise.
type Event interface{ isEvent() }

func (*Message) isEvent()         {}
func (*Read) isEvent()            {}
func (*DeleteForMe) isEvent()     {}
func (*Contacts) isEvent()        {}
func (*Connection) isEvent()      {}
func (*QueueEmpty) isEvent()      {}
func (*DecryptionError) isEvent() {}
func (*GroupAccepted) isEvent()   {}

// ConnState is how the connection stands.
type ConnState int

const (
	Connected ConnState = iota + 1
	Disconnected
)

// Connection reports that the connection came up or went down (signalmeow
// reconnects by itself).
type Connection struct {
	State ConnState
	Err   error
}

// QueueEmpty: everything Signal held for this device while it was away has
// been delivered.
type QueueEmpty struct{}

// DecryptionError: a message arrived that could not be decrypted (a resend
// is asked for automatically).
type DecryptionError struct {
	SenderACI string
	Err       error
}

// Message is one data message, from someone else or from another device of
// the account's own (then SenderACI is the account's). Exactly one of the
// kinds below is what it is: an edit (EditTarget), a reaction, a delete, a
// group change, a timer change, or else a new message with its content.
type Message struct {
	Chat            Chat
	SenderACI       string
	Timestamp       uint64 // when it was sent, unix ms: with the sender, its identity
	ServerTimestamp uint64 // unix ms
	ReceivedAt      uint64 // unix ms, this device's clock
	GroupRevision   uint32

	// EditTarget, when not 0, makes this an edit: the rest is the new
	// content of the message the sender sent at that time.
	EditTarget uint64

	Body        string
	Ranges      []Range
	Attachments []Attachment
	Quote       *Quote
	Previews    []Preview
	Sticker     *Sticker
	Contacts    []SharedContact

	Reaction     *Reaction
	DeleteTarget uint64       // not 0: delete, for everyone, the sender's message of that time
	AdminDelete  *Target      // a group admin deleted someone's message
	GroupChange  *GroupChange // the group was changed (a message that says only that)
	Poll         *Poll
	PollVote     *PollVote
	PollEnd      uint64 // not 0: the sender closed their poll of that time

	ExpireTimer        uint32 // the chat's disappearing-message timer in seconds as of this message; 0 for off
	ExpireTimerVersion uint32
	TimerChange        bool // this message only sets the chat's timer to ExpireTimer
	ViewOnce           bool
	EndSession         bool
	StoryReply         bool // a reply to a story: never part of an export
	Payment            bool // a payment notification (details stay on the phone)
	PaymentNote        string
	GiftBadge          []byte // a donation badge: its receipt credential presentation
	Unsupported        bool   // it needs a newer client than this one to read

	// Withheld: the content was left out on purpose (a disappearing
	// message kept, for a while, only for what it says of its chat: that
	// something arrived, and the chat's timer). Nothing of it is stored.
	Withheld bool

	// What Signal's server attached to a message from someone else, by
	// which it can be reported as spam (Client.ReportSpam): its id on the
	// server, and the token that comes with it (sometimes none).
	ServerGUID     string
	ReportingToken []byte
}

// Target names a message: its author and when it was sent.
type Target struct {
	AuthorACI string
	Sent      uint64
}

// Range is formatting, or a mention, over part of a body. Start and Length
// count UTF-16 code units, as Signal does.
type Range struct {
	Start, Length uint32
	Style         string // bold | italic | spoiler | strikethrough | monospace; "" for a mention
	MentionACI    string
}

// Attachment is a file a message points to. The file itself stays on
// Signal's servers, encrypted, for about 45 days: Client.Download fetches
// it.
type Attachment struct {
	ContentType string
	FileName    string
	Size        uint32
	Width       uint32
	Height      uint32
	Caption     string
	BlurHash    string
	Voice       bool // a voice message
	Borderless  bool
	GIF         bool
	ClientUUID  []byte // 16 bytes, when the sender gave one

	CDNKey          string // where it is on the transit CDN
	CDNNumber       uint32
	Key             []byte // 64 bytes: AES and MAC keys
	Digest          []byte // SHA-256 of the encrypted file
	PlaintextHash   []byte // SHA-256 of the file itself, when known
	UploadTimestamp uint64 // unix ms
	IncrementalMAC  []byte
	ChunkSize       uint32
}

// Quote is the message a reply answers.
type Quote struct {
	Target      Target
	Text        string
	Ranges      []Range
	Attachments []QuotedAttachment
	Kind        string // "" (normal) | gift-badge | poll
}

// QuotedAttachment is what a quote shows of the quoted message's file.
type QuotedAttachment struct {
	ContentType string
	FileName    string
	Thumbnail   *Attachment
}

// Preview is a link preview.
type Preview struct {
	URL, Title, Description string
	Date                    uint64
	Image                   *Attachment
}

// Sticker is a sticker message.
type Sticker struct {
	PackID, PackKey []byte
	ID              uint32
	Emoji           string
	Data            *Attachment
}

// SharedContact is a contact card sent as a message.
type SharedContact struct {
	Given, Family, Prefix, Suffix, Middle, Nickname string
	Organization                                    string
	Phones                                          []ContactValue
	Emails                                          []ContactValue
	Addresses                                       []ContactAddress
	Avatar                                          *Attachment
}

// ContactValue is a phone number or an email address of a contact card.
type ContactValue struct {
	Value, Label string
	Type         string // home | mobile | work | custom | ""
}

// ContactAddress is a postal address of a contact card.
type ContactAddress struct {
	Type, Label                                                  string // Type: home | work | custom | ""
	Street, POBox, Neighborhood, City, Region, Postcode, Country string
}

// Reaction adds an emoji to a message, or takes it away.
type Reaction struct {
	Emoji  string
	Remove bool
	Target Target
}

// Poll is a new poll.
type Poll struct {
	Question      string
	Options       []string
	AllowMultiple bool
}

// PollVote is the sender's vote in a poll: the options they now choose.
type PollVote struct {
	Target  Target
	Options []uint32
	Count   uint32
}

// GroupChange is what a group update did, as far as sigcli tells it apart.
type GroupChange struct {
	UpdaterACI  string
	Revision    uint32
	Title       *string
	Description *string
	Timer       *uint32 // seconds
	AvatarSet   bool
	Added       []string // ACIs
	Removed     []string // ACIs; the updater's own is them leaving
	Invited     []string // service ids: an ACI, or "PNI:<uuid>" for an invitation to a number
	Other       bool     // something else changed too (roles, invitations, access, …)
}

// Read: the account read these messages on another of its devices.
type Read struct {
	Messages []Target
}

// DeleteForMe: the account deleted these on another of its devices, for
// itself only.
type DeleteForMe struct {
	Messages      []ChatTarget
	Conversations []ConversationDelete
}

// ConversationDelete: a whole chat deleted on another of the account's
// devices, or a message request answered there with delete, block and
// delete, or spam.
type ConversationDelete struct {
	Chat
	// UpTo: what was sent up to then (unix ms) goes, and what came after
	// stays: the newest of the messages that device named as the chat's
	// last, else when it deleted it. 0: every message.
	UpTo uint64
	// Full: the chat itself was deleted, not only emptied: once nothing of
	// it is left, it goes too.
	Full bool
}

// ChatTarget names a message and its chat.
type ChatTarget struct {
	Chat Chat
	Target
}

// GroupAccepted: the account accepted the invitation to a group (its
// message request) on another of its devices.
type GroupAccepted struct {
	GroupID string // the group's identifier, base64, as Chat.GroupID
}

// Contacts: what is known of these people changed (the account's contact
// list was synced, a profile was fetched).
type Contacts struct {
	People []Person
}

// Person is what is known of someone.
type Person struct {
	ACI, PNI      string
	Number        string // "+15551234567", when known
	ProfileGiven  string
	ProfileFamily string
	ContactGiven  string // the name in the account's own contact list
	ContactFamily string
	Nickname      string
	ProfileKey    []byte
	Blocked       bool
	Accepted      bool // the account accepted messages from them (not a message request)
	// Stranger: Signal's own records of the account say it has not accepted
	// messages from them (their chat is a message request there), or, once
	// those records have been read from Signal's storage (the account's
	// contact list and settings), hold nothing about them at all. False for
	// someone the account accepted, and while the records have not been
	// read: then nothing is known either way.
	Stranger bool
}

// Group is a group as Signal's servers hold it.
type Group struct {
	ID                string // base64
	MasterKey         []byte
	Title             string
	Description       string
	AvatarURL         string
	Revision          uint32
	Timer             uint32 // seconds
	AnnouncementsOnly bool
	InviteLinkPass    []byte
	AccessAttributes  string // any | member | administrator | unsatisfiable | ""
	AccessMembers     string
	AccessInviteLink  string
	Members           []GroupMember
	Pending           []GroupMember // invited, not yet joined; AddedBy and Timestamp set
	Requesting        []GroupMember // asked to join; Timestamp set
	Banned            []GroupMember // Timestamp set
}

// GroupMember is someone in (or at the door of) a group.
type GroupMember struct {
	ServiceID  string // an ACI, or "PNI:<uuid>" for an invitation to a number
	Admin      bool
	JoinedAt   uint32 // the group revision they joined at
	AddedByACI string
	Timestamp  uint64
}

// Outgoing is a message to send.
type Outgoing struct {
	Text string
	File string // path of a file to attach; Text is then its caption
	// The chat's disappearing-message timer, which every message must
	// repeat or the chat's timer breaks for everyone.
	ExpireTimer        uint32
	ExpireTimerVersion uint32
	Quote              *Quote // optional reply quote (sent as a quoted reply and preserved on edit)
}

// Sent is a message that was sent.
type Sent struct {
	Timestamp  uint64
	Attachment *Attachment // the file as uploaded, with its PlaintextHash
	// The disappearing-message timer the message went out with: for a
	// group, the one Signal's servers gave for it just before sending.
	ExpireTimer uint32
}
