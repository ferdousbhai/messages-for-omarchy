package iphone

import (
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/texts/internal/gm"
)

// Where the Messages app keeps its messages and the Contacts app its
// people, in the home folder.
const (
	macMessages = "Library/Messages"
	macContacts = "Library/Application Support/AddressBook"
)

// How the Mac is watched, and how long a message may take to show that it
// went out (variables for the tests).
var (
	MacLook   = 2 * time.Second
	MacSent   = 30 * time.Second
	Osascript = "/usr/bin/osascript"
)

// ErrNoAccess: macOS keeps other programs' files from this one.
var ErrNoAccess = errors.New("macOS does not let imsgcli read Messages")

// Mac is the Messages app of this Mac. Its database is read where it is, and
// never written: the app itself is asked to send.
type Mac struct {
	Refuses
	dir, home string
	logf      func(string, ...any)

	mu      sync.Mutex
	up      bool
	handle  func(any)
	last    int64           // the newest row handed over
	since   int64           // what was changed until then, in the database's time
	sending map[string]bool // messages seen before they went out, by guid
	unread  map[string]bool // chats
	known   names
	met     time.Time // when known was read
}

// OpenMac is the Messages app, for the store folder dir.
func OpenMac(dir string, logf func(string, ...any)) (*Mac, error) {
	p, ok := Load(dir)
	if !ok || !p.Mac {
		return nil, gm.ErrUnpaired
	}
	home, err := os.UserHomeDir()
	return &Mac{dir: dir, home: home, logf: logf, sending: map[string]bool{}, unread: map[string]bool{}}, err
}

// TryMac reports whether the Messages app's database can be read.
func TryMac(ctx context.Context) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	m := &Mac{home: home}
	if err := m.access(); err != nil {
		return err
	}
	return query(ctx, m.db(), "SELECT 1 AS N FROM message LIMIT 1", func(struct{ N int }) {})
}

func (m *Mac) db() string { return filepath.Join(m.home, macMessages, "chat.db") }

// access tells a database that may not be read from one that is not there.
func (m *Mac) access() error {
	f, err := os.Open(m.db())
	switch {
	case errors.Is(err, fs.ErrPermission):
		return ErrNoAccess
	case errors.Is(err, fs.ErrNotExist):
		return errors.New("the Messages app has no messages on this Mac: open it and sign in")
	case err != nil:
		return err
	}
	return f.Close()
}

// read is the chats, and the messages choose picks: a condition on m (a
// message) and j (its chat), which it may make from the chats. Without choose
// it is the chats alone, with what is newest in them.
func (m *Mac) read(ctx context.Context, choose func(*History) string) (*History, error) {
	if err := m.access(); err != nil {
		return nil, err
	}
	h := &History{names: m.names(ctx), msgs: map[string][]gm.Message{}}
	h.media = m.file
	if err := h.readChats(ctx, m.db()); err != nil {
		return nil, err
	}
	for i := range h.chats {
		c := &h.chats[i]
		if c.Group { // the Mac's app answers one, unlike Bluetooth
			c.ReadOnly = false
		}
	}
	if choose == nil {
		return h, m.latest(ctx, h)
	}
	only := choose(h)
	if only == "" {
		return h, nil
	}
	was := slices.Clone(h.chats) // what readMessages says of them goes by the messages it saw
	err := h.readMessages(ctx, m.db(), only)
	h.chats = was
	return h, err
}

