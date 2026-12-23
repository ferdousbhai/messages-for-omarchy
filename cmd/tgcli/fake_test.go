package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/delegate"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
)

// The commands are tested against a made-up Telegram: nothing here opens a
// connection, and every path is under the test's temp directory. The names
// are fictional.

// testHash stands in for the app key's hash. No output may ever hold it.
const testHash = "5ec2e7c0ffee5ec2e7c0ffee5ec2e7aa"

const adaID, samID, noorID, patID = 101, 102, 103, 104

var (
	adaPeer  = tg.PeerID{Type: tg.PeerUser, ID: adaID}
	samPeer  = tg.PeerID{Type: tg.PeerUser, ID: samID}
	noorPeer = tg.PeerID{Type: tg.PeerUser, ID: noorID}
	patPeer  = tg.PeerID{Type: tg.PeerUser, ID: patID} // not a contact
	lantern  = tg.PeerID{Type: tg.PeerChat, ID: 202}   // a group the account is added to
	crewPeer = tg.PeerID{Type: tg.PeerChat, ID: 201}
	crew2    = tg.PeerID{Type: tg.PeerChannel, ID: 301} // a private supergroup with the same title
	gazette  = tg.PeerID{Type: tg.PeerChannel, ID: 302} // a broadcast channel
)

// world is the made-up Telegram: one account's side of it.
type world struct {
	mu           sync.Mutex
	self         tg.Self
	password     string // two-step verification, if any
	code         string // the login code sent for a phone login
	peers        map[tg.PeerID]tg.Peer
	dialogs      []tg.Dialog
	history      map[tg.PeerID][]tg.Message
	files        map[int64][]byte
	nextID       int
	events       chan tg.Event
	runErr       error // what connecting fails with
	ended        bool  // the session was terminated from another device
	logouts      int
	slow         time.Duration // how long a download takes
	stuck        chan struct{} // a connection that does not end until this is closed
	shown        []string      // login codes shown as QR codes
	read         []string      // the chats marked read, and up to which message
	blocked      []tg.PeerID
	archived     []string
	identity     []tg.Options
	drafts       map[tg.PeerID]string // each chat's draft on Telegram
	draftReplies map[tg.PeerID]int    // each chat's draft reply_to on Telegram
	reading      int                  // chat list reads under way
	held         chan struct{}        // while set, a chat list read waits for it (holdList)
	drafted      []string             // every draft saved or taken away, in order
	noDrafts     error                // what saving a draft, and asking for one, fails with
	noHistory    error                // what asking for a page of history fails with
	deleted      []tg.PeerID          // the chats deleted, in order
	reported     []tg.PeerID          // the chats reported as spam
	refuse       bool                 // Telegram takes no report
	editErr      error                // what editing fails with, when set
	edited       []string             // "peer:id=text" edited, in order
	reactErr     error                // what reacting fails with, when set
	reacted      []string             // "peer:id=emoji" reacted ("" taken away), in order
}

func newWorld(self tg.Self) *world {
	w := &world{
		self: self, peers: map[tg.PeerID]tg.Peer{}, history: map[tg.PeerID][]tg.Message{},
		files: map[int64][]byte{}, nextID: 1000, events: make(chan tg.Event, 64), drafts: map[tg.PeerID]string{},
		draftReplies: map[tg.PeerID]int{},
	}
	for _, p := range []tg.Peer{
		{PeerID: tg.PeerID{Type: tg.PeerUser, ID: self.ID}, Kind: tg.KindUser, FirstName: self.FirstName, LastName: self.LastName, Phone: self.Phone},
		{PeerID: samPeer, Kind: tg.KindUser, FirstName: "Sam", LastName: "Lee", Username: "samlee", Phone: "15550102", Contact: true},
		{PeerID: noorPeer, Kind: tg.KindUser, FirstName: "Noor", LastName: "Haddad", Contact: true},
		{PeerID: patPeer, Kind: tg.KindUser, FirstName: "Pat", LastName: "Okafor"},
		{PeerID: lantern, Kind: tg.KindGroup, Title: "Lantern Walk"},
		{PeerID: crewPeer, Kind: tg.KindGroup, Title: "Dock Crew"},
		{PeerID: crew2, Kind: tg.KindSupergroup, Title: "Dock Crew"},
		{PeerID: gazette, Kind: tg.KindChannel, Title: "Tide Gazette", Username: "tidegazette", Public: true},
	} {
		w.peers[p.PeerID] = p
	}
	return w
}

