package iphone

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/texts/internal/gm"
)

const (
	smsDB  = "Library/SMS/sms.db"
	bookDB = "Library/AddressBook/AddressBook.sqlitedb"
	filesP = "Library/SMS/Attachments/"
)

// History is the messages of a backup, handed over as a phone's.
type History struct {
	Refuses // it can only be read

	b     *Backup
	files map[string]file // the attachments the backup has, by path
	media func(filename string, state int) (id string, there bool)

	byRow map[int64]string  // which chat a row of the database is
	index map[string]int    // where it is in chats
	guids map[string]string // the name Messages has for a chat, by id
	names names
	chats []gm.Chat
	msgs  map[string][]gm.Message // by chat, oldest first
}

// ReadHistory reads the messages and the address book of a backup.
func ReadHistory(ctx context.Context, b *Backup) (*History, error) {
	h := &History{b: b, names: newNames(), msgs: map[string][]gm.Message{}}
	lib, err := b.files(ctx, "Library/")
	if err != nil {
		return nil, err
	}
	if _, ok := lib[smsDB]; !ok {
		return nil, errors.New("the backup has no messages in it")
	}
	h.files = map[string]file{}
	for p, f := range lib {
		if strings.HasPrefix(p, filesP) {
			h.files[p] = f
		}
	}
	unpack := func(rel, name string) (string, error) {
		path := filepath.Join(b.tmp, name)
		for _, end := range []string{"", "-wal"} { // its newest changes may be beside it
			if f, ok := lib[rel+end]; ok {
				if err := b.extract(f, path+end); err != nil {
					return "", fmt.Errorf("%s: %w", rel+end, err)
				}
			}
		}
		return path, nil
	}
	if _, ok := lib[bookDB]; ok {
		path, err := unpack(bookDB, "contacts.db")
		if err == nil {
			err = h.readNames(ctx, path)
		}
		if err != nil {
			return nil, fmt.Errorf("the address book: %w", err)
		}
	}
	h.media = func(filename string, _ int) (string, bool) {
		rel := strings.TrimPrefix(strings.TrimPrefix(filename, "~/"), "/var/mobile/")
		_, there := h.files[rel]
		return rel, there
	}
	path, err := unpack(smsDB, "sms.db")
	if err != nil {
		return nil, err
	}
	if err := h.readChats(ctx, path); err != nil {
		return nil, fmt.Errorf("the chats: %w", err)
	}
	if err := h.readMessages(ctx, path, "1"); err != nil {
		return nil, fmt.Errorf("the messages: %w", err)
	}
	// Every import looks at every chat: an old message may have a new
	// reaction, with nothing newer beside it.
	for i := range h.chats {
		h.chats[i].LatestID += "@" + strconv.FormatInt(time.Now().UnixNano(), 10)
	}
	h.chats = slices.DeleteFunc(h.chats, func(c gm.Chat) bool { return len(h.msgs[c.ID]) == 0 })
	return h, nil
}

func (h *History) readNames(ctx context.Context, path string) error {
	type row struct{ First, Last, Org, Value string }
	return query(ctx, path, `SELECT coalesce(p.First, '') AS First, coalesce(p.Last, '') AS Last, coalesce(p.Organization, '') AS Org, v.value AS Value
		FROM ABMultiValue v JOIN ABPerson p ON p.ROWID = v.record_id
		WHERE v.property IN (3, 4) AND v.value IS NOT NULL ORDER BY p.ROWID`, func(r row) {
		name := strings.Join(strings.Fields(r.First+" "+r.Last), " ")
		if name == "" {
			name = strings.TrimSpace(r.Org)
		}
		h.names.add(r.Value, name)
	})
}

// appleEpoch is where the phone counts from.
var appleEpoch = time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC).Unix()

func appleTime(v int64) time.Time {
	if v > 1e12 || v < -1e12 { // nanoseconds, since iOS 11
		return time.Unix(appleEpoch+v/1e9, v%1e9)
	}
	return time.Unix(appleEpoch+v, 0)
}

// reactions the phone has names for.
var tapbacks = map[int]string{0: "❤️", 1: "👍", 2: "👎", 3: "😂", 4: "‼️", 5: "❓"}

// col selects a column that not every version has.
func col(have map[string]bool, table, name, without string) string {
	if have[name] {
		return "coalesce(" + table + "." + name + ", " + without + ") AS " + name
	}
	return without + " AS " + name
}