// latest says of each chat what is newest in it: also a reaction, an edit or
// a message taken back, for which it is read again.
func (m *Mac) latest(ctx context.Context, h *History) error {
	has, err := columns(ctx, m.db(), "message")
	if err != nil {
		return err
	}
	changed := []string{"0"}
	for _, c := range []string{"date_edited", "date_retracted"} {
		if has[c] {
			changed = append(changed, "coalesce(max(m."+c+"), 0)")
		}
	}
	type row struct {
		Chat, Row, Date, Changed int64
		Unread                   int
	}
	newest := map[string]row{}
	if err := query(ctx, m.db(), `SELECT j.chat_id AS Chat, max(m.ROWID) AS Row, max(m.date) AS Date, `+strings.Join(changed, " + ")+` AS Changed,
		max(m.is_from_me = 0 AND m.is_read = 0 AND m.item_type = 0 AND m.associated_message_type = 0) AS Unread
		FROM message m JOIN chat_message_join j ON j.message_id = m.ROWID GROUP BY j.chat_id`, func(r row) {
		id := h.byRow[r.Chat]
		n := newest[id]
		newest[id] = row{Row: max(n.Row, r.Row), Date: max(n.Date, r.Date), Changed: max(n.Changed, r.Changed), Unread: max(n.Unread, r.Unread)}
	}); err != nil {
		return err
	}
	h.chats = slices.DeleteFunc(h.chats, func(c gm.Chat) bool { return newest[c.ID].Row == 0 })
	for i := range h.chats {
		c := &h.chats[i]
		n := newest[c.ID]
		c.LatestID, c.Last, c.Unread = fmt.Sprintf("%d.%d", n.Row, n.Changed), appleTime(n.Date), n.Unread != 0
		h.index[c.ID] = i
	}
	return nil
}

// names is people, looked up again now and then.
func (m *Mac) names(ctx context.Context) names {
	m.mu.Lock()
	defer m.mu.Unlock()
	if time.Since(m.met) > 10*time.Minute {
		m.known, m.met = m.people(ctx), time.Now()
	}
	return m.known
}

// people is the Contacts app's, as far as it may be read: names are extras.
func (m *Mac) people(ctx context.Context) names {
	n := newNames()
	books, _ := filepath.Glob(filepath.Join(m.home, macContacts, "Sources", "*", "AddressBook-v22.abcddb"))
	for _, book := range append(books, filepath.Join(m.home, macContacts, "AddressBook-v22.abcddb")) {
		if _, err := os.Stat(book); err != nil {
			continue
		}
		type row struct{ First, Last, Org, Value string }
		for _, v := range []string{"p.ZFULLNUMBER AS Value FROM ZABCDPHONENUMBER p", "p.ZADDRESS AS Value FROM ZABCDEMAILADDRESS p"} {
			_ = query(ctx, book, `SELECT coalesce(r.ZFIRSTNAME, '') AS First, coalesce(r.ZLASTNAME, '') AS Last, coalesce(r.ZORGANIZATION, '') AS Org, `+
				v+` JOIN ZABCDRECORD r ON r.Z_PK = p.ZOWNER ORDER BY r.Z_PK`, func(r row) {
				n.add(r.Value, cmp.Or(strings.Join(strings.Fields(r.First+" "+r.Last), " "), strings.TrimSpace(r.Org)))
			})
		}
	}
	return n
}

// file is an attachment's path within the Messages folder, and whether it is
// there in full: what is still coming (states 1 to 4) is not.
func (m *Mac) file(filename string, state int) (string, bool) {
	rel := strings.TrimPrefix(strings.TrimPrefix(filename, "~/"), m.home+"/")
	rel, ok := strings.CutPrefix(rel, macMessages+"/")
	if !ok || state >= 1 && state <= 4 {
		return "", false
	}
	root, err := os.OpenRoot(filepath.Join(m.home, macMessages))
	if err != nil {
		return "", false
	}
	defer root.Close()
	info, err := root.Stat(rel)
	return rel, err == nil && info.Mode().IsRegular()
}

// arriving is how long a file may come after its message.
const arriving = 24 * time.Hour

// settle has files that are not there yet asked for again (Upload).
func settle(msgs []gm.Message) []gm.Message {
	for i := range msgs {
		for k := range msgs[i].Media {
			if f := &msgs[i].Media[k]; f.Gone && time.Since(msgs[i].At) < arriving {
				f.ID, f.Gone = "", false
			}
		}
	}
	return msgs
}

// text is s as SQL that nothing in it can end.
func text(s string) string { return "CAST(x'" + hex.EncodeToString([]byte(s)) + "' AS TEXT)" }

// about is the condition for the messages called guids and the reactions to them.
func about(guids map[string]bool) string {
	var list []string
	for g := range guids {
		list = append(list, text(g))
	}
	if len(list) == 0 {
		return ""
	}
	slices.Sort(list)
	in := " IN (" + strings.Join(list, ", ") + ")"
	return "(m.guid" + in + " OR m.associated_message_type BETWEEN 2000 AND 3999 AND " + target + in + ")"
}

