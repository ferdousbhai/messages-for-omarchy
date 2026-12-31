// Package smsarchiver turns what a phone's Google Messages hands over into
// chat folders: a _chat.txt with the attachments beside it, as an iPhone
// exports a chat (internal/archive, which wacli's chats are kept by too).
//
// What that format has no place for is beside it in the bookkeeping folder: how the phone
// has each chat (state.json), and what a message answers, its reactions and
// a file still to fetch (details/<chat>.json).
package smsarchiver

import (
	"encoding/json"
	"errors"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/chatfile"
	"github.com/ferdousbhai/messages-for-omarchy/internal/draft"
	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
	"github.com/ferdousbhai/messages-for-omarchy/internal/screen"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
	"github.com/ferdousbhai/messages-for-omarchy/texts/internal/gm"
	"github.com/ferdousbhai/messages-for-omarchy/texts/internal/tool"
)

func meta(root string, p ...string) string {
	return filepath.Join(append([]string{root, tool.MetaDir()}, p...)...)
}

// OpenArchive opens the chats of the account folder root.
func OpenArchive(root string, readOnly bool, logf func(string, ...any)) (*archive.Archive, error) {
	return archive.Open(archive.Options{Root: root, MetaDir: tool.MetaDir(), ReadOnly: readOnly, Logf: logf})
}

// OpenScreener and OpenDrafts are the account folder's Screener and drafts.
func OpenScreener(root string) *screen.List { return screen.Open(meta(root)) }
func OpenDrafts(root string) *draft.Store   { return draft.Open(meta(root)) }

// Chat is how the phone last had a chat.
type Chat struct {
	Conv     string      `json:"conv"`  // the phone's own id for it
	Epoch    int         `json:"epoch"` // which phone gave that id: see State.Epoch
	Name     string      `json:"name,omitempty"`
	Latest   string      `json:"latest,omitempty"`
	Unread   bool        `json:"unread,omitempty"`
	Archived bool        `json:"archived,omitempty"`
	ReadOnly bool        `json:"read_only,omitempty"`
	RCS      bool        `json:"rcs,omitempty"`
	Group    bool        `json:"group,omitempty"`
	Partial  bool        `json:"partial,omitempty"` // see gm.Chat
	Outgoing string      `json:"outgoing,omitempty"`
	People   []gm.Person `json:"people,omitempty"`
}

// State is state.json.
type State struct {
	// Phone is the phone the ids are of. A phone that is reset or replaced
	// numbers its chats and messages anew: Epoch then goes up, and is part
	// of every id saved from there on, so no old message is taken for a new
	// one.
	Phone string `json:"phone"`
	Epoch int    `json:"epoch"`
	// Synced: every chat was read once. A chat that turns up later is new.
	Synced bool             `json:"synced"`
	Chats  map[string]*Chat `json:"chats"` // by the id `chats` lists
}

// ReadState is the account folder's state.json, empty without one.
func ReadState(root string) (State, error) {
	s := State{}
	b, err := os.ReadFile(meta(root, "state.json"))
	if err == nil {
		err = json.Unmarshal(b, &s)
	} else if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if s.Chats == nil {
		s.Chats = map[string]*Chat{}
	}
	return s, err
}

func (s State) write(root string) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return fsutil.WriteFile(meta(root, "state.json"), "", 0o600, b)
}

// msgID is how a message of the phone's is named here, and phoneID the way
// back; ok is false for one of a phone that is gone.
func (s State) msgID(id string) string {
	if s.Epoch == 0 {
		return id
	}
	return "p" + strconv.Itoa(s.Epoch) + "-" + id
}

func (s State) phoneID(id string) (phone string, ok bool) {
	id, _, _ = strings.Cut(id, ".") // a further file of the message
	if s.Epoch == 0 {
		return id, !strings.HasPrefix(id, "p")
	}
	return strings.CutPrefix(id, "p"+strconv.Itoa(s.Epoch)+"-")
}

// Detail is what _chat.txt can't say of a message.
type Detail struct {
	RCS       bool             `json:"rcs,omitempty"`
	Quote     *watch.Quote     `json:"quote,omitempty"`
	Reactions []watch.Reaction `json:"reactions,omitempty"`
	Fetch     *gm.Media        `json:"fetch,omitempty"` // its file, still to be fetched
	GaveUp    string           `json:"gave_up,omitempty"`
}

func (d Detail) empty() bool {
	return !d.RCS && d.Quote == nil && len(d.Reactions) == 0 && d.Fetch == nil && d.GaveUp == ""
}

// Details is one chat's details file, by message id.
type Details map[string]Detail

func detailsPath(root, chat string) string {
	return meta(root, "details", url.PathEscape(chat)+".json")
}

