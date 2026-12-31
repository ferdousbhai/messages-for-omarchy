package smsarchiver

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/bar"
	"github.com/ferdousbhai/messages-for-omarchy/internal/chatfile"
	"github.com/ferdousbhai/messages-for-omarchy/internal/lock"
	"github.com/ferdousbhai/messages-for-omarchy/internal/screen"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
	"github.com/ferdousbhai/messages-for-omarchy/texts/internal/gm"
)

// Conn is what an archiver asks of the phone (*gm.Client).
type Conn interface {
	Chats(ctx context.Context) ([]gm.Chat, error)
	Chat(ctx context.Context, id string) (gm.Chat, error)
	NewChat(ctx context.Context, number string) (gm.Chat, error)
	Messages(ctx context.Context, chatID string, from *gm.Page) ([]gm.Message, *gm.Page, error)
	Send(ctx context.Context, to gm.Chat, m gm.Outgoing) error
	React(ctx context.Context, in gm.Chat, msgID, emoji, had string) error
	MarkRead(ctx context.Context, chatID, msgID string) error
	DeleteChat(ctx context.Context, ch gm.Chat) error
	Leave(ctx context.Context, ch gm.Chat) error
	Block(ctx context.Context, ch gm.Chat, report bool) error
	Download(ctx context.Context, m gm.Media, w io.Writer) error
	Upload(ctx context.Context, msgID, part string) (gm.Message, error)
}

// Me is how your own messages are signed in a chat's file.
const Me = "You"

// Options is what New needs.
type Options struct {
	Root         string // the account's folder
	Phone        string // gm.PhoneID of its pairing
	Conn         Conn
	History      bool  // Conn is a backup: nothing in it is news
	MaxFileBytes int64 // larger files are not fetched; 0 for no limit
	Logf         func(string, ...any)
}

// Archiver saves one phone's chats.
type Archiver struct {
	o      Options
	ar     *archive.Archive
	det    *details
	screen *screen.List
	hub    *watch.Hub
	bar    chan struct{}

	// mu is held while a message is saved or the state changes, and never
	// while the phone is asked something.
	mu     sync.Mutex
	st     State
	byConv map[string]string    // the phone's id of a chat → ours
	gone   map[string]time.Time // chats deleted while this ran, by the phone's id
	sent   map[string]*sending  // sends waiting to hear how they went, by TmpID
	names  sync.Map             // number → name, for the archive (which asks with a chat locked)
	status Status

	queue   chan any
	again   chan struct{} // the chats are to be compared with the phone's
	media   chan struct{} // a file waits to be fetched
	tries   map[string]int
	caught  atomic.Bool
	reading atomic.Bool
	added   atomic.Int64
	pending atomic.Int64
	active  atomic.Int64 // unix ns of the last thing done
	wg      sync.WaitGroup
	cancel  context.CancelFunc
}

// sending is a message the phone was handed, until it says how that went.
type sending struct {
	how  chan sentAs
	key  string // the chat
	text string
	file bool
	last string // the chat's newest message before it, by the phone's id
	at   time.Time
}

type sentAs struct {
	id string
	m  gm.Message
}

// Timings, which the tests shorten.
var (
	compareEvery = 30 * time.Minute // besides whenever something may have been missed
	retryAfter   = 30 * time.Second
	fetchAgain   = []time.Duration{20 * time.Second, 2 * time.Minute, 10 * time.Minute}
	mediaWait    = time.Minute      // how long `watch` holds a message back for its file
	SentWait     = 45 * time.Second // how long a send waits to hear that it went out
)

// recent is how old a message may be to count as news when it is read from
// the phone rather than delivered: older ones are history.
const recent = 24 * time.Hour

