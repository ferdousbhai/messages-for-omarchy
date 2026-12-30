package iphone

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/smscli/internal/gm"
)

// The names messages have that a backup did not give: "m…" for one that came
// in (see idOf), "s…" for one sent from here.
func fromBluetooth(id string) bool { return id != "" && (id[0] == 'm' || id[0] == 's') }

const (
	inbox    = 200             // how many messages the phone is asked for; it lists some days' worth
	lookOver = 2 * time.Minute // it does not announce every message
	cutAt    = 120             // a listed text this long, in bytes, may go on
)

// Client is an iPhone over Bluetooth.
type Client struct {
	Refuses
	dir   string
	phone Phone
	logf  func(string, ...any)

	mu     sync.Mutex
	known  known
	names  names
	link   link
	handle func(any)
	msgs   map[string]gm.Message // what the phone listed, by handle
	unread map[string]bool       // by handle
	named  map[string]string     // names the phone sent along, by address
	taken  map[string]string     // which handle has a backup's message, by its id

	look sync.Mutex // one look at the inbox at a time
	dial func(ctx context.Context, addr string) (link, error)
}

// Open is the iPhone of the store folder dir; nothing connects until Run.
func Open(dir string, logf func(string, ...any)) (*Client, error) {
	p, ok := Load(dir)
	if !ok || p.Address == "" {
		return nil, gm.ErrUnpaired
	}
	k, err := loadKnown(dir)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Join(dir, knownFile), err)
	}
	n := newNames()
	for addr, name := range k.Names {
		n.add(addr, name)
	}
	return &Client{
		dir: dir, phone: p, logf: logf, known: k, names: n, dial: dial,
		msgs: map[string]gm.Message{}, unread: map[string]bool{}, named: map[string]string{}, taken: map[string]string{},
	}, nil
}

// Try opens a session with the phone at addr and ends it: whether it shares
// its messages.
func Try(ctx context.Context, addr string) error {
	l, err := dial(ctx, addr)
	if err == nil {
		l.Close()
	}
	return err
}

// IsConnected: messages come in and can be sent.
func (c *Client) IsConnected() bool { _, err := c.up(); return err == nil }

func (c *Client) up() (link, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.link == nil {
		return nil, gm.ErrNotConnected
	}
	return c.link, nil
}

// Run opens the session and hands over what comes in, until ctx or the
// session ends.
func (c *Client) Run(ctx context.Context, handle func(any)) error {
	l, err := c.dial(ctx, c.phone.Address)
	if err != nil {
		return err
	}
	defer l.Close()
	c.mu.Lock()
	c.handle = handle
	c.mu.Unlock()
	if err := c.read(ctx, l, false); err != nil {
		return err
	}
	c.mu.Lock()
	c.link = l
	c.mu.Unlock()
	defer func() { c.mu.Lock(); c.link = nil; c.mu.Unlock() }()
	handle(gm.Connection{Up: true})
	handle(gm.CatchUp{})
	t := time.NewTicker(lookOver)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case _, ok := <-l.News():
			if !ok {
				return errors.New("the iPhone ended the Bluetooth session (out of reach?)")
			}
		case <-t.C:
		}
		if err := c.read(ctx, l, true); err != nil && ctx.Err() == nil {
			return err
		}
	}
}

// read looks at the inbox; tell hands over what is new in it.
func (c *Client) read(ctx context.Context, l link, tell bool) error {
	c.look.Lock()
	defer c.look.Unlock()
	list, err := l.List(ctx, inbox)
	if err != nil {
		return err
	}
	slices.SortFunc(list, func(a, b listed) int { return cmp.Or(cmp.Compare(a.At, b.At), cmp.Compare(a.Handle, b.Handle)) })
	for _, x := range list {
		c.mu.Lock()
		had, seen := c.msgs[x.Handle]
		was := c.unread[x.Handle]
		c.unread[x.Handle] = !x.Read
		c.mu.Unlock()
		if seen {
			if was && x.Read && tell { // read on the phone
				chat := c.chat(had.ChatID)
				c.handle(&chat)
			}
			continue
		}
		if x.From == "" || x.Text == "" || len(x.Text) >= cutAt {
			b, err := l.Get(ctx, x.Handle)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			from, name, text, ok := parseBMessage(b)
			switch {
			case err == nil && ok:
				x.From, x.Name, x.Text = cmp.Or(x.From, from), cmp.Or(x.Name, name), cmp.Or(text, x.Text)
			case x.From == "":
				c.logf("the iPhone lists a message it does not give (%v); it is asked again", err)
				c.mu.Lock()
				delete(c.unread, x.Handle)
				c.mu.Unlock()
				continue
			default:
				c.logf("a long message may be cut short: the iPhone did not give the whole of it (%v)", err)
			}
		}
		m := c.add(x)
		if tell {
			chat := c.chat(m.ChatID)
			c.handle(&chat)
			c.handle(&m)
		}
	}
	return nil
}

// add takes a listed message up, in the chat and by the name a backup has it
// under if one does.
func (c *Client) add(x listed) gm.Message {
	c.mu.Lock()
	defer c.mu.Unlock()
	from := address(x.From)
	if name := x.Name; name != "" && address(name) != from {
		c.named[from] = name
	}
	at, ok := mapTime(x.At)
	if !ok {
		at = time.Now().Truncate(time.Second)
	}
	m := gm.Message{ID: c.idOf(x.Handle, at, ok), ChatID: from, From: person(from, c.nameLocked(from)), At: at, State: gm.Received, Text: plainText(x.Text)}
	if m.Text == "" {
		m.State = gm.Waiting // a photo or a file: the next backup has it
	}
	if a, ok := c.sameLocked(x.Handle, m); ok {
		m.ID, m.ChatID = a.ID, a.Chat
	}
	c.msgs[x.Handle] = m
	return m
}

