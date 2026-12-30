package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/smscli/internal/iphone"
	"github.com/ferdousbhai/messages-for-omarchy/smscli/internal/iphone/iphonetest"
)

const testUDID = "00008130-000A11112222001C"

// newIPhoneEnv is an env whose phones are what the real code makes of them.
func newIPhoneEnv(t *testing.T) *env {
	t.Helper()
	client, id := newClient, phoneID
	e := newEnv(t)
	newClient, phoneID = client, id
	every, ask, mac := allowEvery, askPassword, onMac
	onMac = false
	allowEvery = 10 * time.Millisecond
	askPassword = func(context.Context) (string, error) { return "", errNoPassword } // never on the desktop
	t.Cleanup(func() { allowEvery, askPassword, onMac = every, ask, mac })
	return e
}

type listedChat struct {
	Account, Name, ID, Kind, Path string
	Messages                      int
	Unread                        bool
	Complete                      bool `json:"history_complete"`
	ReadOnly                      bool `json:"read_only"`
	Screen                        string
}

func (e *env) chats() map[string]listedChat {
	e.t.Helper()
	var list []listedChat
	data(e.t, e.ok("chats", "--json"), &list)
	m := map[string]listedChat{}
	for _, c := range list {
		m[c.ID] = c
	}
	return m
}

func (e *env) text(c listedChat) string {
	e.t.Helper()
	b, err := os.ReadFile(filepath.Join(c.Path, "_chat.txt"))
	if err != nil {
		e.t.Fatal(err)
	}
	return string(b)
}

func aBackup(at time.Time) iphonetest.Backup {
	return iphonetest.Backup{
		People: map[string]string{"+15550142": "Sam Okafor", "+15550143": "Noor Haddad"},
		Groups: map[string][]string{"Book club": {"+15550142", "+15550143"}},
		Messages: []iphonetest.Message{
			{GUID: "A1", Chat: "+15550142", From: "+15550142", At: at.Add(-48 * time.Hour), Text: "Morning"},
			{GUID: "A2", Chat: "+15550142", At: at.Add(-47 * time.Hour), Text: "Sent from the phone", ReplyTo: "A1"},
			{GUID: "A3", Chat: "+15550142", From: "+15550142", At: at, Text: "Lunch?"},
			{GUID: "A4", Chat: "+15550142", From: "+15550142", At: at.Add(time.Minute), Files: []iphonetest.File{{Name: "IMG_1.jpg", Mime: "image/jpeg", Data: "a photo"}}},
			{GUID: "B1", Chat: "Book club", From: "+15550143", At: at.Add(2 * time.Minute), Text: "Tuesday then"},
			{GUID: "C1", Chat: "+15550199", From: "+15550199", At: at.Add(-72 * time.Hour), Text: "Your parcel"},
		},
	}
}

