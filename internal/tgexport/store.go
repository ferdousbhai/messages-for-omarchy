// Package tgexport keeps one Telegram account's chats as plain folders, each
// shaped like Telegram Desktop's own "Export chat history" in JSON:
//
//	<root>/<chat folder>/result.json
//	<root>/<chat folder>/_chat.txt
//	<root>/<chat folder>/photos/ video_files/ voice_messages/ ...
//	<root>/.tgcli/    bookkeeping: chats.json, index/, journal/, tmp/
//
// result.json is byte-compatible with what Telegram Desktop writes for a
// single chat: same keys, order, indentation and escaping. The folders are
// the data; .tgcli only makes them fast to use and can be rebuilt from them.
// The package knows nothing of the network: whoever talks to Telegram hands
// it messages.
//
// # What cannot match a real export
//
// Three things in an export depend on what only Telegram Desktop has, so
// the caller decides them and this package only gives them their shape: the
// running number in a made-up file name ("photo_12@..."), which counts the
// media of one export run; the extension of such a name, which comes from
// Qt's table of file types; and the spacing of "phone_number" in a shared
// contact, which comes from Telegram's table of phone formats.
//
// # Concurrency
//
// A Store and its Chats are safe to use from many goroutines: each chat has
// one lock, so writes to a chat queue up and writes to different chats run
// side by side. Readers never see a half-made change: a loop over a chat's
// Messages sees the chat as it was when the loop began, and may write to it.
// What the caller must keep to: only one process has a store open for
// writing; others open it ReadOnly (a lock file of the caller's own decides
// who). A ReadOnly store follows the writer's changes, and can find a file
// mid-append: it returns the error, and the next try reads it whole.
package tgexport

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
)

const (
	// ResultFile is the name of a chat's messages file, as in an export.
	ResultFile = "result.json"
	// MirrorFile is the human-readable plain-text mirror kept beside result.json.
	MirrorFile = "_chat.txt"

	metaDir    = ".tgcli"
	chatsFile  = "chats.json"
	indexDir   = "index"
	journalDir = "journal"
	tmpDir     = "tmp"
)

// The values of a chat's "type".
const (
	ChatPersonal          = "personal_chat"
	ChatBot               = "bot_chat"
	ChatSavedMessages     = "saved_messages"
	ChatReplies           = "replies"
	ChatVerificationCodes = "verification_codes"
	ChatPrivateGroup      = "private_group"
	ChatPrivateSupergroup = "private_supergroup"
	ChatPublicSupergroup  = "public_supergroup"
	ChatPrivateChannel    = "private_channel"
	ChatPublicChannel     = "public_channel"
)

var (
	ErrReadOnly = errors.New("the Telegram folder is opened read-only")
	ErrNotFound = errors.New("no such message")
	// ErrChatGone is what a chat that was deleted (DeleteChat) answers to
	// whoever still holds it.
	ErrChatGone = errors.New("the chat was deleted")
)

// PeerID names a chat the way the export names senders: "user123" (a person,
// a bot, Saved Messages), "chat123" (a basic group) or "channel123" (a
// supergroup or channel). The number is the bare id, the chat's "id".
type PeerID string

func UserPeer(id int64) PeerID    { return PeerID("user" + strconv.FormatInt(id, 10)) }
func GroupPeer(id int64) PeerID   { return PeerID("chat" + strconv.FormatInt(id, 10)) }
func ChannelPeer(id int64) PeerID { return PeerID("channel" + strconv.FormatInt(id, 10)) }

// split is the peer's kind ("user", "chat", "channel") and bare id.
func (p PeerID) split() (kind string, id int64, ok bool) {
	for _, kind := range []string{"user", "chat", "channel"} {
		if rest, found := strings.CutPrefix(string(p), kind); found {
			id, err := strconv.ParseInt(rest, 10, 64)
			return kind, id, err == nil && id > 0
		}
	}
	return "", 0, false
}

// OwnSequence reports whether the chat numbers its messages itself, as
// supergroups and channels do. All other chats of an account share one
// sequence, and Telegram's delete updates for them carry message ids only:
// see Store.FindMessage.
func (p PeerID) OwnSequence() bool { return strings.HasPrefix(string(p), "channel") }

// peerKind is the kind of peer a chat type belongs to; "" if the type is
// none this package knows.
func peerKind(chatType string) string {
	switch chatType {
	case ChatPersonal, ChatBot, ChatSavedMessages, ChatReplies, ChatVerificationCodes:
		return "user"
	case ChatPrivateGroup:
		return "chat"
	case ChatPrivateSupergroup, ChatPublicSupergroup, ChatPrivateChannel, ChatPublicChannel:
		return "channel"
	}
	return ""
}