// target is the message a reaction is to: "p:0/<guid>" or "bp:<guid>".
const target = `CASE WHEN instr(m.associated_message_guid, '/') > 0 THEN substr(m.associated_message_guid, instr(m.associated_message_guid, '/') + 1)
	ELSE replace(m.associated_message_guid, 'bp:', '') END`

// Run watches the database, until ctx ends or it can't be read.
func (m *Mac) Run(ctx context.Context, handle func(any)) error {
	stamp := m.stamp()
	if err := m.mark(ctx); err != nil {
		return err
	}
	m.mu.Lock()
	m.up, m.handle = true, handle
	m.mu.Unlock()
	defer func() { m.mu.Lock(); m.up = false; m.mu.Unlock() }()
	handle(gm.Connection{Up: true})
	handle(gm.CatchUp{})
	t := time.NewTicker(MacLook)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
		now := m.stamp()
		if now == stamp {
			continue
		}
		if err := m.news(ctx); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		stamp = now
	}
}

// stamp changes with every write to the database.
func (m *Mac) stamp() string {
	s := ""
	for _, end := range []string{"", "-wal"} {
		if info, err := os.Stat(m.db() + end); err == nil {
			s += fmt.Sprint(info.Size(), info.ModTime().UnixNano(), " ")
		}
	}
	return s
}

// mark has news begin with what comes after now.
func (m *Mac) mark(ctx context.Context) error {
	if err := m.access(); err != nil {
		return err
	}
	m.since = (time.Now().Unix() - appleEpoch) * 1e9
	return query(ctx, m.db(), "SELECT coalesce(max(ROWID), 0) AS N FROM message", func(r struct{ N int64 }) { m.last = r.N })
}

// news hands over what came or changed since it last looked.
func (m *Mac) news(ctx context.Context) error {
	has, err := columns(ctx, m.db(), "message")
	if err != nil {
		return err
	}
	since := (time.Now().Unix() - appleEpoch) * 1e9
	cond := []string{"m.ROWID > " + strconv.FormatInt(m.last, 10)}
	for _, c := range []string{"date_edited", "date_retracted"} {
		if has[c] {
			cond = append(cond, "m."+c+" > "+strconv.FormatInt(m.since-60e9, 10))
		}
	}
	type row struct {
		Row          int64
		GUID, Target string
		Kind         int
	}
	guids, last := map[string]bool{}, m.last
	for g := range m.sending {
		guids[g] = true
	}
	if err := query(ctx, m.db(), `SELECT m.ROWID AS Row, coalesce(m.guid, '') AS GUID, m.associated_message_type AS Kind, coalesce(`+target+`, '') AS Target
		FROM message m JOIN chat_message_join j ON j.message_id = m.ROWID WHERE `+strings.Join(cond, " OR "), func(r row) {
		last = max(last, r.Row)
		if r.Kind >= 2000 && r.Kind < 4000 {
			r.GUID = r.Target
		}
		if r.GUID != "" {
			guids[r.GUID] = true
		}
	}); err != nil {
		return err
	}
	h, err := m.read(ctx, func(*History) string { return about(guids) })
	if err != nil {
		return err
	}
	if err := m.latest(ctx, h); err != nil {
		return err
	}
	seen := map[string]bool{}
	for i := range h.chats {
		c := &h.chats[i]
		msgs := settle(h.msgs[c.ID])
		if len(msgs) > 0 || m.unread[c.ID] != c.Unread {
			m.handle(c)
		}
		m.unread[c.ID] = c.Unread
		for k := range msgs {
			seen[msgs[k].ID] = true
			m.handle(&msgs[k])
		}
	}
	if err := m.unsent(ctx, guids, seen); err != nil {
		return err
	}
	m.last, m.since = last, since
	return nil
}

// unsent notes which of guids are still going out.
func (m *Mac) unsent(ctx context.Context, guids, seen map[string]bool) error {
	left := map[string]bool{}
	for g := range guids {
		if !seen[g] {
			left[g] = true
		}
	}
	m.sending = map[string]bool{}
	only := about(left)
	if only == "" {
		return nil
	}
	return query(ctx, m.db(), `SELECT m.guid AS GUID FROM message m WHERE m.is_from_me = 1 AND m.is_sent = 0 AND m.error = 0 AND m.item_type = 0
		AND m.associated_message_type = 0 AND m.date > `+strconv.FormatInt((time.Now().Add(-sendingFor).Unix()-appleEpoch)*1e9, 10)+` AND `+only,
		func(r struct{ GUID string }) { m.sending[r.GUID] = true })
}

