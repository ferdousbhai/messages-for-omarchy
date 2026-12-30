package iphone

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/smscli/internal/gm"
	"github.com/ferdousbhai/messages-for-omarchy/smscli/internal/iphone/iphonetest"
)

const (
	sam  = "+15550142"
	noor = "noor@example.com"
	udid = "00008130-000A11112222001C"
)

var day = time.Date(2026, 11, 28, 9, 0, 0, 0, time.Local)

func made(password string) iphonetest.Backup {
	return iphonetest.Backup{
		Password: password,
		People:   map[string]string{"(555) 015-5014": "Kim Ode", "+1 555 0142": "Sam Okafor", "Noor@Example.com": "Noor Haddad"},
		Groups:   map[string][]string{"Book club": {sam, noor}},
		Messages: []iphonetest.Message{
			{GUID: "A1", Chat: sam, From: sam, At: day, Text: "Morning"},
			{GUID: "A2", Chat: sam, At: day.Add(time.Minute), Text: strings.Repeat("long ", 60), InBody: true, ReplyTo: "A1"},
			{GUID: "A3", Chat: sam, From: sam, At: day.Add(2 * time.Minute), React: "A2", Kind: 2001},
			{GUID: "A4", Chat: sam, From: sam, At: day.Add(3 * time.Minute), Text: "\ufffc", Unread: true, Files: []iphonetest.File{
				{Name: "IMG_1.heic", Mime: "image/heic", Data: "a photo"}, {Name: "gone.pdf", Mime: "application/pdf", Data: "x", Missing: true}}},
			{GUID: "A5", Chat: sam, From: sam, At: day.Add(4 * time.Minute), React: "A1", Kind: 2006, Emoji: "🌊"},
			{GUID: "A6", Chat: sam, From: sam, At: day.Add(5 * time.Minute), React: "A1", Kind: 3006, Emoji: "🌊"},
			{GUID: "A7", Chat: sam, At: day.Add(6 * time.Minute), Text: "never went", Failed: true},
			{GUID: "B1", Chat: "Book club", From: noor, At: day.Add(time.Hour), Text: "Tuesday?", InBody: true},
			{GUID: "B2", Chat: "Book club", From: sam, At: day.Add(2 * time.Hour), Text: "oops", Retracted: true},
			{GUID: "C1", Chat: "+15550155014", From: "+15550155014", At: day, Text: "it's Kim's"},
		},
	}
}

