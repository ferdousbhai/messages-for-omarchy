// Package iphonetest makes iPhones up for tests: a backup of one, and one on
// Bluetooth behind a stand-in for obexd. Nothing in it reaches a real phone.
package iphonetest

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
)

// UID is a reference within a keyed archive.
type UID byte

// Plist writes a binary property list of maps, slices, strings, bytes, ints,
// bools and UIDs.
func Plist(v any) []byte {
	var objs [][]byte
	head := func(kind byte, n int) []byte {
		if n < 15 {
			return []byte{kind<<4 | byte(n)}
		}
		return binary.BigEndian.AppendUint32([]byte{kind<<4 | 15, 0x12}, uint32(n))
	}
	var add func(v any) uint16
	add = func(v any) uint16 {
		at := len(objs)
		objs = append(objs, nil)
		var b []byte
		switch v := v.(type) {
		case bool:
			b = []byte{8}
			if v {
				b[0] = 9
			}
		case int:
			b = binary.BigEndian.AppendUint64([]byte{0x13}, uint64(v))
		case UID:
			b = []byte{0x80, byte(v)}
		case string:
			b = append(head(5, len(v)), v...)
		case []byte:
			b = append(head(4, len(v)), v...)
		case []any:
			b = head(10, len(v))
			for _, x := range v {
				b = binary.BigEndian.AppendUint16(b, add(x))
			}
		case map[string]any:
			keys := make([]string, 0, len(v))
			for k := range v {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			b = head(13, len(v))
			for _, k := range keys {
				b = binary.BigEndian.AppendUint16(b, add(k))
			}
			for _, k := range keys {
				b = binary.BigEndian.AppendUint16(b, add(v[k]))
			}
		default:
			panic(fmt.Sprintf("a %T in a property list", v))
		}
		objs[at] = b
		return uint16(at)
	}
	add(v)
	out := []byte("bplist00")
	var table []byte
	for _, o := range objs {
		table = binary.BigEndian.AppendUint32(table, uint32(len(out)))
		out = append(out, o...)
	}
	start := len(out)
	out = append(append(out, table...), 0, 0, 0, 0, 0, 0, 4, 2)
	out = binary.BigEndian.AppendUint64(out, uint64(len(objs)))
	out = binary.BigEndian.AppendUint64(out, 0)
	return binary.BigEndian.AppendUint64(out, uint64(start))
}

// Wrap is AES key wrap (RFC 3394).
func Wrap(kek, key []byte) []byte {
	block, _ := aes.NewCipher(kek)
	a, r := bytes.Repeat([]byte{0xa6}, 8), bytes.Clone(key)
	n := len(key) / 8
	for j := range 6 {
		for i := 1; i <= n; i++ {
			b := append(bytes.Clone(a), r[(i-1)*8:i*8]...)
			block.Encrypt(b, b)
			binary.BigEndian.PutUint64(a, binary.BigEndian.Uint64(b)^uint64(n*j+i))
			copy(r[(i-1)*8:], b[8:])
		}
	}
	return append(a, r...)
}

// Message is a row of the phone's messages. Chat is a number, an address or
// the name of a group (see Backup.Groups).
type Message struct {
	GUID, Chat, From, Text string // From "" is the phone's owner
	At                     time.Time
	InBody                 bool   // the text is where newer phones have it
	React                  string // the message this is a reaction to
	Kind                   int    // of the reaction: 2000 to 3006
	Emoji                  string
	ReplyTo                string
	Unread, Retracted      bool
	Failed                 bool
	Files                  []File
}

// File is an attachment. One that is Missing is not in the backup.
type File struct {
	Name, Mime, Data string
	Missing          bool
}

// Backup is what a made-up phone has.
type Backup struct {
	Password string
	People   map[string]string   // names in the address book, by number as written there
	Groups   map[string][]string // numbers, by the group's name; its id is "chat" and the name
	Messages []Message
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func body(text string) string {
	b := append([]byte("\x04\x0bstreamtyped\x81\xe8\x03\x84\x01@\x84\x84\x84\x12NSAttributedString\x00\x84\x84\x08NSObject\x00\x85\x92\x84\x84\x84\x08NSString\x01\x94\x84\x01+"), byte(len(text)))
	if len(text) >= 0x80 {
		b = append(b[:len(b)-1], 0x81, byte(len(text)), byte(len(text)>>8))
	}
	return hex.EncodeToString(append(append(b, text...), "\x86\x84\x02iI"...))
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// run has sqlite3 do sql in the database at path.
func run(t testing.TB, path string, sql ...string) {
	t.Helper()
	if _, err := exec.LookPath("sqlite3"); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("sqlite3 is not installed")
		}
		t.Skip("sqlite3 is not installed")
	}
	cmd := exec.Command("sqlite3", "-batch", "-bail", path)
	cmd.Stdin = strings.NewReader(".timeout 5000\nBEGIN;\n" + strings.Join(sql, ";\n") + ";\nCOMMIT;\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", path, err, out)
	}
}

