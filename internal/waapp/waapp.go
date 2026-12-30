// Package waapp reads the database WhatsApp's own app for Mac (and iPhone)
// keeps its chats in. It works on a copy and never writes to the app's files.
package waapp

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/sqliteutil"
)

// File is the database's name, by which an import knows it.
const File = "ChatStorage.sqlite"

// DefaultPath is where WhatsApp for Mac keeps it.
func DefaultPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "Group Containers", "group.net.whatsapp.WhatsApp.shared", File), nil
}

// Message is a message as the app keeps it.
type Message struct {
	ID       string // WhatsApp's own, the same on every device
	Chat     string // JID
	ChatName string
	Sender   string // JID; "" for your own
	FromMe   bool
	Time     time.Time
	Kind     string // text | image | video | audio | contact | location | document | gif | sticker
	Text     string // or caption
	Title    string // a document's name
	File     string // relative to the store's folder; "" without one
	Lat, Lon float64
}

// Store is a copy of the app's database, open for reading.
type Store struct {
	// Accounts are the JIDs of the account the app is linked to, as far as
	// it tells: none for a database without its neighbours.
	Accounts []string
	// AsOf is the time of the newest message: the app ran then.
	AsOf time.Time
	// Names are what people call themselves, by JID; Numbers the phone
	// number JID of a hidden one.
	Names, Numbers map[string]string

	db    *sql.DB
	files *os.Root
}

// appleEpoch is 2001-01-01, which the app counts seconds from.
const appleEpoch = 978307200

// kinds are the message types with something to save. Notices (6, 10),
// deleted messages and reactions (14), view-once messages and whatever a
// newer app adds are not among them.
var kinds = map[int]string{
	0: "text", 1: "image", 2: "video", 3: "audio", 4: "contact", 5: "location",
	7: "text", 8: "document", 11: "gif", 15: "sticker",
}

// Open copies the database at path, and what lies beside it, into tmp and
// opens the copy. The caller removes tmp.
func Open(ctx context.Context, path, tmp string) (_ *Store, err error) {
	copied, err := snapshot(path, tmp)
	if err != nil {
		return nil, err
	}
	s := &Store{Names: map[string]string{}, Numbers: map[string]string{}}
	defer func() {
		if err != nil {
			s.Close()
		}
	}()
	if s.db, err = open(copied); err != nil {
		return nil, err
	}
	// The app names files from the folder "Message" beside its database.
	if root, rerr := os.OpenRoot(filepath.Join(filepath.Dir(path), "Message")); rerr == nil {
		s.files = root
	} else if !errors.Is(rerr, os.ErrNotExist) {
		return nil, rerr
	}
	var newest sql.NullFloat64
	if err = s.db.QueryRowContext(ctx, `SELECT max(ZMESSAGEDATE) FROM ZWAMESSAGE WHERE ZMESSAGEDATE < ?`,
		float64(time.Now().Unix()-appleEpoch)).Scan(&newest); err != nil {
		return nil, fmt.Errorf("%s is not a WhatsApp database this wacli can read: %w", path, err)
	}
	s.AsOf = appleTime(newest.Float64)
	s.pairs(ctx, s.db, `SELECT ZJID, ZPUSHNAME FROM ZWAPROFILEPUSHNAME`, s.Names)
	s.beside(ctx, path, tmp, "ContactsV2.sqlite", func(db *sql.DB) {
		lids := map[string]string{}
		s.pairs(ctx, db, `SELECT ZLID, ZWHATSAPPID FROM ZWAADDRESSBOOKCONTACT`, lids)
		for lid, pn := range lids {
			if !strings.Contains(lid, "@") {
				lid += "@lid"
			}
			s.Numbers[lid] = pn
		}
	})
	s.beside(ctx, path, tmp, "Axolotl.sqlite", func(db *sql.DB) {
		for _, column := range []string{"ZUSERJIDSTRING", "ZACCOUNTJIDSTRING"} {
			ids := map[string]string{}
			s.pairs(ctx, db, `SELECT `+column+`, `+column+` FROM ZWAZMDACCOUNT`, ids)
			for id := range ids {
				if !slices.Contains(s.Accounts, id) {
					s.Accounts = append(s.Accounts, id)
				}
			}
		}
	})
	return s, nil
}

func (s *Store) Close() {
	if s.db != nil {
		s.db.Close()
	}
	if s.files != nil {
		s.files.Close()
	}
}

func open(path string) (*sql.DB, error) {
	return sql.Open("sqlite3", sqliteutil.FileURI(path, "_busy_timeout=5000"))
}

// beside reads another of the app's databases, when it is there.
func (s *Store) beside(ctx context.Context, path, tmp, name string, read func(*sql.DB)) {
	copied, err := snapshot(filepath.Join(filepath.Dir(path), name), tmp)
	if err != nil {
		return
	}
	db, err := open(copied)
	if err != nil {
		return
	}
	defer db.Close()
	read(db)
}

// pairs adds a query's two columns to into. What an app's version doesn't
// have is left out: names and numbers are extras.
func (s *Store) pairs(ctx context.Context, db *sql.DB, query string, into map[string]string) {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var k, v sql.NullString
		if rows.Scan(&k, &v) == nil && k.String != "" && v.String != "" {
			into[k.String] = v.String
		}
	}
}