// ReadDetails is a chat's details, empty without a file.
func ReadDetails(root, chat string) (Details, error) {
	d := Details{}
	err := fsutil.ReadJSON(detailsPath(root, chat), &d)
	return d, err
}

// Fill adds what d says of the messages to them.
func (d Details) Fill(msgs ...*watch.Message) {
	for _, m := range msgs {
		if x, ok := d[m.ID]; ok && m.Kind != "delete" {
			m.Quote, m.Reactions = x.Quote, x.Reactions
		}
	}
}

// Messages is a page of a saved chat, as `messages` prints it.
func Messages(ar *archive.Archive, chat string, before int64, limit int) ([]watch.Message, error) {
	msgs, err := chatfile.PageFast(ar, chat, before, limit)
	if err != nil {
		return nil, err
	}
	d, err := ReadDetails(ar.Root(), chat)
	if err != nil {
		return nil, err
	}
	for i := range msgs {
		d.Fill(&msgs[i])
	}
	return msgs, nil
}

// details keeps the details files of the running sync.
type details struct {
	root  string
	mu    sync.Mutex
	chats map[string]Details
}

// loadDetails reads every chat's, so one that can't be read stops the start
// instead of being written over.
func loadDetails(root string) (*details, error) {
	d := &details{root: root, chats: map[string]Details{}}
	files, err := os.ReadDir(meta(root, "details"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, f := range files {
		name, ok := strings.CutSuffix(f.Name(), ".json")
		chat, err := url.PathUnescape(name)
		if !ok || err != nil {
			continue // not a chat's
		}
		if d.chats[chat], err = ReadDetails(root, chat); err != nil {
			return nil, err
		}
	}
	return d, nil
}

func (d *details) of(chat string) Details {
	if d.chats[chat] == nil {
		d.chats[chat] = Details{}
	}
	return d.chats[chat]
}

func (d *details) get(chat, id string) Detail {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.of(chat)[id]
}

// set changes one message's detail and writes the chat's file if that made
// a difference and hold is false; it reports whether it did.
func (d *details) set(chat, id string, hold bool, edit func(*Detail)) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	of := d.of(chat)
	was := of[id]
	x := was
	edit(&x)
	if same(was, x) {
		return false, nil
	}
	if x.empty() {
		delete(of, id)
	} else {
		of[id] = x
	}
	if hold {
		return true, nil
	}
	return true, d.writeLocked(chat)
}

func same(a, b Detail) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

func (d *details) write(chat string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.writeLocked(chat)
}

func (d *details) writeLocked(chat string) error {
	path := detailsPath(d.root, chat)
	if len(d.of(chat)) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	b, err := json.Marshal(d.of(chat))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return fsutil.WriteFile(path, "", 0o600, b)
}

func (d *details) drop(chat string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.chats[chat] = Details{}
	return d.writeLocked(chat)
}

// waiting is the messages of a chat whose file is still to be fetched.
func (d *details) waiting(chat string) []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []string
	for id, x := range d.of(chat) {
		if x.Fetch != nil {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

func sortedKeys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }

// Status is the bookkeeping folder/status.json, which a running sync writes for `<tool>
// doctor`.
type Status struct {
	PID          int       `json:"pid"`
	PIDNamespace string    `json:"pid_namespace,omitempty"`
	StartedAt    time.Time `json:"started_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	Connected    bool      `json:"connected"`
	Why          string    `json:"why,omitempty"` // when not connected
	LastSaved    time.Time `json:"last_saved,omitzero"`
	Unpaired     bool      `json:"unpaired,omitempty"`
	UnpairedAt   time.Time `json:"unpaired_at,omitzero"`
	NewMessages  int64     `json:"new_messages"`
	PendingMedia int       `json:"pending_media"`
	LostMedia    int       `json:"lost_media,omitempty"` // files the phone no longer gives
	CaughtUp     time.Time `json:"caught_up,omitzero"`   // when the chats were last compared with the phone's
	Behind       string    `json:"behind,omitempty"`     // why reading the phone's chats fails, though connected
	BehindSince  time.Time `json:"behind_since,omitzero"`
	Stopped      bool      `json:"stopped,omitempty"`
	Problems     []string  `json:"problems,omitempty"`
}

// ReadStatus returns the last status a sync wrote.
func ReadStatus(root string) (Status, error) {
	var s Status
	b, err := os.ReadFile(meta(root, "status.json"))
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(b, &s)
}

// ClearUnpaired forgets that the pairing ended: a new one is there.
func ClearUnpaired(root string) error {
	s, err := ReadStatus(root)
	if err != nil || !s.Unpaired {
		return nil
	}
	s.Unpaired, s.UnpairedAt = false, time.Time{}
	return s.write(root)
}

func (s Status) write(root string) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFile(meta(root, "status.json"), "", 0o600, b)
}
