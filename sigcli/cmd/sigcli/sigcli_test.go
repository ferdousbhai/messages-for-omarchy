package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sig"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigexport"
)

const (
	adaACI = "0a1b2c3d-0000-4000-8000-00000000000a"
	boACI  = "0a1b2c3d-0000-4000-8000-0000000000b0"
	samACI = "0a1b2c3d-0000-4000-8000-00000000000b"
	kaiACI = "0a1b2c3d-0000-4000-8000-00000000000d" // nobody the account knows
	t0     = uint64(1764300000000)
)

// world is one Signal account as the commands see it, made up. Nothing in
// these tests connects anywhere.
type world struct {
	mu       sync.Mutex
	self     sig.Self
	events   chan sig.Event
	kick     chan error // makes the connection end with this error
	sent     []string
	quoted   []string // "chat|author|sent|text" quoted on Send, in order
	names    []string // the device names links were made with
	shown    []string // the codes drawn
	linkErr  error
	up       bool
	sendTime uint64
	hold     chan struct{} // when set: nothing is delivered, or declared delivered, until it closes
	read     []string      // what Signal was told was read: "sender|[sent …]"
	blocked  []string
	deleted  []string // the chats the other devices were told to delete: "chat|[{author sent} …]"
	reported []string // the messages reported as spam: "sender|guid"
	spam     []string // the chats the other devices were told were spam
	edited   []string // "chat|targetSent|text" edited, in order
	editErr  error
	reacted  []string // "chat|author|targetSent|emoji|remove" reacted, in order
	reactErr error
}

func newWorld(aci, number string) *world {
	return &world{
		self: sig.Self{ACI: aci, Number: number, DeviceID: 2, ProfileKey: bytes.Repeat([]byte{1}, 32),
			MediaRootBackupKey: bytes.Repeat([]byte{9}, 32), GivenName: "Ada"},
		events: make(chan sig.Event, 64), kick: make(chan error, 1), sendTime: t0 + 1000,
	}
}

// signal is the accounts a test's clients reach: the one being linked, and
// the linked ones by ACI.
type signal struct {
	mu      sync.Mutex
	linking *world
	worlds  map[string]*world
}

type fakeClient struct {
	s   *signal
	dir string
}

func (c *fakeClient) world() *world {
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	if self, ok := sig.Linked(c.dir); ok {
		return c.s.worlds[self.ACI]
	}
	return c.s.linking
}

func (c *fakeClient) Self() (sig.Self, bool) {
	if _, ok := sig.Linked(c.dir); !ok {
		return sig.Self{}, false
	}
	return c.world().self, true
}

