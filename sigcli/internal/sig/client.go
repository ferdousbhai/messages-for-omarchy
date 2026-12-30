package sig

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	_ "github.com/mattn/go-sqlite3" // signalmeow's store is SQL; this is its SQLite driver
	"github.com/rs/zerolog"
	"go.mau.fi/mautrix-signal/pkg/libsignalgo"
	"go.mau.fi/mautrix-signal/pkg/signalmeow"
	"go.mau.fi/mautrix-signal/pkg/signalmeow/events"
	"go.mau.fi/mautrix-signal/pkg/signalmeow/protobuf/signalpb"
	"go.mau.fi/mautrix-signal/pkg/signalmeow/store"
	"go.mau.fi/mautrix-signal/pkg/signalmeow/types"
	"go.mau.fi/mautrix-signal/pkg/signalmeow/web"
	"go.mau.fi/util/dbutil"
	"google.golang.org/protobuf/proto"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
)

const (
	sessionFile = "session.db"
	selfFile    = "self.json"
)

// Options opens a Client.
type Options struct {
	// Dir is the account's folder in the store: it holds session.db,
	// signalmeow's database (keys, sessions, contacts), one account each.
	Dir string
	// Logf gets signalmeow's warnings and errors, a line each.
	Logf func(format string, args ...any)
}

// Client is one account's device.
type Client struct {
	opts      Options
	log       zerolog.Logger
	db        *sql.DB
	container *store.Container
	dev       *store.Device // nil until linked

	mu  sync.Mutex
	cli *signalmeow.Client // while Run is connected
	up  bool
}

// logWriter hands zerolog's lines to Logf.
type logWriter struct {
	logf func(string, ...any)
}

func (w logWriter) Write(p []byte) (int, error) {
	var line struct {
		Level, Message, Error string
	}
	if json.Unmarshal(p, &line) != nil {
		return len(p), nil
	}
	msg := line.Message
	if line.Error != "" {
		msg += ": " + line.Error
	}
	w.logf("signal: %s", msg)
	return len(p), nil
}

// Open opens the account's store, making it if need be. It does not
// connect.
func Open(opts Options) (*Client, error) {
	if err := fsutil.EnsurePrivateDir(opts.Dir); err != nil {
		return nil, err
	}
	c := &Client{opts: opts, log: zerolog.Nop()}
	if opts.Logf != nil {
		c.log = zerolog.New(logWriter{opts.Logf}).Level(zerolog.WarnLevel)
	}
	path := filepath.Join(opts.Dir, sessionFile)
	// Made here, private, before SQLite would make it with the umask's mode.
	if f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600); err != nil {
		return nil, err
	} else {
		f.Close()
	}
	db, err := sql.Open("sqlite3", "file:"+path+"?_foreign_keys=on&_journal_mode=WAL&_busy_timeout=10000")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	c.db = db
	wrapped, err := dbutil.NewWithDB(db, "sqlite3")
	if err != nil {
		db.Close()
		return nil, err
	}
	c.container = store.NewStore(wrapped, dbutil.ZeroLogger(c.log))
	ctx := context.Background()
	if err := c.container.Upgrade(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	devices, err := c.container.GetAllDevices(ctx)
	if err != nil {
		db.Close()
		return nil, err
	}
	if len(devices) > 0 {
		c.dev = devices[0]
		// A link made but not recorded (a stop at the wrong moment) is
		// recorded now, so that every command sees it, logout included.
		if _, ok := Linked(opts.Dir); !ok && c.dev.IsDeviceLoggedIn() {
			if err := c.writePeek(); err != nil {
				db.Close()
				return nil, err
			}
		}
	}
	return c, nil
}

// Close closes the store.
func (c *Client) Close() error { return c.db.Close() }

func selfOf(d *store.DeviceData) Self {
	s := Self{ACI: d.ACI.String(), PNI: uuidText(d.PNI), Number: d.Number, DeviceID: d.DeviceID}
	if d.MediaRootBackupKey != nil {
		s.MediaRootBackupKey = d.MediaRootBackupKey.Slice()
	}
	if r := d.AccountRecord; r != nil {
		s.GivenName, s.FamilyName, s.ProfileKey = r.GetGivenName(), r.GetFamilyName(), r.GetProfileKey()
	}
	return s
}

// Self is the linked account; false when the store holds no device Signal
// would accept (never linked, or logged out).
func (c *Client) Self() (Self, bool) {
	if c.dev == nil || !c.dev.IsDeviceLoggedIn() {
		return Self{}, false
	}
	s := selfOf(&c.dev.DeviceData)
	if len(s.ProfileKey) == 0 {
		if key, err := c.dev.RecipientStore.MyProfileKey(context.Background()); err == nil && key != nil {
			s.ProfileKey = key[:]
		}
	}
	return s, true
}

// peek is self.json: who the folder is linked as, without any key, so that
// a command can tell without opening a database the sync has open.
type peek struct {
	ACI      string `json:"aci"`
	PNI      string `json:"pni,omitempty"`
	Number   string `json:"number,omitempty"`
	DeviceID int    `json:"device_id"`
}

func (c *Client) writePeek() error {
	s := selfOf(&c.dev.DeviceData)
	data, _ := json.Marshal(peek{ACI: s.ACI, PNI: s.PNI, Number: s.Number, DeviceID: s.DeviceID})
	return fsutil.WriteFile(filepath.Join(c.opts.Dir, selfFile), "", 0o600, data)
}

// Linked reports who the store folder dir is linked as, without opening
// its database: false when it never was, or no longer is.
func Linked(dir string) (Self, bool) {
	data, err := os.ReadFile(filepath.Join(dir, selfFile))
	var p peek
	if err != nil || json.Unmarshal(data, &p) != nil || p.ACI == "" {
		return Self{}, false
	}
	return Self{ACI: p.ACI, PNI: p.PNI, Number: p.Number, DeviceID: p.DeviceID}, true
}

// LinkOptions links a device.
type LinkOptions struct {
	DeviceName string           // what the phone lists this device as
	ShowQR     func(url string) // draws each code; a code lasts under a minute and is replaced
}

// How long a code is shown before a new one is asked for, and how many
// times: Signal closes the linking connection after a minute.
var (
	qrRefresh   = 45 * time.Second
	qrRefreshes = 20
)

