package app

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
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/skill"
	"github.com/ferdousbhai/messages-for-omarchy/texts/internal/gm"
	"github.com/ferdousbhai/messages-for-omarchy/texts/internal/tool"
)

// phone is an Android phone as the commands see it, made up. Nothing in
// these tests connects anywhere.
type phone struct {
	id string

	mu       sync.Mutex
	up       bool
	silent   bool // the line is up, but it answers nothing
	chats    []gm.Chat
	msgs     map[string][]gm.Message // by chat, oldest first
	pages    map[*gm.Page]int        // where a page ends
	handle   func(any)
	kick     chan error // ends the connection with this error
	next     int
	how      string   // how sends go: "" sent, "failed", "silent", "uncertain", "refused", "nameless" (sent, without its TmpID)
	did      []string // what the phone was asked to change, in order
	asked    int      // pages of messages asked for
	files    map[string]string
	noUpload bool
}

var day = time.Date(2026, 11, 28, 9, 0, 0, 0, time.Local)

func newPhone(id string) *phone {
	return &phone{id: id, msgs: map[string][]gm.Message{}, pages: map[*gm.Page]int{}, kick: make(chan error, 1), next: 100, files: map[string]string{}}
}

var (
	me   = gm.Person{ID: "1", Number: "+15550100", Me: true}
	sam  = gm.Person{ID: "2", Name: "Sam Okafor", Number: "+15550142", Contact: true}
	noor = gm.Person{ID: "3", Name: "Noor Haddad", Number: "+15550143", Contact: true}
)

func (p *phone) chat(id string, people ...gm.Person) *gm.Chat {
	p.chats = append(p.chats, gm.Chat{ID: id, People: append([]gm.Person{me}, people...), Group: len(people) > 1, Outgoing: me.ID})
	return &p.chats[len(p.chats)-1]
}

func (p *phone) find(id string) *gm.Chat {
	i := slices.IndexFunc(p.chats, func(c gm.Chat) bool { return c.ID == id })
	if i < 0 {
		return nil
	}
	return &p.chats[i]
}

// says puts a message in a chat, before anything is connected.
func (p *phone) says(chat string, from gm.Person, at time.Time, text string) *gm.Message {
	p.next++
	m := gm.Message{ID: strconv.Itoa(p.next), ChatID: chat, From: from, FromMe: from.Me, At: at, State: gm.Received, Text: text}
	if from.Me {
		m.State = gm.Sent
	}
	p.msgs[chat] = append(p.msgs[chat], m)
	c := p.find(chat)
	c.LatestID, c.Last = m.ID, at
	return &p.msgs[chat][len(p.msgs[chat])-1]
}

// live is says for a message that arrives while connected.
func (p *phone) live(chat string, from gm.Person, text string, edit func(*gm.Message)) gm.Message {
	p.mu.Lock()
	m := p.says(chat, from, time.Now().Truncate(time.Second), text)
	if edit != nil {
		edit(m)
	}
	c, sent, h := *p.find(chat), *m, p.handle
	p.mu.Unlock()
	h(&c)
	h(&sent)
	return sent
}

type fakeClient struct{ p *phone }

func (c fakeClient) IsConnected() bool { c.p.mu.Lock(); defer c.p.mu.Unlock(); return c.p.up }

func (c fakeClient) Run(ctx context.Context, handle func(any)) error {
	c.p.mu.Lock()
	c.p.up, c.p.handle = true, handle
	c.p.mu.Unlock()
	defer func() { c.p.mu.Lock(); c.p.up = false; c.p.mu.Unlock() }()
	handle(gm.Connection{Up: true})
	handle(gm.CatchUp{})
	select {
	case <-ctx.Done():
		return nil
	case err := <-c.p.kick:
		return err
	}
}

func (c fakeClient) Chats(context.Context) ([]gm.Chat, error) {
	c.p.mu.Lock()
	defer c.p.mu.Unlock()
	if c.p.silent {
		return nil, gm.ErrUncertain
	}
	return slices.Clone(c.p.chats), nil
}