type Options struct {
	Root string
	// Location is the zone "date" is written in. The export has local time
	// without a zone; pass time.Local unless testing.
	Location *time.Location
	// ReadOnly never writes, not even repairs or the index: for commands
	// that run next to the process that owns the folders.
	ReadOnly bool
	Logf     func(format string, args ...any)
}

// ChatInfo is a chat's record in .tgcli/chats.json: what finds its folder
// again by id, whatever either is renamed to.
type ChatInfo struct {
	Peer   PeerID `json:"-"`
	Folder string `json:"folder"`
	Name   string `json:"name"`
	Type   string `json:"type"`
}

// Store is one account's folder of chats.
type Store struct {
	opts  Options
	mu    sync.Mutex // guards meta, chats and unreadable; taken after a chat's lock, never before
	meta  map[PeerID]*ChatInfo
	chats map[PeerID]*Chat
	// unreadable are the chats whose result.json could not be read when
	// they were last asked for, and why.
	unreadable map[PeerID]string

	// crashAppend, in tests, stands in for the write of an append and can
	// stop it part way, as a power cut would.
	crashAppend func(f *os.File, data []byte, off int64) error
}

// Open opens the store at Root, creating it if needed. It finishes folder
// renames a crash interrupted and takes in chat folders it has no record of
// (the bookkeeping was lost, or a real export was copied in).
func Open(opts Options) (*Store, error) {
	if strings.TrimSpace(opts.Root) == "" {
		return nil, errors.New("the Telegram folder's path is required")
	}
	if opts.Location == nil {
		opts.Location = time.Local
	}
	if opts.Logf == nil {
		opts.Logf = func(string, ...any) {}
	}
	s := &Store{opts: opts, meta: map[PeerID]*ChatInfo{}, chats: map[PeerID]*Chat{}}
	if !opts.ReadOnly {
		// Temp files left by a crash are removed; nothing else writes here
		// while this process owns the store.
		if err := os.RemoveAll(s.metaPath(tmpDir)); err != nil {
			return nil, err
		}
		for _, d := range []string{indexDir, journalDir, tmpDir} {
			if err := os.MkdirAll(s.metaPath(d), 0o700); err != nil {
				return nil, err
			}
		}
	}
	data, err := os.ReadFile(s.metaPath(chatsFile))
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		if err := json.Unmarshal(data, &s.meta); err != nil {
			return nil, fmt.Errorf("%s: %w", chatsFile, err)
		}
	}
	for peer, info := range s.meta {
		info.Peer = peer
	}
	return s, s.adoptFolders()
}

func (s *Store) Root() string              { return s.opts.Root }
func (s *Store) Location() *time.Location  { return s.opts.Location }
func (s *Store) path(folder string) string { return filepath.Join(s.opts.Root, folder) }
func (s *Store) metaPath(p ...string) string {
	return filepath.Join(append([]string{s.opts.Root, metaDir}, p...)...)
}
func (s *Store) indexPath(peer PeerID) string { return s.metaPath(indexDir, string(peer)+".tsv") }

func (s *Store) writeFile(path string, fill func(w *bufio.Writer) error) error {
	return fsutil.WriteAtomic(path, s.metaPath(tmpDir), 0o600, fill)
}

func (s *Store) saveMetaLocked() error {
	data, err := json.MarshalIndent(s.meta, "", "  ")
	if err != nil {
		return err
	}
	return s.writeFile(s.metaPath(chatsFile), func(w *bufio.Writer) error {
		_, err := w.Write(append(data, '\n'))
		return err
	})
}

// adoptFolders records chat folders that have no record: any folder of Root
// holding a result.json whose header names a chat not yet known.
func (s *Store) adoptFolders() error {
	entries, err := os.ReadDir(s.opts.Root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	known := map[string]bool{}
	for _, info := range s.meta {
		known[info.Folder] = true
	}
	changed := false
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || known[e.Name()] {
			continue
		}
		hdr, err := readHeader(filepath.Join(s.path(e.Name()), ResultFile))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		kind := peerKind(hdr.Type)
		if err != nil || kind == "" || hdr.ID <= 0 {
			s.opts.Logf("folder %q is not taken in: its %s names no chat this tool knows (%v)", e.Name(), ResultFile, err)
			continue
		}
		peer := PeerID(kind + strconv.FormatInt(hdr.ID, 10))
		if other, ok := s.meta[peer]; ok {
			s.opts.Logf("folder %q is not taken in: %q already holds chat %s", e.Name(), other.Folder, peer)
			continue
		}
		s.meta[peer] = &ChatInfo{Peer: peer, Folder: e.Name(), Name: hdr.Name, Type: hdr.Type}
		changed = true
	}
	if changed && !s.opts.ReadOnly {
		return s.saveMetaLocked()
	}
	return nil
}