// linkError says a refused link in words.
func linkError(err error) error {
	var le signalmeow.DeviceLinkError
	if !errors.As(err, &le) {
		return err
	}
	switch le.StatusCode {
	case http.StatusConflict:
		return errors.New("Signal refused the link: this sigcli lacks something the account's other devices need; update sigcli")
	case http.StatusLengthRequired:
		return errors.New("the Signal account already has as many linked devices as it may: remove one on the phone (Settings → Linked devices) and run `sigcli auth` again")
	case http.StatusForbidden:
		return errors.New("Signal refused the code (it was used already, or is too old): run `sigcli auth` again")
	case http.StatusTooManyRequests:
		return errors.New("Signal is limiting how often devices may be linked: wait a while, then run `sigcli auth` again")
	}
	return err
}

// provision is signalmeow.PerformProvisioning; tests put a made-up one in
// its place.
var provision = signalmeow.PerformProvisioning

// Link makes this store a linked device of the Signal account whose phone
// scans the code. The phone is offered "Transfer message history"; if its
// owner takes that, TransferPending is true afterwards.
func (c *Client) Link(ctx context.Context, o LinkOptions) (Self, error) {
	ctx = c.log.WithContext(ctx)
	for try := 0; try < qrRefreshes; try++ {
		attempt, cancel := context.WithCancel(ctx)
		ch := provision(attempt, c.container, o.DeviceName, true)
		data, again, err := awaitLink(attempt, ch, o.ShowQR)
		cancel()
		switch {
		case err != nil:
			return Self{}, linkError(err)
		case again:
			continue
		}
		dev, err := c.container.DeviceByACI(ctx, data.ACI)
		if err != nil || dev == nil {
			return Self{}, fmt.Errorf("the link was made but its device was not stored: %v", err)
		}
		c.dev = dev
		if err := c.writePeek(); err != nil {
			return Self{}, err
		}
		return selfOf(&dev.DeviceData), nil
	}
	return Self{}, errors.New("the code was not scanned in time; run `sigcli auth` again")
}

// awaitLink follows one provisioning attempt: the code is shown, and then
// either the phone scans it (data), or the code grows old (again).
func awaitLink(ctx context.Context, ch chan signalmeow.ProvisioningResponse, show func(string)) (data *store.DeviceData, again bool, err error) {
	old := time.NewTimer(qrRefresh)
	defer old.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, false, ctx.Err()
		case <-old.C:
			return nil, true, nil
		case resp, ok := <-ch:
			switch {
			case !ok:
				return nil, false, errors.New("linking ended without an answer from Signal")
			case resp.Err != nil || resp.State == signalmeow.StateProvisioningError:
				if resp.Err == nil {
					resp.Err = errors.New("linking failed")
				}
				return nil, false, resp.Err
			case resp.State == signalmeow.StateProvisioningURLReceived:
				if show != nil {
					show(resp.ProvisioningURL)
				}
			case resp.State == signalmeow.StateProvisioningDataReceived:
				return resp.ProvisioningData, false, nil
			}
		}
	}
}

func (c *Client) client() *signalmeow.Client {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cli
}

// IsConnected reports whether Run has a connection to Signal right now.
func (c *Client) IsConnected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cli != nil && c.up
}

// verdict is what a connection status means for Run: carry on (nil, false),
// or stop with an error (retry: the caller may run again later).
func verdict(st signalmeow.SignalConnectionStatus) (err error, stop bool) {
	var status web.HTTPStatusError
	if errors.As(st.Err, &status) && status.StatusCode == 499 {
		return ErrOutdated, true
	}
	switch st.Event {
	case signalmeow.SignalConnectionEventLoggedOut:
		return ErrLoggedOut, true
	case signalmeow.SignalConnectionEventFatalError:
		return fmt.Errorf("the connection to Signal failed for good: %w", st.Err), true
	}
	return nil, false
}

// How sure "Signal no longer accepts this device" has to be before Run
// says so: that many answers in a row, each on a connection of its own,
// with a pause between. One 401, 403 or 422 can be a server having a bad
// moment, and acting on a wrong guess would end a working link.
var (
	unlinkedAnswers = 3
	unlinkedPause   = 30 * time.Second
)

// Run connects and stays connected (signalmeow reconnects by itself),
// handing every event to handle, until ctx ends (nil) or the connection
// ends for good: ErrLoggedOut, ErrOutdated, or another error after which
// running again may work.
//
// ErrLoggedOut is only a report. Nothing is deleted on it: the session
// stays as it is until `sigcli auth logout` or a new `sigcli auth`, so a wrong
// conclusion costs a restart and not the link.
//
// Nothing here tells anyone the account read or saw anything: no read
// receipts, no viewed receipts, no typing indicators are sent by receiving.
// (The delivery receipt signalmeow sends for a received message says only
// that it reached a device.) Only MarkRead says a message was read, and
// only the `mark-read` command calls it.
func (c *Client) Run(ctx context.Context, handle func(Event) error) error {
	if c.dev == nil || !c.dev.IsDeviceLoggedIn() {
		return ErrLoggedOut
	}
	if _, err := os.Stat(filepath.Join(c.opts.Dir, keysClearedFile)); err == nil {
		return ErrKeysCleared // said once, true until a new link: never connect like this
	}
	answers := 0
	for {
		began := time.Now()
		err := c.runOnce(ctx, handle)
		if !errors.Is(err, ErrLoggedOut) {
			return err
		}
		// A connection that held for a while was a working link: the
		// refusals before it do not count any more.
		if time.Since(began) >= goodConnection {
			answers = 0
		}
		if answers++; answers >= unlinkedAnswers {
			return err
		}
		c.log.Warn().Msgf("Signal refused this device (answer %d of %d before it is believed); connecting again in %s", answers, unlinkedAnswers, unlinkedPause)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(unlinkedPause):
		}
	}
}

// goodConnection is how long a connection has to last before a refusal
// after it starts the count anew.
var goodConnection = 5 * time.Minute

// connect is how a connection is made; tests put a made-up one in its
// place.
var connect = func(ctx context.Context, cli *signalmeow.Client) (chan signalmeow.SignalConnectionStatus, func(), error) {
	statuses, err := cli.StartReceiveLoops(ctx)
	return statuses, func() {
		if cli.AuthedWS != nil { // signalmeow stops them itself on one path, and they are gone then
			_ = cli.StopReceiveLoops()
		}
	}, err
}