// IsConnected: the database is being watched.
func (m *Mac) IsConnected() bool { m.mu.Lock(); defer m.mu.Unlock(); return m.up }

// Chats is every chat of the Messages app.
func (m *Mac) Chats(ctx context.Context) ([]gm.Chat, error) {
	h, err := m.read(ctx, nil)
	if err != nil {
		return nil, err
	}
	return h.chats, nil
}

// Chat is one of them.
func (m *Mac) Chat(ctx context.Context, id string) (gm.Chat, error) {
	h, err := m.read(ctx, nil)
	if err != nil {
		return gm.Chat{}, err
	}
	return h.Chat(ctx, id)
}

// NewChat is the chat with a number or an address, there already or not.
func (m *Mac) NewChat(ctx context.Context, number string) (gm.Chat, error) {
	h, err := m.read(ctx, nil)
	if err != nil {
		return gm.Chat{}, err
	}
	id := address(number)
	if c, _ := h.Chat(ctx, id); !c.Deleted {
		return c, nil
	}
	return direct(id, h.names.of(id)), nil
}

// Messages is a whole chat at once, newest first.
func (m *Mac) Messages(ctx context.Context, chat string, _ *gm.Page) ([]gm.Message, *gm.Page, error) {
	h, err := m.read(ctx, func(h *History) string {
		var rows []string
		for row, id := range h.byRow {
			if id == chat {
				rows = append(rows, strconv.FormatInt(row, 10))
			}
		}
		if len(rows) == 0 {
			return ""
		}
		return "j.chat_id IN (" + strings.Join(rows, ", ") + ")"
	})
	if err != nil {
		return nil, nil, err
	}
	msgs := settle(h.msgs[chat])
	slices.Reverse(msgs)
	return msgs, nil, nil
}

// Upload looks again for a file that had not come yet.
func (m *Mac) Upload(ctx context.Context, msgID, _ string) (gm.Message, error) {
	h, err := m.read(ctx, func(*History) string { return about(map[string]bool{msgID: true}) })
	if err != nil {
		return gm.Message{}, err
	}
	for _, msgs := range h.msgs {
		for _, x := range msgs {
			x.Media = slices.DeleteFunc(x.Media, func(f gm.Media) bool { return f.Gone })
			if x.ID == msgID && len(x.Media) > 0 {
				return x, nil
			}
		}
	}
	return gm.Message{}, errors.New("the Messages app does not have the file yet")
}

// Download copies a file out of the Messages folder.
func (m *Mac) Download(_ context.Context, f gm.Media, w io.Writer) error {
	root, err := os.OpenRoot(filepath.Join(m.home, macMessages))
	if err != nil {
		return err
	}
	defer root.Close()
	in, err := root.Open(f.ID)
	if err != nil {
		return err
	}
	defer in.Close()
	_, err = io.Copy(w, in)
	return err
}

// tell asks the Messages app to send what ("text" or "file") to a chat by
// its name there, or to a person through a service.
const tell = `on run argv
	set {how, whom, what, body} to argv
	if what is "file" then set body to POSIX file body
	tell application "Messages"
		if how is "chat" then
			send body to chat id whom
		else if how is "iMessage" then
			send body to participant whom of (1st account whose service type = iMessage)
		else
			send body to participant whom of (1st account whose service type = SMS)
		end if
	end tell
end run
`

func script(ctx context.Context, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, Osascript, append([]string{"-"}, args...)...)
	cmd.Stdin = strings.NewReader(tell)
	b, err := cmd.CombinedOutput()
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return gm.ErrUncertain
	case strings.Contains(string(b), "-1743"):
		return errors.New("macOS does not let imsgcli use Messages: allow it under System Settings → Privacy & Security → Automation")
	}
	return fmt.Errorf("the Messages app refused: %s", strings.TrimSpace(string(b)))
}