// say adds a message to a chat's history and its chat to the chat list.
func (w *world) say(peer, from tg.PeerID, id int, body string) tg.Message {
	w.mu.Lock()
	defer w.mu.Unlock()
	m := tg.Message{
		ID: id, Peer: peer, From: from, Out: from.ID == w.self.ID,
		Date: time.Date(2025, 3, 1, 9, id%60, 0, 0, time.UTC).Add(time.Duration(id/60) * time.Hour), Text: body,
	}
	w.history[peer] = append(w.history[peer], m)
	// The chat list carries each chat's newest message, as Telegram's does:
	// a chat it shows first is decided by it (the Screener).
	i := slices.IndexFunc(w.dialogs, func(d tg.Dialog) bool { return d.Peer.PeerID == peer })
	if i < 0 {
		w.dialogs = append(w.dialogs, tg.Dialog{Peer: w.peers[peer]})
		i = len(w.dialogs) - 1
	}
	d := &w.dialogs[i]
	if id >= d.TopMessage {
		last := m
		d.TopMessage, d.Last = id, &last
	}
	return m
}

// arrived is a message delivered as it came: the chat list counts it unread
// until the chat is read, as Telegram's does. What was said before (the
// history a test begins with) is read.
func (w *world) arrived(ev tg.Event) {
	m, ok := ev.(tg.NewMessage)
	if !ok || m.Message.Out {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for i := range w.dialogs {
		if d := &w.dialogs[i]; d.Peer.PeerID == m.Message.Peer && m.Message.ID > d.ReadInboxMaxID {
			d.UnreadCount++
		}
	}
}

// fakeClient is one directory's connection to a world.
type fakeClient struct {
	w   *world
	dir string
	mu  sync.Mutex
	up  bool
}

// telegram is the worlds a test's clients connect to: the one being linked
// (pending) and the linked ones, by user id.
type telegram struct {
	mu      sync.Mutex
	linking *world
	worlds  map[int64]*world
	// connecting runs once, as the next client is made: what happens after
	// a command read its files and before it reaches Telegram.
	connecting func()
}

func (tgm *telegram) client(opts tg.Options) (client, error) {
	tgm.mu.Lock()
	defer tgm.mu.Unlock()
	if f := tgm.connecting; f != nil {
		tgm.connecting = nil
		f()
	}
	w := tgm.linking
	if self, ok := tg.SignedIn(opts.Dir); ok {
		w = tgm.worlds[self.ID]
	}
	if w == nil {
		return nil, errors.New("the test has no Telegram account for " + opts.Dir)
	}
	w.mu.Lock()
	w.identity = append(w.identity, opts)
	w.mu.Unlock()
	return &fakeClient{w: w, dir: opts.Dir}, nil
}

func (c *fakeClient) accountFile() string { return filepath.Join(c.dir, "account.json") }

// signIn writes what tg keeps of a signed-in account.
func (c *fakeClient) signIn() error {
	data, _ := json.Marshal(c.w.self)
	if err := os.WriteFile(c.accountFile(), data, 0o600); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(c.dir, "session.json"), []byte(`{"made":"up"}`), 0o600)
}

func (c *fakeClient) Self() (tg.Self, bool) { return tg.SignedIn(c.dir) }
func (c *fakeClient) IsAuthed() bool        { _, ok := tg.SignedIn(c.dir); return ok }

func (c *fakeClient) IsConnected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.up
}

func (c *fakeClient) setConnected(on bool) {
	c.mu.Lock()
	c.up = on
	c.mu.Unlock()
}