// New opens the account's folder to save into.
func New(o Options) (*Archiver, error) {
	ar, err := OpenArchive(o.Root, false, o.Logf)
	if err != nil {
		return nil, err
	}
	st, err := ReadState(o.Root)
	if err != nil {
		return nil, fmt.Errorf("state.json: %w", err)
	}
	det, err := loadDetails(o.Root)
	if err != nil {
		return nil, err
	}
	if st.Phone != o.Phone {
		if st.Phone != "" {
			st.Epoch++
			o.Logf("this is another phone than before, or it was reset: its messages are added to the chats saved from the last one")
		}
		st.Phone, st.Synced = o.Phone, false
		if err := st.write(o.Root); err != nil {
			return nil, err
		}
	}
	if o.History {
		st.Synced = false
	}
	a := &Archiver{
		o: o, ar: ar, st: st, det: det, screen: OpenScreener(o.Root),
		hub: watch.NewHub(), bar: make(chan struct{}, 1), byConv: map[string]string{}, gone: map[string]time.Time{},
		sent: map[string]*sending{}, tries: map[string]int{},
		queue: make(chan any, 4096), again: make(chan struct{}, 1), media: make(chan struct{}, 1),
	}
	a.status = Status{PID: os.Getpid(), PIDNamespace: lock.PIDNamespace(), StartedAt: time.Now()}
	if old, err := ReadStatus(o.Root); err == nil { // on show until a connection succeeds
		a.status.Unpaired, a.status.UnpairedAt, a.status.LastSaved, a.status.CaughtUp = old.Unpaired, old.UnpairedAt, old.LastSaved, old.CaughtUp
	}
	for key, c := range st.Chats {
		if c.Epoch == st.Epoch {
			a.byConv[c.Conv] = key
		}
		a.learn(c.People)
	}
	ar.SetSenderNames(func(_ string, r archive.Row) string {
		if r.FromMe {
			return Me
		}
		name, _ := a.names.Load(r.Sender)
		s, _ := name.(string)
		return s
	})
	a.touch()
	return a, nil
}

func (a *Archiver) learn(people []gm.Person) {
	for _, p := range people {
		if !p.Me && p.Number != "" {
			a.names.Store(p.Number, cleanName(p))
		}
	}
}

func cleanName(p gm.Person) string { return archive.CleanName(cmp.Or(p.Name, p.Number, "Unknown")) }

func (a *Archiver) touch() { a.active.Store(time.Now().UnixNano()) }

// Start saves what Handle is given, reads what the phone has, fetches files
// and reports the status, until Close.
func (a *Archiver) Start(ctx context.Context) {
	ctx, a.cancel = context.WithCancel(ctx)
	a.touch()
	a.countPending()
	a.wg.Go(func() { a.work(ctx) })
	a.wg.Go(func() { a.compare(ctx) })
	a.wg.Go(func() { a.fetch(ctx) })
	a.wg.Go(func() { a.report(ctx) })
}

// Close ends that and writes what is unwritten. End the connection first.
func (a *Archiver) Close() {
	if a.cancel != nil {
		a.cancel()
		a.wg.Wait()
	}
	a.hub.Close()
	if err := a.ar.FlushAll(); err != nil {
		a.o.Logf("saving: %v", err)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.st.write(a.o.Root); err != nil {
		a.o.Logf("saving: %v", err)
	}
	a.status.Connected, a.status.Stopped = false, true
	a.writeStatusLocked()
}

// Handle takes what gm's Run hands over.
func (a *Archiver) Handle(evt any) {
	switch e := evt.(type) {
	case gm.Connection:
		a.mu.Lock()
		a.status.Connected, a.status.Why = e.Up, e.Why
		if e.Up {
			a.status.Unpaired, a.status.UnpairedAt = false, time.Time{}
			wake(a.media) // files from the last run wait for this
		}
		a.writeStatusLocked()
		a.mu.Unlock()
		a.changed()
	case gm.CatchUp:
		wake(a.again)
	default:
		select {
		case a.queue <- evt:
		default: // far behind: what is dropped is read from the phone
			wake(a.again)
		}
	}
}

// Unpaired notes that the pairing is over.
func (a *Archiver) Unpaired() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.status.Connected, a.status.Unpaired, a.status.UnpairedAt = false, true, time.Now()
	a.writeStatusLocked()
	a.changed()
}