func (h *History) readChats(ctx context.Context, path string) error {
	inChat, err := columns(ctx, path, "chat")
	if err != nil {
		return err
	}
	if !inChat["chat_identifier"] {
		return errors.New("a database imsgcli does not know")
	}

	// The phone has a chat for each way of reaching the same person; here
	// they are one.
	h.byRow, h.index, h.guids = map[int64]string{}, map[string]int{}, map[string]string{}
	type chatRow struct {
		ROWID        int64  `json:"id"`
		Identifier   string `json:"chat_identifier"`
		Style        int    `json:"style"`
		DisplayName  string `json:"display_name"`
		IsArchived   int    `json:"is_archived"`
		IsBlackholed int    `json:"is_blackholed"`
		GUID         string `json:"guid"`
	}
	if err := query(ctx, path, "SELECT c.ROWID AS id, coalesce(c.chat_identifier, '') AS chat_identifier, "+strings.Join([]string{
		col(inChat, "c", "style", "45"), col(inChat, "c", "display_name", "''"), col(inChat, "c", "is_archived", "0"), col(inChat, "c", "is_blackholed", "0"), col(inChat, "c", "guid", "''"),
	}, ", ")+" FROM chat c ORDER BY c.ROWID", func(r chatRow) {
		c := direct(address(r.Identifier), "")
		if r.Style == 43 {
			c = gm.Chat{ID: r.Identifier, Group: true, ReadOnly: true, Name: r.DisplayName, People: []gm.Person{me}, Outgoing: me.ID}
		} else if name := h.names.of(c.ID); name != "" {
			c.People[1] = person(c.ID, name)
		}
		if c.ID == "" {
			return
		}
		c.Archived, c.Spam = r.IsArchived != 0, r.IsBlackholed != 0
		h.byRow[r.ROWID], h.guids[c.ID] = c.ID, cmp.Or(r.GUID, h.guids[c.ID]) // the newest way
		if i, ok := h.index[c.ID]; ok {
			was := &h.chats[i]
			if c.Name != "" {
				was.Name = c.Name
			}
			was.Archived, was.Spam = was.Archived && c.Archived, was.Spam && c.Spam
			return
		}
		h.index[c.ID] = len(h.chats)
		h.chats = append(h.chats, c)
	}); err != nil {
		return err
	}
	type member struct {
		Chat int64
		ID   string
	}
	return query(ctx, path, "SELECT j.chat_id AS Chat, h.id AS ID FROM chat_handle_join j JOIN handle h ON h.ROWID = j.handle_id", func(r member) {
		i, ok := h.index[h.byRow[r.Chat]]
		if !ok || !h.chats[i].Group {
			return
		}
		p := address(r.ID)
		if !slices.ContainsFunc(h.chats[i].People, func(q gm.Person) bool { return q.ID == p }) {
			h.chats[i].People = append(h.chats[i].People, person(p, h.names.of(p)))
		}
	})
}