func (c *fakeClient) Run(ctx context.Context, handler tg.Handler, fn func(ctx context.Context) error) error {
	if !c.IsAuthed() {
		return tg.ErrNotAuthed
	}
	c.w.mu.Lock()
	runErr, ended := c.w.runErr, c.w.ended
	c.w.mu.Unlock()
	if ended {
		os.Remove(c.accountFile())
		if handler != nil {
			_ = handler(ctx, tg.ConnectionState{State: tg.LoggedOut})
		}
		return tg.ErrLoggedOut
	}
	if runErr != nil {
		return runErr
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	c.setConnected(true)
	defer c.setConnected(false)
	var events chan tg.Event
	if handler != nil {
		events = c.w.events
		if err := handler(ctx, tg.ConnectionState{State: tg.Connected}); err != nil {
			return err
		}
	}
	done := make(chan error, 1)
	go func() { done <- fn(ctx) }()
	for {
		select {
		case err := <-done:
			c.w.mu.Lock()
			stuck := c.w.stuck
			c.w.mu.Unlock()
			if stuck != nil {
				<-stuck
			}
			return err
		case ev := <-events:
			c.w.arrived(ev)
			if err := handler(ctx, ev); err != nil {
				cancel()
				<-done
				return err
			}
		}
	}
}

func (c *fakeClient) LoginQR(ctx context.Context, l tg.QRLogin) error {
	if c.IsAuthed() {
		return nil
	}
	// The code is replaced once before the phone scans it.
	for _, token := range []string{"first", "second"} {
		url := "tg://login?token=" + token
		c.w.mu.Lock()
		c.w.shown = append(c.w.shown, url)
		c.w.mu.Unlock()
		if err := l.Show(ctx, tg.QRCode{URL: url, Expires: time.Now().Add(30 * time.Second)}); err != nil {
			return err
		}
	}
	if err := c.checkPassword(ctx, l.Password); err != nil {
		return err
	}
	return c.signIn()
}

func (c *fakeClient) LoginPhone(ctx context.Context, l tg.PhoneLogin) error {
	if c.IsAuthed() {
		return nil
	}
	phone, err := l.Phone(ctx)
	if err != nil {
		return err
	}
	if strings.NewReplacer("+", "", " ", "").Replace(phone) != c.w.self.Phone {
		return tg.ErrNoAccount
	}
	info := tg.CodeInfo{Via: "app", Length: 5}
	for {
		code, err := l.Code(ctx, info)
		if err != nil {
			return err
		}
		if code == c.w.code {
			break
		}
		if info.Wrong {
			return tg.ErrCodeInvalid
		}
		info.Wrong = true
	}
	if err := c.checkPassword(ctx, l.Password); err != nil {
		return err
	}
	return c.signIn()
}

func (c *fakeClient) checkPassword(ctx context.Context, ask tg.PasswordFunc) error {
	if c.w.password == "" {
		return nil
	}
	if ask == nil {
		return tg.ErrPasswordNeeded
	}
	for wrong := false; ; wrong = true {
		pw, err := ask(ctx, wrong)
		if err != nil {
			return err
		}
		if pw == c.w.password {
			return nil
		}
		if wrong {
			return tg.ErrPasswordInvalid
		}
	}
}

func (c *fakeClient) Logout(context.Context) error {
	if !c.IsAuthed() {
		return tg.ErrNotAuthed
	}
	c.w.mu.Lock()
	c.w.logouts++
	c.w.mu.Unlock()
	return os.Remove(c.accountFile())
}

func (c *fakeClient) Peer(id tg.PeerID) (tg.Peer, bool) {
	c.w.mu.Lock()
	defer c.w.mu.Unlock()
	p, ok := c.w.peers[id]
	return p, ok
}

func (c *fakeClient) Resolve(_ context.Context, target string) (tg.Peer, error) {
	c.w.mu.Lock()
	defer c.w.mu.Unlock()
	if !c.connected() {
		return tg.Peer{}, tg.ErrNotConnected
	}
	if id, ok := tg.ParsePeerID(target); ok {
		if p, ok := c.w.peers[id]; ok {
			return p, nil
		}
		return tg.Peer{}, fmt.Errorf("%q: %w", target, tg.ErrPeerNotFound)
	}
	var matches []tg.Peer
	for _, p := range c.w.peers {
		switch {
		case strings.HasPrefix(target, "@"):
			if strings.EqualFold(p.Username, target[1:]) {
				matches = append(matches, p)
			}
		case strings.HasPrefix(target, "+"):
			if p.Phone != "" && p.Phone == target[1:] {
				matches = append(matches, p)
			}
		case p.Name() == target:
			matches = append(matches, p)
		}
	}
	sort.Slice(matches, func(i, j int) bool { return matches[i].PeerID.String() < matches[j].PeerID.String() })
	switch len(matches) {
	case 0:
		return tg.Peer{}, fmt.Errorf("%q: %w", target, tg.ErrPeerNotFound)
	case 1:
		return matches[0], nil
	}
	return tg.Peer{}, &tg.AmbiguousPeerError{Target: target, Matches: matches}
}

// connected is IsConnected for a caller holding the world's lock.
func (c *fakeClient) connected() bool { return c.IsConnected() }

func (c *fakeClient) send(to tg.PeerID, body string, media *tg.Media, replyTo int) (tg.Message, error) {
	c.w.mu.Lock()
	defer c.w.mu.Unlock()
	if !c.connected() {
		return tg.Message{}, tg.ErrNotConnected
	}
	c.w.nextID++
	m := tg.Message{
		ID: c.w.nextID, Peer: to, From: tg.PeerID{Type: tg.PeerUser, ID: c.w.self.ID}, Out: true,
		Date: time.Now().Truncate(time.Second), Text: body, Media: media,
	}
	if replyTo > 0 {
		m.ReplyTo = &tg.Reply{MessageID: replyTo}
	}
	c.w.history[to] = append(c.w.history[to], m)
	// As Telegram does: what was sent is reported as a new message too.
	select {
	case c.w.events <- tg.NewMessage{Message: m}:
	default:
	}
	return m, nil
}

func (c *fakeClient) SendText(_ context.Context, to tg.PeerID, body string, replyTo int) (tg.Message, error) {
	return c.send(to, body, nil, replyTo)
}

func (c *fakeClient) EditText(_ context.Context, to tg.PeerID, id int, body string) (tg.Message, error) {
	c.w.mu.Lock()
	defer c.w.mu.Unlock()
	if !c.connected() {
		return tg.Message{}, tg.ErrNotConnected
	}
	if c.w.editErr != nil {
		return tg.Message{}, c.w.editErr
	}
	msgs := c.w.history[to]
	for i := range msgs {
		if msgs[i].ID != id {
			continue
		}
		if msgs[i].Text == body {
			return tg.Message{}, tg.ErrNotModified
		}
		msgs[i].Text = body
		msgs[i].EditDate = time.Now().Truncate(time.Second)
		m := msgs[i]
		c.w.edited = append(c.w.edited, fmt.Sprintf("%s:%d=%s", to, id, body))
		select {
		case c.w.events <- tg.EditedMessage{Message: m}:
		default:
		}
		return m, nil
	}
	return tg.Message{}, tg.ErrEditNotFound
}

// React gives the message the account's reaction alone, as a chat of two
// with nobody else reacting has it.
func (c *fakeClient) React(_ context.Context, to tg.PeerID, id int, emoji string) (*tg.ReactionsChanged, error) {
	c.w.mu.Lock()
	defer c.w.mu.Unlock()
	if !c.connected() {
		return nil, tg.ErrNotConnected
	}
	if c.w.reactErr != nil {
		return nil, c.w.reactErr
	}
	msgs := c.w.history[to]
	for i := range msgs {
		if msgs[i].ID != id {
			continue
		}
		msgs[i].Reactions = nil
		if emoji != "" {
			self := tg.PeerID{Type: tg.PeerUser, ID: c.w.self.ID}
			msgs[i].Reactions = []tg.Reaction{{Emoji: tg.Emoticon(emoji), Count: 1, Recent: []tg.Reactor{{From: self, Date: time.Now().Truncate(time.Second)}}}}
		}
		c.w.reacted = append(c.w.reacted, fmt.Sprintf("%s:%d=%s", to, id, emoji))
		return &tg.ReactionsChanged{Peer: to, MessageID: id, Reactions: msgs[i].Reactions}, nil
	}
	return nil, tg.ErrEditNotFound
}

func (c *fakeClient) SendFile(_ context.Context, to tg.PeerID, path, caption string, replyTo int) (tg.Message, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return tg.Message{}, err
	}
	c.w.mu.Lock()
	id := int64(9000 + len(c.w.files))
	c.w.files[id] = data
	c.w.mu.Unlock()
	return c.send(to, caption, &tg.Media{Kind: tg.MediaDocument, Document: &tg.Document{
		ID: id, Kind: tg.DocFile, FileName: filepath.Base(path), MimeType: "text/plain", Size: int64(len(data)),
		File: tg.FileRef{ID: id, AccessHash: 1, FileReference: []byte("ref")},
	}}, replyTo)
}