// readHeader reads the chat's name, type and id from the start of a
// result.json, however long the file is.
func readHeader(path string) (Header, error) {
	f, err := os.Open(path)
	if err != nil {
		return Header{}, err
	}
	defer f.Close()
	end, err := newScanner(f, 0, 4096).header()
	if err != nil {
		return Header{}, err
	}
	head := make([]byte, end)
	if _, err := f.ReadAt(head, 0); err != nil {
		return Header{}, err
	}
	return parseHead(head)
}

// Chats lists the known chats sorted by folder name.
func (s *Store) Chats() []ChatInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ChatInfo, 0, len(s.meta))
	for _, info := range s.meta {
		out = append(out, *info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Folder < out[j].Folder })
	return out
}

func (s *Store) Info(peer PeerID) (ChatInfo, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	info, ok := s.meta[peer]
	if !ok {
		return ChatInfo{}, false
	}
	return *info, true
}

// StatChat returns the directory and result.json file stamp of peer without
// opening result.json or loading its index.
func (s *Store) StatChat(peer PeerID) (dir string, stamp FileStamp, ok bool, err error) {
	s.mu.Lock()
	info, ok := s.meta[peer]
	if !ok {
		s.mu.Unlock()
		return "", FileStamp{}, false, nil
	}
	dir = s.path(info.Folder)
	s.mu.Unlock()
	fi, serr := os.Stat(filepath.Join(dir, ResultFile))
	stamp, err = stampOf(fi, serr)
	return dir, stamp, true, err
}

// Chat returns an existing chat.
func (s *Store) Chat(peer PeerID) (*Chat, error) {
	s.mu.Lock()
	c, err := s.chatLocked(peer)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c, c.load()
}

// chatLocked returns the chat's single Chat value, creating it unloaded. It
// is loaded under its own lock after s.mu is released, so the lock order
// stays chat before store everywhere.
func (s *Store) chatLocked(peer PeerID) (*Chat, error) {
	if c, ok := s.chats[peer]; ok {
		return c, nil
	}
	info, ok := s.meta[peer]
	if !ok {
		return nil, fmt.Errorf("unknown chat %s", peer)
	}
	c := &Chat{s: s, info: info}
	s.chats[peer] = c
	return c, nil
}

// EnsureChat returns the chat, creating its folder and an empty result.json
// on first use. chatType is one of the Chat* values; name is the chat's
// display name, which names the folder too (for Saved Messages, whose header
// has no name, it only names the folder). suffix tells the folder apart when
// another chat already uses the name ("Ada Park (ada_p)"); without one, or
// if that is taken too, a number does.
func (s *Store) EnsureChat(peer PeerID, chatType, name, suffix string) (*Chat, bool, error) {
	kind, _, ok := peer.split()
	if !ok {
		return nil, false, fmt.Errorf("%q is not a chat id like user123, chat123 or channel123", peer)
	}
	if want := peerKind(chatType); want != "" && want != kind {
		return nil, false, fmt.Errorf("chat %s cannot be a %s", peer, chatType)
	}
	s.mu.Lock()
	_, existed := s.meta[peer]
	if !existed {
		if s.opts.ReadOnly {
			s.mu.Unlock()
			return nil, false, ErrReadOnly
		}
		// Record first, then create the folder: a crash in between leaves a
		// record whose folder is made on first use, not an unclaimed folder
		// that pushes the chat to another name.
		folder := s.freeFolderLocked(name, suffix, peer)
		s.meta[peer] = &ChatInfo{Peer: peer, Folder: folder, Name: name, Type: chatType}
		if err := s.saveMetaLocked(); err != nil {
			delete(s.meta, peer)
			s.mu.Unlock()
			return nil, false, err
		}
	}
	c, err := s.chatLocked(peer)
	s.mu.Unlock()
	if err != nil {
		return nil, false, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c, !existed, c.load()
}

// DeleteChat removes a chat for good: its folder with everything in it,
// its record in chats.json, its index and its journal. A chat that is not
// known is gone already. Whoever still holds the chat gets ErrChatGone
// from it, and its folder is not made again; EnsureChat with the same id
// later makes a new one.
//
// The folder is first moved into the bookkeeping's tmp folder (which the
// next Open empties), then the record goes, then the moved folder: a crash
// in between leaves a record whose folder is gone, which the next write
// makes again, empty (nothing of the deleted messages), never a folder
// that is taken in again with them.
func (s *Store) DeleteChat(peer PeerID) error {
	if s.opts.ReadOnly {
		return ErrReadOnly
	}
	s.mu.Lock()
	if _, ok := s.meta[peer]; !ok {
		s.mu.Unlock()
		return nil
	}
	c, err := s.chatLocked(peer)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	// Chat before store, as everywhere: no write to the chat runs from
	// here on.
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gone {
		return nil
	}
	aside, err := os.MkdirTemp(s.metaPath(tmpDir), "deleted-")
	if err != nil {
		return err
	}
	moved := filepath.Join(aside, "chat")
	if err := os.Rename(c.dir(), moved); err != nil && !errors.Is(err, os.ErrNotExist) {
		os.Remove(aside)
		return err
	}
	s.mu.Lock()
	info := s.meta[peer]
	delete(s.meta, peer)
	if err := s.saveMetaLocked(); err != nil {
		s.meta[peer] = info
		s.mu.Unlock()
		if rerr := os.Rename(moved, c.dir()); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
			s.opts.Logf("%s: %v; its folder is in %s", info.Folder, rerr, moved)
		}
		os.Remove(aside)
		return err
	}
	delete(s.chats, peer)
	delete(s.unreadable, peer)
	s.mu.Unlock()
	c.gone, c.loaded = true, false
	c.idx, c.media, c.given, c.lastRaw, c.mtimeNS = nil, nil, nil, nil, 0
	for _, p := range []string{s.indexPath(peer), c.journalPath()} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			s.opts.Logf("%s: %v", info.Folder, err)
		}
	}
	if err := os.RemoveAll(aside); err != nil {
		s.opts.Logf("%s: %v (the next start removes it)", info.Folder, err)
	}
	return nil
}