func wake(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (a *Archiver) changed() { wake(a.bar) }

// work saves live chats and messages, one after another.
func (a *Archiver) work(ctx context.Context) {
	for {
		// What was queued is saved before the end, unless it takes asking.
		select {
		case evt := <-a.queue:
			a.live(ctx, evt)
			continue
		default:
		}
		select {
		case <-ctx.Done():
			return
		case evt := <-a.queue:
			a.live(ctx, evt)
		}
	}
}

func (a *Archiver) live(ctx context.Context, evt any) {
	a.touch()
	switch e := evt.(type) {
	case *gm.Chat:
		a.mu.Lock()
		if e.Deleted {
			if key, ok := a.byConv[e.ID]; ok {
				a.dropLocked(key)
			}
		} else {
			a.adoptLocked(*e)
			a.writeStateLocked()
		}
		a.mu.Unlock()
		a.changed()
	case *gm.Message:
		a.mu.Lock()
		key, known := a.byConv[e.ChatID]
		a.mu.Unlock()
		if !known {
			c, err := a.o.Conn.Chat(ctx, e.ChatID)
			if err != nil {
				a.o.Logf("a message in a chat the phone gives no details of (%v); it is read with the next comparison", err)
				wake(a.again)
				return
			}
			a.mu.Lock()
			key = a.adoptLocked(c)
			a.mu.Unlock()
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if key == "" { // spam, or a deleted chat
			a.answerLocked("", "", *e)
			return
		}
		id, err := a.saveLocked(key, *e, saving{news: true})
		if err != nil {
			a.o.Logf("saving a message: %v", err)
			wake(a.again)
		}
		a.answerLocked(key, id, *e)
		a.writeStateLocked()
	}
}

// answerLocked tells a waiting Send how its message went. Some phones drop
// the TmpID: then it is the new message of yours that says the same.
func (a *Archiver) answerLocked(key, id string, m gm.Message) {
	if !m.FromMe || (m.State != gm.Sent && m.State != gm.Failed) {
		return
	}
	tmp := m.TmpID
	if tmp == "" {
		for t, s := range a.sent {
			if s.is(key, m) && (tmp == "" || s.at.Before(a.sent[tmp].at)) {
				tmp = t
			}
		}
	}
	if s := a.sent[tmp]; s != nil {
		delete(a.sent, tmp)
		s.how <- sentAs{id, m}
	}
}

// is reports whether m, which has no TmpID, is the message being sent.
func (s *sending) is(key string, m gm.Message) bool {
	id, err := strconv.ParseInt(m.ID, 10, 64)
	last, _ := strconv.ParseInt(s.last, 10, 64)
	return err == nil && id > last && key == s.key && s.file == (len(m.Media) > 0) &&
		strings.TrimSpace(m.Text) == strings.TrimSpace(s.text)
}

func (a *Archiver) writeStateLocked() {
	if err := a.st.write(a.o.Root); err != nil {
		a.o.Logf("saving state.json: %v", err)
	}
}

// safeKey is a chat's id without what `open` reads as something else.
func safeKey(s string) string {
	return strings.NewReplacer("/", "_", "#", "_", "\n", " ").Replace(strings.TrimSpace(s))
}

// adoptLocked notes how the phone has a chat, and answers our id for it:
// who a one-to-one chat is with, by number, which outlives the phone. ""
// for one that is not saved (spam).
func (a *Archiver) adoptLocked(c gm.Chat) string {
	key, known := a.byConv[c.ID]
	if c.Deleted || c.Spam && !known {
		return ""
	}
	if !known {
		key = a.newKeyLocked(c)
		a.byConv[c.ID] = key
	}
	was := a.st.Chats[key]
	now := &Chat{
		Conv: c.ID, Epoch: a.st.Epoch, Name: c.Name, Unread: c.Unread && !c.Spam, Archived: c.Archived, ReadOnly: c.ReadOnly || c.Spam,
		RCS: c.RCS, Group: c.Group, Outgoing: c.Outgoing, People: c.People, Partial: c.Partial && (was == nil || was.Partial),
	}
	if was != nil && was.Epoch == now.Epoch {
		now.Latest = was.Latest
	}
	a.st.Chats[key] = now
	a.learn(c.People)
	if info, ok := a.ar.Info(key); ok {
		a.renameLocked(key, info, c)
	}
	return key
}

func (a *Archiver) newKeyLocked(c gm.Chat) string {
	own := a.st.msgID(c.ID)
	if c.Group {
		for _, key := range sortedKeys(a.st.Chats) { // the same group on the phone before
			if old := a.st.Chats[key]; old.Group && old.Epoch != a.st.Epoch && members(old.People) == members(c.People) {
				return key
			}
		}
		return "g" + own
	}
	p, ok := c.Other()
	if !ok || safeKey(p.Number) == "" {
		return "c" + own
	}
	key := safeKey(p.Number)
	if old := a.st.Chats[key]; old != nil && old.Epoch == a.st.Epoch { // a second chat with them
		return key + "~" + own
	}
	return key
}

func members(people []gm.Person) string {
	var n []string
	for _, p := range people {
		if !p.Me {
			n = append(n, p.Number)
		}
	}
	slices.Sort(n)
	return strings.Join(n, ",")
}

func chatName(key string, c gm.Chat) string {
	var names []string
	for _, p := range c.People {
		if !p.Me {
			names = append(names, cleanName(p))
		}
	}
	if !c.Group {
		names = names[:min(1, len(names))]
	}
	return archive.CleanName(cmp.Or(c.Name, strings.Join(names, ", "), key))
}

func suffix(c gm.Chat) string {
	if p, ok := c.Other(); ok && !c.Group {
		return p.Number
	}
	return ""
}

// renameLocked follows a name changed in the phone's address book.
func (a *Archiver) renameLocked(key string, info archive.ChatInfo, c gm.Chat) {
	if name := chatName(key, c); name != info.Name {
		if _, err := a.ar.Rename(key, name, suffix(c)); err != nil {
			a.o.Logf("renaming a chat: %v", err)
			return
		}
	}
	chat, err := a.ar.Chat(key)
	if err != nil {
		return
	}
	if _, err := chat.RenameSenders(func(r archive.Row, sender string) (string, bool) {
		name, ok := a.names.Load(r.Sender)
		if r.FromMe || !ok || name == sender {
			return "", false
		}
		return name.(string), true
	}); err != nil {
		a.o.Logf("renaming a sender: %v", err)
	}
}

// compare reads what the phone has and this folder has not: all of it the
// first time, and what was missed whenever that may be something.
func (a *Archiver) compare(ctx context.Context) {
	t := time.NewTicker(compareEvery)
	defer t.Stop()
	wait := retryAfter
	var retry <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.again:
		case <-t.C:
		case <-retry:
		}
		retry = nil
		a.mu.Lock()
		up := a.status.Connected
		a.mu.Unlock()
		if !up {
			continue // the next connection asks for it
		}
		a.reading.Store(true)
		err := a.compareOnce(ctx)
		a.reading.Store(false)
		a.touch()
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			a.o.Logf("reading the phone's chats: %v; trying again in %s", err, wait)
			a.mu.Lock()
			a.status.Behind = err.Error()
			if errors.Is(err, gm.ErrUncertain) {
				a.status.Behind = "the phone is not answering (is it on and online?)"
			}
			if a.status.BehindSince.IsZero() {
				a.status.BehindSince = time.Now()
			}
			a.writeStatusLocked()
			a.mu.Unlock()
			retry = time.After(wait)
			wait = min(wait*2, 10*time.Minute)
			continue
		}
		wait = retryAfter
	}
}