// idOf names a message by the phone and its handle there, and by its time
// within a quarter of an hour, which no time zone changes: a phone that was
// reset counts anew, and an old message must not be taken for a new one.
func (c *Client) idOf(handle string, at time.Time, dated bool) string {
	id := "m" + sum(c.phone.Address)[:4] + "-" + handle
	if dated {
		id += "-" + strconv.FormatInt(at.Unix()%900, 10)
	}
	return id
}

// sameLocked is the message of the last backup that m is.
func (c *Client) sameLocked(handle string, m gm.Message) (best arrived, ok bool) {
	at, text := m.At.Unix(), sum(m.Text)
	i, _ := slices.BinarySearchFunc(c.known.Recent, at-sameArrival, func(a arrived, t int64) int { return cmp.Compare(a.At, t) })
	for _, a := range c.known.Recent[i:] {
		if a.At > at+sameArrival {
			break
		}
		if by := c.taken[a.ID]; by != "" && by != handle || a.From != m.From.ID || a.Sum != text && m.Text != "" {
			continue
		}
		if !ok || abs(a.At-at) < abs(best.At-at) {
			best, ok = a, true
		}
	}
	if ok {
		c.taken[best.ID] = handle
	}
	return best, ok
}

func abs(n int64) int64 { return max(n, -n) }

func (c *Client) nameLocked(addr string) string { return cmp.Or(c.names.of(addr), c.named[addr]) }

// chat is a chat as the phone and the last backup have it.
func (c *Client) chat(id string) gm.Chat {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.chatLocked(id)
}

func (c *Client) chatLocked(id string) gm.Chat {
	chat, ok := c.known.Chats[id]
	if !ok {
		chat = direct(id, c.nameLocked(id))
		chat.Partial = true
	}
	chat.Unread, chat.People = false, slices.Clone(chat.People)
	for h, m := range c.msgs {
		if m.ChatID != id {
			continue
		}
		chat.Unread = chat.Unread || c.unread[h]
		if m.At.After(chat.Last) || m.At.Equal(chat.Last) && m.ID > chat.LatestID {
			chat.Last, chat.LatestID = m.At, m.ID
		}
	}
	return chat
}

// Chats is the chats the phone lists messages of.
func (c *Client) Chats(context.Context) ([]gm.Chat, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ids := map[string]bool{}
	for _, m := range c.msgs {
		ids[m.ChatID] = true
	}
	var list []gm.Chat
	for id := range ids {
		list = append(list, c.chatLocked(id))
	}
	slices.SortFunc(list, func(a, b gm.Chat) int { return cmp.Or(b.Last.Compare(a.Last), cmp.Compare(a.ID, b.ID)) })
	return list, nil
}

// Chat is one chat; one with a person is there for the asking.
func (c *Client) Chat(_ context.Context, id string) (gm.Chat, error) { return c.chat(id), nil }

// NewChat is the chat with a number that has none yet.
func (c *Client) NewChat(_ context.Context, number string) (gm.Chat, error) {
	return c.chat(address(number)), nil
}

// Messages is what the phone lists of a chat, newest first.
func (c *Client) Messages(_ context.Context, chat string, _ *gm.Page) ([]gm.Message, *gm.Page, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var list []gm.Message
	for _, m := range c.msgs {
		if m.ChatID == chat {
			list = append(list, m)
		}
	}
	slices.SortFunc(list, func(a, b gm.Message) int { return cmp.Or(b.At.Compare(a.At), cmp.Compare(b.ID, a.ID)) })
	return list, nil, nil
}

// Send hands the phone a text, which it sends as iMessage or SMS as it sees
// fit. It then says no more about it: that the phone took it is all there is.
func (c *Client) Send(ctx context.Context, to gm.Chat, m gm.Outgoing) error {
	switch {
	case to.Group:
		return errors.New("an iPhone sends no computer's message to a group")
	case m.File != "":
		return errors.New("an iPhone takes only text from a computer, no files")
	}
	l, err := c.up()
	if err != nil {
		return err
	}
	b, err := newBMessage(to.ID, m.Text)
	if err != nil {
		return err
	}
	if err := l.Push(ctx, b); errors.Is(err, errMaybe) {
		return gm.ErrUncertain
	} else if err != nil {
		return err
	}
	c.mu.Lock()
	handle := c.handle
	c.mu.Unlock()
	handle(&gm.Message{ID: "s" + m.TmpID, TmpID: m.TmpID, ChatID: to.ID, From: me, FromMe: true, At: time.Now().Truncate(time.Second), State: gm.Sent, Text: m.Text})
	return nil
}

// MarkRead marks what the phone lists of a chat read.
func (c *Client) MarkRead(ctx context.Context, chat, _ string) error {
	l, err := c.up()
	if err != nil {
		return err
	}
	c.mu.Lock()
	var handles []string
	for h, m := range c.msgs {
		if m.ChatID == chat && c.unread[h] {
			handles = append(handles, h)
		}
	}
	c.mu.Unlock()
	for _, h := range handles {
		if err := l.MarkRead(ctx, h); err != nil {
			return err
		}
		c.mu.Lock()
		c.unread[h] = false
		c.mu.Unlock()
	}
	return nil
}

// Unpair forgets the phone here. The Bluetooth pairing is the system's.
func (c *Client) Unpair(context.Context) error {
	p := c.phone
	p.Address = ""
	return p.Save(c.dir)
}
