package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/accounts"
	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/archiver"
	"github.com/ferdousbhai/messages-for-omarchy/internal/draft"
	"github.com/ferdousbhai/messages-for-omarchy/internal/sqliteutil"

	"go.mau.fi/whatsmeow/proto/waAdv"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
)

// saveChat saves a chat with one message from someone else in ar.
func saveChat(t *testing.T, ar *archive.Archive, jid, name, kind string) {
	t.Helper()
	c, _, err := ar.EnsureChat(jid, name, kind, "")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Unix(1700000000, 0).UTC()
	if _, err := c.Insert(archive.Row{ID: "X-" + jid, TS: at.Unix(), Sender: jid}, func(int) archive.Entry {
		return archive.Entry{Time: at, Sender: name, Text: "hello"}
	}); err != nil {
		t.Fatal(err)
	}
	if err := ar.FlushAll(); err != nil {
		t.Fatal(err)
	}
}

// A name two chats of one account have is not taken for another account's
// chat of that name: both accounts are named, and --account then tells
// which chat is meant.
func TestFindSavedDoesNotPassOverANameAmbiguousInAnAccount(t *testing.T) {
	f := savedAccount(t) // +15551234567 has Maya
	reg, err := accounts.Load(f.storeDir, f.archiveDir)
	if err != nil {
		t.Fatal(err)
	}
	b := reg.Add("15557654321@s.whatsapp.net", "+15557654321")
	fakeSession(t, reg.SessionPath(*b), "15557654321:7@s.whatsapp.net")
	if err := reg.Save(); err != nil {
		t.Fatal(err)
	}
	ar, err := archive.Open(archive.Options{Root: reg.ArchiveRoot(*b), Location: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	saveChat(t, ar, "14155550101@s.whatsapp.net", "Maya", "dm")
	saveChat(t, ar, "14155550102@s.whatsapp.net", "Maya", "dm")

	_, err = run(t, f, "messages", "--chat", "Maya")
	if err == nil || !strings.Contains(err.Error(), "several accounts") ||
		!strings.Contains(err.Error(), "+15551234567") || !strings.Contains(err.Error(), "+15557654321") {
		t.Fatalf("Maya in both accounts: %v", err)
	}
	if _, err := run(t, f, "messages", "--chat", "Maya", "--account", "+15557654321"); !errors.Is(err, errAmbiguousChat) {
		t.Fatalf("two chats named Maya in one account: %v", err)
	}
	if _, err := run(t, f, "messages", "--chat", "Maya", "--account", "+15551234567"); err != nil {
		t.Fatalf("the one Maya of the first account: %v", err)
	}
}

const (
	rinaLID = "123456789012345@lid"
	rinaPN  = "15550001111@s.whatsapp.net"
)

// liveSession is a session as `sync --follow` holds it, with one account
// whose chats are Rina's (saved under her hidden ID) and a group; nothing
// connects, and what mark-read and block would send is recorded.
func liveSession(t *testing.T) (s *session, read, blocked *[]string) {
	t.Helper()
	f := testFlags(t)
	reg, err := accounts.Load(f.storeDir, f.archiveDir)
	if err != nil {
		t.Fatal(err)
	}
	a := reg.Add("15551234567@s.whatsapp.net", "+15551234567")
	if err := reg.Save(); err != nil {
		t.Fatal(err)
	}
	linkedSession(t, reg.SessionPath(*a))
	acct, err := openAccount(f, reg, *a, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		acct.arc.Close()
		acct.wa.Close()
	})
	saveChat(t, acct.ar, rinaLID, "Rina", "dm")
	saveChat(t, acct.ar, bookClub, "Book club", "group")
	acct.wa.StoreLIDMapping(context.Background(), rinaLID, rinaPN)

	read, blocked = &[]string{}, &[]string{}
	oldWait, oldRead, oldBlock := waitReady, markChatRead, blockChat
	t.Cleanup(func() { waitReady, markChatRead, blockChat = oldWait, oldRead, oldBlock })
	waitReady = func(*account, context.Context) error { return nil }
	markChatRead = func(_ *archiver.Archiver, _ context.Context, chat string) (int, error) {
		*read = append(*read, chat)
		return 1, nil
	}
	blockChat = func(arc *archiver.Archiver, ctx context.Context, chat string) error {
		if strings.HasSuffix(chat, "@g.us") {
			return oldBlock(arc, ctx, chat) // refuses before anything is sent
		}
		*blocked = append(*blocked, chat)
		return nil
	}
	return &session{f: f, reg: reg, accounts: []*account{acct}}, read, blocked
}

var (
	linkedSessionOnce  sync.Once
	linkedSessionBytes []byte
	linkedSessionErr   error
)

// linkedSession is a whatsmeow store with a linked device in it, as
// linking leaves one: what keeps the hidden IDs people have.
func linkedSession(t *testing.T, path string) {
	t.Helper()
	linkedSessionOnce.Do(func() {
		dir, err := os.MkdirTemp("", "wacli-linked-tpl-*")
		if err != nil {
			linkedSessionErr = err
			return
		}
		defer os.RemoveAll(dir)
		tpl := filepath.Join(dir, "session.db")
		ctx := context.Background()
		container, err := sqlstore.New(ctx, "sqlite3", sqliteutil.FileURI(tpl, "_foreign_keys=on"), nil)
		if err != nil {
			linkedSessionErr = err
			return
		}
		device := container.NewDevice()
		device.ID = &types.JID{User: "15551234567", Device: 7, Server: types.DefaultUserServer}
		device.Account = &waAdv.ADVSignedDeviceIdentity{Details: []byte{1}, AccountSignature: make([]byte, 64), AccountSignatureKey: make([]byte, 32), DeviceSignature: make([]byte, 64)}
		if err := device.Save(ctx); err != nil {
			container.Close()
			linkedSessionErr = err
			return
		}
		container.Close()
		linkedSessionBytes, linkedSessionErr = os.ReadFile(tpl)
	})
	if linkedSessionErr != nil {
		t.Fatal(linkedSessionErr)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, linkedSessionBytes, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestMarkReadOverIPCFindsTheSavedChat(t *testing.T) {
	s, read, _ := liveSession(t)
	ctx := context.Background()
	// Her number names the chat saved under her hidden ID.
	res, err := request{Op: "read", Chat: "+1 555 000 1111"}.run(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	if m, ok := res.(map[string]any); !ok || m["chat"] != rinaLID || !slices.Equal(*read, []string{rinaLID}) {
		t.Fatalf("result %v, read %v", res, *read)
	}
	// A chat that isn't saved is refused, and nothing is sent.
	if _, err := (request{Op: "read", Chat: "+1 555 999 0000"}).run(ctx, s); err == nil || !strings.Contains(err.Error(), "no saved chat") {
		t.Fatalf("an unsaved chat: %v", err)
	}
	if len(*read) != 1 {
		t.Fatalf("read %v: something was sent for an unsaved chat", *read)
	}
}

func TestBlockOverIPCIsForSavedPeople(t *testing.T) {
	s, _, blocked := liveSession(t)
	ctx := context.Background()
	if _, err := (request{Op: "block", Chat: rinaPN}).run(ctx, s); err != nil || !slices.Equal(*blocked, []string{rinaLID}) {
		t.Fatalf("block Rina: %v, blocked %v", err, *blocked)
	}
	if _, err := (request{Op: "block", Chat: "Book club"}).run(ctx, s); err == nil || !strings.Contains(err.Error(), "group") {
		t.Fatalf("a group was blocked: %v", err)
	}
	if _, err := (request{Op: "block", Chat: "Nobody"}).run(ctx, s); err == nil {
		t.Fatal("a chat that isn't saved was blocked")
	}
	if len(*blocked) != 1 {
		t.Fatalf("blocked %v", *blocked)
	}
}

// archive and unarchive, through the sync: the saved chat a number names
// is the one WhatsApp is asked about, and one that isn't saved is refused.
func TestArchiveOverIPCFindsTheSavedChat(t *testing.T) {
	s, _, _ := liveSession(t)
	ctx := context.Background()
	var asked []string
	old := archiveChat
	t.Cleanup(func() { archiveChat = old })
	archiveChat = func(_ *archiver.Archiver, _ context.Context, chat string, archived bool) error {
		asked = append(asked, fmt.Sprint(chat, " ", archived))
		return nil
	}
	res, err := request{Op: "archive", Chat: "+1 555 000 1111"}.run(ctx, s)
	if m, ok := res.(map[string]any); err != nil || !ok || m["chat"] != rinaLID || m["archived"] != true {
		t.Fatalf("archive: %v, %v", res, err)
	}
	res, err = request{Op: "archive", Chat: "Book club", Undo: true}.run(ctx, s)
	if m, ok := res.(map[string]any); err != nil || !ok || m["chat"] != bookClub || m["archived"] != false {
		t.Fatalf("unarchive: %v, %v", res, err)
	}
	if !slices.Equal(asked, []string{rinaLID + " true", bookClub + " false"}) {
		t.Fatalf("asked %v", asked)
	}
	if _, err := (request{Op: "archive", Chat: "Nobody"}).run(ctx, s); err == nil || len(asked) != 2 {
		t.Fatalf("an unsaved chat: %v, asked %v", err, asked)
	}
}

func TestReadRPCsServeLiveSessionAndFallbackOnDirMismatch(t *testing.T) {
	s, _, _ := liveSession(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop, err := serveIPC(ctx, s.f, s)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()

	// Write a draft so `draft list` exercises the IPC path too.
	if _, _, err := archiver.OpenDrafts(s.accounts[0].ar.Root()).SetIf(
		draft.Draft{Chat: bookClub, Name: "Book club", Text: "See you at six", At: 1700000000000}, "",
	); err != nil {
		t.Fatal(err)
	}

	// Matching --dir serves chats, messages, and drafts over .send.sock.
	outChats, err := run(t, s.f, "chats", "--json")
	if err != nil || !strings.Contains(outChats, `"name":"Book club"`) || !strings.Contains(outChats, `"name":"Rina"`) {
		t.Fatalf("chats over IPC: err=%v out=%s", err, outChats)
	}
	outMsgs, err := run(t, s.f, "messages", "--chat", "Book club", "--limit", "5", "--json")
	if err != nil || !strings.Contains(outMsgs, `"text":"hello"`) || !strings.Contains(outMsgs, `"source":"whatsapp"`) {
		t.Fatalf("messages over IPC: err=%v out=%s", err, outMsgs)
	}
	outDrafts, err := run(t, s.f, "draft", "list", "--json")
	if err != nil || !strings.Contains(outDrafts, `"text":"See you at six"`) {
		t.Fatalf("drafts over IPC: err=%v out=%s", err, outDrafts)
	}

	// Mismatched --dir gets dir_mismatch from sync and falls back cleanly to the caller's own folder (empty).
	other := &rootFlags{storeDir: s.f.storeDir, archiveDir: t.TempDir()}
	outOther, err := run(t, other, "chats", "--json")
	if err != nil || strings.Contains(outOther, `"Book club"`) {
		t.Fatalf("dir mismatch fallback: err=%v out=%s", err, outOther)
	}
}