func (c fakeClient) Chat(_ context.Context, id string) (gm.Chat, error) {
	c.p.mu.Lock()
	defer c.p.mu.Unlock()
	if x := c.p.find(id); x != nil {
		return *x, nil
	}
	return gm.Chat{ID: id, Deleted: true}, nil
}

func (c fakeClient) NewChat(_ context.Context, number string) (gm.Chat, error) {
	c.p.mu.Lock()
	defer c.p.mu.Unlock()
	return *c.p.chat("90"+number[len(number)-2:], gm.Person{ID: "9", Number: number}), nil
}

// Messages hands out two at a time, newest first, as the phone does.
func (c fakeClient) Messages(_ context.Context, chat string, from *gm.Page) ([]gm.Message, *gm.Page, error) {
	c.p.mu.Lock()
	defer c.p.mu.Unlock()
	c.p.asked++
	all := c.p.msgs[chat]
	end := len(all)
	if from != nil {
		end = c.p.pages[from]
	}
	start := max(0, end-2)
	page := slices.Clone(all[start:end])
	slices.Reverse(page)
	if start == 0 {
		return page, nil, nil
	}
	next := &gm.Page{}
	c.p.pages[next] = start
	return page, next, nil
}

func (c fakeClient) Send(_ context.Context, to gm.Chat, m gm.Outgoing) error {
	c.p.mu.Lock()
	how, h := c.p.how, c.p.handle
	c.p.did = append(c.p.did, fmt.Sprintf("send|%s|%s|%s|%s", to.ID, m.Text, filepath.Base(m.File), m.ReplyTo))
	switch how {
	case "refused":
		c.p.mu.Unlock()
		return gm.ErrNotConnected
	case "uncertain":
		c.p.mu.Unlock()
		return gm.ErrUncertain
	case "silent":
		c.p.mu.Unlock()
		return nil
	}
	x := c.p.says(to.ID, me, time.Now().Truncate(time.Second), m.Text)
	x.TmpID, x.ReplyTo, x.RCS = m.TmpID, m.ReplyTo, to.RCS
	if how == "nameless" {
		x.TmpID = ""
	}
	if m.File != "" {
		b, _ := os.ReadFile(m.File)
		c.p.files["up"+x.ID] = string(b)
		x.Media = []gm.Media{{Part: "p", ID: "up" + x.ID, Mime: "application/pdf", Name: filepath.Base(m.File), Size: int64(len(b))}}
	}
	sending, done := *x, *x
	sending.State = gm.Sending
	if how == "failed" {
		x.State, x.Why = gm.Failed, "no signal"
		done = *x
	}
	c.p.mu.Unlock()
	go func() { h(&sending); h(&done) }()
	return nil
}

func (p *phone) note(format string, args ...any) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.did = append(p.did, fmt.Sprintf(format, args...))
	return nil
}

func (p *phone) took() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	d := p.did
	p.did = nil
	return d
}

func (c fakeClient) React(_ context.Context, in gm.Chat, id, emoji, had string) error {
	return c.p.note("react|%s|%s|%s|%s", in.ID, id, emoji, had)
}
func (c fakeClient) MarkRead(_ context.Context, chat, id string) error {
	return c.p.note("read|%s|%s", chat, id)
}
func (c fakeClient) DeleteChat(_ context.Context, ch gm.Chat) error {
	c.p.mu.Lock()
	c.p.chats = slices.DeleteFunc(c.p.chats, func(x gm.Chat) bool { return x.ID == ch.ID })
	c.p.mu.Unlock()
	return c.p.note("delete|%s", ch.ID)
}
func (c fakeClient) Leave(_ context.Context, ch gm.Chat) error { return c.p.note("leave|%s", ch.ID) }
func (c fakeClient) Block(_ context.Context, ch gm.Chat, report bool) error {
	return c.p.note("block|%s|%v", ch.ID, report)
}

func (c fakeClient) Download(_ context.Context, m gm.Media, w io.Writer) error {
	c.p.mu.Lock()
	b, ok := c.p.files[m.ID]
	c.p.mu.Unlock()
	if !ok {
		return errors.New("no such file")
	}
	_, err := io.WriteString(w, b)
	return err
}