// keysClearedFile marks, in the account's store folder, a device whose
// keys signalmeow cleared (see refused). It goes with the folder when a new
// link replaces it, and with Logout.
const keysClearedFile = "keys-cleared"

// refused is what signalmeow's "logged out" event means. If signalmeow
// cleared the device's keys on the way (its answer to a 422 on a key
// upload: every pre-key and every session deleted, the password emptied),
// the device is beyond use: connected again it would upload new one-time
// keys only, while the server kept the old signed ones whose private halves
// are gone, and every message sent to it would fail to decrypt, be
// acknowledged, and be lost. So it is marked, durably, and never connected
// again as it is. The password is put back for one purpose: so that
// `sigcli auth logout` can still remove the device on Signal's side.
func (c *Client) refused(ctx context.Context, password string) error {
	if c.dev.Password != "" {
		return ErrLoggedOut
	}
	// The mark first, and the password back only once it is written: a
	// password without the mark would let the next start connect a device
	// that can decrypt nothing. Without either, the next start finds no
	// password and does not connect; only `logout` can then no longer
	// remove the device on Signal's side (the phone still can).
	if err := os.WriteFile(filepath.Join(c.opts.Dir, keysClearedFile), []byte(now().UTC().Format(time.RFC3339)+"\n"), 0o600); err != nil {
		c.log.Warn().Msgf("could not note that the keys were cleared, so the password is not put back: %v", err)
		return ErrKeysCleared
	}
	c.keepPassword(context.WithoutCancel(ctx), password)
	return ErrKeysCleared
}

// keepPassword puts the device's password back if it was cleared. On one
// answer of Signal's (422 to an upload of pre-keys) signalmeow by itself
// deletes this device's pre-keys and sessions and clears its password,
// before sigcli is asked anything. The pre-keys are made anew at the next
// connection and sessions are set up again as messages come, but without
// the password the link itself would be gone on a single answer; with it,
// the answer is one of several that have to agree (see Run).
func (c *Client) keepPassword(ctx context.Context, password string) {
	if c.dev.Password != "" || password == "" {
		return
	}
	c.dev.Password = password
	if err := c.dev.DeviceStore.PutDevice(ctx, &c.dev.DeviceData); err != nil {
		c.log.Warn().Msgf("the device's password could not be put back: %v", err)
	}
}

// runOnce is one connection, kept until it ends for good.
func (c *Client) runOnce(ctx context.Context, handle func(Event) error) (err error) {
	ctx = c.log.WithContext(ctx)
	password := c.dev.Password
	// However this connection ends, the device's state decides what it
	// was, not which of signalmeow's signals happened to be seen first:
	// when signalmeow clears the keys it stops the connection (closing the
	// status channel) before it says "logged out", so the event may never
	// be the one read. A password that was there and is empty now was
	// emptied by signalmeow's key clearing, the only thing that empties it.
	// (Registered first, so it runs last: after the connection's loops have
	// stopped and nothing writes the device any more.)
	defer func() {
		if password != "" && c.dev.Password == "" {
			err = c.refused(ctx, password)
		}
	}()
	var loggedOut = make(chan struct{}, 1)
	cli := signalmeow.NewClient(c.dev, c.log, func(ev events.SignalEvent) bool {
		if _, ok := ev.(*events.LoggedOut); ok {
			select {
			case loggedOut <- struct{}{}:
			default:
			}
			return true
		}
		out := c.convert(ctx, ev)
		return out == nil || handle(out) == nil
	})
	cli.SyncContactsOnConnect = true
	statuses, stop, err := connect(ctx, cli)
	if err != nil {
		return fmt.Errorf("connecting to Signal: %w", err)
	}
	c.mu.Lock()
	c.cli = cli
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.cli, c.up = nil, false
		c.mu.Unlock()
		stop()
	}()
	synced := false
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-loggedOut:
			return ErrLoggedOut // or ErrKeysCleared: the deferred look at the device says
		case st, ok := <-statuses:
			if !ok {
				return errors.New("the connection to Signal ended")
			}
			if err, stop := verdict(st); stop {
				return err
			}
			switch st.Event {
			case signalmeow.SignalConnectionEventConnected:
				c.mu.Lock()
				c.up = true
				c.mu.Unlock()
				if !synced && c.dev.MasterKey != nil {
					synced = true
					cli.QueueStorageSync(ctx) // the account's contact list, as the bridge does
				}
				_ = handle(&Connection{State: Connected})
			case signalmeow.SignalConnectionEventDisconnected, signalmeow.SignalConnectionEventError:
				c.mu.Lock()
				c.up = false
				c.mu.Unlock()
				_ = handle(&Connection{State: Disconnected, Err: st.Err})
			}
		}
	}
}

// lookupTimeout bounds blocking Signal server lookups made inside the
// WebSocket event callback so a slow profile or group RPC never freezes
// incoming message delivery.
var lookupTimeout = 5 * time.Second

// convert turns a signalmeow event into one of this package's; nil for
// those sigcli has no use for (typing, receipts for what was sent, a
// view-once message opened elsewhere, a call: its outcome is not told to a
// linked device this way, and a line that guessed would be wrong, so calls
// are left to the phone).
func (c *Client) convert(ctx context.Context, ev events.SignalEvent) Event {
	switch e := ev.(type) {
	case *events.ChatEvent:
		m := convertChat(e)
		if m == nil {
			return nil
		}
		if dm, ok := e.Event.(*signalpb.DataMessage); ok && len(dm.GetGroupV2().GetGroupChange()) > 0 {
			m.GroupChange = &GroupChange{Other: true, Revision: dm.GetGroupV2().GetRevision(), UpdaterACI: m.SenderACI}
			if cli := c.client(); cli != nil {
				lctx, cancel := context.WithTimeout(ctx, lookupTimeout)
				gc, err := cli.DecryptGroupChange(lctx, dm.GetGroupV2())
				cancel()
				if err == nil {
					m.GroupChange = convertGroupChange(gc)
				}
			}
		}
		return m
	case *events.ReadSelf:
		return convertRead(e)
	case *events.DeleteForMe:
		return convertDeleteForMe(e)
	case *events.ContactList:
		out := &Contacts{}
		for _, r := range e.Contacts {
			out.People = append(out.People, c.person(r))
		}
		return out
	case *events.MessageRequestResponse:
		// A message request answered with delete, block and delete, or
		// spam on another of the account's devices: that device deleted
		// the chat, and so does this one.
		if e.Type != signalpb.SyncMessage_MessageRequestResponse_ACCEPT {
			chat := Chat{ACI: uuidText(e.ThreadACI)}
			if e.GroupID != nil {
				chat = Chat{GroupID: e.GroupID.String()}
			}
			if d := requestDeleted(e.Type, chat, e.Timestamp); d != nil && (chat.ACI != "" || chat.IsGroup()) {
				return d
			}
			return nil
		}
		// One accepted there: who it was from is someone the account knows
		// now, or the group one the account is glad to be in.
		if e.GroupID != nil {
			return &GroupAccepted{GroupID: e.GroupID.String()}
		}
		if e.ThreadACI == uuid.Nil {
			return nil
		}
		lctx, cancel := context.WithTimeout(ctx, lookupTimeout)
		p, err := c.Contact(lctx, e.ThreadACI.String())
		cancel()
		if err != nil {
			return nil
		}
		return &Contacts{People: []Person{p}}
	case *events.QueueEmpty:
		return &QueueEmpty{}
	case *events.DecryptionError:
		return &DecryptionError{SenderACI: e.Sender.String(), Err: e.Err}
	}
	return nil
}