func (c *fakeClient) Link(_ context.Context, o sig.LinkOptions) (sig.Self, error) {
	w := c.world()
	if w == nil {
		return sig.Self{}, errors.New("the test has no account to link")
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.names = append(w.names, o.DeviceName)
	for _, url := range []string{"sgnl://linkdevice?uuid=1", "sgnl://linkdevice?uuid=2"} { // the first grows old
		o.ShowQR(url)
		w.shown = append(w.shown, url)
	}
	if w.linkErr != nil {
		return sig.Self{}, w.linkErr
	}
	data, _ := json.Marshal(map[string]any{"aci": w.self.ACI, "number": w.self.Number, "device_id": 2})
	if err := os.WriteFile(filepath.Join(c.dir, "self.json"), data, 0o600); err != nil {
		return sig.Self{}, err
	}
	os.WriteFile(filepath.Join(c.dir, "session.db"), []byte("made up"), 0o600)
	c.s.mu.Lock()
	c.s.worlds[w.self.ACI] = w
	c.s.mu.Unlock()
	return w.self, nil
}

func (c *fakeClient) Run(ctx context.Context, handle func(sig.Event) error) error {
	w := c.world()
	if w == nil {
		return sig.ErrLoggedOut
	}
	w.mu.Lock()
	w.up = true
	w.mu.Unlock()
	defer func() { w.mu.Lock(); w.up = false; w.mu.Unlock() }()
	if err := handle(&sig.Connection{State: sig.Connected}); err != nil {
		return err
	}
	drained := false
	for {
		// As Signal does: once what it held has been handed over, it says so.
		if w.hold != nil {
			select {
			case <-w.hold:
				w.hold = nil
			case <-ctx.Done():
				return nil
			}
		}
		if !drained && len(w.events) == 0 {
			drained = true
			if err := handle(&sig.QueueEmpty{}); err != nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case err := <-w.kick:
			return err // as the real client: it reports, and deletes nothing
		case ev := <-w.events:
			if err := handle(ev); err != nil {
				return err
			}
		}
	}
}

func (c *fakeClient) IsConnected() bool {
	w := c.world()
	if w == nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.up
}

func (c *fakeClient) Contact(_ context.Context, aci string) (sig.Person, error) {
	if aci == samACI {
		return sig.Person{ACI: samACI, Number: "+15550101", ProfileGiven: "Sam", ProfileFamily: "Okafor", Accepted: true}, nil
	}
	if aci == kaiACI { // a message request, as Signal's records have it
		return sig.Person{ACI: kaiACI, ProfileGiven: "Kai", ProfileFamily: "Lindqvist", Stranger: true}, nil
	}
	return sig.Person{ACI: aci, ProfileGiven: "Noor", Accepted: true}, nil
}

func (c *fakeClient) Group(context.Context, sig.Chat) (sig.Group, error) {
	return sig.Group{}, errors.New("no groups in this test")
}
func (c *fakeClient) Download(context.Context, sig.Attachment, *os.File) error { return sig.ErrGone }
func (c *fakeClient) TransferPending() bool                                    { return false }
func (c *fakeClient) Transfer(context.Context, func([]byte, func() ([]byte, error)) error) error {
	return sig.ErrNoTransfer
}
func (c *fakeClient) SkipTransfer(context.Context) error { return nil }
func (c *fakeClient) FreshGroup(ctx context.Context, chat sig.Chat) (sig.Group, error) {
	return c.Group(ctx, chat)
}
func (c *fakeClient) FindNumber(_ context.Context, n string) (sig.Person, bool) {
	return sig.Person{ACI: boACI}, n == "+15550777"
}

func (c *fakeClient) Send(_ context.Context, to sig.Chat, m sig.Outgoing) (sig.Sent, error) {
	w := c.world()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.sendTime++
	w.sent = append(w.sent, fmt.Sprintf("%s|%s|%s|%d", to.ACI, m.Text, filepath.Base(m.File), m.ExpireTimer))
	if m.Quote != nil {
		w.quoted = append(w.quoted, fmt.Sprintf("%s|%s|%d|%s", to.ACI, m.Quote.Target.AuthorACI, m.Quote.Target.Sent, m.Quote.Text))
	}
	return sig.Sent{Timestamp: w.sendTime, ExpireTimer: m.ExpireTimer}, nil
}

func (c *fakeClient) Edit(_ context.Context, to sig.Chat, targetSent uint64, m sig.Outgoing) (sig.Sent, error) {
	w := c.world()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.editErr != nil {
		return sig.Sent{}, w.editErr
	}
	w.sendTime = max(w.sendTime+1, targetSent+1)
	who := to.ACI
	if to.IsGroup() {
		who = to.GroupID
	}
	w.edited = append(w.edited, fmt.Sprintf("%s|%d|%s", who, targetSent, m.Text))
	return sig.Sent{Timestamp: w.sendTime, ExpireTimer: m.ExpireTimer}, nil
}

func (c *fakeClient) React(_ context.Context, to sig.Chat, target sig.Target, emoji string, remove bool) (sig.Sent, error) {
	w := c.world()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.reactErr != nil {
		return sig.Sent{}, w.reactErr
	}
	w.sendTime++
	who := to.ACI
	if to.IsGroup() {
		who = to.GroupID
	}
	w.reacted = append(w.reacted, fmt.Sprintf("%s|%s|%d|%s|%v", who, target.AuthorACI, target.Sent, emoji, remove))
	return sig.Sent{Timestamp: w.sendTime}, nil
}

func (c *fakeClient) MarkRead(_ context.Context, sender string, sent []uint64) error {
	w := c.world()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.read = append(w.read, fmt.Sprintf("%s|%v", sender, sent))
	return nil
}

func (c *fakeClient) Block(_ context.Context, aci string) error {
	w := c.world()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.blocked = append(w.blocked, aci)
	return nil
}

func (c *fakeClient) LeaveGroup(context.Context, sig.Chat) (bool, error) {
	return false, errors.New("no groups in this test")
}

func (c *fakeClient) DeleteChat(_ context.Context, chat sig.Chat, recent []sig.Target) error {
	w := c.world()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.deleted = append(w.deleted, fmt.Sprintf("%s|%v", chat.ACI, recent))
	return nil
}

func (c *fakeClient) ReportSpam(_ context.Context, sender, guid string, _ []byte) error {
	w := c.world()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.reported = append(w.reported, sender+"|"+guid)
	return nil
}

func (c *fakeClient) Spam(_ context.Context, chat sig.Chat) error {
	w := c.world()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.spam = append(w.spam, chat.ACI)
	return nil
}

func (c *fakeClient) Logout(context.Context) error {
	return os.Remove(filepath.Join(c.dir, "self.json"))
}
func (c *fakeClient) Close() error { return nil }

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
	signal *signal
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, base: t.TempDir(), signal: &signal{worlds: map[string]*world{}}}
	t.Setenv("HOME", filepath.Join(e.base, "home"))
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(e.base, "run"))
	t.Setenv("SIGCLI_ACCOUNT", "")
	old := newClient
	newClient = func(dir string, _ func(string, ...any)) (client, error) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		return &fakeClient{s: e.signal, dir: dir}, nil
	}
	t.Cleanup(func() { newClient = old })
	testOut.take()
	testErr.take()
	return e
}

