// Package gm is the phone's side of gmsgcli: Google Messages on an Android
// phone, reached as its web page reaches it (mautrix's libgm). What the rest
// of gmsgcli sees are the plain types in this file.
package gm

import (
	"errors"
	"time"
)

// Person is someone in a chat, or you (one for each SIM).
type Person struct {
	ID      string `json:"id"` // the phone's participant id
	Name    string `json:"name,omitempty"`
	Number  string `json:"number,omitempty"` // "+15551234567", a short code or a sender's name ("MYBANK")
	Me      bool   `json:"me,omitempty"`
	Contact bool   `json:"contact,omitempty"` // in the phone's address book
}

// Chat is a conversation as the phone has it now.
type Chat struct {
	ID       string // the phone's own number for it, gone when the phone is reset
	Name     string
	Group    bool
	RCS      bool
	Unread   bool
	Archived bool
	Spam     bool // in the phone's spam or blocked folder
	Deleted  bool
	ReadOnly bool // the phone lets nobody answer it (a sender that is a name)
	People   []Person
	Outgoing string // the participant id you write as: which SIM
	LatestID string // its newest message
	Partial  bool   // an iPhone's, of which no backup was read: messages from before are missing
	Last     time.Time
}

// Other is who a one-to-one chat is with.
func (c Chat) Other() (Person, bool) {
	for _, p := range c.People {
		if !p.Me && p.Number != "" {
			return p, true
		}
	}
	return Person{}, false
}

// State is how far a message got.
type State int

const (
	Unknown    State = iota // nothing to save
	Received                // someone else's
	Waiting                 // someone else's, not downloaded by the phone yet
	Unreadable              // someone else's, which the phone can't get
	Sending
	Sent
	Failed
	Retracted // taken back by its sender
	Deleted   // deleted on the phone
	System    // a line the phone writes itself
)

// Media is one attachment and how to fetch it.
type Media struct {
	Part  string `json:"part,omitempty"` // names the attachment within its message
	ID    string `json:"id,omitempty"`   // "" until the phone has uploaded it
	Key   []byte `json:"key,omitempty"`
	Name  string `json:"name,omitempty"`
	Mime  string `json:"mime,omitempty"`
	Size  int64  `json:"size,omitempty"`
	Thumb bool   `json:"thumb,omitempty"` // ID is only a small preview
	Gone  bool   `json:"gone,omitempty"`  // it is no longer to be had
}

// Reaction is one emoji on a message and the participant ids behind it.
type Reaction struct {
	Emoji  string
	People []string
}

// Message is one message as the phone has it now.
type Message struct {
	ID, ChatID string
	TmpID      string // what the sending side called it
	From       Person
	FromMe     bool
	At         time.Time
	State      State
	Why        string // for Failed: the phone's reason
	RCS        bool
	Text       string
	Media      []Media
	Reactions  []Reaction
	ReplyTo    string
}

// Connected and the rest are what Run hands over, beside *Chat and *Message.
type (
	// Connection says how the line to the phone stands.
	Connection struct {
		Up  bool
		Why string // when down
	}
	// CatchUp says messages may have been missed: read the chats again.
	CatchUp struct{}
)

// Outgoing is a message to send. TmpID (NewTmpID) may come back in the *Message that
// shows how it went.
type Outgoing struct {
	TmpID, Text, File, ReplyTo string
}

var (
	// ErrUnpaired: the phone or Google ended the pairing; `gmsgcli auth`.
	ErrUnpaired = errors.New("this computer is no longer paired with the phone")
	// ErrNotConnected: no line to the phone for now.
	ErrNotConnected = errors.New("not connected to the phone (is it on and online?)")
	// ErrUncertain: Google took the request and the phone has not answered,
	// so it may still be carried out once the phone is back online.
	ErrUncertain = errors.New("the phone has not answered; it may still do this when it is back online")
)