func (c *fakeClient) SaveDraft(_ context.Context, to tg.PeerID, text string, replyTo int) error {
	c.w.mu.Lock()
	defer c.w.mu.Unlock()
	if !c.connected() {
		return tg.ErrNotConnected
	}
	if c.w.noDrafts != nil {
		return c.w.noDrafts
	}
	if replyTo > 0 {
		c.w.drafted = append(c.w.drafted, fmt.Sprintf("%s=%q@%d", to, text, replyTo))
	} else {
		c.w.drafted = append(c.w.drafted, fmt.Sprintf("%s=%q", to, text))
	}
	if text == "" {
		delete(c.w.drafts, to)
		delete(c.w.draftReplies, to)
	} else {
		c.w.drafts[to] = text
		c.w.draftReplies[to] = replyTo
	}
	return nil
}

func (c *fakeClient) Draft(_ context.Context, of tg.PeerID) (string, int, time.Time, error) {
	c.w.mu.Lock()
	defer c.w.mu.Unlock()
	if !c.connected() {
		return "", 0, time.Time{}, tg.ErrNotConnected
	}
	if c.w.noDrafts != nil {
		return "", 0, time.Time{}, c.w.noDrafts
	}
	return c.w.drafts[of], c.w.draftReplies[of], time.Now(), nil
}