// readMessages adds the messages that are, being m of chat j, as only says.
func (h *History) readMessages(ctx context.Context, path, only string) error {
	has, err := columns(ctx, path, "message")
	if err != nil {
		return err
	}
	if !has["guid"] {
		return errors.New("a database imsgcli does not know")
	}
	inFile, err := columns(ctx, path, "attachment")
	if err != nil {
		return err
	}
	from := " FROM message m JOIN chat_message_join j ON j.message_id = m.ROWID "

	media := map[int64][]gm.Media{}
	type fileRow struct {
		Msg              int64
		Path, Mime, Name string
		Size             int64
		State            int `json:"transfer_state"`
	}
	if err := query(ctx, path, `SELECT j.message_id AS Msg, coalesce(a.filename, '') AS Path, coalesce(a.mime_type, '') AS Mime,
		coalesce(a.transfer_name, '') AS Name, coalesce(a.total_bytes, 0) AS Size, `+col(inFile, "a", "transfer_state", "5")+`
		FROM attachment a JOIN message_attachment_join j ON j.attachment_id = a.ROWID
		WHERE j.message_id IN (SELECT m.ROWID`+from+`WHERE `+only+`) ORDER BY j.message_id, a.ROWID`, func(r fileRow) {
		if strings.HasSuffix(r.Name, ".pluginPayloadAttachment") {
			return // a link's preview
		}
		id, there := h.media(r.Path, r.State)
		media[r.Msg] = append(media[r.Msg], gm.Media{
			Part: strconv.Itoa(len(media[r.Msg])), ID: id, Mime: r.Mime, Name: filepath.Base("/" + r.Name), Size: r.Size, Gone: !there,
		})
	}); err != nil {
		return err
	}

	type msgRow struct {
		ROWID     int64  `json:"id"`
		Chat      int64  `json:"chat"`
		GUID      string `json:"guid"`
		Text      string `json:"text"`
		Body      string `json:"body"`
		Date      int64  `json:"date"`
		Mine      int    `json:"mine"`
		Handle    string `json:"handle"`
		Read      int    `json:"is_read"`
		Error     int    `json:"error"`
		Item      int    `json:"item_type"`
		Kind      int    `json:"associated_message_type"`
		Target    string `json:"associated_message_guid"`
		Emoji     string `json:"associated_message_emoji"`
		ReplyTo   string `json:"thread_originator_guid"`
		Retracted int64  `json:"date_retracted"`
		Sent      int    `json:"is_sent"`
	}
	body := "''"
	if has["attributedBody"] { // where the text is on newer phones
		body = "CASE WHEN coalesce(m.text, '') = '' THEN coalesce(hex(m.attributedBody), '') ELSE '' END"
	}
	type spot struct {
		chat string
		i    int
	}
	where := map[string]spot{}
	type reaction struct{ who, emoji string }
	reacted := map[string][]reaction{}
	err = query(ctx, path, "SELECT m.ROWID AS id, j.chat_id AS chat, m.guid AS guid, coalesce(m.text, '') AS text, "+body+` AS body, m.date AS date,
		coalesce(m.is_from_me, 0) AS mine, coalesce(h.id, '') AS handle, `+strings.Join([]string{
		col(has, "m", "is_read", "1"), col(has, "m", "error", "0"), col(has, "m", "item_type", "0"), col(has, "m", "associated_message_type", "0"),
		col(has, "m", "associated_message_guid", "''"), col(has, "m", "associated_message_emoji", "''"),
		col(has, "m", "thread_originator_guid", "''"), col(has, "m", "date_retracted", "0"),
		col(has, "m", "is_sent", "1"),
	}, ", ")+from+`LEFT JOIN handle h ON h.ROWID = m.handle_id
		WHERE `+only+` ORDER BY m.date, m.ROWID`, func(r msgRow) {
		i, ok := h.index[h.byRow[r.Chat]]
		if _, twice := where[r.GUID]; !ok || twice || r.GUID == "" || r.Item != 0 { // item: a name changed, someone left
			return
		}
		c := &h.chats[i]
		from := me
		if r.Mine == 0 {
			addr := address(r.Handle)
			if addr == "" && !c.Group {
				addr = c.ID
			}
			from = person(addr, h.names.of(addr))
		}
		if r.Kind >= 2000 && r.Kind < 4000 {
			_, target, _ := strings.Cut(r.Target, "/") // "p:0/<guid>"
			if target == "" {
				target = strings.TrimPrefix(r.Target, "bp:")
			}
			emoji := tapbacks[r.Kind%1000]
			if r.Kind%1000 == 6 {
				emoji = r.Emoji
			}
			list := slices.DeleteFunc(reacted[target], func(x reaction) bool { return x.who == from.ID })
			if r.Kind < 3000 && emoji != "" {
				list = append(list, reaction{from.ID, emoji})
			}
			reacted[target] = list
			return
		}
		m := gm.Message{
			ID: r.GUID, ChatID: c.ID, From: from, FromMe: r.Mine != 0, At: appleTime(r.Date),
			State: gm.Received, Text: plainText(r.Text), Media: media[r.ROWID], ReplyTo: r.ReplyTo,
		}
		if m.Text == "" && r.Body != "" {
			if raw, err := hex.DecodeString(r.Body); err == nil {
				m.Text = plainText(archivedText(raw))
			}
		}
		if m.FromMe {
			m.State = gm.Sent
		}
		switch {
		case r.Retracted != 0:
			m.State, m.Text, m.Media = gm.Retracted, "", nil
		case r.Error != 0 && m.FromMe:
			return // it never went out
		case m.FromMe && r.Sent == 0 && time.Since(m.At) < sendingFor:
			return // it has not yet
		case m.Text == "" && len(m.Media) == 0:
			return // an app's own, or a game's
		}
		if !m.FromMe && r.Read == 0 {
			c.Unread = true
		}
		c.LatestID, c.Last = m.ID, m.At
		where[m.ID] = spot{c.ID, len(h.msgs[c.ID])}
		h.msgs[c.ID] = append(h.msgs[c.ID], m)
	})
	if err != nil {
		return err
	}
	for guid, list := range reacted {
		at, ok := where[guid]
		if !ok {
			continue
		}
		m := &h.msgs[at.chat][at.i]
		for _, r := range list {
			i := slices.IndexFunc(m.Reactions, func(x gm.Reaction) bool { return x.Emoji == r.emoji })
			if i < 0 {
				i = len(m.Reactions)
				m.Reactions = append(m.Reactions, gm.Reaction{Emoji: r.emoji})
			}
			m.Reactions[i].People = append(m.Reactions[i].People, r.who)
		}
	}
	return nil
}