func (a *Archiver) compareOnce(ctx context.Context) error {
	chats, err := a.o.Conn.Chats(ctx)
	if err != nil {
		return err
	}
	a.mu.Lock()
	news := a.st.Synced
	type job struct {
		key string
		c   gm.Chat
	}
	var jobs []job
	for _, c := range chats {
		if key := a.adoptLocked(c); key != "" {
			info, _ := a.ar.Info(key)
			if a.st.Chats[key].Latest != c.LatestID || !info.BackfillDone {
				jobs = append(jobs, job{key, c})
			}
		}
	}
	a.writeStateLocked()
	a.mu.Unlock()
	a.changed()
	var failed error
	for _, j := range jobs { // one at a time: it is the phone that answers
		if err := a.read(ctx, j.key, j.c, news); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			failed = errors.Join(failed, err)
		}
	}
	if failed != nil {
		return failed
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.st.Synced = true
	a.writeStateLocked()
	a.status.CaughtUp, a.status.Behind, a.status.BehindSince = time.Now(), "", time.Time{}
	a.writeStatusLocked()
	a.caught.Store(true)
	return nil
}

// read saves a chat's messages, going back from the newest: to its first
// one if that was never reached, else to what is saved already.
func (a *Archiver) read(ctx context.Context, key string, c gm.Chat, news bool) error {
	info, _ := a.ar.Info(key)
	whole := !info.BackfillDone
	had := map[string]bool{}
	var kept []gm.Message // a catch-up's pages, saved oldest first at the end
	var from *gm.Page
	for {
		msgs, next, err := a.o.Conn.Messages(ctx, c.ID, from)
		if err != nil {
			return err
		}
		fresh := msgs[:0:0]
		for _, m := range msgs {
			if m.ID != "" && !had[m.ID] {
				had[m.ID] = true
				fresh = append(fresh, m)
			}
		}
		// The phone's order within a moment is newest first.
		slices.Reverse(fresh)
		slices.SortStableFunc(fresh, func(x, y gm.Message) int { return x.At.Compare(y.At) })
		a.touch()
		known := a.allSaved(key, fresh)
		if whole {
			if err := a.savePage(key, fresh, saving{older: true, page: true, news: news}); err != nil {
				return err
			}
		} else {
			kept = append(slices.Clone(fresh), kept...)
		}
		if next == nil || len(fresh) == 0 || known && !whole {
			break
		}
		from = next
	}
	if err := a.savePage(key, kept, saving{page: true, news: news}); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	st := a.st.Chats[key]
	if st == nil || st.Conv != c.ID { // deleted meanwhile
		return nil
	}
	st.Latest = c.LatestID
	a.quotesLocked(key)
	a.writeStateLocked()
	if _, ok := a.ar.Info(key); !ok {
		return nil // nothing in it to save
	}
	return a.ar.UpdateInfo(key, func(i *archive.ChatInfo) { i.BackfillDone = true })
}