// Send has the Messages app send, and waits until its database says that the
// message went out.
func (m *Mac) Send(ctx context.Context, to gm.Chat, o gm.Outgoing) error {
	if !m.IsConnected() {
		return gm.ErrNotConnected
	}
	h, err := m.read(ctx, nil)
	if err != nil {
		return err
	}
	ways := [][2]string{{"iMessage", to.ID}, {"SMS", to.ID}}
	if guid := h.guids[to.ID]; guid != "" {
		ways = [][2]string{{"chat", guid}}
	} else if to.Group {
		return errors.New("the Messages app does not have the group")
	}
	if o.File == "" {
		return m.send(ctx, to, ways, "text", o.Text, o.TmpID)
	}
	// The app may read its own folder, and not every other.
	staged, err := m.stage(o.File)
	if err != nil {
		return err
	}
	defer os.RemoveAll(filepath.Dir(staged))
	if err := m.send(ctx, to, ways, "file", staged, o.TmpID); err != nil || o.Text == "" {
		return err
	}
	if err := m.send(ctx, to, ways, "text", o.Text, ""); err != nil {
		return fmt.Errorf("the file went out and its caption did not: %w", errors.Join(gm.ErrUncertain, err))
	}
	return nil
}

func (m *Mac) stage(file string) (string, error) {
	in, err := os.Open(file)
	if err != nil {
		return "", err
	}
	defer in.Close()
	dir, err := os.MkdirTemp(filepath.Join(m.home, macMessages, "Attachments"), "imsgcli-")
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, filepath.Base(file))
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err == nil {
		_, err = io.Copy(out, in)
		err = errors.Join(err, out.Close())
	}
	if err != nil {
		os.RemoveAll(dir)
		return "", err
	}
	return path, nil
}

// errFailed: the app tried, and the message did not go out.
var errFailed = errors.New("the Messages app could not deliver it")

func (m *Mac) send(ctx context.Context, to gm.Chat, ways [][2]string, what, body, tmpID string) (err error) {
	for _, way := range ways { // the next only after one that surely failed
		var before int64
		if err := query(ctx, m.db(), "SELECT coalesce(max(ROWID), 0) AS N FROM message", func(r struct{ N int64 }) { before = r.N }); err != nil {
			return err
		}
		if err = script(ctx, way[0], way[1], what, body); errors.Is(err, gm.ErrUncertain) {
			return err
		} else if err != nil {
			continue
		}
		if err = m.wentOut(ctx, to, before, what, body, tmpID); !errors.Is(err, errFailed) {
			return err
		}
	}
	return err
}

// wentOut waits for the message in the database, and hands it over.
func (m *Mac) wentOut(ctx context.Context, to gm.Chat, before int64, what, body, tmpID string) error {
	end := time.Now().Add(MacSent)
	for time.Now().Before(end) {
		select {
		case <-ctx.Done():
			return gm.ErrUncertain
		case <-time.After(MacLook / 8):
		}
		h, err := m.read(ctx, func(*History) string {
			return "m.ROWID > " + strconv.FormatInt(before, 10) + " AND m.is_from_me = 1 AND m.is_sent = 1 AND m.error = 0"
		})
		if err != nil {
			return gm.ErrUncertain
		}
		for _, x := range h.msgs[to.ID] {
			if what == "text" && x.Text == plainText(body) || what == "file" && len(x.Media) > 0 {
				x := settle([]gm.Message{x})[0]
				x.TmpID = tmpID
				m.handle(&x)
				return nil
			}
		}
		failed := 0
		if err := query(ctx, m.db(), `SELECT count(*) AS N FROM message m JOIN chat_message_join j ON j.message_id = m.ROWID JOIN chat c ON c.ROWID = j.chat_id
			WHERE m.ROWID > `+strconv.FormatInt(before, 10)+` AND m.is_from_me = 1 AND m.error <> 0 AND c.guid = `+text(cmp.Or(h.guids[to.ID], "-")), func(r struct{ N int }) { failed = r.N }); err != nil {
			return gm.ErrUncertain
		}
		if failed > 0 {
			return errFailed
		}
	}
	return gm.ErrUncertain
}

// MarkRead is for the owner's hand: the app has no word for it.
func (m *Mac) MarkRead(context.Context, string, string) error {
	return errors.New("the Messages app lets no program mark a chat read; open the chat in it")
}

// Unpair forgets the Messages app here; it goes on as it is.
func (m *Mac) Unpair(context.Context) error {
	p, _ := Load(m.dir)
	p.Mac = false
	return p.Save(m.dir)
}