func (c fakeClient) Upload(_ context.Context, msg, part string) (gm.Message, error) {
	c.p.mu.Lock()
	defer c.p.mu.Unlock()
	if c.p.noUpload {
		return gm.Message{}, errors.New("the phone no longer has the file")
	}
	c.p.files["full"+msg] = "the whole file"
	return gm.Message{Media: []gm.Media{{Part: part, ID: "full" + msg, Mime: "image/png"}}}, nil
}

func (c fakeClient) Unpair(context.Context) error { return errors.New("replaced in newEnv") }

type unpairing struct {
	fakeClient
	dir string
}

func (c unpairing) Unpair(context.Context) error {
	return os.Remove(filepath.Join(c.dir, "session.json"))
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) take() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.buf.String()
	b.buf.Reset()
	return s
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

var testOut, testErr = &lockedBuffer{}, &lockedBuffer{}

func init() {
	stdout, stderr = testOut, testErr
	tick, reconnectAfter = 10*time.Millisecond, 10*time.Millisecond
}

type env struct {
	t      *testing.T
	base   string
	phones map[string]*phone
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, base: t.TempDir(), phones: map[string]*phone{}}
	t.Setenv("HOME", filepath.Join(e.base, "home"))
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(e.base, "run"))
	t.Setenv("GMSGCLI_ACCOUNT", "")
	use(tool.GoogleMessages, "0", skill.Skill{})
	oldClient, oldPair, oldID := newClient, pair, phoneID
	phoneID = func(dir string) string {
		b, _ := os.ReadFile(filepath.Join(dir, "session.json"))
		return string(b)
	}
	newClient = func(dir string, _ func(string, ...any)) (client, error) {
		return unpairing{fakeClient{e.phones[phoneID(dir)]}, dir}, nil
	}
	t.Cleanup(func() { newClient, pair, phoneID = oldClient, oldPair, oldID })
	testOut.take()
	testErr.take()
	return e
}

func (e *env) dir(p ...string) string {
	return filepath.Join(append([]string{e.base, tool.Current.Messenger}, p...)...)
}

// run runs one command and returns what it printed.
func (e *env) run(args ...string) (string, error) {
	root := newRoot()
	root.SetArgs(append([]string{"--store", filepath.Join(e.base, "store"), "--dir", e.dir()}, args...))
	err := root.Execute()
	return testOut.take(), err
}

func (e *env) ok(args ...string) string {
	e.t.Helper()
	out, err := e.run(args...)
	if err != nil {
		e.t.Fatalf("gmsgcli %s: %v\n%s", strings.Join(args, " "), err, testErr.String())
	}
	return out
}

// pair pairs with p.
func (e *env) pair(p *phone, args ...string) string {
	e.t.Helper()
	e.phones[p.id] = p
	pair = func(_ context.Context, dir string, o gm.PairOptions) error {
		o.Say("Sign in")
		o.Emoji("🕊️")
		return os.WriteFile(filepath.Join(dir, "session.json"), []byte(p.id), 0o600)
	}
	return e.ok(append([]string{"auth", "--idle-exit", "30ms"}, args...)...)
}

// follow runs `sync --follow` until the test ends or stop is called.
func (e *env) follow() (stop func()) {
	e.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	old := signalContext
	first := true
	signalContext = func() (context.Context, context.CancelFunc) {
		if first {
			first = false
			return ctx, func() {}
		}
		return context.WithTimeout(context.Background(), 20*time.Second)
	}
	done := make(chan struct{})
	go func() { defer close(done); _, _ = e.run("sync", "--follow") }()
	var once sync.Once
	stop = func() { once.Do(func() { cancel(); <-done; signalContext = old }) }
	e.t.Cleanup(stop)
	waitFor(e.t, "the sync's start", func() bool { return strings.Contains(testErr.String(), "Ctrl+C to stop.") })
	return stop
}

func data(t *testing.T, out string, into any) {
	t.Helper()
	var env struct {
		Success bool            `json:"ok"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil || !env.Success {
		t.Fatalf("%q: %v", out, err)
	}
	if err := json.Unmarshal(env.Data, into); err != nil {
		t.Fatalf("%s: %v", env.Data, err)
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for i := 0; !cond(); i++ {
		if i > 500 {
			t.Fatalf("%s did not happen\n%s", what, testErr.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}