// sendingFor is how long a message may take to go out.
const sendingFor = 10 * time.Minute

// plainText is a message's text without the marks its files stand at.
func plainText(s string) string { return strings.TrimSpace(strings.ReplaceAll(s, "\ufffc", "")) }

// archivedText is the string an archived NSAttributedString (a typedstream)
// begins with; what comes after is how it looks.
func archivedText(b []byte) string {
	_, b, ok := bytes.Cut(b, []byte("\x84\x01+"))
	if !ok || len(b) == 0 {
		return ""
	}
	n, b := uint64(b[0]), b[1:]
	size := map[uint64]int{0x81: 2, 0x82: 4, 0x83: 8}[n]
	if size > 0 {
		if len(b) < size {
			return ""
		}
		var x [8]byte
		copy(x[:], b[:size])
		n, b = binary.LittleEndian.Uint64(x[:]), b[size:]
	}
	if n > uint64(len(b)) {
		return ""
	}
	return strings.ToValidUTF8(string(b[:n]), "\ufffd")
}

// Count is how many chats and messages the backup has.
func (h *History) Count() (chats, messages int) {
	for _, m := range h.msgs {
		messages += len(m)
	}
	return len(h.chats), messages
}

// How far the two clocks may be apart: what came in has the phone's own time
// both ways, what was sent from here this computer's.
const (
	sameArrival = 5
	sameSending = 180
)

// Meet gives the messages that ar has from Bluetooth the names they have
// there, so they are not saved twice; a group's message that could only be
// put with its sender is taken from there. It answers how many moved.
func (h *History) Meet(ar *archive.Archive) (moved int, err error) {
	type row struct {
		archive.Row
		text string
		used bool
	}
	live := map[string][]row{}
	of := func(chat string) []row {
		if rows, ok := live[chat]; ok {
			return rows
		}
		rows := []row{}
		if c, err := ar.Chat(chat); err == nil {
			for _, r := range c.Rows() {
				if fromBluetooth(r.ID) {
					_, e, _ := c.RowEntry(r.ID)
					rows = append(rows, row{Row: r, text: strings.TrimSpace(e.Text)})
				}
			}
		}
		live[chat] = rows
		return rows
	}
	find := func(chat string, m gm.Message) *row {
		rows, at := of(chat), m.At.Unix()
		within := int64(sameArrival)
		if m.FromMe {
			within = sameSending
		}
		var best *row
		var bestOff int64
		same, only := 0, (*row)(nil)
		for i := range rows {
			r := &rows[i]
			off := max(r.TS-at, at-r.TS)
			if r.used || r.FromMe != m.FromMe || off > within {
				continue
			}
			if off <= sameArrival {
				same, only = same+1, r
			}
			if r.text == strings.TrimSpace(m.Text) && (best == nil || off < bestOff) {
				best, bestOff = r, off
			}
		}
		if best == nil && same == 1 && !m.FromMe && (only.text == "" || m.State == gm.Retracted) {
			best = only // it came without its photo, or was taken back since
		}
		if best != nil {
			best.used = true
		}
		return best
	}
	names := map[string]string{}
	// One-to-one chats first: what is theirs is not a group's.
	for _, groups := range []bool{false, true} {
		for _, c := range h.chats {
			if c.Group != groups {
				continue
			}
			key := c.ID
			if groups {
				key = "g" + c.ID
			}
			saved, _ := ar.Chat(key)
			for i := range h.msgs[c.ID] {
				m := &h.msgs[c.ID][i]
				if saved != nil && saved.Has(m.ID) {
					continue
				}
				if r := find(key, *m); r != nil {
					names[m.ID], m.ID = r.ID, r.ID
					continue
				}
				if !groups || m.FromMe {
					continue
				}
				if r := find(m.From.ID, *m); r != nil {
					with, err := ar.Chat(m.From.ID)
					if err != nil {
						return moved, err
					}
					if _, err := with.Remove(r.ID); err != nil {
						return moved, err
					}
					if err := with.Flush(); err != nil {
						return moved, err
					}
					moved++
				}
			}
		}
	}
	for _, c := range h.chats {
		for i := range h.msgs[c.ID] {
			if m := &h.msgs[c.ID][i]; names[m.ReplyTo] != "" {
				m.ReplyTo = names[m.ReplyTo]
			}
		}
	}
	return moved, nil
}