func read(t *testing.T, b iphonetest.Backup, password string) *History {
	t.Helper()
	dir, err := FindBackup(filepath.Dir(b.Write(t, t.TempDir(), udid)))
	if err != nil {
		t.Fatal(err)
	}
	if Encrypted(dir) != (b.Password != "") {
		t.Fatal("whether it is encrypted")
	}
	o, err := OpenBackup(dir, t.TempDir(), password)
	if err != nil {
		t.Fatal(err)
	}
	h, err := ReadHistory(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestHistory(t *testing.T) {
	for _, password := range []string{"", "correct horse"} {
		t.Run("password "+password, func(t *testing.T) {
			t.Parallel()
			h := read(t, made(password), password)
			if chats, n := h.Count(); chats != 3 || n != 6 {
				t.Fatalf("%d chats, %d messages", chats, n)
			}
			m := h.msgs[sam]
			if len(m) != 3 || m[0].Text != "Morning" || m[0].From.Name != "Sam Okafor" || !m[0].At.Equal(day.Add(123)) || len(m[0].Reactions) != 0 {
				t.Fatalf("%+v", m)
			}
			if !m[1].FromMe || m[1].Text != strings.TrimSpace(strings.Repeat("long ", 60)) || m[1].ReplyTo != "A1" ||
				len(m[1].Reactions) != 1 || m[1].Reactions[0].Emoji != "👍" || m[1].Reactions[0].People[0] != sam {
				t.Fatalf("%+v", m[1])
			}
			if m[2].Text != "" || len(m[2].Media) != 2 || m[2].Media[0].Gone || !m[2].Media[1].Gone {
				t.Fatalf("%+v", m[2])
			}
			var photo bytes.Buffer
			if err := h.Download(context.Background(), m[2].Media[0], &photo); err != nil || photo.String() != "a photo" {
				t.Fatalf("%q, %v", photo.String(), err)
			}
			c, _ := h.Chat(context.Background(), sam)
			if !c.Unread || c.ReadOnly || c.Group {
				t.Fatalf("%+v", c)
			}
			g, _ := h.Chat(context.Background(), "chatBook club")
			if g.Name != "Book club" || !g.Group || !g.ReadOnly || len(g.People) != 3 || g.People[2].Name != "Noor Haddad" {
				t.Fatalf("%+v", g)
			}
			if b := h.msgs[g.ID]; b[0].Text != "Tuesday?" || b[0].From.ID != noor || b[1].State != gm.Retracted || b[1].Text != "" {
				t.Fatalf("%+v", b)
			}
			if k := h.msgs["+15550155014"][0]; k.From.Name != "Kim Ode" || k.Text != "it's Kim's" { // saved without its country code
				t.Fatalf("%+v", k)
			}
		})
	}
}

func TestWrongPassword(t *testing.T) {
	dir := made("correct horse").Write(t, t.TempDir(), udid)
	for _, password := range []string{"", "wrong"} {
		if _, err := OpenBackup(dir, t.TempDir(), password); !errors.Is(err, ErrPassword) {
			t.Fatalf("%q: %v", password, err)
		}
	}
}

func TestFindBackup(t *testing.T) {
	dir := t.TempDir()
	if _, err := FindBackup(dir); !errors.Is(err, ErrNoBackup) {
		t.Fatal(err)
	}
	for _, d := range []string{"a", "b"} {
		_ = os.Mkdir(filepath.Join(dir, d), 0o700)
		_ = os.WriteFile(filepath.Join(dir, d, "Manifest.db"), nil, 0o600)
	}
	if _, err := FindBackup(dir); err == nil || errors.Is(err, ErrNoBackup) {
		t.Fatal(err)
	}
}

// RFC 3394, 4.6.
func TestUnwrap(t *testing.T) {
	kek, _ := hex.DecodeString("000102030405060708090A0B0C0D0E0F101112131415161718191A1B1C1D1E1F")
	wrapped, _ := hex.DecodeString("28C9F404C4B810F4CBCCB35CFB87F8263F5786E2D80ED326CBC7F0E71A99F43BFB988B9B7A02DD21")
	key, ok := aesUnwrap(kek, wrapped)
	if !ok || hex.EncodeToString(key) != "00112233445566778899aabbccddeeff000102030405060708090a0b0c0d0e0f" {
		t.Fatalf("%x %v", key, ok)
	}
	wrapped[3]++
	if _, ok := aesUnwrap(kek, wrapped); ok {
		t.Fatal("a wrong key opened")
	}
}

// A backup is a file from elsewhere: nothing in one may bring this down.
func FuzzParsePlist(f *testing.F) {
	f.Add(iphonetest.Plist(map[string]any{"a": []any{1, "b", true, []byte("c"), iphonetest.UID(3)}, "d": strings.Repeat("x", 40)}))
	f.Fuzz(func(t *testing.T, b []byte) { _, _ = parsePlist(b) })
}

func FuzzMessage(f *testing.F) {
	b, _ := newBMessage(sam, "hello\nBEGIN:MSG\n end:msg")
	f.Add(b)
	f.Fuzz(func(t *testing.T, b string) { parseBMessage(b); archivedText([]byte(b)) })
}

func TestBMessage(t *testing.T) {
	text := "two\nlines é\nEND:MSG\n END:BMSG\nend"
	b, err := newBMessage(sam, text)
	if err != nil {
		t.Fatal(err)
	}
	from := strings.Index(b, "BEGIN:MSG")
	to := strings.Index(b, "END:MSG\r\nEND:BBODY") + len("END:MSG\r\n")
	if !strings.Contains(b, "LENGTH:"+itoa(to-from)+"\r\n") || strings.Contains(strings.ReplaceAll(b, "\r\n", ""), "\n") {
		t.Fatalf("%q", b)
	}
	if _, _, got, ok := parseBMessage(b); !ok || got != text {
		t.Fatalf("%q", got)
	}
	if b, _ := newBMessage(noor, "x"); !strings.Contains(b, "\r\nEMAIL:7:"+noor+"\r\n") {
		t.Fatalf("%q", b)
	}
	for _, to := range []string{"", "MYBANK", "+1555;0142", "+1555\r\nTEL:+1", "a@b\nc", "a@b:c"} {
		if _, err := newBMessage(to, "x"); err == nil {
			t.Errorf("%q can be written to", to)
		}
	}
	if _, err := newBMessage(sam, " \n"); err == nil {
		t.Error("an empty message")
	}
}

func itoa(n int) string {
	return strings.TrimLeft(string([]byte{byte('0' + n/100), byte('0' + n/10%10), byte('0' + n%10)}), "0")
}

func TestAddress(t *testing.T) {
	for in, want := range map[string]string{"+1 (555) 014-2": "+15550142", "Noor@Example.com ": noor, "MYBANK": "MYBANK", "72000": "72000", "BANK 24": "BANK 24"} {
		if got := address(in); got != want {
			t.Errorf("%q is %q", in, got)
		}
	}
}

func TestDevices(t *testing.T) {
	p := iphonetest.NewPhone(t)
	list, err := Devices(context.Background())
	if err != nil || len(list) != 1 || list[0] != (Device{p.Address, "Alex's iPhone", true}) {
		t.Fatalf("%+v, %v", list, err)
	}
}

func TestTry(t *testing.T) {
	p := iphonetest.NewPhone(t)
	if err := Try(context.Background(), p.Address); err != nil {
		t.Fatal(err)
	}
	for why, want := range map[string]error{"Forbidden": ErrForbidden, "Connection refused (111)": errBusy} {
		p.Refuse(why)
		if err := Try(context.Background(), p.Address); !errors.Is(err, want) {
			t.Errorf("%s: %v", why, err)
		}
	}
}

// Without obexd nothing answers to its name.
func TestNoObex(t *testing.T) {
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/nonexistent")
	if err := Try(context.Background(), "AA:BB:CC:00:11:22"); err == nil {
		t.Fatal("no bus, no error")
	}
}

// A push whose end is never heard of may have gone out.
func TestUncertainPush(t *testing.T) {
	p := iphonetest.NewPhone(t)
	l, err := dial(context.Background(), p.Address)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	p.Pushes("silent")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := l.Push(ctx, "x"); !errors.Is(err, errMaybe) {
		t.Fatal(err)
	}
	p.Pushes("error")
	if err := l.Push(context.Background(), "x"); err == nil || errors.Is(err, errMaybe) {
		t.Fatal(err)
	}
	p.Pushes("")
	if err := l.Push(context.Background(), "x"); err != nil {
		t.Fatal(err)
	}
}