// Short enough for a file system's 255-byte names, with a suffix.
const folderNameBytes = 180

// freeFolderLocked picks a folder name for name that no other chat or file
// uses.
func (s *Store) freeFolderLocked(name, suffix string, peer PeerID) string {
	base := truncateBytes(cleanFolderName(name), folderNameBytes)
	if base == "" { // nothing usable in a file name
		base = string(peer)
	}
	taken := func(f string) bool {
		for _, info := range s.meta {
			if strings.EqualFold(info.Folder, f) {
				return true
			}
		}
		return exists(s.path(f))
	}
	if !taken(base) {
		return base
	}
	if suffix = cleanFolderName(suffix); suffix != "" {
		if f := fmt.Sprintf("%s (%s)", base, suffix); !taken(f) {
			return f
		}
	}
	for i := 2; ; i++ {
		if f := fmt.Sprintf("%s (%d)", base, i); !taken(f) {
			return f
		}
	}
}

// cleanFolderName makes a display name safe as a folder name: one line, no
// path separators, no invisible direction marks, not hidden.
func cleanFolderName(name string) string {
	name = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		switch {
		case r == '/' || r == '\\' || r == 0:
			return '_'
		case r == 0x200e || r == 0x200f || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069):
			return -1
		case r < 0x20:
			return ' '
		}
		return r
	}, name)), " ")
	return strings.TrimLeft(name, ".")
}

// truncateBytes cuts s to at most max bytes, at a character boundary.
func truncateBytes(s string, max int) string {
	if len(s) <= max {
		return s
	}
	s = s[:max]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return strings.TrimSpace(s)
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// FindMessage answers which chat holds message id among the chats that
// share the account's one sequence of ids (people, bots, basic groups):
// what a delete update without a chat needs. Supergroups and channels are
// not looked at; their updates name them. The first call reads every such
// chat's index (not its messages); later calls search memory.
//
// A chat that cannot be read is passed over, and listed by Problems: one
// damaged file must not stop every delete of the account.
func (s *Store) FindMessage(id int64) (PeerID, bool) {
	for _, info := range s.Chats() {
		if info.Peer.OwnSequence() {
			continue
		}
		c, err := s.Chat(info.Peer)
		s.mu.Lock()
		if _, was := s.unreadable[info.Peer]; err != nil && !was {
			s.opts.Logf("%s cannot be read and is passed over: %v", info.Folder, err)
		}
		if err != nil {
			if s.unreadable == nil {
				s.unreadable = map[PeerID]string{}
			}
			s.unreadable[info.Peer] = fmt.Sprintf("%s cannot be read: %v", info.Folder, err)
		} else {
			delete(s.unreadable, info.Peer)
		}
		s.mu.Unlock()
		if err == nil && c.Has(id) {
			return info.Peer, true
		}
	}
	return "", false
}

// Problems lists the chats found unreadable, sorted.
func (s *Store) Problems() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.unreadable))
	for _, p := range s.unreadable {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}