// Remember leaves in the store folder dir what Bluetooth needs of this.
func (h *History) Remember(dir string) error {
	k := known{Names: h.names.whole, Chats: map[string]gm.Chat{}, Recent: []arrived{}}
	since := time.Now().Add(-recently)
	for _, c := range h.chats {
		k.Chats[c.ID] = c
		for _, p := range c.People { // found by the end of the number
			if !p.Me && p.Name != "" {
				k.Names[p.ID] = p.Name
			}
		}
		for _, m := range h.msgs[c.ID] {
			if !m.FromMe && m.At.After(since) {
				k.Recent = append(k.Recent, arrived{ID: m.ID, Chat: c.ID, From: m.From.ID, At: m.At.Unix(), Sum: sum(m.Text)})
			}
		}
	}
	slices.SortStableFunc(k.Recent, func(a, b arrived) int { return int(a.At - b.At) })
	return writeJSON(filepath.Join(dir, knownFile), k)
}

// ---- as a phone ----

// Run says that the history can be read, until ctx ends.
func (h *History) Run(ctx context.Context, handle func(any)) error {
	handle(gm.Connection{Up: true})
	handle(gm.CatchUp{})
	<-ctx.Done()
	return nil
}

// IsConnected: a backup is always there.
func (h *History) IsConnected() bool { return true }

// Chats is every chat of the backup.
func (h *History) Chats(context.Context) ([]gm.Chat, error) { return h.chats, nil }

// Chat is one of them.
func (h *History) Chat(_ context.Context, id string) (gm.Chat, error) {
	for _, c := range h.chats {
		if c.ID == id {
			return c, nil
		}
	}
	return gm.Chat{ID: id, Deleted: true}, nil
}

// Messages is a whole chat at once: there may be gaps anywhere in what
// Bluetooth brought.
func (h *History) Messages(_ context.Context, chat string, _ *gm.Page) ([]gm.Message, *gm.Page, error) {
	msgs := slices.Clone(h.msgs[chat])
	slices.Reverse(msgs)
	return msgs, nil, nil
}

// Download takes a file from the backup.
func (h *History) Download(_ context.Context, m gm.Media, w io.Writer) error {
	f, ok := h.files[m.ID]
	if !ok {
		return errors.New("the backup does not have the file")
	}
	tmp, err := os.CreateTemp(h.b.tmp, "file-")
	if err != nil {
		return err
	}
	tmp.Close()
	defer os.Remove(tmp.Name())
	if err := h.b.extract(f, tmp.Name()); err != nil {
		return err
	}
	r, err := os.Open(tmp.Name())
	if err != nil {
		return err
	}
	defer r.Close()
	_, err = io.Copy(w, r)
	return err
}

// Refuses answers what an iPhone lets no computer do.
type Refuses struct{}

var errNotOnIPhone = errors.New("an iPhone lets no computer do this; do it on the phone")

func (Refuses) NewChat(context.Context, string) (gm.Chat, error) {
	return gm.Chat{}, gm.ErrNotConnected
}
func (Refuses) Send(context.Context, gm.Chat, gm.Outgoing) error { return gm.ErrNotConnected }
func (Refuses) React(context.Context, gm.Chat, string, string, string) error {
	return errNotOnIPhone
}
func (Refuses) MarkRead(context.Context, string, string) error { return gm.ErrNotConnected }
func (Refuses) DeleteChat(context.Context, gm.Chat) error      { return errNotOnIPhone }
func (Refuses) Leave(context.Context, gm.Chat) error           { return errNotOnIPhone }
func (Refuses) Block(context.Context, gm.Chat, bool) error     { return errNotOnIPhone }
func (Refuses) Download(context.Context, gm.Media, io.Writer) error {
	return errors.New("only a backup has the file")
}
func (Refuses) Upload(context.Context, string, string) (gm.Message, error) {
	return gm.Message{}, errors.New("only a backup has the file")
}
func (Refuses) Unpair(context.Context) error { return nil }