func TestImport(t *testing.T) {
	e := newIPhoneEnv(t)
	b := aBackup(time.Now().Add(-time.Hour))
	b.Password = "correct horse"
	dir := b.Write(t, e.base, testUDID)
	if _, err := e.run("import", dir); !errors.Is(err, errNoPassword) {
		t.Fatal(err)
	}
	t.Setenv("SMSCLI_BACKUP_PASSWORD", "wrong")
	if _, err := e.run("import", dir); !errors.Is(err, iphone.ErrPassword) {
		t.Fatal(err)
	}
	t.Setenv("SMSCLI_BACKUP_PASSWORD", b.Password)
	e.ok("import", dir)
	chats := e.chats()
	sam, club := chats["+15550142"], chats["gchatBook club"]
	if len(chats) != 3 || sam.Account != "iphone" || sam.Name != "Sam Okafor" || !sam.Complete || sam.ReadOnly || !club.ReadOnly || club.Kind != "group" {
		t.Fatalf("%+v", chats)
	}
	if chats["+15550199"].Screen != "in" {
		t.Error("an old chat went to the Screener")
	}
	text := e.text(sam)
	for _, want := range []string{"Sam Okafor: Morning", "You: Sent from the phone", "Sam Okafor: Lunch?", "PHOTO"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
	photos, _ := filepath.Glob(filepath.Join(sam.Path, "*PHOTO*.jpg"))
	if len(photos) != 1 {
		t.Fatalf("photos: %v", photos)
	}
	if left, _ := filepath.Glob(filepath.Join(e.base, "store", "import-*")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
	if _, err := os.Stat(filepath.Join(dir, "Manifest.db")); err != nil {
		t.Error("the user's own backup was touched")
	}
	// Again, with what changed since: a reaction to an old message.
	b.Messages = append(b.Messages, iphonetest.Message{GUID: "A9", Chat: "+15550142", From: "+15550142", At: time.Now().Add(-time.Minute), React: "A2", Kind: 2000})
	dir = b.Write(t, filepath.Join(e.base, "later"), testUDID)
	e.ok("import", dir)
	if got := e.text(e.chats()["+15550142"]); got != text {
		t.Errorf("a second import changed\n%s\nto\n%s", text, got)
	}
	if out := e.ok("messages", "--chat", "+15550142", "--json"); !strings.Contains(out, "❤️") {
		t.Errorf("the new reaction is missing: %s", out)
	}
	// Another phone's is not mixed in unasked.
	other := b.Write(t, e.base, "00008130-000B33334444001C")
	if _, err := e.run("import", other); err == nil {
		t.Error("another phone's backup went into the first one's folder")
	}
	e.ok("import", other, "--name", "work")
	if out := e.ok("doctor", "--json"); strings.Contains(out, "not paired") {
		t.Errorf("doctor wants an imported phone paired: %s", out)
	}
	if _, err := e.run("send", "text", "--account", "iphone", "--to", "+15550142", "--message", "x"); err == nil {
		t.Error("sent without a phone")
	}
}

// The backup this makes itself is gone afterwards, unless it is to be kept.
func TestImportMakesTheBackup(t *testing.T) {
	e := newIPhoneEnv(t)
	old := backUpPhone
	t.Cleanup(func() { backUpPhone = old })
	fails := false
	backUpPhone = func(_ context.Context, dir string, say func(string), _ io.Writer) (string, error) {
		if fails {
			return "", errors.New("the cable came off")
		}
		say("Backing up")
		return aBackup(time.Now()).Write(t, dir, testUDID), nil
	}
	made := filepath.Join(e.base, "store", "backup")
	gone := func() bool { _, err := os.Stat(made); return errors.Is(err, os.ErrNotExist) }
	e.ok("import")
	if !gone() {
		t.Error("the backup was left behind")
	}
	e.ok("import", "--keep")
	fails = true
	if _, err := e.run("import"); err == nil || gone() {
		t.Error("a failure took the kept backup away")
	}
	fails = false
	e.ok("import")
	if !gone() {
		t.Error("the kept backup outlived an import that keeps none")
	}
}

func TestIPhoneLive(t *testing.T) {
	e := newIPhoneEnv(t)
	p := iphonetest.NewPhone(t)
	at := time.Now().Add(-time.Hour).Truncate(time.Second)
	lunch := p.Has("+15550142", "Sam", "Lunch?", at)
	p.Has("+15550142", "Sam", "", at.Add(time.Minute))
	p.Has("+15550143", "Noor", "Tuesday then", at.Add(2*time.Minute)) // to the group, which Bluetooth does not say

	// The switch on the phone is off at first.
	p.Refuse("Forbidden")
	time.AfterFunc(100*time.Millisecond, func() { p.Refuse("") })
	e.ok("auth", "--iphone", "--idle-exit", "30ms")
	if !strings.Contains(testErr.String(), "Show Notifications") {
		t.Error("not told about the switch")
	}
	chats := e.chats()
	sam := chats["+15550142"]
	if len(chats) != 2 || sam.Name != "Sam" || sam.Messages != 2 || sam.Complete || !sam.Unread || sam.Screen != "in" {
		t.Fatalf("%+v", chats)
	}

	stop := e.follow()
	waitFor(t, "the connection", func() bool {
		return strings.Contains(e.ok("doctor", "--json"), `"connected":true`) || strings.Contains(e.ok("doctor", "--json"), `"connected": true`)
	})
	long := strings.Repeat("a long message é ", 20) + "\nand its end"
	p.Gets("+15550142", "Sam", long, time.Now())
	waitFor(t, "the live message", func() bool { return strings.Contains(e.text(sam), "and its end") })

	out := e.ok("send", "text", "--to", "+15550142", "--message", "On my way", "--json")
	if !strings.Contains(out, "+15550142") || len(p.Sent()) != 1 || !strings.Contains(p.Sent()[0], "On my way") {
		t.Fatalf("%s %q", out, p.Sent())
	}
	waitFor(t, "the sent message", func() bool { return strings.Contains(e.text(sam), "You: On my way") })
	p.Pushes("error")
	if _, err := e.run("send", "text", "--to", "+15550142", "--message", "Refused"); err == nil || strings.Contains(e.text(sam), "Refused") {
		t.Fatalf("a refused message: %v", err)
	}
	p.Pushes("")
	file := filepath.Join(e.base, "a.pdf")
	_ = os.WriteFile(file, []byte("x"), 0o600)
	if _, err := e.run("send", "file", "--to", "+15550142", "--file", file); err == nil {
		t.Error("a file was sent")
	}
	if _, err := e.run("delete-chat", "--chat", "+15550142"); err == nil {
		t.Error("a chat was deleted")
	}
	if p.Read(lunch) {
		t.Error("saving marked a message read")
	}
	e.ok("mark-read", "--chat", "+15550142")
	if !p.Read(lunch) || e.chats()["+15550142"].Unread {
		t.Error("mark-read did not")
	}
	sessions := p.Sessions()
	p.Drop()
	waitFor(t, "the reconnection", func() bool { return p.Sessions() > sessions })
	stop()

	// The backup fills in the rest, and nothing is there twice.
	b := aBackup(at)
	b.Messages = append(b.Messages, iphonetest.Message{GUID: "A8", Chat: "+15550142", At: time.Now(), Text: "On my way"})
	e.ok("import", b.Write(t, e.base, testUDID))
	check := func(when string) {
		t.Helper()
		chats := e.chats()
		sam, club := chats["+15550142"], chats["gchatBook club"]
		text := e.text(sam)
		if sam.Account != "iphone" || sam.Name != "Sam Okafor" || !sam.Complete || len(chats) != 4 {
			t.Fatalf("%s: %+v", when, chats)
		}
		for _, once := range []string{"Morning", "Sent from the phone", "Lunch?", "On my way", "PHOTO", "and its end"} {
			if strings.Count(text, once) != 1 {
				t.Errorf("%s: %q is there %d times in\n%s", when, once, strings.Count(text, once), text)
			}
		}
		if strings.Count(e.text(club), "Tuesday then") != 1 || chats["+15550143"].Messages != 0 {
			t.Errorf("%s: the group's message: %+v", when, chats)
		}
	}
	check("after the import")
	e.ok("sync", "--idle-exit", "30ms")
	check("after the next sync")
	if out := e.ok("auth", "logout"); strings.Contains(out, "error") {
		t.Error(out)
	}
	if _, err := e.run("sync"); err == nil {
		t.Error("synced an iPhone that was logged out")
	}
	// Paired again, it is the same account.
	e.ok("auth", "--iphone", "--idle-exit", "30ms")
	check("paired again")
}

// On a Mac the Messages app is the iPhone: its history, what comes in and
// what goes out, with the same commands.
func TestMacMessages(t *testing.T) {
	e := newIPhoneEnv(t)
	onMac = true
	b := aBackup(time.Now().Add(-time.Hour))
	b.Messages = append(b.Messages, iphonetest.Message{GUID: "A9", Chat: "+15550142", From: "+15550142", At: time.Now().Add(-time.Minute), React: "A2", Kind: 2000})
	m := iphonetest.NewMac(t, os.Getenv("HOME"), b)
	script, look, sent := iphone.Osascript, iphone.MacLook, iphone.MacSent
	iphone.Osascript, iphone.MacLook, iphone.MacSent = m.Script(), 20*time.Millisecond, 2*time.Second
	t.Cleanup(func() { iphone.Osascript, iphone.MacLook, iphone.MacSent = script, look, sent })

	e.ok("auth", "--iphone", "--idle-exit", "30ms")
	chats := e.chats()
	sam, club := chats["+15550142"], chats["gchatBook club"]
	if len(chats) != 3 || sam.Account != "iphone" || sam.Name != "Sam Okafor" || !sam.Complete || club.ReadOnly || club.Kind != "group" || sam.Screen != "in" {
		t.Fatalf("%+v", chats)
	}
	for _, want := range []string{"Sam Okafor: Morning", "You: Sent from the phone", "Sam Okafor: Lunch?"} {
		if !strings.Contains(e.text(sam), want) {
			t.Errorf("no %q in\n%s", want, e.text(sam))
		}
	}
	photos := func() int { list, _ := filepath.Glob(filepath.Join(sam.Path, "*PHOTO*.jpg")); return len(list) }
	if photos() != 1 || !strings.Contains(e.ok("messages", "--chat", "+15550142", "--json"), "❤️") {
		t.Errorf("%d photos, or no reaction", photos())
	}

	if !strings.Contains(strings.ReplaceAll(e.ok("doctor", "--json"), " ", ""), `"iphone":true`) {
		t.Error("doctor does not say that it is an iPhone")
	}
	stop := e.follow()
	defer func() { stop() }()
	waitFor(t, "the connection", func() bool {
		return strings.Contains(strings.ReplaceAll(e.ok("doctor", "--json"), " ", ""), `"connected":true`)
	})
	m.Gets(1, "L1", "Are you there?")
	waitFor(t, "the live message", func() bool { return strings.Contains(e.text(sam), "Sam Okafor: Are you there?") })
	waitFor(t, "unread", func() bool { return e.chats()["+15550142"].Unread })
	m.Do("UPDATE message SET is_read = 1")
	waitFor(t, "read in the app", func() bool { return !e.chats()["+15550142"].Unread })

	// A reaction to an old message, an edit, and one taken back.
	m.Do("INSERT INTO message (guid, date, is_from_me, handle_id, error, item_type, associated_message_type, associated_message_guid, is_sent, is_read) SELECT 'R1', date, 0, handle_id, 0, 0, 2001, 'p:0/L1', 0, 1 FROM message WHERE guid = 'L1'",
		"INSERT INTO chat_message_join VALUES (1, last_insert_rowid())")
	waitFor(t, "the reaction", func() bool { return strings.Contains(e.ok("messages", "--chat", "+15550142", "--json"), "👍") })
	at := "(strftime('%s', 'now') - 978307200) * 1000000000"
	m.Do("UPDATE message SET text = 'Are you here?', date_edited = " + at + " WHERE guid = 'L1'")
	waitFor(t, "the edit", func() bool {
		return strings.Contains(e.text(sam), "Are you here?") && !strings.Contains(e.text(sam), "Are you there?")
	})
	m.Do("UPDATE message SET date_retracted = " + at + " WHERE guid = 'L1'")
	waitFor(t, "the retraction", func() bool { return !strings.Contains(e.text(sam), "Are you here?") })

	// Sent in the app: once it went out, and not before.
	m.Do("INSERT INTO message (guid, text, date, is_from_me, handle_id, error, item_type, associated_message_type, is_sent, is_read) VALUES ('O1', 'From the app', "+at+", 1, 0, 0, 0, 0, 0, 0)",
		"INSERT INTO chat_message_join VALUES (1, last_insert_rowid())")
	m.Gets(1, "L2", "Next")
	waitFor(t, "the next message", func() bool { return strings.Contains(e.text(sam), "Next") })
	if strings.Contains(e.text(sam), "From the app") {
		t.Error("saved a message that had not gone out")
	}
	m.Do("UPDATE message SET is_sent = 1 WHERE guid = 'O1'")
	waitFor(t, "the app's message", func() bool { return strings.Contains(e.text(sam), "You: From the app") })

	// Sending: to a chat, a group, a file, and someone new.
	odd := `-- "it's" $HOME; it\'s é`
	e.ok("send", "text", "--to", "+15550142", "--message", odd)
	waitFor(t, "what was sent", func() bool { return strings.Contains(e.text(sam), "You: "+odd) })
	e.ok("send", "text", "--to", "gchatBook club", "--message", "See you all")
	if !strings.Contains(m.Asked(), "chat|iMessage;+;chatBook club|text|See you all") {
		t.Errorf("asked: %s", m.Asked())
	}
	file := filepath.Join(e.base, "it's a.pdf")
	_ = os.WriteFile(file, []byte("x"), 0o600)
	e.ok("send", "file", "--to", "+15550142", "--file", file, "--caption", "The list")
	waitFor(t, "the file", func() bool {
		list, _ := filepath.Glob(filepath.Join(sam.Path, "*a.pdf"))
		return len(list) == 1 && strings.Contains(e.text(sam), "You: The list")
	})
	if left, _ := filepath.Glob(filepath.Join(m.Home, "Library/Messages/Attachments/smscli-*")); len(left) != 0 {
		t.Errorf("left in the Messages folder: %v", left)
	}
	m.Mode("noimessage")
	e.ok("send", "text", "--to", "+15550177", "--message", "By SMS")
	if !strings.Contains(m.Asked(), "SMS|+15550177|text|By SMS") {
		t.Errorf("asked: %s", m.Asked())
	}
	asked := strings.Count(m.Asked(), "\n")
	for mode, want := range map[string]string{"fails": "could not deliver", "silent": "may still", "refuses": "Automation"} {
		m.Mode(mode)
		if _, err := e.run("send", "text", "--to", "+15550142", "--message", "No "+mode); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", mode, err)
		}
		if strings.Contains(e.text(sam), "No "+mode) {
			t.Errorf("%s: saved as sent", mode)
		}
	}
	if n := strings.Count(m.Asked(), "\n") - asked; n != 3 {
		t.Errorf("a message to a chat was tried %d times in 3", n)
	}
	for _, args := range [][]string{{"mark-read", "--chat", "+15550142"}, {"delete-chat", "--chat", "+15550142"}} {
		if _, err := e.run(args...); err == nil {
			t.Errorf("%v did something", args)
		}
	}
	stop()
	stop = func() {}

	// Missed while the sync was off; and a backup of the phone adds nothing twice.
	m.Gets(1, "L3", "While you were out")
	e.ok("sync", "--idle-exit", "30ms")
	text := e.text(sam)
	if strings.Count(text, "While you were out") != 1 || strings.Count(text, "Lunch?") != 1 {
		t.Errorf("after a pause:\n%s", text)
	}
	e.ok("import", b.Write(t, e.base, testUDID))
	if got := e.text(sam); got != text || photos() != 1 {
		t.Errorf("the backup changed\n%s\nto\n%s", text, got)
	}
	e.ok("auth", "logout")
	if _, err := e.run("sync"); err == nil {
		t.Error("synced after the logout")
	}
	e.ok("auth", "--iphone", "--idle-exit", "30ms")
	if len(e.chats()) != 4 || e.text(sam) != text {
		t.Errorf("taken up again: %+v", e.chats())
	}
}

// A photo's row is there before the photo.
func TestMacFileThatComesLater(t *testing.T) {
	e := newIPhoneEnv(t)
	onMac = true
	b := aBackup(time.Now().Add(-time.Minute))
	b.Messages[3].Files[0].Missing = true
	m := iphonetest.NewMac(t, os.Getenv("HOME"), b)
	look := iphone.MacLook
	iphone.MacLook = 20 * time.Millisecond
	t.Cleanup(func() { iphone.MacLook = look })
	e.ok("auth", "--iphone", "--idle-exit", "30ms")
	m.Put("Library/Messages/Attachments/01/IMG_1.jpg", "a photo")
	e.ok("sync", "--idle-exit", "1s")
	if list, _ := filepath.Glob(filepath.Join(e.chats()["+15550142"].Path, "*PHOTO*.jpg")); len(list) != 1 {
		t.Errorf("photos: %v", list)
	}
}

func TestMacWithoutAccess(t *testing.T) {
	e := newIPhoneEnv(t)
	onMac = true
	if _, err := e.run("auth", "--iphone"); err == nil || !strings.Contains(err.Error(), "sign in") {
		t.Errorf("no Messages: %v", err)
	}
	m := iphonetest.NewMac(t, os.Getenv("HOME"), aBackup(time.Now()))
	db := filepath.Join(m.Home, "Library/Messages/chat.db")
	if err := os.Chmod(db, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := e.run("auth", "--iphone"); !errors.Is(err, iphone.ErrNoAccess) || !strings.Contains(testErr.String(), "Full Disk Access") {
		t.Errorf("kept out: %v", err)
	}
}