func (c *fakeClient) MarkRead(_ context.Context, peer tg.PeerID, maxID int, unmark bool) error {
	c.w.mu.Lock()
	defer c.w.mu.Unlock()
	if !c.connected() {
		return tg.ErrNotConnected
	}
	c.w.read = append(c.w.read, fmt.Sprintf("%s<=%d unmark=%v", peer, maxID, unmark))
	for i := range c.w.dialogs {
		if d := &c.w.dialogs[i]; d.Peer.PeerID == peer {
			d.ReadInboxMaxID, d.UnreadCount = max(d.ReadInboxMaxID, maxID), 0
			d.UnreadMark = d.UnreadMark && !unmark
		}
	}
	return nil
}

func (c *fakeClient) SetArchived(_ context.Context, chat tg.PeerID, archived bool) error {
	c.w.mu.Lock()
	defer c.w.mu.Unlock()
	if !c.connected() {
		return tg.ErrNotConnected
	}
	c.w.archived = append(c.w.archived, fmt.Sprintf("%s %v", chat, archived))
	return nil
}

func (c *fakeClient) Block(_ context.Context, user tg.PeerID) error {
	c.w.mu.Lock()
	defer c.w.mu.Unlock()
	if !c.connected() {
		return tg.ErrNotConnected
	}
	c.w.blocked = append(c.w.blocked, user)
	return nil
}