// stored is a file of the phone's.
type stored struct {
	domain, path string
	data         []byte
}

// messages is the database of the messages as SQL, and their files, which
// the phone keeps in the folder attachments.
func (b Backup) messages(attachments string) (sms []string, files []stored) {
	sms = []string{
		"CREATE TABLE message (ROWID INTEGER PRIMARY KEY, guid TEXT, text TEXT, attributedBody BLOB, date INTEGER, is_from_me INTEGER, handle_id INTEGER, is_read INTEGER, error INTEGER, item_type INTEGER, associated_message_type INTEGER, associated_message_guid TEXT, associated_message_emoji TEXT, thread_originator_guid TEXT, date_retracted INTEGER, is_sent INTEGER, date_edited INTEGER)",
		"CREATE TABLE handle (ROWID INTEGER PRIMARY KEY, id TEXT)",
		"CREATE TABLE chat (ROWID INTEGER PRIMARY KEY, chat_identifier TEXT, style INTEGER, display_name TEXT, is_archived INTEGER, is_blackholed INTEGER, guid TEXT)",
		"CREATE TABLE chat_message_join (chat_id INTEGER, message_id INTEGER)",
		"CREATE TABLE chat_handle_join (chat_id INTEGER, handle_id INTEGER)",
		"CREATE TABLE attachment (ROWID INTEGER PRIMARY KEY, filename TEXT, mime_type TEXT, transfer_name TEXT, total_bytes INTEGER, transfer_state INTEGER)",
		"CREATE TABLE message_attachment_join (message_id INTEGER, attachment_id INTEGER)",
	}
	var people, chats []string
	handle := func(n string) int {
		if i := slices.Index(people, n); i >= 0 {
			return i + 1
		}
		people = append(people, n)
		sms = append(sms, fmt.Sprintf("INSERT INTO handle VALUES (%d, %s)", len(people), quote(n)))
		return len(people)
	}
	chat := func(n string) int {
		if i := slices.Index(chats, n); i >= 0 {
			return i + 1
		}
		chats = append(chats, n)
		id, style, name, with := n, 45, "", []string{n}
		if members, ok := b.Groups[n]; ok {
			id, style, name, with = "chat"+n, 43, n, members
		}
		sms = append(sms, fmt.Sprintf("INSERT INTO chat VALUES (%d, %s, %d, %s, 0, 0, %s)", len(chats), quote(id), style, quote(name), quote(fmt.Sprintf("iMessage;%c;%s", map[int]rune{43: '+', 45: '-'}[style], id))))
		for _, p := range with {
			sms = append(sms, fmt.Sprintf("INSERT INTO chat_handle_join VALUES (%d, %d)", len(chats), handle(p)))
		}
		return len(chats)
	}
	bit := map[bool]int{true: 1}
	num := 0
	for i, m := range b.Messages {
		from, target, retracted := 0, "", int64(0)
		if m.From != "" {
			from = handle(m.From)
		}
		if m.React != "" {
			target = "p:0/" + m.React
		}
		at := (m.At.Unix()-978307200)*1e9 + 123
		if m.Retracted {
			retracted = at
		}
		text, blob := quote(m.Text), "NULL"
		if m.InBody {
			text, blob = "NULL", "x'"+body(m.Text)+"'"
		}
		sms = append(sms,
			fmt.Sprintf("INSERT INTO message VALUES (%d, %s, %s, %s, %d, %d, %d, %d, %d, 0, %d, %s, %s, %s, %d, %d, 0)", i+1, quote(m.GUID), text, blob, at,
				bit[m.From == ""], from, 1-bit[m.Unread], 22*bit[m.Failed], m.Kind, quote(target), quote(m.Emoji), quote(m.ReplyTo), retracted, bit[m.From == "" && !m.Failed]),
			fmt.Sprintf("INSERT INTO chat_message_join VALUES (%d, %d)", chat(m.Chat), i+1))
		for _, f := range m.Files {
			num++
			rel := fmt.Sprintf("%s/%02d/%s", attachments, num, f.Name)
			sms = append(sms,
				fmt.Sprintf("INSERT INTO attachment VALUES (%d, %s, %s, %s, %d, 5)", num, quote("~/"+rel), quote(f.Mime), quote(f.Name), len(f.Data)),
				fmt.Sprintf("INSERT INTO message_attachment_join VALUES (%d, %d)", i+1, num))
			if !f.Missing {
				files = append(files, stored{"MediaDomain", rel, []byte(f.Data)})
			}
		}
	}
	return sms, files
}