func (a *Archiver) allSaved(key string, msgs []gm.Message) bool {
	c, err := a.ar.Chat(key)
	if err != nil {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, m := range msgs {
		if saves(m.State) && !c.Has(a.st.msgID(m.ID)) {
			return false
		}
	}
	return true
}

func (a *Archiver) savePage(key string, msgs []gm.Message, how saving) error {
	if len(msgs) == 0 {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	st := a.st.Chats[key]
	if st == nil {
		return nil
	}
	if c, err := a.ar.Chat(key); err == nil { // write the page once
		if how.older {
			c.HoldOlder()
		} else {
			c.Hold()
		}
		defer func() { _ = c.Release() }()
	} else {
		how.older = false // a new chat's first page has nothing to go before
	}
	var after []func()
	how.after = &after
	for _, m := range msgs {
		id, err := a.saveLocked(key, m, how)
		if err != nil {
			return err
		}
		after = append(after, func() { a.answerLocked(key, id, m) })
	}
	if c, err := a.ar.Chat(key); err == nil {
		if err := c.Flush(); err != nil {
			return err
		}
	}
	err := a.det.write(key)
	for _, tell := range after {
		tell()
	}
	return err
}

// saves reports whether a message in this state is written down: not one
// that did not go out, or not yet.
func saves(s gm.State) bool {
	switch s {
	case gm.Received, gm.Waiting, gm.Unreadable, gm.Sent, gm.Retracted, gm.System:
		return true
	}
	return false
}

// saving is how a message comes: live, or on a page read from the phone.
type saving struct {
	news  bool // tell `watch`, and screen a new chat
	page  bool // one of many: the caller writes the files
	older bool // the page is older than what is saved
	// after is what to tell `watch` once the page is on disk.
	after *[]func()
}

// tell has `watch` told by fn when what it tells is on disk.
func (how saving) tell(fn func()) {
	switch {
	case !how.news:
	case how.after != nil:
		*how.after = append(*how.after, fn)
	default:
		fn()
	}
}

// saveLocked writes a message into its chat, or what changed of it, and
// answers its id.
func (a *Archiver) saveLocked(key string, m gm.Message, how saving) (string, error) {
	id := a.st.msgID(m.ID)
	st := a.st.Chats[key]
	if !saves(m.State) || m.ID == "" || st == nil {
		return id, nil // deleting a message on the phone leaves it here
	}
	if at, ok := a.gone[st.Conv]; ok && !m.At.After(at) {
		return id, nil
	}
	if m.State == gm.System && m.Text == "" || m.State == gm.Sent && m.Text == "" && len(m.Media) == 0 {
		return id, nil
	}
	ch := gm.Chat{ID: st.Conv, Name: st.Name, Group: st.Group, People: st.People}
	kind := "dm"
	if st.Group {
		kind = "group"
	}
	c, created, err := a.ar.EnsureChat(key, chatName(key, ch), kind, suffix(ch))
	if err != nil {
		return id, err
	}
	from := a.sender(ch, m)
	if created && how.news && !m.FromMe && m.State != gm.System && !st.knows(m.From) {
		if err := a.screen.Arrived(key); err != nil {
			a.o.Logf("warning: screener: %v", err)
		}
	}
	if m.FromMe && (how.news || a.o.History) {
		if err := a.screen.Answered(key); err != nil {
			a.o.Logf("warning: screener: %v", err)
		}
	}
	how.news = how.news && (!how.page || time.Since(m.At) < recent)
	if c.Has(id) {
		return id, a.updateLocked(c, id, m, st, how)
	}

	files := m.Media
	if len(files) == 0 {
		files = []gm.Media{{}}
	}
	for i, f := range files {
		partID := id
		e := archive.Entry{Time: m.At, Sender: from}
		if i == 0 {
			e.Text = m.Text
		} else {
			partID += "." + strconv.Itoa(i+1)
		}
		switch {
		case m.State == gm.Retracted:
			e.MakeDeleted(retracted(m.FromMe))
		case m.State == gm.System:
			e.Sender = c.Name()
			e.MakeSystem(m.Text)
		case m.State == gm.Unreadable:
			e.Sender = c.Name()
			e.MakeSystem("A message from " + from + " could not be read by the phone.")
		case m.State == gm.Waiting:
			e.Omitted = archive.OmittedText("document")
		case len(m.Media) > 0:
			e.Omitted = archive.OmittedText(mediaType(f.Mime))
			if mediaType(f.Mime) == "document" {
				e.DocLabel = archive.DocLabel(f.Name, 0)
			}
		case m.Text == "":
			return id, nil
		}
		if a.st.Epoch > 0 && how.page && c.Find(e) { // saved from the phone before
			continue
		}
		insert := c.Insert
		if how.older {
			insert = c.InsertOlder
		}
		if _, err := insert(archive.Row{ID: partID, TS: m.At.Unix(), FromMe: m.FromMe, Sender: m.From.Number}, func(int) archive.Entry { return e }); err != nil {
			return id, err
		}
		if !how.page {
			if err := c.Flush(); err != nil {
				return id, err
			}
		}
		a.added.Add(1)
		a.status.LastSaved = time.Now()
		if _, err := a.det.set(key, partID, how.page, func(d *Detail) {
			d.RCS = m.RCS
			if i == 0 {
				d.Quote, d.Reactions = a.quote(c, m), reactions(st, m)
			}
			if len(m.Media) > 0 && !f.Gone && (m.State == gm.Received || m.State == gm.Sent) {
				d.Fetch = &f
			}
		}); err != nil {
			return id, err
		}
		if len(m.Media) > 0 && !f.Gone {
			a.pending.Add(1)
			wake(a.media)
		}
		if m.State != gm.Retracted {
			how.tell(func() { a.tell(c, partID) })
		}
	}
	return id, nil
}

func retracted(mine bool) string {
	if mine {
		return archive.DeletedByMe
	}
	return archive.DeletedByThem
}

// knows is whether p is someone in the phone's address book.
func (c *Chat) knows(p gm.Person) bool {
	if p.Contact {
		return true
	}
	return slices.ContainsFunc(c.People, func(q gm.Person) bool {
		return q.Contact && !q.Me && (q.ID == p.ID || p.Number != "" && q.Number == p.Number)
	})
}

// sender is how a message's sender is written in the chat's file; it fills
// in what the message leaves out of them.
func (a *Archiver) sender(c gm.Chat, m gm.Message) string {
	if m.FromMe {
		return Me
	}
	p := m.From
	for _, q := range c.People {
		if q.ID == p.ID && p.ID != "" {
			p = q
		}
	}
	if p.Name == "" && p.Number == "" && !c.Group {
		p, _ = c.Other()
	}
	return cleanName(p)
}

func reactions(st *Chat, m gm.Message) []watch.Reaction {
	var out []watch.Reaction
	for _, r := range m.Reactions {
		x := watch.Reaction{Emoji: r.Emoji, Count: len(r.People)}
		for _, id := range r.People {
			i := slices.IndexFunc(st.People, func(p gm.Person) bool { return p.ID == id })
			switch {
			case i < 0:
			case st.People[i].Me:
				x.Mine = true
				x.From = append(x.From, Me)
			default:
				x.From = append(x.From, cleanName(st.People[i]))
			}
		}
		out = append(out, x)
	}
	return out
}

func (a *Archiver) quote(c *archive.Chat, m gm.Message) *watch.Quote {
	if m.ReplyTo == "" {
		return nil
	}
	return quoteOf(c, a.st.msgID(m.ReplyTo))
}

func quoteOf(c *archive.Chat, id string) *watch.Quote {
	q := &watch.Quote{ID: id}
	if r, e, ok := c.RowEntry(id); ok && e.Deleted == "" {
		q.From, q.FromMe, q.Text, q.File = e.Sender, r.FromMe, clip(e.Text, 200), e.Attachment
	}
	return q
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// quotesLocked fills in quotes of messages that were read after the ones
// answering them.
func (a *Archiver) quotesLocked(key string) {
	c, err := a.ar.Chat(key)
	if err != nil {
		return
	}
	a.det.mu.Lock()
	defer a.det.mu.Unlock()
	found := false
	for id, d := range a.det.of(key) {
		if d.Quote != nil && d.Quote.From == "" {
			if q := quoteOf(c, d.Quote.ID); q.From != "" {
				d.Quote, found = q, true
				a.det.of(key)[id] = d
			}
		}
	}
	if found {
		if err := a.det.writeLocked(key); err != nil {
			a.o.Logf("saving a chat's details: %v", err)
		}
	}
}

// updateLocked writes what changed of a saved message.
func (a *Archiver) updateLocked(c *archive.Chat, id string, m gm.Message, st *Chat, how saving) error {
	key := c.JID()
	e, _ := c.Get(id)
	if e.Deleted != "" {
		return nil
	}
	if m.State == gm.Retracted {
		for i := range max(1, len(m.Media)) {
			part := id
			if i > 0 {
				part += "." + strconv.Itoa(i+1)
			}
			if done, err := c.MarkDeleted(part, retracted(m.FromMe)); err != nil || !done {
				return err
			}
			if err := c.Flush(); err != nil {
				return err
			}
			if _, err := a.det.set(key, part, how.page, func(d *Detail) { *d = Detail{RCS: d.RCS} }); err != nil {
				return err
			}
			how.tell(func() { a.tellChange(c, part, "delete") })
		}
		return nil
	}
	if m.State != gm.Received && m.State != gm.Sent {
		return nil
	}
	d := a.det.get(key, id)
	if e.System || e.Omitted == archive.OmittedText("document") && e.DocLabel == "" && d.Fetch == nil && d.GaveUp == "" { // the phone has now got what it was still waiting for
		if done, err := c.Remove(id); err != nil || !done {
			return err
		}
		_, err := a.saveLocked(key, m, how)
		return err
	}
	edited := false
	if m.Text != "" && m.Text != e.Text {
		edited = m.RCS && e.Text != ""
		if _, err := c.Update(id, func(e *archive.Entry) bool {
			e.Text, e.Edited = m.Text, e.Edited || edited
			return true
		}); err != nil {
			return err
		}
		if !how.page {
			if err := c.Flush(); err != nil {
				return err
			}
		}
	}
	reacted, err := a.det.set(key, id, how.page, func(d *Detail) { d.Reactions = reactions(st, m) })
	if err != nil {
		return err
	}
	for i, f := range m.Media { // the phone has uploaded a file, or a better one
		part := id
		if i > 0 {
			part += "." + strconv.Itoa(i+1)
		}
		better := false
		if _, err := a.det.set(key, part, how.page, func(d *Detail) {
			if d.Fetch != nil && f.ID != "" && f.ID != d.Fetch.ID && !f.Thumb {
				d.Fetch, better = &f, true
			}
		}); err != nil {
			return err
		}
		if better {
			delete(a.tries, key+"|"+part)
			wake(a.media)
		}
	}
	if edited {
		how.tell(func() { a.tellChange(c, id, "edit") })
	}
	if reacted {
		how.tell(func() { a.tellChange(c, id, "react") })
	}
	return nil
}

// message is a saved message as `watch` prints it.
func (a *Archiver) message(c *archive.Chat, id string) (watch.Message, bool) {
	m, ok := chatfile.Of(c, id)
	if !ok || m.Kind == "" {
		return m, false
	}
	d := a.det.get(c.JID(), id)
	m.Quote, m.Reactions = d.Quote, d.Reactions
	return m, true
}

// tell publishes a new message, once its file is there or was waited for.
func (a *Archiver) tell(c *archive.Chat, id string) {
	a.changed()
	if !a.hub.Watched() {
		return
	}
	key := c.JID()
	if a.det.get(key, id).Fetch != nil {
		a.hub.Hold(key+"|"+id, mediaWait, func() { a.fetched(key, id) })
		return
	}
	if m, ok := a.message(c, id); ok {
		a.hub.Send(m)
	}
}

// fetched publishes a message tell held back.
func (a *Archiver) fetched(key, id string) {
	if !a.hub.Release(key + "|" + id) {
		return
	}
	if c, err := a.ar.Chat(key); err == nil {
		if m, ok := a.message(c, id); ok && m.Kind != "delete" {
			a.hub.Send(m)
		}
	}
}

func (a *Archiver) tellChange(c *archive.Chat, id, change string) {
	a.changed()
	if m, ok := a.message(c, id); ok {
		a.hub.Send(chatfile.AsChange(m, change, time.Now()))
	}
}

// dropLocked takes a chat's saved copy away.
func (a *Archiver) dropLocked(key string) {
	st := a.st.Chats[key]
	if st != nil {
		a.gone[st.Conv] = time.Now()
		delete(a.byConv, st.Conv)
		delete(a.st.Chats, key)
	}
	info, had, err := a.ar.DeleteChat(key)
	if err != nil {
		a.o.Logf("deleting a chat: %v", err)
	}
	if err := errors.Join(a.det.drop(key), a.screen.Answered(key)); err != nil {
		a.o.Logf("deleting what is kept of a chat: %v", err)
	}
	if _, err := OpenDrafts(a.o.Root).Delete(key); err != nil {
		a.o.Logf("deleting a chat's draft: %v", err)
	}
	a.writeStateLocked()
	a.countPending()
	if had {
		a.hub.Send(watch.Gone(a.folder(), key, info.Name, a.chatPath(info), time.Now()))
	}
	a.changed()
}

// ---- what the commands and the bar ask ----

// Archive is the account's chats.
func (a *Archiver) Archive() *archive.Archive { return a.ar }

// State is how the phone has the chats now.
func (a *Archiver) State() State {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.st
	s.Chats = make(map[string]*Chat, len(a.st.Chats))
	for k, v := range a.st.Chats {
		c := *v
		s.Chats[k] = &c
	}
	return s
}

// Subscribe and MessagesSince are what `watch` streams (watch.Source).
func (a *Archiver) Subscribe() (<-chan watch.Message, func()) { return a.hub.Subscribe() }

func (a *Archiver) MessagesSince(since int64) []watch.Message {
	msgs := chatfile.Since(a.ar, since)
	for i := range msgs {
		d := a.det.get(msgs[i].Thread, msgs[i].ID)
		msgs[i].Quote, msgs[i].Reactions = d.Quote, d.Reactions
	}
	return msgs
}

// Notify is signalled when what the bar shows may have changed.
func (a *Archiver) Notify() <-chan struct{} { return a.bar }

// Standing is how the account stands, in the bar's words.
func (a *Archiver) Standing() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case a.status.Unpaired:
		return "unlinked"
	case a.status.Connected:
		return "connected"
	}
	return "connecting"
}

func (a *Archiver) named(keys []string) []bar.Named {
	var out []bar.Named
	for _, key := range keys {
		if info, ok := a.ar.Info(key); ok {
			out = append(out, bar.Named{ID: key, Name: info.Name, At: a.ar.LastSent(key)})
		}
	}
	slices.SortStableFunc(out, func(x, y bar.Named) int { return cmp.Compare(y.At, x.At) })
	return out
}

// Unread is the chats the phone has unread, without archived ones and the
// Screener's.
func (a *Archiver) Unread() []bar.Named {
	a.mu.Lock()
	var keys []string
	for _, key := range sortedKeys(a.st.Chats) {
		if c := a.st.Chats[key]; c.Unread && !c.Archived {
			keys = append(keys, key)
		}
	}
	a.mu.Unlock()
	return a.named(slices.DeleteFunc(keys, func(k string) bool { return a.screen.State(k) != screen.In }))
}

// WaitingChats is the chats in the Screener.
func (a *Archiver) WaitingChats() []bar.Named { return a.named(a.screen.Waiting()) }

// NewestMessage is a chat's newest message.
func (a *Archiver) NewestMessage(key string) (watch.Message, bool) {
	msgs, err := chatfile.PageFast(a.ar, key, 0, 1)
	if err != nil || len(msgs) == 0 {
		return watch.Message{}, false
	}
	return msgs[0], true
}

// Added is how many messages were saved; PendingMedia the files to fetch;
// CaughtUp whether the phone's chats were compared since the start; Idle how
// long nothing has happened.
func (a *Archiver) Added() int64      { return a.added.Load() }
func (a *Archiver) PendingMedia() int { return int(a.pending.Load()) }
func (a *Archiver) CaughtUp() bool    { return a.caught.Load() }
func (a *Archiver) Idle() time.Duration {
	if a.reading.Load() {
		return 0
	}
	return time.Since(time.Unix(0, a.active.Load()))
}

func (a *Archiver) report(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		a.mu.Lock()
		a.writeStatusLocked()
		a.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			a.ar.Trim(10 * time.Minute)
		}
	}
}

func (a *Archiver) writeStatusLocked() {
	a.status.UpdatedAt, a.status.NewMessages, a.status.PendingMedia = time.Now(), a.added.Load(), int(a.pending.Load())
	a.status.Problems = a.ar.Problems()
	if err := a.status.write(a.o.Root); err != nil {
		a.o.Logf("saving status.json: %v", err)
	}
}