// holdList keeps the chat list from being read, once no read of it is under
// way, until release is called: Telegram changing behind a sync that has not
// heard of it yet, which a read of the list would tell it.
func (w *world) holdList() (release func()) {
	held := make(chan struct{})
	w.mu.Lock()
	w.held = held
	w.mu.Unlock()
	for {
		w.mu.Lock()
		n := w.reading
		w.mu.Unlock()
		if n == 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	return func() {
		w.mu.Lock()
		w.held = nil
		w.mu.Unlock()
		close(held)
	}
}

func (c *fakeClient) Dialogs(ctx context.Context, yield func(tg.Dialog) error) (bool, error) {
	c.w.mu.Lock()
	for c.w.held != nil {
		held := c.w.held
		c.w.mu.Unlock()
		select {
		case <-held:
		case <-ctx.Done():
			return false, ctx.Err()
		}
		c.w.mu.Lock()
	}
	c.w.reading++
	list := slices.Clone(c.w.dialogs)
	for i := range list {
		// The chat list says each chat's draft, as Telegram's does.
		if text := c.w.drafts[list[i].Peer.PeerID]; text != "" {
			list[i].Draft, list[i].DraftDate = text, time.Now()
		}
	}
	c.w.mu.Unlock()
	defer func() {
		c.w.mu.Lock()
		c.w.reading--
		c.w.mu.Unlock()
	}()
	for _, d := range list {
		if err := yield(d); err != nil {
			return false, err
		}
	}
	return true, nil
}

func (c *fakeClient) HasDialog(_ context.Context, chat tg.PeerID) (bool, error) {
	c.w.mu.Lock()
	defer c.w.mu.Unlock()
	if !c.connected() {
		return false, tg.ErrNotConnected
	}
	return !slices.Contains(c.w.deleted, chat), nil
}

// DeleteChat deletes the chat as Telegram does: off the list, its history
// gone; a group or channel left.
func (c *fakeClient) DeleteChat(_ context.Context, chat tg.PeerID) (bool, error) {
	c.w.mu.Lock()
	defer c.w.mu.Unlock()
	if !c.connected() {
		return false, tg.ErrNotConnected
	}
	if chat.Type == tg.PeerUser && chat.ID == c.w.self.ID {
		return false, tg.ErrOwnChat
	}
	c.w.deleted = append(c.w.deleted, chat)
	c.w.dialogs = slices.DeleteFunc(c.w.dialogs, func(d tg.Dialog) bool { return d.Peer.PeerID == chat })
	delete(c.w.history, chat)
	return chat.Type != tg.PeerUser, nil
}

func (c *fakeClient) ReportSpam(_ context.Context, chat tg.PeerID) (bool, error) {
	c.w.mu.Lock()
	defer c.w.mu.Unlock()
	if !c.connected() {
		return false, tg.ErrNotConnected
	}
	c.w.reported = append(c.w.reported, chat)
	return !c.w.refuse, nil
}

func (c *fakeClient) History(_ context.Context, peer tg.PeerID, beforeID, limit int) (tg.Page, error) {
	c.w.mu.Lock()
	defer c.w.mu.Unlock()
	if c.w.noHistory != nil {
		return tg.Page{}, c.w.noHistory
	}
	all := slices.Clone(c.w.history[peer])
	sort.Slice(all, func(i, j int) bool { return all[i].ID > all[j].ID })
	var page tg.Page
	for _, m := range all {
		if (beforeID == 0 || m.ID < beforeID) && len(page.Messages) < limit {
			page.Messages = append(page.Messages, m)
		}
	}
	return page, nil
}

func (c *fakeClient) Messages(_ context.Context, peer tg.PeerID, ids []int) (tg.Found, error) {
	c.w.mu.Lock()
	defer c.w.mu.Unlock()
	var found tg.Found
	for _, id := range ids {
		i := slices.IndexFunc(c.w.history[peer], func(m tg.Message) bool { return m.ID == id })
		if i < 0 {
			found.Gone = append(found.Gone, id)
		} else {
			found.Messages = append(found.Messages, c.w.history[peer][i])
		}
	}
	return found, nil
}

func (c *fakeClient) DownloadFile(ctx context.Context, ref tg.FileRef, path string) error {
	c.w.mu.Lock()
	data, ok := c.w.files[ref.ID]
	slow := c.w.slow
	c.w.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(slow):
	}
	if !ok {
		return errors.New("no such file")
	}
	return os.WriteFile(path, data, 0o600)
}

// safeBuffer is where a test's commands print.
type safeBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *safeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// take returns what was printed since the last take.
func (b *safeBuffer) take() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.buf.String()
	b.buf.Reset()
	return s
}

// env is one test's computer: its folders, settings and Telegram.
type env struct {
	t        *testing.T
	base     string
	dir      string // the Telegram folder
	store    string
	tg       *telegram
	out, err *safeBuffer
	all      strings.Builder // everything any command printed
}

// following waits until the running sync takes requests: it handles
// Telegram's updates before it opens its socket, so what it wrote down from
// them is no sign that a command reaches it yet.
func (e *env) following() {
	e.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		// The socket's file is there a moment before it is listened on: a
		// connection says it is. One that asks nothing is let go.
		if conn, err := delegate.Dial(context.Background(), e.store); err == nil {
			conn.Close()
			return
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("the sync never took requests\n%s", e.err.take())
		}
	}
}