// Contact is what is known of the person with this ACI; connected, their
// profile is fetched when what is stored is old.
func (c *Client) Contact(ctx context.Context, aci string) (Person, error) {
	id, err := uuid.Parse(aci)
	if err != nil {
		return Person{}, err
	}
	var r *types.Recipient
	if cli := c.client(); cli != nil {
		r, err = cli.ContactByACI(c.log.WithContext(ctx), id)
	} else if c.dev != nil {
		r, err = c.dev.RecipientStore.LoadAndUpdateRecipient(ctx, id, uuid.Nil, nil)
	}
	if err != nil {
		return Person{}, err
	}
	if r == nil {
		return Person{ACI: id.String(), Stranger: c.recordsRead()}, nil
	}
	return c.person(r), nil
}

// recordsRead reports whether the account's own records (its contact list
// and its settings) have been read from Signal's storage: before that, a
// person the store says nothing of may still be someone the account knows.
func (c *Client) recordsRead() bool { return c.dev != nil && c.dev.AccountRecord != nil }

// person is what the store holds of someone, and whether that makes them a
// stranger to the account (see Person.Stranger).
func (c *Client) person(r *types.Recipient) Person {
	p := convertPerson(r)
	p.Stranger = stranger(r.Whitelisted, c.recordsRead())
	return p
}

// stranger is Person.Stranger from what signalmeow keeps: whether the
// account accepted them (nil when no record says), and whether the
// account's records have been read at all.
func stranger(accepted *bool, recordsRead bool) bool {
	if accepted != nil {
		return !*accepted
	}
	return recordsRead
}

// FindNumber is the person the store knows by this phone number. Signal's
// servers are not asked.
func (c *Client) FindNumber(ctx context.Context, e164 string) (Person, bool) {
	if c.dev == nil {
		return Person{}, false
	}
	r, err := c.dev.RecipientStore.LoadRecipientByE164(ctx, e164)
	if err != nil || r == nil || r.ACI == uuid.Nil {
		return Person{}, false
	}
	return c.person(r), true
}

// Group fetches a group from Signal's servers (using signalmeow's cache when
// present).
func (c *Client) Group(ctx context.Context, chat Chat) (Group, error) {
	return lookupGroup(c, ctx, chat, false)
}

// FreshGroup is the group as Signal's servers have it at this moment,
// never an earlier answer: for what must not be decided on old news (the
// timer a message is sent with, who is an administrator). The error wraps
// ErrUnreachable when the servers could not be asked; any other error is
// their answer (the account is not in the group, there is no such group).
func (c *Client) FreshGroup(ctx context.Context, chat Chat) (Group, error) {
	return lookupGroup(c, ctx, chat, true)
}

// lookupGroup is (*Client).group; tests put a stand-in in its place.
var lookupGroup = (*Client).group

