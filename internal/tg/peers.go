package tg

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

// ErrPeerNotFound is a target Resolve could not find, or a peer whose access
// hash was never seen, so Telegram would not accept a request for it.
var ErrPeerNotFound = errors.New("peer not found")

// AmbiguousPeerError is a title or name that several known peers have.
type AmbiguousPeerError struct {
	Target  string
	Matches []Peer
}

func (e *AmbiguousPeerError) Error() string {
	names := make([]string, 0, len(e.Matches))
	for _, p := range e.Matches {
		names = append(names, p.PeerID.String())
	}
	return fmt.Sprintf("%q matches %d chats (%s): use one of these ids", e.Target, len(e.Matches), strings.Join(names, ", "))
}

// peerStore keeps every peer seen in peers.json. Telegram only accepts a
// request about a user or channel together with the access hash it handed
// out for that peer, so without this file nothing could be addressed after
// a restart until it happened to show up again.
//
// It is one JSON file rewritten atomically when something changed: the set
// is small (the account's chats and the people in them), changes are rare
// once the dialogs were listed, and it needs no dependency.
type peerStore struct {
	path string
	logf func(string, ...any)

	mu    sync.Mutex
	peers map[PeerID]Peer
}

type peerFile struct {
	Version int    `json:"version"`
	Peers   []Peer `json:"peers"`
}

const peerFileVersion = 1

// openPeerStore loads the file. One that cannot be decoded is set aside and
// the store starts empty: peers come back as dialogs and messages are seen
// again, and the session is not touched.
func openPeerStore(dir string, logf func(string, ...any)) (*peerStore, error) {
	s := &peerStore{path: filepath.Join(dir, peersFile), logf: logf, peers: map[PeerID]Peer{}}
	raw, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read peers: %w", err)
	}
	var f peerFile
	if err := json.Unmarshal(raw, &f); err != nil || f.Version != peerFileVersion {
		aside, rerr := setAside(s.path)
		if rerr != nil {
			return nil, fmt.Errorf("peers file is unreadable and could not be set aside: %w", rerr)
		}
		logf("telegram: peers file was unreadable, set aside as %s; starting empty", aside)
		return s, nil
	}
	for _, p := range f.Peers {
		if !p.IsZero() {
			s.peers[p.PeerID] = p
		}
	}
	return s, nil
}

func (s *peerStore) get(id PeerID) (Peer, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.peers[id]
	return p, ok
}

func (s *peerStore) all() []Peer {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sortedLocked()
}

func (s *peerStore) sortedLocked() []Peer {
	out := make([]Peer, 0, len(s.peers))
	for _, p := range s.peers {
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b Peer) int {
		return cmp.Or(cmp.Compare(a.Type, b.Type), cmp.Compare(a.ID, b.ID))
	})
	return out
}

func (s *peerStore) saveLocked() error {
	return writeJSON(s.path, peerFile{Version: peerFileVersion, Peers: s.sortedLocked()})
}

// merge combines a record just seen with the one kept. A "min" record is a
// reduced one Telegram sends inside some messages: its access hash cannot
// address the peer and its phone is absent, so it never replaces those of a
// full record.
func merge(old Peer, seen Peer) Peer {
	out := seen
	usable := old.AccessHash != 0 && !old.Min
	if (seen.Min || seen.AccessHash == 0) && usable {
		out.AccessHash, out.Min = old.AccessHash, false
	}
	if out.Phone == "" {
		out.Phone = old.Phone
	}
	if seen.Min {
		// A min record leaves fields out rather than clearing them.
		if out.Username == "" {
			out.Username, out.Public = old.Username, old.Public
		}
		if out.FirstName == "" && out.LastName == "" {
			out.FirstName, out.LastName = old.FirstName, old.LastName
		}
		if out.Title == "" {
			out.Title = old.Title
		}
		// Nor does it say whether the user is a contact, or whether the
		// account is in the group.
		out.Contact, out.Left = old.Contact, old.Left
	}
	if out.Kind == "" {
		out.Kind = old.Kind
	}
	return out
}