// Write makes the backup in the folder dir/udid and answers its path.
func (b Backup) Write(t testing.TB, dir, udid string) string {
	t.Helper()
	root, tmp := filepath.Join(dir, udid), t.TempDir()
	must(t, os.MkdirAll(root, 0o700))
	db := func(name string, sql []string) []byte {
		t.Helper()
		path := filepath.Join(tmp, name)
		run(t, path, sql...)
		raw, err := os.ReadFile(path)
		must(t, err)
		return raw
	}
	sms, files := b.messages("Library/SMS/Attachments")
	files = append(files, stored{"HomeDomain", "Library/SMS/sms.db", db("sms.db", sms)})
	book := []string{
		"CREATE TABLE ABPerson (ROWID INTEGER PRIMARY KEY, First TEXT, Last TEXT, Organization TEXT)",
		"CREATE TABLE ABMultiValue (record_id INTEGER, property INTEGER, value TEXT)",
	}
	n := 0
	for number, name := range b.People {
		n++
		first, last, _ := strings.Cut(name, " ")
		kind := 3
		if strings.Contains(number, "@") {
			kind = 4
		}
		book = append(book, fmt.Sprintf("INSERT INTO ABPerson VALUES (%d, %s, %s, NULL)", n, quote(first), quote(last)),
			fmt.Sprintf("INSERT INTO ABMultiValue VALUES (%d, %d, %s)", n, kind, quote(number)))
	}
	files = append(files, stored{"HomeDomain", "Library/AddressBook/AddressBook.sqlitedb", db("book.db", book)})

	const class = 3
	classKey := bytes.Repeat([]byte{7}, 32)
	seal := func(data []byte) (sealed, key []byte) {
		if b.Password == "" {
			return data, nil
		}
		k := sha256.Sum256(append([]byte("key of "), data...))
		pad := aes.BlockSize - len(data)%aes.BlockSize
		data = append(bytes.Clone(data), bytes.Repeat([]byte{byte(pad)}, pad)...)
		block, _ := aes.NewCipher(k[:])
		cipher.NewCBCEncrypter(block, make([]byte, aes.BlockSize)).CryptBlocks(data, data)
		return data, append(binary.LittleEndian.AppendUint32(nil, class), Wrap(classKey, k[:])...)
	}
	manifest := []string{"CREATE TABLE Files (fileID TEXT PRIMARY KEY, domain TEXT, relativePath TEXT, flags INTEGER, file BLOB)"}
	for _, f := range files {
		h := sha1.Sum([]byte(f.domain + "-" + f.path))
		id := hex.EncodeToString(h[:])
		data, key := seal(f.data)
		rec := map[string]any{"Size": len(f.data), "ProtectionClass": class}
		objs := []any{"$null", rec}
		if key != nil {
			rec["EncryptionKey"] = UID(2)
			objs = append(objs, map[string]any{"NS.data": key})
		}
		info := Plist(map[string]any{"$archiver": "NSKeyedArchiver", "$top": map[string]any{"root": UID(1)}, "$objects": objs})
		manifest = append(manifest, fmt.Sprintf("INSERT INTO Files VALUES (%s, %s, %s, 1, x'%x')", quote(id), quote(f.domain), quote(f.path), info))
		must(t, os.MkdirAll(filepath.Join(root, id[:2]), 0o700))
		must(t, os.WriteFile(filepath.Join(root, id[:2], id), data, 0o600))
	}
	data, key := seal(db("Manifest.db", manifest))
	must(t, os.WriteFile(filepath.Join(root, "Manifest.db"), data, 0o600))
	info := map[string]any{"IsEncrypted": b.Password != "", "Version": "10.0"}
	if b.Password != "" {
		tlv := func(tag string, v []byte) []byte {
			return append(binary.BigEndian.AppendUint32([]byte(tag), uint32(len(v))), v...)
		}
		u32 := func(n uint32) []byte { return binary.BigEndian.AppendUint32(nil, n) }
		k, _ := pbkdf2.Key(sha256.New, b.Password, []byte("first salt"), 20, 32)
		k, _ = pbkdf2.Key(sha1.New, string(k), []byte("second salt"), 10, 32)
		info["ManifestKey"] = key
		info["BackupKeyBag"] = slices.Concat(
			tlv("VERS", u32(5)), tlv("TYPE", u32(1)), tlv("UUID", make([]byte, 16)), tlv("SALT", []byte("second salt")), tlv("ITER", u32(10)),
			tlv("DPIC", u32(20)), tlv("DPSL", []byte("first salt")),
			tlv("UUID", make([]byte, 16)), tlv("CLAS", u32(class)), tlv("WRAP", u32(2)), tlv("WPKY", Wrap(k, classKey)),
			tlv("UUID", make([]byte, 16)), tlv("CLAS", u32(11)), tlv("WRAP", u32(1)), tlv("WPKY", make([]byte, 40)))
	}
	must(t, os.WriteFile(filepath.Join(root, "Manifest.plist"), Plist(info), 0o600))
	return root
}