// unreachable tells a failure to ask from an answer.
func unreachable(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

func (c *Client) group(ctx context.Context, chat Chat, fresh bool) (Group, error) {
	cli := c.client()
	if cli == nil {
		return Group{}, fmt.Errorf("%w: %w", ErrUnreachable, ErrNotConnected)
	}
	ctx = c.log.WithContext(ctx)
	if len(chat.GroupMasterKey) == 32 {
		if _, err := cli.StoreMasterKey(ctx, types.SerializedGroupMasterKey(base64.StdEncoding.EncodeToString(chat.GroupMasterKey))); err != nil {
			return Group{}, err
		}
	}
	if fresh {
		// signalmeow keeps a group for a day or so once fetched; forgetting
		// it makes the next call ask Signal's servers.
		cli.GroupCache.Delete(types.GroupIdentifier(chat.GroupID))
	}
	g, _, err := cli.RetrieveGroupByID(ctx, types.GroupIdentifier(chat.GroupID), 0)
	if err != nil {
		if unreachable(err) {
			return Group{}, fmt.Errorf("%w: %w", ErrUnreachable, err)
		}
		return Group{}, err
	}
	if g == nil {
		return Group{}, fmt.Errorf("Signal has no group %s for this account", chat.GroupID)
	}
	return convertGroup(g), nil
}

// download is signalmeow.DownloadAttachment; tests put a made-up one in
// its place.
var download = signalmeow.DownloadAttachment

// maxEncrypted is the most that a file of size bytes takes up encrypted:
// Signal pads it by up to a twentieth (a small one to 541 bytes), and an IV,
// a cipher block's padding and a MAC come on top.
func maxEncrypted(size uint32) int64 { return int64(size) + int64(size)/20 + 1024 }

// transferLimit is the context key of the most bytes a response may bring.
type transferLimit struct{}

// limitedTransport holds a response to its request's transferLimit.
// signalmeow sets aside what the server says is coming and then writes all
// that comes, and compares that with the message only afterwards.
type limitedTransport struct{ http.RoundTripper }

func init() {
	web.SignalHTTPClient.Transport = limitedTransport{web.SignalHTTPClient.Transport}
}

func (t limitedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.RoundTripper.RoundTrip(req)
	limit, limited := req.Context().Value(transferLimit{}).(int64)
	if err != nil || !limited || resp.StatusCode > 400 { // of an error signalmeow reads a few KB
		return resp, err
	}
	if resp.ContentLength > limit {
		resp.Body.Close()
		return nil, &http.MaxBytesError{Limit: limit}
	}
	resp.Body = http.MaxBytesReader(nil, resp.Body, limit)
	return resp, nil
}

// Download fetches an attachment's file from Signal's CDN into into,
// decrypted and checked. No more is taken, in memory or on disk, than a file
// of a.Size can need. ErrGone: the servers no longer have it. ErrTooLarge:
// they have more than that.
func (c *Client) Download(ctx context.Context, a Attachment, into *os.File) error {
	digest, plain := a.Digest, false
	if len(digest) == 0 {
		digest, plain = a.PlaintextHash, len(a.PlaintextHash) > 0
	}
	ctx = context.WithValue(c.log.WithContext(ctx), transferLimit{}, maxEncrypted(a.Size))
	_, err := download(ctx, 0, a.CDNKey, a.CDNNumber, a.Key, digest, plain, a.Size, into)
	var over *http.MaxBytesError
	switch {
	case errors.Is(err, signalmeow.ErrAttachmentNotFound):
		return ErrGone
	case errors.As(err, &over):
		return ErrTooLarge
	}
	return err
}

// contentType guesses a file's type from its name, else its first bytes.
func contentType(name string, data []byte) string {
	if t := mime.TypeByExtension(strings.ToLower(filepath.Ext(name))); t != "" {
		t, _, _ = strings.Cut(t, ";")
		return t
	}
	return http.DetectContentType(data)
}

// Send sends a text, or a file with a caption, to a person or a group, and
// returns it as sent. It is the only thing in sigcli that sends a message,
// and only the `send` command calls it.
func (c *Client) Send(ctx context.Context, to Chat, m Outgoing) (Sent, error) {
	cli := c.client()
	if cli == nil || !c.IsConnected() {
		return Sent{}, ErrNotConnected
	}
	ctx = c.log.WithContext(ctx)
	ts := uint64(now().UnixMilli())
	dm := &signalpb.DataMessage{Timestamp: &ts}
	if m.Text != "" {
		dm.Body = &m.Text
	}
	if m.ExpireTimer > 0 {
		dm.ExpireTimer = &m.ExpireTimer
	}
	if m.ExpireTimerVersion > 0 {
		dm.ExpireTimerVersion = &m.ExpireTimerVersion
	}
	// A group's timer is the group's, asked of Signal's servers now and
	// never taken from what was saved earlier: a message without the
	// timer would stay when the group's messages are meant to go.
	var group Group
	if to.IsGroup() {
		var err error
		if group, err = c.FreshGroup(ctx, to); err != nil {
			return Sent{}, fmt.Errorf("the group could not be read from Signal, so nothing was sent: %w", err)
		}
		dm.ExpireTimer, dm.ExpireTimerVersion = nil, nil
		if group.Timer > 0 {
			dm.ExpireTimer = &group.Timer
		}
	}
	if key, err := c.dev.RecipientStore.MyProfileKey(ctx); err == nil && key != nil {
		dm.ProfileKey = key[:]
	}
	dm.Quote = protoQuote(m.Quote)
	sent := Sent{Timestamp: ts, ExpireTimer: dm.GetExpireTimer()}
	if m.File != "" {
		data, err := os.ReadFile(m.File)
		if err != nil {
			return Sent{}, err
		}
		ptr, err := cli.UploadAttachment(ctx, data)
		if err != nil {
			return Sent{}, fmt.Errorf("uploading %s: %w", filepath.Base(m.File), err)
		}
		name, ctype := filepath.Base(m.File), contentType(m.File, data)
		ptr.FileName, ptr.ContentType = &name, &ctype
		dm.Attachments = []*signalpb.AttachmentPointer{ptr}
		sent.Attachment = convertAttachment(ptr)
		sum := sha256.Sum256(data)
		sent.Attachment.PlaintextHash = sum[:]
	}
	if to.IsGroup() {
		dm.GroupV2 = &signalpb.GroupContextV2{MasterKey: group.MasterKey, Revision: &group.Revision}
	}
	if err := deliver(ctx, cli, to, signalmeow.WrapDataMessage(dm), "message", "sending"); err != nil {
		return Sent{}, err
	}
	return sent, nil
}

// deliver sends content to a person or to a group (whose context the
// message already carries). what and doing name it in an error: "message",
// "sending". It is a variable so tests can inspect sent content offline.
var deliver = sendContent

func sendContent(ctx context.Context, cli *signalmeow.Client, to Chat, content *signalpb.Content, what, doing string) error {
	if to.IsGroup() {
		res, err := cli.SendGroupMessage(ctx, types.GroupIdentifier(to.GroupID), content)
		if err != nil {
			return err
		}
		if len(res.SuccessfullySentTo) == 0 && len(res.FailedToSendTo) > 0 {
			return fmt.Errorf("the %s reached nobody in the group: %w", what, res.FailureError())
		}
		return nil
	}
	id, err := uuid.Parse(to.ACI)
	if err != nil {
		return fmt.Errorf("recipient %q: %w", to.ACI, err)
	}
	if res := cli.SendMessage(ctx, libsignalgo.NewACIServiceID(id), content); !res.WasSuccessful {
		return fmt.Errorf("%s failed: %w", doing, res.Error)
	}
	return nil
}

// Edit changes the text of a sent message (identified by targetSent, its
// latest revision's timestamp) for everyone in the chat and returns the new
// edit revision's timestamp.
func (c *Client) Edit(ctx context.Context, to Chat, targetSent uint64, m Outgoing) (Sent, error) {
	cli := c.client()
	if cli == nil || !c.IsConnected() {
		return Sent{}, ErrNotConnected
	}
	if strings.TrimSpace(m.Text) == "" {
		return Sent{}, errors.New("message text is empty")
	}
	ctx = c.log.WithContext(ctx)
	ts := max(uint64(now().UnixMilli()), targetSent+1)
	dm := &signalpb.DataMessage{Timestamp: &ts, Body: &m.Text}
	if m.ExpireTimer > 0 {
		return Sent{}, ErrDisappearing
	}
	if m.ExpireTimerVersion > 0 {
		dm.ExpireTimerVersion = &m.ExpireTimerVersion
	}
	var group Group
	if to.IsGroup() {
		var err error
		if group, err = c.FreshGroup(ctx, to); err != nil {
			return Sent{}, fmt.Errorf("the group could not be read from Signal, so nothing was edited: %w", err)
		}
		if group.Timer > 0 {
			return Sent{}, ErrDisappearing
		}
		dm.ExpireTimer, dm.ExpireTimerVersion = nil, nil
	}
	if key, err := c.dev.RecipientStore.MyProfileKey(ctx); err == nil && key != nil {
		dm.ProfileKey = key[:]
	}
	dm.Quote = protoQuote(m.Quote)
	if to.IsGroup() {
		dm.GroupV2 = &signalpb.GroupContextV2{MasterKey: group.MasterKey, Revision: &group.Revision}
	}
	content := signalmeow.WrapEditMessage(&signalpb.EditMessage{
		TargetSentTimestamp: proto.Uint64(targetSent),
		DataMessage:         dm,
	})
	if err := deliver(ctx, cli, to, content, "edit", "editing"); err != nil {
		return Sent{}, err
	}
	return Sent{Timestamp: ts}, nil
}

func protoQuote(q *Quote) *signalpb.DataMessage_Quote {
	if q == nil || q.Target.Sent == 0 || q.Target.AuthorACI == "" {
		return nil
	}
	pq := &signalpb.DataMessage_Quote{
		Id:        proto.Uint64(q.Target.Sent),
		AuthorAci: proto.String(q.Target.AuthorACI),
	}
	if u, err := uuid.Parse(q.Target.AuthorACI); err == nil {
		pq.AuthorAciBinary = u[:]
	}
	if q.Text != "" {
		pq.Text = proto.String(q.Text)
	}
	switch q.Kind {
	case "gift-badge":
		pq.Type = signalpb.DataMessage_Quote_GIFT_BADGE.Enum()
	case "poll":
		pq.Type = signalpb.DataMessage_Quote_POLL.Enum()
	}
	for _, qa := range q.Attachments {
		att := &signalpb.DataMessage_Quote_QuotedAttachment{}
		if qa.ContentType != "" {
			att.ContentType = proto.String(qa.ContentType)
		}
		if qa.FileName != "" {
			att.FileName = proto.String(qa.FileName)
		}
		pq.Attachments = append(pq.Attachments, att)
	}
	return pq
}

// React puts emoji on the message target names, in place of the account's
// reaction there, or with remove takes away the account's reaction emoji,
// for everyone in the chat. It returns when the reaction was sent. A
// reaction carries no timer: it goes with the message it is on.
func (c *Client) React(ctx context.Context, to Chat, target Target, emoji string, remove bool) (Sent, error) {
	cli := c.client()
	if cli == nil || !c.IsConnected() {
		return Sent{}, ErrNotConnected
	}
	author, err := uuid.Parse(target.AuthorACI)
	if err != nil {
		return Sent{}, fmt.Errorf("the message's author %q: %w", target.AuthorACI, err)
	}
	ctx = c.log.WithContext(ctx)
	ts := uint64(now().UnixMilli())
	dm := &signalpb.DataMessage{
		Timestamp:               &ts,
		RequiredProtocolVersion: proto.Uint32(uint32(signalpb.DataMessage_REACTIONS)),
		Reaction: &signalpb.DataMessage_Reaction{
			Emoji:                 proto.String(emoji),
			Remove:                proto.Bool(remove),
			TargetAuthorAciBinary: author[:],
			TargetSentTimestamp:   proto.Uint64(target.Sent),
		},
	}
	if to.IsGroup() {
		group, err := c.Group(ctx, to)
		if err != nil {
			return Sent{}, fmt.Errorf("the group could not be read from Signal, so no reaction was sent: %w", err)
		}
		dm.GroupV2 = &signalpb.GroupContextV2{MasterKey: group.MasterKey, Revision: &group.Revision}
	}
	if err := deliver(ctx, cli, to, signalmeow.WrapDataMessage(dm), "reaction", "reacting"); err != nil {
		return Sent{}, err
	}
	return Sent{Timestamp: ts}, nil
}

// readReceipts is how many timestamps one receipt names at most.
const readReceipts = 100

// MarkRead says that the account has read the messages sender sent at
// these times, as opening their chat in Signal does: a read receipt to the
// sender, and the read sync message to the account's other devices, which
// stop showing them unread.
//
// The receipt goes only where Signal's own apps would send one: not when
// read receipts are off in the account's settings, not to someone the
// account has blocked or has not accepted yet (a message request), and not
// while the account's settings have not been read from Signal's storage,
// since nothing then says they are on. The account's own devices are told
// in every case. (signalmeow sends the sync message along with a receipt
// and does not say how that went: only when no receipt is sent is a failure
// to tell the other devices an error here.)
func (c *Client) MarkRead(ctx context.Context, sender string, sent []uint64) error {
	cli := c.client()
	if cli == nil || !c.IsConnected() {
		return ErrNotConnected
	}
	id, err := uuid.Parse(sender)
	if err != nil {
		return fmt.Errorf("sender %q: %w", sender, err)
	}
	ctx = c.log.WithContext(ctx)
	receipts := false
	if id != c.dev.ACI {
		r, err := c.dev.RecipientStore.LoadAndUpdateRecipient(ctx, id, uuid.Nil, nil)
		receipts = err == nil && sendsReceipt(r, c.recordsRead())
	}
	if blocked, err := c.dev.RecipientStore.IsBlocked(ctx, id); err != nil || blocked {
		receipts = false
	}
	for len(sent) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		part := sent[:min(len(sent), readReceipts)]
		sent = sent[len(part):]
		if receipts {
			// signalmeow leaves the receipt out where the settings or a
			// message request say so, and tells the other devices either way.
			res := cli.SendMessage(ctx, libsignalgo.NewACIServiceID(id), signalmeow.ReadReceptMessageForTimestamps(part))
			if res.WasSuccessful {
				continue
			}
			c.log.Warn().Msgf("a read receipt could not be sent (%v); the account's other devices are still told", res.Error)
		}
		if err := c.syncSelf(ctx, cli, readSync(id, part), "the account's other devices could not be told what was read"); err != nil {
			return err
		}
	}
	return nil
}

