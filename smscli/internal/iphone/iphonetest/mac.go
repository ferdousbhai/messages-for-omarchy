package iphonetest

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Mac is the Messages app of a made-up Mac, whose home folder is Home.
type Mac struct {
	Home string
	t    testing.TB
}

// NewMac makes one with the messages and people of b.
func NewMac(t testing.TB, home string, b Backup) *Mac {
	t.Helper()
	m := &Mac{Home: home, t: t}
	sql, files := b.messages("Library/Messages/Attachments")
	must(t, os.MkdirAll(filepath.Join(home, "Library/Messages/Attachments"), 0o700))
	for _, f := range files {
		m.Put(f.path, string(f.data))
	}
	run(t, m.db(), sql...)
	run(t, m.db(), "COMMIT; PRAGMA journal_mode=WAL; BEGIN")
	book := filepath.Join(home, "Library/Application Support/AddressBook/Sources/A1")
	must(t, os.MkdirAll(book, 0o700))
	people := []string{
		"CREATE TABLE ZABCDRECORD (Z_PK INTEGER PRIMARY KEY, ZFIRSTNAME TEXT, ZLASTNAME TEXT, ZORGANIZATION TEXT)",
		"CREATE TABLE ZABCDPHONENUMBER (ZOWNER INTEGER, ZFULLNUMBER TEXT)",
		"CREATE TABLE ZABCDEMAILADDRESS (ZOWNER INTEGER, ZADDRESS TEXT)",
	}
	n := 0
	for number, name := range b.People {
		n++
		first, last, _ := strings.Cut(name, " ")
		people = append(people, fmt.Sprintf("INSERT INTO ZABCDRECORD VALUES (%d, %s, %s, NULL)", n, quote(first), quote(last)),
			fmt.Sprintf("INSERT INTO ZABCDPHONENUMBER VALUES (%d, %s)", n, quote(number)))
	}
	run(t, filepath.Join(book, "AddressBook-v22.abcddb"), people...)
	return m
}

func (m *Mac) db() string { return filepath.Join(m.Home, "Library/Messages/chat.db") }

// Do changes the database, as the app does.
func (m *Mac) Do(sql ...string) { m.t.Helper(); run(m.t, m.db(), sql...) }

// Put writes a file below the home folder.
func (m *Mac) Put(path, data string) {
	m.t.Helper()
	path = filepath.Join(m.Home, path)
	must(m.t, os.MkdirAll(filepath.Dir(path), 0o700))
	must(m.t, os.WriteFile(path, []byte(data), 0o600))
}

// Gets has a message come in, from the first person of a chat (its row).
func (m *Mac) Gets(chat int, guid, text string) {
	m.t.Helper()
	m.Do(fmt.Sprintf(`INSERT INTO message (guid, text, date, is_from_me, handle_id, is_read, error, item_type, associated_message_type, is_sent)
		SELECT %s, %s, %d, 0, (SELECT handle_id FROM chat_handle_join WHERE chat_id = %d LIMIT 1), 0, 0, 0, 0, 0`, quote(guid), quote(text), now(), chat),
		fmt.Sprintf("INSERT INTO chat_message_join VALUES (%d, last_insert_rowid())", chat))
}

func now() int64 { return (time.Now().Unix() - 978307200) * 1e9 }

// Script stands in for osascript: it writes what it was asked to the file
// "asked" in the home folder, and does to the database what "mode" there
// says ("" sends, "fails", "silent", "refuses").
func (m *Mac) Script() string {
	m.t.Helper()
	path := filepath.Join(m.Home, "osascript")
	must(m.t, os.WriteFile(path, []byte(fmt.Sprintf(`#!/bin/sh
cat >/dev/null
[ "$1" = - ] && shift
printf '%%s|%%s|%%s|%%s\n' "$1" "$2" "$3" "$4" >> '%[1]s/asked'
mode=$(cat '%[1]s/mode' 2>/dev/null)
sent=1 error=0
case "$mode$1" in
refuses*) echo "execution error: Not authorized to send Apple events to Messages. (-1743)" >&2; exit 1 ;;
silent*) exit 0 ;;
fails*|noimessageiMessage) sent=0 error=22 ;;
esac
q() { printf %%s "$1" | sed "s/'/''/g"; }
db='%[2]s'
if [ "$1" != chat ]; then
	sqlite3 "$db" ".timeout 5000" "INSERT INTO handle (id) SELECT '$(q "$2")' WHERE NOT EXISTS (SELECT 1 FROM handle WHERE id = '$(q "$2")');
		INSERT INTO chat (chat_identifier, style, guid) SELECT '$(q "$2")', 45, '$1;-;$(q "$2")';
		INSERT INTO chat_handle_join SELECT max(chat.ROWID), (SELECT ROWID FROM handle WHERE id = '$(q "$2")') FROM chat;"
	guid="$1;-;$2"
else guid=$2; fi
at=$(( ($(date +%%s) - 978307200) * 1000000000 ))
text="'$(q "$4")'"; [ "$3" = file ] && text=NULL
sqlite3 "$db" ".timeout 5000" "BEGIN; INSERT INTO message (guid, text, date, is_from_me, handle_id, is_read, error, item_type, associated_message_type, is_sent)
	VALUES ('S' || hex(randomblob(6)), $text, $at, 1, 0, 0, $error, 0, 0, $sent);
	INSERT INTO chat_message_join SELECT ROWID, (SELECT max(ROWID) FROM message) FROM chat WHERE guid = '$(q "$guid")'; COMMIT;"
if [ "$3" = file ]; then
	mkdir -p '%[1]s/Library/Messages/Attachments/zz'; cp "$4" '%[1]s/Library/Messages/Attachments/zz/'
	n=$(basename "$4")
	sqlite3 "$db" ".timeout 5000" "BEGIN; INSERT INTO attachment (filename, mime_type, transfer_name, total_bytes, transfer_state) VALUES ('~/Library/Messages/Attachments/zz/$(q "$n")', 'application/pdf', '$(q "$n")', 1, 5);
		INSERT INTO message_attachment_join SELECT (SELECT max(ROWID) FROM message), max(ROWID) FROM attachment; COMMIT;"
fi
`, m.Home, m.db())), 0o700))
	return path
}

// Mode sets what Script does; Asked is what it was asked, a line each.
func (m *Mac) Mode(mode string) { m.t.Helper(); m.Put("mode", mode) }
func (m *Mac) Asked() string    { b, _ := os.ReadFile(filepath.Join(m.Home, "asked")); return string(b) }