// upsert records the peers and returns those whose name, title or username
// changed from a record already kept, or that the account left.
func (s *peerStore) upsert(seen []Peer) ([]PeerChanged, error) {
	if len(seen) == 0 {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var (
		changes []PeerChanged
		dirty   bool
	)
	for _, p := range seen {
		if p.IsZero() {
			continue
		}
		old, known := s.peers[p.PeerID]
		if known {
			p = merge(old, p)
		}
		if known && old == p {
			continue
		}
		s.peers[p.PeerID] = p
		dirty = true
		// A record with no kind only ever held an access hash (written by
		// the update manager before the full record arrived): its empty
		// name is not a previous name.
		renamed := old.Kind != "" && (old.Name() != p.Name() || old.Username != p.Username)
		if known && (renamed || p.Left && !old.Left) {
			changes = append(changes, PeerChanged{Peer: p})
		}
	}
	if !dirty {
		return nil, nil
	}
	return changes, s.saveLocked()
}

// setHash records an access hash learned by the update manager.
func (s *peerStore) setHash(id PeerID, hash int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.peers[id]
	if ok && p.AccessHash == hash && !p.Min {
		return nil
	}
	p.PeerID, p.AccessHash, p.Min = id, hash, false
	s.peers[id] = p
	return s.saveLocked()
}

func (s *peerStore) hash(id PeerID) (int64, bool) {
	p, ok := s.get(id)
	if !ok || p.Min || p.AccessHash == 0 {
		return 0, false
	}
	return p.AccessHash, true
}

// find returns the peers match accepts.
func (s *peerStore) find(match func(Peer) bool) []Peer {
	var out []Peer
	for _, p := range s.all() {
		if match(p) {
			out = append(out, p)
		}
	}
	return out
}

// peerHasher lets gotd's update manager use the peer store for the access
// hashes it needs to ask for a channel's missed updates. With it a channel
// known only from the dialog list is tracked without an extra request, and
// hashes are not kept in two files. The manager's userID argument is this
// account: the directory holds one account.
type peerHasher struct{ s *peerStore }

func (h peerHasher) SetChannelAccessHash(_ context.Context, _, channelID, accessHash int64) error {
	return h.s.setHash(PeerID{Type: PeerChannel, ID: channelID}, accessHash)
}

func (h peerHasher) GetChannelAccessHash(_ context.Context, _, channelID int64) (int64, bool, error) {
	hash, ok := h.s.hash(PeerID{Type: PeerChannel, ID: channelID})
	return hash, ok, nil
}

func (h peerHasher) SetUserAccessHash(_ context.Context, _, targetUserID, accessHash int64) error {
	return h.s.setHash(PeerID{Type: PeerUser, ID: targetUserID}, accessHash)
}

func (h peerHasher) GetUserAccessHash(_ context.Context, _, targetUserID int64) (int64, bool, error) {
	hash, ok := h.s.hash(PeerID{Type: PeerUser, ID: targetUserID})
	return hash, ok, nil
}

// Peer returns what is known about a peer.
func (c *Client) Peer(id PeerID) (Peer, bool) { return c.peers.get(id) }

// remember records the users and chats of a response and returns them.
func (c *Client) remember(users []tg.UserClass, chats []tg.ChatClass) ([]Peer, []PeerChanged) {
	peers := convertPeers(users, chats)
	changes, err := c.peers.upsert(peers)
	if err != nil {
		// The peers are still known in memory for this run.
		c.opts.Logf("telegram: save peers: %v", err)
	}
	return peers, changes
}

// inputPeer is how a request names a peer.
func (c *Client) inputPeer(id PeerID) (tg.InputPeerClass, error) {
	switch id.Type {
	case PeerChat:
		return &tg.InputPeerChat{ChatID: id.ID}, nil
	case PeerUser:
		if hash, ok := c.peers.hash(id); ok {
			return &tg.InputPeerUser{UserID: id.ID, AccessHash: hash}, nil
		}
		if self, ok := c.Self(); ok && self.ID == id.ID {
			return &tg.InputPeerSelf{}, nil
		}
	case PeerChannel:
		if hash, ok := c.peers.hash(id); ok {
			return &tg.InputPeerChannel{ChannelID: id.ID, AccessHash: hash}, nil
		}
	}
	return nil, fmt.Errorf("%s: %w (no access hash seen yet; list the dialogs first)", id, ErrPeerNotFound)
}

var (
	usernameRE = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{3,31}$`)
	linkRE     = regexp.MustCompile(`^(?:https?://)?(?:t\.me|telegram\.me)/([A-Za-z][A-Za-z0-9_]{3,31})/?$`)
	phoneRE    = regexp.MustCompile(`^\+?[0-9]{7,15}$`)
)

// Resolve finds the peer a person typed: "me", an id as PeerID.String
// prints it ("user:123"), an @username or t.me link, a phone number, or the
// exact title of a chat or full name of a user. Known peers are answered
// from the peer store; a username or phone number not seen before is asked
// from Telegram when connected. Several chats with the same title give
// *AmbiguousPeerError.
func (c *Client) Resolve(ctx context.Context, target string) (Peer, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return Peer{}, fmt.Errorf("empty target: %w", ErrPeerNotFound)
	}
	notFound := fmt.Errorf("%q: %w", target, ErrPeerNotFound)

	if low := strings.ToLower(target); low == "me" || low == "self" {
		self, ok := c.Self()
		if !ok {
			return Peer{}, ErrNotAuthed
		}
		id := PeerID{Type: PeerUser, ID: self.ID}
		if p, ok := c.peers.get(id); ok {
			return p, nil
		}
		return Peer{
			PeerID: id, Kind: KindUser, FirstName: self.FirstName, LastName: self.LastName,
			Username: self.Username, Phone: self.Phone,
		}, nil
	}
	if id, ok := ParsePeerID(target); ok {
		if p, ok := c.peers.get(id); ok {
			return p, nil
		}
		return Peer{}, notFound
	}
	if m := linkRE.FindStringSubmatch(target); m != nil {
		return c.resolveUsername(ctx, m[1], notFound)
	}
	if name, ok := strings.CutPrefix(target, "@"); ok {
		return c.resolveUsername(ctx, name, notFound)
	}
	if digits := strings.NewReplacer(" ", "", "-", "", "(", "", ")", "").Replace(target); phoneRE.MatchString(digits) {
		return c.resolvePhone(ctx, strings.TrimPrefix(digits, "+"), notFound)
	}

	// A title is matched exactly; case is only ignored when nothing
	// matches as typed, so "Family" and "family" stay two chats.
	matches := c.peers.find(func(p Peer) bool { return p.Name() == target })
	if len(matches) == 0 {
		matches = c.peers.find(func(p Peer) bool { return p.Name() != "" && strings.EqualFold(p.Name(), target) })
	}
	switch {
	case len(matches) == 1:
		return matches[0], nil
	case len(matches) > 1:
		return Peer{}, &AmbiguousPeerError{Target: target, Matches: matches}
	}
	if usernameRE.MatchString(target) {
		return c.resolveUsername(ctx, target, notFound)
	}
	return Peer{}, notFound
}

func (c *Client) resolveUsername(ctx context.Context, name string, notFound error) (Peer, error) {
	if name == "" {
		return Peer{}, notFound
	}
	if m := c.peers.find(func(p Peer) bool { return p.Username != "" && strings.EqualFold(p.Username, name) }); len(m) > 0 {
		return m[0], nil
	}
	api, err := c.api()
	if err != nil {
		return Peer{}, notFound
	}
	res, err := api.ContactsResolveUsername(ctx, &tg.ContactsResolveUsernameRequest{Username: name})
	return c.resolved(res, err, notFound)
}

func (c *Client) resolvePhone(ctx context.Context, digits string, notFound error) (Peer, error) {
	if m := c.peers.find(func(p Peer) bool { return p.Phone != "" && p.Phone == digits }); len(m) > 0 {
		return m[0], nil
	}
	api, err := c.api()
	if err != nil {
		return Peer{}, notFound
	}
	res, err := api.ContactsResolvePhone(ctx, digits)
	return c.resolved(res, err, notFound)
}

func (c *Client) resolved(res *tg.ContactsResolvedPeer, err error, notFound error) (Peer, error) {
	if tgerr.Is(err, "USERNAME_NOT_OCCUPIED", "USERNAME_INVALID", "PHONE_NOT_OCCUPIED") {
		return Peer{}, notFound
	}
	if err != nil {
		return Peer{}, err
	}
	c.remember(res.Users, res.Chats)
	if p, ok := c.peers.get(convertPeerID(res.Peer)); ok {
		return p, nil
	}
	return Peer{}, notFound
}