// sendsReceipt reports whether the sender r is told that their messages
// were read: only once the account's records have been read from Signal's
// storage, and only to someone the account knows, whose message request it
// accepted or whom its contact list names. signalmeow itself leaves out
// only a request that was explicitly not accepted; a stranger whose request
// was never answered gets nothing either.
func sendsReceipt(r *types.Recipient, recordsRead bool) bool {
	if !recordsRead || r == nil || r.Blocked {
		return false
	}
	if r.Whitelisted != nil && *r.Whitelisted {
		return true
	}
	return strings.TrimSpace(r.ContactName+r.Nickname) != ""
}

// readSync is the message that tells the account's other devices which of
// sender's messages it has read.
func readSync(sender uuid.UUID, sent []uint64) *signalpb.SyncMessage {
	msg := &signalpb.SyncMessage{}
	for _, ts := range sent {
		msg.Read = append(msg.Read, &signalpb.SyncMessage_Read{SenderAci: proto.String(sender.String()), SenderAciBinary: sender[:], Timestamp: proto.Uint64(ts)})
	}
	return msg
}

// Block has the account block someone, the way a linked device does: it
// tells the account's other devices (the "message request response" sync
// message, with the answer "block"), and the phone, which keeps the
// account's block list, blocks them and tells Signal's storage. Messages
// from them are dropped by this device from then on. Unblocking is done on
// the phone.
func (c *Client) Block(ctx context.Context, aci string) error {
	cli := c.client()
	if cli == nil || !c.IsConnected() {
		return ErrNotConnected
	}
	id, err := uuid.Parse(aci)
	if err != nil {
		return fmt.Errorf("%q: %w", aci, err)
	}
	if id == c.dev.ACI {
		return errors.New("an account can't block itself")
	}
	if err := c.syncSelf(ctx, cli, blockSync(id), "the account's other devices could not be told to block"); err != nil {
		return err
	}
	return c.markBlocked(ctx, id)
}