func (e *env) dir() string { return filepath.Join(e.base, "Signal") }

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
		e.t.Fatalf("sigcli %s: %v\n%s", strings.Join(args, " "), err, testErr.String())
	}
	return out
}

// link links w as a new account.
func (e *env) link(w *world, args ...string) string {
	e.t.Helper()
	e.signal.mu.Lock()
	e.signal.linking = w
	e.signal.mu.Unlock()
	return e.ok(append([]string{"auth", "--idle-exit", "30ms"}, args...)...)
}

func text(from string, sent uint64, body string) *sig.Message {
	return &sig.Message{Chat: sig.Chat{ACI: samACI}, SenderACI: from, Timestamp: sent, ServerTimestamp: sent, ReceivedAt: sent, Body: body}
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

func TestAuthLinksAndMakesTheFolder(t *testing.T) {
	e := newEnv(t)
	w := newWorld(adaACI, "+1 (555) 010-0")
	w.events <- text(samACI, t0+1, "Tide's at six")
	out := e.link(w, "--json")
	var sum struct {
		Account, Dir, File string
		Chats, Messages    int
		New                int `json:"new_messages"`
	}
	data(t, out, &sum)
	root := filepath.Join(e.dir(), "+15550100")
	if sum.Account != "+15550100" || sum.Dir != root || sum.File != filepath.Join(root, "main.jsonl") || sum.Chats != 1 || sum.Messages != 1 || sum.New != 1 {
		t.Errorf("summary: %+v", sum)
	}
	// The phone lists this computer by what it is; the code was drawn, and
	// again when it grew old.
	if len(w.names) != 1 || !strings.HasPrefix(w.names[0], "sigcli (Omarchy ") || strings.Contains(w.names[0], "arm64") || strings.Contains(w.names[0], "amd64") {
		t.Errorf("device name: %v", w.names)
	}
	if len(w.shown) != 2 || strings.Count(testErr.String(), "Linked devices") != 2 || strings.Contains(out, "sgnl://") {
		t.Errorf("codes: %v", w.shown)
	}
	// A valid export, private, claimed by the account; the session moved
	// out of pending/.
	if problems, err := sigexport.VerifyFile(sum.File); err != nil || len(problems) > 0 {
		t.Errorf("validator: %v %v", problems, err)
	}
	for path, mode := range map[string]os.FileMode{root: 0o700, sum.File: 0o600, filepath.Join(root, "metadata.json"): 0o600, filepath.Join(root, ".sigcli"): 0o700} {
		if st, err := os.Stat(path); err != nil || st.Mode().Perm() != mode {
			t.Errorf("%s: %v %v", path, st, err)
		}
	}
	if id, _ := os.ReadFile(filepath.Join(root, ".sigcli", "account")); strings.TrimSpace(string(id)) != adaACI {
		t.Errorf(".sigcli/account: %q", id)
	}
	// The Signal folder is one a file sync leaves out: an empty .nosync at
	// its top, which a folder from before gets from the next sync.
	marker := filepath.Join(e.dir(), fsutil.NoSyncFile)
	if info, err := os.Stat(marker); err != nil || !info.Mode().IsRegular() || info.Size() != 0 {
		t.Errorf(".nosync: %v %v", info, err)
	}
	os.Remove(marker)
	e.ok("sync", "--idle-exit", "30ms")
	if _, err := os.Stat(marker); err != nil {
		t.Errorf(".nosync was not put back: %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.base, "store", "pending")); err == nil {
		t.Error("pending/ was left behind")
	}
	if _, ok := sig.Linked(filepath.Join(e.base, "store", "+15550100")); !ok {
		t.Error("the session is not in the account's store folder")
	}
	// Linked a second time: refused, and the first link stands.
	e.signal.linking = newWorld(adaACI, "+15550100")
	if _, err := e.run("auth"); !errors.Is(err, errAlreadyLinked) {
		t.Errorf("a second link: %v", err)
	}
	// A refusal from Signal is passed on.
	bad := newWorld(boACI, "+15550200")
	bad.linkErr = errors.New("the Signal account already has as many linked devices as it may")
	e.signal.linking = bad
	if _, err := e.run("auth"); err == nil || !strings.Contains(err.Error(), "as many linked devices") {
		t.Errorf("device limit: %v", err)
	}
}

func TestSyncChatsDoctor(t *testing.T) {
	e := newEnv(t)
	if _, err := e.run("sync"); !errors.Is(err, errUnlinked) {
		t.Errorf("sync before linking: %v", err)
	}
	var doc struct {
		SyncRunning bool `json:"sync_running"`
		Accounts    []struct {
			Account  string
			Linked   bool
			Messages int
			Valid    *bool `json:"valid_export"`
			Problems []string
		}
		Problems []string
	}
	data(t, e.ok("doctor", "--json"), &doc)
	if len(doc.Accounts) != 0 || len(doc.Problems) != 1 || !strings.Contains(doc.Problems[0], "sigcli auth") {
		t.Errorf("doctor before linking: %+v", doc)
	}
	if out := e.ok("chats", "--json"); !strings.Contains(out, `"data":[]`) {
		t.Errorf("chats before linking: %s", out)
	}

	w := newWorld(adaACI, "+15550100")
	e.link(w)
	w.events <- text(samACI, t0+1, "Tide's at six")
	w.events <- text(adaACI, t0+2, "See you there")
	gone := text(samACI, t0+3, "burn after reading")
	gone.ExpireTimer, gone.ExpireTimerVersion = 60, 1
	w.events <- gone
	out := e.ok("sync", "--idle-exit", "30ms")
	if !strings.Contains(out, "New messages: 2") {
		t.Errorf("sync: %s", out)
	}
	file, _ := os.ReadFile(filepath.Join(e.dir(), "+15550100", "main.jsonl"))
	if !strings.Contains(string(file), "See you there") || strings.Contains(string(file), "burn after reading") {
		t.Errorf("main.jsonl: %s", file)
	}

	var chats []chatRow
	data(t, e.ok("chats", "--json"), &chats)
	if len(chats) != 1 || chats[0].Name != "Sam Okafor" || chats[0].ID != "1" || chats[0].Recipient != "2" || chats[0].Kind != "contact" ||
		chats[0].Messages != 2 || chats[0].Last.UnixMilli() != int64(t0+2) || chats[0].Path != filepath.Join(e.dir(), "+15550100", "main.jsonl") {
		t.Errorf("chats: %+v", chats)
	}
	if out := e.ok("chats", "--query", "sam"); !strings.Contains(out, "Sam Okafor") || !strings.Contains(out, "contact") {
		t.Errorf("chats table: %s", out)
	}
	if out := e.ok("chats", "--query", "nobody", "--json"); !strings.Contains(out, `"data":[]`) {
		t.Errorf("a query that matches nothing: %s", out)
	}

	data(t, e.ok("doctor", "--json", "--verify"), &doc)
	if doc.SyncRunning || len(doc.Accounts) != 1 || !doc.Accounts[0].Linked || doc.Accounts[0].Messages != 2 || doc.Accounts[0].Valid == nil || !*doc.Accounts[0].Valid ||
		len(doc.Accounts[0].Problems) != 1 || !strings.Contains(doc.Accounts[0].Problems[0], "sync is not running") {
		t.Errorf("doctor: %+v", doc)
	}
	// A file that is no longer a valid export is said to be.
	os.WriteFile(filepath.Join(e.dir(), "+15550100", "main.jsonl"), append(file, []byte(`{"recipient":{"id":"1","self":{}}}`+"\n")...), 0o600)
	if out := e.ok("doctor", "--verify"); !strings.Contains(out, "not a valid Signal export") {
		t.Errorf("doctor --verify on a broken file: %s", out)
	}
	os.WriteFile(filepath.Join(e.dir(), "+15550100", "main.jsonl"), file, 0o600)

	// The folder renamed by hand is found by its record.
	if err := os.Rename(filepath.Join(e.dir(), "+15550100"), filepath.Join(e.dir(), "Personal")); err != nil {
		t.Fatal(err)
	}
	data(t, e.ok("chats", "--json", "--account", "Personal"), &chats)
	if len(chats) != 1 || chats[0].Account != "Personal" {
		t.Errorf("after the rename: %+v", chats)
	}
}

// A following sync serves `send` and `watch`, writes the bar's line, and
// ends for good, with the exit status that stops the service, when Signal
// drops the device or refuses the version.
func TestFollowSendWatchAndStop(t *testing.T) {
	for i, c := range []struct {
		name string
		kick error
		want error
		says string
	}{
		{"unlinked", sig.ErrLoggedOut, errUnlinked, "dropped this computer"},
		{"outdated", sig.ErrOutdated, errHalted, "too old"},
		// signalmeow cleared the device's keys: halted, with what to do.
		{"keys cleared", sig.ErrKeysCleared, errHalted, "keys were cleared by Signal's library after the server rejected a key upload; nothing more can be saved for this account until it is linked again: run `sigcli auth logout --account +15550100`, then `sigcli auth`"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			w := newWorld(adaACI, "+15550100")
			e.link(w)
			w.events <- text(samACI, t0+1, "Tide's at six")
			done := make(chan error, 1)
			go func() {
				root := newRoot()
				root.SetArgs([]string{"--store", filepath.Join(e.base, "store"), "--dir", e.dir(), "sync", "--follow"})
				done <- root.Execute()
			}()
			barFile := filepath.Join(e.base, "run", "messages", "signal.json")
			waitFor(t, "the bar's line", func() bool {
				b, _ := os.ReadFile(barFile)
				return strings.Contains(string(b), `"state":"connected","unread":1`)
			})
			if i == 0 {
				if b, _ := os.ReadFile(barFile); !strings.Contains(string(b), `"name":"+15550100"`) || !strings.Contains(string(b), `"folder":"`+e.dir()+`"`) {
					t.Errorf("bar: %s", b)
				}
				var doc struct {
					SyncRunning bool `json:"sync_running"`
					Accounts    []struct {
						Linked, Connected bool
						Problems          []string
					}
				}
				if out := e.ok("doctor"); !strings.Contains(out, "HISTORY") || !strings.Contains(out, "SPOOLED") || !strings.Contains(out, "RETRYING") || !strings.Contains(out, "LIBSIGNAL") || !strings.Contains(out, sig.LibsignalVersion) {
					t.Errorf("doctor does not show the history's state, the spools and libsignal: %s", out)
				}
				data(t, e.ok("doctor", "--json"), &doc)
				if !doc.SyncRunning || !doc.Accounts[0].Linked || !doc.Accounts[0].Connected || len(doc.Accounts[0].Problems) != 0 {
					t.Errorf("doctor beside the sync: %+v", doc)
				}
				// Another auth is told to stop the sync first.
				if _, err := e.run("auth"); !errors.Is(err, errAuthBusy) {
					t.Errorf("auth beside the sync: %v", err)
				}

				// watch, in the background, catching up from the start.
				watched := &lockedBuffer{}
				go func() {
					root := newRoot()
					root.SetOut(watched)
					root.SetArgs([]string{"--store", filepath.Join(e.base, "store"), "--dir", e.dir(), "watch", "--since", "1", "--include-mine", "--chat", "Sam Okafor"})
					root.Execute()
				}()
				waitFor(t, "watch catching up", func() bool { return strings.Contains(watched.String(), "Tide's at six") })

				// send, handed to the sync, which holds the store.
				var sent struct{ ID, Chat, Thread string }
				data(t, e.ok("send", "text", "--to", "1", "--message", "On my way", "--json"), &sent)
				if sent.Chat != "Sam Okafor" || sent.Thread != "1" || sent.ID != fmt.Sprintf("%d-1", t0+1001) {
					t.Errorf("sent: %+v", sent)
				}
				doc2 := filepath.Join(e.base, "chart.pdf")
				os.WriteFile(doc2, []byte("%PDF"), 0o600)
				if out := e.ok("send", "file", "--to", "Sam Okafor", "--file", doc2, "--caption", "the chart"); !strings.Contains(out, "to Sam Okafor") {
					t.Errorf("send file: %s", out)
				}
				e.ok("send", "text", "--to", "+1 555 0101", "--message", "by number")
				if got := strings.Join(w.sent, "\n"); got != samACI+"|On my way|.|0\n"+samACI+"|the chart|chart.pdf|0\n"+samACI+"|by number|.|0" {
					t.Errorf("sent to Signal:\n%s", got)
				}
				for _, bad := range [][]string{
					{"--to", "Nobody", "--message", "x"}, {"--to", "99", "--message", "x"}, {"--to", "+15559999", "--message", "x"},
				} {
					if _, err := e.run(append([]string{"send", "text"}, bad...)...); err == nil {
						t.Errorf("send %v went somewhere", bad)
					}
				}
				// Someone the account knows, in a chat sigcli has seen nothing
				// of: its timer is not known, so nothing is sent on a guess.
				for _, to := range []string{"+15550777", boACI} {
					if _, err := e.run("send", "text", "--to", to, "--message", "x"); err == nil || !strings.Contains(err.Error(), "disappearing messages") || !strings.Contains(err.Error(), "Transfer message history") {
						t.Errorf("send into a chat never seen (%s): %v", to, err)
					}
				}
				if len(w.sent) != 3 {
					t.Errorf("a refused send reached Signal: %v", w.sent)
				}
				waitFor(t, "watch printing what was sent", func() bool { return strings.Contains(watched.String(), "by number") })
				lines := strings.Split(strings.TrimSpace(watched.String()), "\n")
				var first struct {
					Source, Account, ID, Thread, Chat, From, Kind, Text, Ref string
					FromMe                                                   bool `json:"from_me"`
					At                                                       int64
				}
				if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
					t.Fatalf("%q: %v", lines[0], err)
				}
				if first.Source != "signal" || first.Account != "+15550100" || first.ID != fmt.Sprintf("%d-2", t0+1) || first.Thread != "1" || first.Chat != "Sam Okafor" ||
					first.From != "Sam Okafor" || first.FromMe || first.Kind != "text" || first.Text != "Tide's at six" || first.At != int64(t0+1) ||
					first.Ref != filepath.Join(e.dir(), "+15550100", "main.jsonl") {
					t.Errorf("watch line: %+v", first)
				}
				if len(lines) != 4 || !strings.Contains(lines[3], `"from_me":true`) {
					t.Errorf("watch lines: %v", lines)
				}
			}

			// Signal ends it.
			w.kick <- c.kick
			select {
			case err := <-done:
				if !errors.Is(err, c.want) {
					t.Errorf("the sync ended with %v, want %v", err, c.want)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the sync did not end")
			}
			if _, err := os.Stat(barFile); err == nil {
				t.Error("the bar's line was left behind")
			}
			out := e.ok("doctor")
			if !strings.Contains(out, c.says) || !strings.Contains(out, "PROBLEM:") {
				t.Errorf("doctor after: %s", out)
			}
			if i == 0 {
				// What was sent is in the file, as the account's own messages.
				file, _ := os.ReadFile(filepath.Join(e.dir(), "+15550100", "main.jsonl"))
				if strings.Count(string(file), `"outgoing":{`) != 3 || !strings.Contains(string(file), `"body":"On my way"`) {
					t.Errorf("main.jsonl: %s", file)
				}
				if _, err := e.run("watch"); !errors.Is(err, errNoSync) {
					t.Errorf("watch without a sync: %v", err)
				}
			}
			// Nothing of the session was deleted on Signal's say-so; and a
			// session Signal dropped gives way to a new link of the account.
			if _, ok := sig.Linked(filepath.Join(e.base, "store", "+15550100")); !ok {
				t.Error("the session was removed when the sync stopped")
			}
			if c.kick == sig.ErrLoggedOut {
				testErr.take()
				e.link(w)
				if said := testErr.String(); !strings.Contains(said, "may still be listed on the phone") {
					t.Errorf("replacing a dropped session did not say the old device may still be listed: %s", said)
				}
				if out := e.ok("doctor"); strings.Contains(out, "dropped this computer") {
					t.Errorf("doctor after linking again: %s", out)
				}
			}
		})
	}
}

func TestLogoutAndSeveralAccounts(t *testing.T) {
	e := newEnv(t)
	ada, bo := newWorld(adaACI, "+15550100"), newWorld(boACI, "")
	// A folder kept from an earlier installation, its store gone: what its
	// last session left (a wait for a history, two days old) is not the
	// first link's.
	kept := filepath.Join(e.dir(), "+15550100", ".sigcli")
	os.MkdirAll(kept, 0o700)
	os.WriteFile(filepath.Join(kept, "account"), []byte(adaACI+"\n"), 0o600)
	os.WriteFile(filepath.Join(kept, "transfer-since"), []byte("1700000000\n"), 0o600)
	e.link(ada)
	if _, err := os.Stat(filepath.Join(kept, "transfer-since")); err == nil {
		t.Error("a first link into a kept folder took over an old session's wait for a history")
	}
	e.link(bo) // an account without a number is named by its id
	ada.events <- text(samACI, t0+1, "for Ada")
	bo.events <- text(samACI, t0+2, "for Bo")
	e.ok("sync", "--idle-exit", "30ms")
	var chats []chatRow
	data(t, e.ok("chats", "--json"), &chats)
	if len(chats) != 2 || chats[0].Account != "+15550100" || chats[1].Account != boACI {
		t.Errorf("chats of two accounts: %+v", chats)
	}
	data(t, e.ok("chats", "--json", "--account", "+1 555 0100"), &chats)
	if len(chats) != 1 {
		t.Errorf("one account's chats: %+v", chats)
	}
	// Which account sends has to be said.
	if _, err := e.run("send", "text", "--to", "1", "--message", "x"); err == nil || !strings.Contains(err.Error(), "--account") {
		t.Errorf("send with two accounts: %v", err)
	}
	e.ok("send", "text", "--to", "1", "--message", "from Bo", "--account", boACI)
	if len(bo.sent) != 1 || len(ada.sent) != 0 {
		t.Errorf("sent: %v %v", ada.sent, bo.sent)
	}

	// What a session knows of itself: none of it outlives the session.
	meta := filepath.Join(e.dir(), "+15550100", ".sigcli")
	stale := func() {
		for _, name := range []string{"spool.jsonl", "retry.jsonl", "transfer-failures"} {
			os.WriteFile(filepath.Join(meta, name), []byte("{}\n"), 0o600)
		}
		// A first attempt at a history transfer, abandoned long ago.
		os.WriteFile(filepath.Join(meta, "transfer-since"), []byte(fmt.Sprintln(time.Now().Add(-48*time.Hour).Unix())), 0o600)
	}
	asFirst := func(when string) {
		t.Helper()
		for _, name := range []string{"spool.jsonl", "retry.jsonl", "transfer-failures", "transfer-since"} {
			if _, err := os.Stat(filepath.Join(meta, name)); err == nil {
				t.Errorf("%s: %s is still there", when, name)
			}
		}
		if raw, _ := os.ReadFile(filepath.Join(meta, "unread.json")); strings.Contains(string(raw), "timer_seen") {
			t.Errorf("%s: a chat's timer is still taken for seen: %s", when, raw)
		}
		if raw, _ := os.ReadFile(filepath.Join(meta, "status.json")); strings.Contains(string(raw), "halted") || strings.Contains(string(raw), "logged_out") || strings.Contains(string(raw), "history_") {
			t.Errorf("%s: the old session's status: %s", when, raw)
		}
	}
	if raw, _ := os.ReadFile(filepath.Join(meta, "unread.json")); !strings.Contains(string(raw), "timer_seen") {
		t.Fatalf("the first session saw no timer: %s", raw)
	}
	stale()
	e.ok("auth", "logout", "--account", "+15550100")
	asFirst("after logout")
	stale() // and whatever else was left lying about
	if _, ok := sig.Linked(filepath.Join(e.base, "store", "+15550100")); ok {
		t.Error("still linked after logout")
	}
	if _, err := os.Stat(filepath.Join(e.dir(), "+15550100", "main.jsonl")); err != nil {
		t.Error("logout removed the folder")
	}
	// The other account carries on alone, and needs no --account now.
	e.ok("send", "text", "--to", "1", "--message", "again")
	if len(bo.sent) != 2 {
		t.Errorf("sent after the other's logout: %v", bo.sent)
	}
	// Linked again, the account takes up its folder.
	e.link(ada)
	if file, _ := os.ReadFile(filepath.Join(e.dir(), "+15550100", "main.jsonl")); !strings.Contains(string(file), "for Ada") {
		t.Errorf("after linking again: %s", file)
	}
	asFirst("after linking again")
	// So a message is not sent into the old chat on the old session's word.
	if _, err := e.run("send", "text", "--to", "1", "--message", "x", "--account", "+15550100"); err == nil || !strings.Contains(err.Error(), "disappearing messages") {
		t.Errorf("send on a timer only the old session saw: %v", err)
	}
}

func TestSkillCompletionAndHelp(t *testing.T) {
	e := newEnv(t)
	if out := e.ok("skill", "show"); !strings.Contains(out, "references/writing-and-limits.md") {
		t.Errorf("skill show: %.200s", out)
	}
	e.ok("skill", "install")
	if got, err := os.ReadFile(filepath.Join(e.base, "home", ".agents", "skills", "sigcli", "SKILL.md")); err != nil || !bytes.Contains(got, []byte("name: sigcli")) {
		t.Errorf("installed skill: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(e.base, "home", ".agents", "skills", "sigcli", "references", "writing-and-limits.md")); err != nil || !bytes.Contains(got, []byte("## Limits: what the folders do not tell you")) {
		t.Errorf("installed reference: %v", err)
	}
	e.ok("skill", "remove")
	for _, shell := range []string{"bash", "zsh", "fish"} {
		root := newRoot()
		var buf bytes.Buffer
		root.SetOut(&buf)
		root.SetArgs([]string{"completion", shell})
		if err := root.Execute(); err != nil || !strings.Contains(buf.String()+testOut.take(), "sigcli") {
			t.Errorf("completion %s: %v", shell, err)
		}
	}
	if deviceName() == "" || !strings.HasPrefix(deviceName(), "sigcli (Omarchy ") {
		t.Errorf("device name %q", deviceName())
	}
}

// A one-shot sync does not take silence for "done" before Signal has said
// that its backlog is delivered: a backlog slow to start is still saved.
func TestSyncWaitsForSignalsBacklogBeforeCallingItQuiet(t *testing.T) {
	e := newEnv(t)
	w := newWorld(adaACI, "+15550100")
	e.link(w)
	// Signal is slow: the first message comes well after the idle time.
	go func() {
		time.Sleep(60 * time.Millisecond)
		w.events <- text(samACI, t0+1, "late, but held for this device all along")
	}()
	w.hold = make(chan struct{}) // the backlog is not declared delivered until the test says
	go func() {
		for len(w.events) == 0 {
			time.Sleep(5 * time.Millisecond)
		}
		close(w.hold)
	}()
	out := e.ok("sync", "--idle-exit", "20ms")
	if !strings.Contains(out, "New messages: 1") {
		t.Errorf("the sync ended before the backlog came: %s", out)
	}
}

func TestSendToBarePlusDoesNotPanicAndThreadMatchesRecipient(t *testing.T) {
	e := newEnv(t)
	w := newWorld(adaACI, "+15550100")
	e.link(w)
	w.events <- text(samACI, t0+1, "hi")
	note := &sig.Message{Chat: sig.Chat{ACI: adaACI}, SenderACI: adaACI, Timestamp: t0 + 2, ServerTimestamp: t0 + 2, ReceivedAt: t0 + 2, Body: "note to self"}
	w.events <- note
	e.ok("sync", "--idle-exit", "30ms")

	if _, err := e.run("send", "text", "--to", "+", "--message", "oops"); err == nil {
		t.Fatal("send --to + unexpectedly succeeded")
	}
	raw := e.ok("send", "text", "--to", "Sam Okafor", "--message", "reply", "--json")
	var env struct {
		Data struct {
			Thread string `json:"thread"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		t.Fatal(err)
	}
	var samID string
	for _, r := range e.chats() {
		if r.Name == "Sam Okafor" {
			samID = r.ID
		}
	}
	if env.Data.Thread != samID || samID == "" {
		t.Fatalf("sent.thread = %q, want Sam Okafor's chat id %q", env.Data.Thread, samID)
	}
}