func newEnv(t *testing.T) *env {
	t.Helper()
	base := t.TempDir()
	e := &env{
		t: t, base: base, dir: filepath.Join(base, "Telegram"), store: filepath.Join(base, "state", "tgcli"),
		tg: &telegram{worlds: map[int64]*world{}}, out: &safeBuffer{}, err: &safeBuffer{},
	}
	// Nothing of the real computer: not its home, its settings, its
	// Telegram folder, or its app key.
	for k, v := range map[string]string{
		"HOME": filepath.Join(base, "home"), "XDG_CONFIG_HOME": filepath.Join(base, "config"),
		"XDG_STATE_HOME": filepath.Join(base, "state"), "XDG_RUNTIME_DIR": filepath.Join(base, "run"),
		"TGCLI_DIR": e.dir, "TGCLI_STORE_DIR": "", "TGCLI_ACCOUNT": "", "TGCLI_INCLUDE_CHANNELS": "",
		"TGCLI_MAX_FILE_MB": "", envAPIID: "424242", envAPIHash: testHash,
	} {
		t.Setenv(k, v)
	}
	for _, d := range []string{"home", "config", "run"} {
		if err := os.MkdirAll(filepath.Join(base, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	restore := []func(){
		swap(&newClient, e.tg.client), swap[io.Writer](&stdout, e.out), swap[io.Writer](&stderr, e.err),
		swap(&tick, 5*time.Millisecond), swap(&reconnectAfter, 5*time.Millisecond), swap(&pagePause, time.Millisecond), swap(&flushEvery, 10*time.Millisecond), swap(&closeWait, 5*time.Second),
		swap(&builtinAPIID, ""), swap(&builtinAPIHash, ""),
		swap(&ask, func(string) (string, error) { return "", errors.New("the test was asked something") }),
		swap[tg.PasswordFunc](&askPassword, func(context.Context, bool) (string, error) { return "", errors.New("the test was asked a password") }),
		swap(&signalContext, func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), 20*time.Second)
		}),
	}
	t.Cleanup(func() {
		for _, r := range restore {
			r()
		}
		keepSecret("")
	})
	return e
}

func swap[T any](p *T, v T) (restore func()) {
	old := *p
	*p = v
	return func() { *p = old }
}

// run runs one command and returns what it printed and its error.
func (e *env) run(args ...string) (stdout, stderr string, err error) {
	e.t.Helper()
	root := newRoot()
	root.SetArgs(args)
	err = root.Execute()
	stdout, stderr = e.out.take(), e.err.take()
	fmt.Fprintf(&e.all, "$ tgcli %s\n%s%s", strings.Join(args, " "), stdout, stderr)
	if err != nil {
		fmt.Fprintf(&e.all, "error: %v\n", err)
	}
	return stdout, stderr, err
}

// ok runs a command that must succeed.
func (e *env) ok(args ...string) string {
	e.t.Helper()
	stdout, stderr, err := e.run(args...)
	if err != nil {
		e.t.Fatalf("tgcli %s: %v\n%s", strings.Join(args, " "), err, stderr)
	}
	return stdout
}

// data is the "data" of a --json answer.
func (e *env) data(args ...string) any {
	e.t.Helper()
	out := e.ok(append(args, "--json")...)
	var env struct {
		Success bool `json:"ok"`
		Data    any  `json:"data"`
		Error   any  `json:"error"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil || !env.Success || env.Error != nil {
		e.t.Fatalf("tgcli %s --json printed %q (%v)", strings.Join(args, " "), out, err)
	}
	return env.Data
}

// link signs a made-up account in, as `tgcli auth` with a QR code does.
func (e *env) link(w *world, args ...string) string {
	e.t.Helper()
	e.tg.mu.Lock()
	e.tg.linking = w
	e.tg.worlds[w.self.ID] = w
	e.tg.mu.Unlock()
	// By QR code unless the test signs in another way: the fake accepts
	// the scan at once, where the default asks for a number and a code.
	if !slices.Contains(args, "--phone") && !slices.Contains(args, "--ask") {
		args = append([]string{"--qr"}, args...)
	}
	args = slices.DeleteFunc(args, func(a string) bool { return a == "--ask" })
	return e.ok(append([]string{"auth", "--idle-exit", "30ms"}, args...)...)
}

func ada() *world {
	return newWorld(tg.Self{ID: adaID, FirstName: "Ada", LastName: "Park", Phone: "15550100"})
}

// result reads a chat's result.json.
func (e *env) result(account, chat string) string {
	e.t.Helper()
	data, err := os.ReadFile(filepath.Join(e.dir, account, chat, "result.json"))
	if err != nil {
		e.t.Fatal(err)
	}
	return string(data)
}

// resultWith is a chat's result.json once it holds want, or as it is after
// ten seconds: a running sync writes a message down a moment after what it
// shows of it (a chat waits in the Screener before its message is saved).
func (e *env) resultWith(account, chat, want string) string {
	e.t.Helper()
	var got string
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		data, err := os.ReadFile(filepath.Join(e.dir, account, chat, "result.json"))
		if got = string(data); err == nil && strings.Contains(got, want) {
			break
		}
	}
	return got
}