func (c *Client) markBlocked(ctx context.Context, id uuid.UUID) error {
	_, err := c.dev.RecipientStore.LoadAndUpdateRecipient(c.log.WithContext(ctx), id, uuid.Nil, func(r *types.Recipient) (bool, error) {
		changed := !r.Blocked
		r.Blocked = true
		return changed, nil
	})
	return err
}

// blockSync is the message that tells the account's other devices to block
// someone.
func blockSync(who uuid.UUID) *signalpb.SyncMessage {
	return &signalpb.SyncMessage{Content: &signalpb.SyncMessage_MessageRequestResponse_{
		MessageRequestResponse: &signalpb.SyncMessage_MessageRequestResponse{
			ThreadAciBinary: who[:], Type: signalpb.SyncMessage_MessageRequestResponse_BLOCK.Enum(),
		},
	}}
}

// ErrLastAdmin: the account is the only administrator of a group others
// are in, and leaving would leave the group without one.
var ErrLastAdmin = errors.New("you are this group's only administrator: make someone else one on the phone first, or delete the chat there")

// LeaveGroup has the account leave a group, as "Leave group" on a phone
// does: the group's members are told that it left. left is false when the
// account is not in the group (any more), which Signal's servers say by no
// longer letting it read the group; an invitation never accepted is one of
// those, and stays as it is. As on a phone, the only administrator of a
// group others are in cannot leave it (ErrLastAdmin).
func (c *Client) LeaveGroup(ctx context.Context, chat Chat) (left bool, err error) {
	cli := c.client()
	if cli == nil || !c.IsConnected() {
		return false, ErrNotConnected
	}
	g, err := c.FreshGroup(ctx, chat)
	if notMember(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("the group could not be read from Signal, so it was not left: %w", err)
	}
	me := c.dev.ACI
	if !slices.ContainsFunc(g.Members, func(m GroupMember) bool { return m.ServiceID == me.String() }) {
		return false, nil
	}
	if err := mayLeave(g, me.String()); err != nil {
		return false, err
	}
	ctx = c.log.WithContext(ctx)
	gid := types.GroupIdentifier(chat.GroupID)
	_, err = cli.UpdateGroup(ctx, &signalmeow.GroupChange{DeleteMembers: []*uuid.UUID{&me}}, gid)
	cli.GroupCache.Delete(gid)
	switch {
	case notMember(err):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("leaving the group: %w", err)
	}
	return true, nil
}

// notMember reports whether Signal's servers answered that the account is
// not in a group (no longer, or never was).
func notMember(err error) bool {
	return errors.Is(err, signalmeow.AuthorizationFailedError) || errors.Is(err, signalmeow.NotFoundError)
}

// mayLeave refuses the account (aci) leaving g when it is g's only
// administrator and others are in it.
func mayLeave(g Group, aci string) error {
	admins, mine := 0, false
	for _, m := range g.Members {
		if m.Admin {
			admins++
			mine = mine || m.ServiceID == aci
		}
	}
	if mine && admins == 1 && len(g.Members) > 1 {
		return ErrLastAdmin
	}
	return nil
}

// DeleteChat has the account's other devices delete a chat, as deleting
// it on one of them does: a "delete for me" of the whole conversation,
// which names the chat's newest messages as this device has them (recent:
// who wrote each, and when). Each device deletes what it has of the chat
// up to the newest of those it has too, and the chat with it; what came
// after stays. Nobody else is told anything.
func (c *Client) DeleteChat(ctx context.Context, chat Chat, recent []Target) error {
	cli := c.client()
	if cli == nil || !c.IsConnected() {
		return ErrNotConnected
	}
	msg, err := conversationDelete(chat, recent)
	if err != nil {
		return err
	}
	return c.syncSelf(ctx, cli, msg, "the account's other devices could not be told to delete the chat")
}

// syncSelf sends a sync message to the account's other devices.
func (c *Client) syncSelf(ctx context.Context, cli *signalmeow.Client, msg *signalpb.SyncMessage, failed string) error {
	res := cli.SendMessage(c.log.WithContext(ctx), libsignalgo.NewACIServiceID(c.dev.ACI), signalmeow.WrapSyncMessage(msg))
	if !res.WasSuccessful {
		if res.Error == nil {
			return errors.New(failed)
		}
		return fmt.Errorf("%s: %w", failed, res.Error)
	}
	return nil
}