// Messages hands every message sent up to until to each, chat by chat and
// oldest first, and counts those of a kind it can't save.
func (s *Store) Messages(ctx context.Context, until time.Time, each func(Message) error) (unread int, err error) {
	place := "0, 0"
	if s.has(ctx, "ZWAMEDIAITEM", "ZLATITUDE") && s.has(ctx, "ZWAMEDIAITEM", "ZLONGITUDE") {
		place = "COALESCE(i.ZLATITUDE, 0), COALESCE(i.ZLONGITUDE, 0)"
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT m.ZSTANZAID, c.ZCONTACTJID, COALESCE(c.ZPARTNERNAME, ''), COALESCE(g.ZMEMBERJID, m.ZFROMJID, ''),
		       COALESCE(m.ZISFROMME, 0), m.ZMESSAGEDATE, COALESCE(m.ZMESSAGETYPE, 0), COALESCE(m.ZTEXT, ''),
		       COALESCE(i.ZTITLE, ''), COALESCE(i.ZMEDIALOCALPATH, ''), `+place+`
		FROM ZWAMESSAGE m
		JOIN ZWACHATSESSION c ON c.Z_PK = m.ZCHATSESSION
		LEFT JOIN ZWAGROUPMEMBER g ON g.Z_PK = m.ZGROUPMEMBER
		LEFT JOIN ZWAMEDIAITEM i ON i.Z_PK = m.ZMEDIAITEM
		WHERE m.ZSTANZAID IS NOT NULL AND c.ZCONTACTJID IS NOT NULL AND m.ZMESSAGEDATE <= ? AND COALESCE(c.ZREMOVED, 0) = 0
		ORDER BY c.Z_PK, m.ZMESSAGEDATE, m.Z_PK`, float64(until.Unix()-appleEpoch))
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var m Message
		var at float64
		var kind int
		if err := rows.Scan(&m.ID, &m.Chat, &m.ChatName, &m.Sender, &m.FromMe, &at, &kind, &m.Text, &m.Title, &m.File, &m.Lat, &m.Lon); err != nil {
			return unread, err
		}
		m.Time, m.Kind = appleTime(at), kinds[kind]
		switch {
		case m.Kind == "":
			if kind != 6 && kind != 10 && kind != 14 {
				unread++
			}
			continue
		case m.FromMe:
			m.Sender = ""
		case !strings.HasSuffix(m.Chat, "@g.us"):
			m.Sender = m.Chat
		}
		if m.Kind == "document" {
			if m.Title == "" {
				m.Title = filepath.Base(m.File)
			}
		} else if m.Text == "" && m.Kind != "contact" && m.Kind != "location" {
			m.Text = m.Title // where the app keeps a caption
		}
		if err := each(m); err != nil {
			return unread, err
		}
	}
	return unread, rows.Err()
}

func (s *Store) has(ctx context.Context, table, column string) bool {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info(?) WHERE name = ?`, table, column).Scan(&n)
	return err == nil && n > 0
}

// Copy writes a message's file, no larger than limit, to a new one in dir and
// returns its path, or "" when the app doesn't have the file. A path that
// leads out of the app's folder is refused.
func (s *Store) Copy(file, dir string, limit int64) (string, error) {
	if s.files == nil || file == "" {
		return "", nil
	}
	file = strings.TrimPrefix(file, "/")
	info, err := s.files.Lstat(file)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > limit {
		return "", nil
	}
	in, err := s.files.Open(file)
	if err != nil {
		return "", err
	}
	defer in.Close()
	return copyTo(in, dir, "import-*")
}

// snapshot copies a database and its log into tmp, again when the app wrote
// to it meanwhile.
func snapshot(path, tmp string) (string, error) {
	for range 5 {
		before, err := stamp(path)
		if err != nil {
			return "", err
		}
		dir, err := os.MkdirTemp(tmp, "app-")
		if err != nil {
			return "", err
		}
		for _, suffix := range []string{"", "-wal"} {
			in, err := os.Open(path + suffix)
			if suffix != "" && errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return "", err
			}
			copied, err := copyTo(in, dir, "copy-*")
			in.Close()
			if err != nil {
				return "", err
			}
			if err := os.Rename(copied, filepath.Join(dir, filepath.Base(path)+suffix)); err != nil {
				return "", err
			}
		}
		if after, err := stamp(path); err == nil && after == before {
			return filepath.Join(dir, filepath.Base(path)), nil
		}
		if err := os.RemoveAll(dir); err != nil {
			return "", err
		}
		time.Sleep(200 * time.Millisecond)
	}
	return "", fmt.Errorf("%s keeps changing; close WhatsApp and try again", path)
}

func copyTo(in io.Reader, dir, pattern string) (string, error) {
	out, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", err
	}
	_, err = io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(out.Name())
		return "", err
	}
	return out.Name(), nil
}

// stamp tells whether the database or its log was written.
func stamp(path string) (string, error) {
	db, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	s := fmt.Sprint(db.Size(), db.ModTime().UnixNano())
	if wal, err := os.Stat(path + "-wal"); err == nil {
		s += fmt.Sprint(" ", wal.Size(), wal.ModTime().UnixNano())
	}
	return s, nil
}

func appleTime(secs float64) time.Time {
	return time.Unix(int64(secs)+appleEpoch, 0)
}