// conversation is how a sync message names a chat.
func conversation(chat Chat) (*signalpb.ConversationIdentifier, error) {
	if chat.IsGroup() {
		raw, err := base64.StdEncoding.DecodeString(chat.GroupID)
		if err != nil || len(raw) != 32 {
			return nil, fmt.Errorf("group %q: not a group id", chat.GroupID)
		}
		return &signalpb.ConversationIdentifier{Identifier: &signalpb.ConversationIdentifier_ThreadGroupId{ThreadGroupId: raw}}, nil
	}
	u, err := uuid.Parse(chat.ACI)
	if err != nil {
		return nil, fmt.Errorf("%q: %w", chat.ACI, err)
	}
	return &signalpb.ConversationIdentifier{Identifier: &signalpb.ConversationIdentifier_ThreadServiceIdBinary{ThreadServiceIdBinary: u[:]}}, nil
}

// conversationDelete is the message that has the account's other devices
// delete a chat up to the newest of recent, the chat with it.
func conversationDelete(chat Chat, recent []Target) (*signalpb.SyncMessage, error) {
	conv, err := conversation(chat)
	if err != nil {
		return nil, err
	}
	var named []*signalpb.AddressableMessage
	for _, t := range recent {
		if u, err := uuid.Parse(t.AuthorACI); err == nil {
			named = append(named, &signalpb.AddressableMessage{
				Author:        &signalpb.AddressableMessage_AuthorServiceIdBinary{AuthorServiceIdBinary: u[:]},
				SentTimestamp: proto.Uint64(t.Sent),
			})
		}
	}
	return &signalpb.SyncMessage{Content: &signalpb.SyncMessage_DeleteForMe_{DeleteForMe: &signalpb.SyncMessage_DeleteForMe{
		ConversationDeletes: []*signalpb.SyncMessage_DeleteForMe_ConversationDelete{{
			Conversation: conv, MostRecentMessages: named, IsFullDelete: proto.Bool(true),
		}},
	}}}, nil
}

// ReportSpam reports one message from sender to Signal as spam, by what
// Signal's server attached to it when it was delivered (Message.ServerGUID
// and Message.ReportingToken), as "Report spam" on a phone does for a
// chat's newest messages. Only the `report-spam` command calls it.
func (c *Client) ReportSpam(ctx context.Context, sender, serverGUID string, token []byte) error {
	cli := c.client()
	if cli == nil || !c.IsConnected() {
		return ErrNotConnected
	}
	id, err := uuid.Parse(sender)
	if err != nil {
		return fmt.Errorf("sender %q: %w", sender, err)
	}
	return cli.ReportSpam(c.log.WithContext(ctx), id, serverGUID, token)
}

// Spam tells the account's other devices that a chat was reported as spam,
// as reporting it on one of them does (the answer to a message request,
// as a sync message): for a person "block and report", and they are blocked
// as with Block; for a group "report". Signal itself is told by ReportSpam.
func (c *Client) Spam(ctx context.Context, chat Chat) error {
	cli := c.client()
	if cli == nil || !c.IsConnected() {
		return ErrNotConnected
	}
	msg, err := spamSync(chat)
	if err != nil {
		return err
	}
	if !chat.IsGroup() && strings.EqualFold(chat.ACI, c.dev.ACI.String()) {
		return errors.New("an account can't report itself")
	}
	if err := c.syncSelf(ctx, cli, msg, "the account's other devices could not be told it was spam"); err != nil {
		return err
	}
	if chat.IsGroup() {
		return nil
	}
	id, _ := uuid.Parse(chat.ACI)
	return c.markBlocked(ctx, id)
}

// spamSync is the message that tells the account's other devices a chat
// was reported as spam: blocked and reported, for a person.
func spamSync(chat Chat) (*signalpb.SyncMessage, error) {
	answer := &signalpb.SyncMessage_MessageRequestResponse{Type: signalpb.SyncMessage_MessageRequestResponse_SPAM.Enum()}
	if chat.IsGroup() {
		raw, err := base64.StdEncoding.DecodeString(chat.GroupID)
		if err != nil || len(raw) != 32 {
			return nil, fmt.Errorf("group %q: not a group id", chat.GroupID)
		}
		answer.GroupId = raw
	} else {
		u, err := uuid.Parse(chat.ACI)
		if err != nil {
			return nil, fmt.Errorf("%q: %w", chat.ACI, err)
		}
		answer.ThreadAciBinary = u[:]
		answer.Type = signalpb.SyncMessage_MessageRequestResponse_BLOCK_AND_SPAM.Enum()
	}
	return &signalpb.SyncMessage{Content: &signalpb.SyncMessage_MessageRequestResponse_{MessageRequestResponse: answer}}, nil
}

// Logout removes this device from the account's linked devices (connecting
// for a moment to say so) and forgets the account's keys. A device Signal
// already dropped is only forgotten.
func (c *Client) Logout(ctx context.Context) error {
	if c.dev == nil {
		return nil
	}
	var unlinkErr error
	if c.dev.IsDeviceLoggedIn() {
		ctx := c.log.WithContext(ctx)
		cli := signalmeow.NewClient(c.dev, c.log, func(events.SignalEvent) bool { return false })
		statuses, err := cli.StartReceiveLoops(ctx)
		if err == nil {
			unlinkErr = errors.New("no connection to Signal")
			deadline := time.After(30 * time.Second)
		wait:
			for {
				select {
				case st, ok := <-statuses:
					if !ok {
						break wait
					}
					if st.Event == signalmeow.SignalConnectionEventConnected {
						unlinkErr = cli.Unlink(ctx)
						break wait
					}
					if verr, stop := verdict(st); stop {
						if errors.Is(verr, ErrLoggedOut) {
							unlinkErr = nil // Signal has dropped it already
						} else {
							unlinkErr = verr
						}
						break wait
					}
				case <-deadline:
					break wait
				case <-ctx.Done():
					break wait
				}
			}
			if cli.AuthedWS != nil {
				_ = cli.StopReceiveLoops()
			}
		} else {
			unlinkErr = err
		}
	}
	if unlinkErr != nil {
		return fmt.Errorf("could not tell Signal to remove this device (%w); it stays linked: try again, or remove it on the phone (Settings → Linked devices) and run `sigcli auth logout` again", unlinkErr)
	}
	if err := c.container.DeleteDevice(ctx, &c.dev.DeviceData); err != nil {
		return err
	}
	c.dev = nil
	_ = os.Remove(filepath.Join(c.opts.Dir, selfFile))
	_ = os.Remove(filepath.Join(c.opts.Dir, keysClearedFile))
	return nil
}

// LibsignalVersion is the libsignal this build links.
const LibsignalVersion = libsignalgo.Version
