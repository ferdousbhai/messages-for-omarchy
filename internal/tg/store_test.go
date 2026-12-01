package tg

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/gotd/td/telegram/updates"
)

func nolog(string, ...any) {}

func mode(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

func TestPeerStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	s, err := openPeerStore(dir, nolog)
	if err != nil {
		t.Fatal(err)
	}
	ada := Peer{PeerID: user(1), Kind: KindUser, AccessHash: 11, FirstName: "Ada", LastName: "Quill", Username: "ada", Phone: "15550100"}
	news := Peer{PeerID: channel(1), Kind: KindChannel, AccessHash: 99, Title: "News", Username: "news", Public: true}
	family := Peer{PeerID: chat(1), Kind: KindGroup, Title: "Family"}
	if changes, err := s.upsert([]Peer{ada, news, family}); err != nil || len(changes) != 0 {
		t.Fatalf("first upsert: %v %v", changes, err)
	}
	if got := mode(t, filepath.Join(dir, peersFile)); got != 0o600 {
		t.Errorf("peers file mode %o, want 600", got)
	}

	// Same id in three id spaces stays three peers, across a reopen.
	re, err := openPeerStore(dir, nolog)
	if err != nil {
		t.Fatal(err)
	}
	diff(t, re.all(), []Peer{news, family, ada})
	if hash, ok := re.hash(channel(1)); !ok || hash != 99 {
		t.Errorf("channel hash = %d %v", hash, ok)
	}
	if _, ok := re.hash(chat(1)); ok {
		t.Error("a basic group has no access hash")
	}
}

func TestPeerStoreMerge(t *testing.T) {
	s, err := openPeerStore(t.TempDir(), nolog)
	if err != nil {
		t.Fatal(err)
	}
	ada := Peer{PeerID: user(1), Kind: KindUser, AccessHash: 11, FirstName: "Ada", Username: "ada", Phone: "15550100", Contact: true}
	if _, err := s.upsert([]Peer{ada}); err != nil {
		t.Fatal(err)
	}

	// A min record must not replace the usable hash or drop the phone, and
	// does not say the user is no contact any more.
	changes, err := s.upsert([]Peer{{PeerID: user(1), Kind: KindUser, AccessHash: 666, Min: true, FirstName: "Ada"}})
	if err != nil || len(changes) != 0 {
		t.Fatalf("min upsert: %v %v", changes, err)
	}
	got, _ := s.get(user(1))
	diff(t, got, ada)

	// A rename is reported with the record before it.
	renamed := ada
	renamed.FirstName, renamed.Username = "Ada L.", "adal"
	changes, err = s.upsert([]Peer{renamed})
	if err != nil {
		t.Fatal(err)
	}
	diff(t, changes, []PeerChanged{{Old: ada, Peer: renamed}})

	// Seeing the same record again changes nothing.
	if changes, _ := s.upsert([]Peer{renamed}); len(changes) != 0 {
		t.Errorf("unchanged record reported: %v", changes)
	}

	// A min record alone is kept, but cannot address the peer.
	if _, err := s.upsert([]Peer{{PeerID: user(2), Kind: KindUser, AccessHash: 5, Min: true, FirstName: "Seen"}}); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.hash(user(2)); ok {
		t.Error("a min hash was offered as usable")
	}

	// A hash the update manager stored before the full record arrived is
	// not a previous name.
	if err := s.setHash(channel(5), 55); err != nil {
		t.Fatal(err)
	}
	changes, _ = s.upsert([]Peer{{PeerID: channel(5), Kind: KindChannel, AccessHash: 55, Title: "News"}})
	if len(changes) != 0 {
		t.Errorf("first full record reported as a rename: %v", changes)
	}
}

func TestPeerStoreConcurrent(t *testing.T) {
	dir := t.TempDir()
	s, err := openPeerStore(dir, nolog)
	if err != nil {
		t.Fatal(err)
	}
	h := peerHasher{s: s}
	ctx := context.Background()
	var wg sync.WaitGroup
	for w := range 8 {
		wg.Go(func() {
			for i := range 25 {
				id := int64(w*100 + i + 1)
				if _, err := s.upsert([]Peer{{PeerID: user(id), Kind: KindUser, AccessHash: id, FirstName: fmt.Sprint("U", id)}}); err != nil {
					t.Error(err)
				}
				if err := h.SetChannelAccessHash(ctx, testSelf, id, id*2); err != nil {
					t.Error(err)
				}
				s.get(user(id))
				s.all()
				h.GetUserAccessHash(ctx, testSelf, id)
			}
		})
	}
	wg.Wait()
	re, err := openPeerStore(dir, nolog)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(re.all()); n != 400 {
		t.Fatalf("%d peers after concurrent writes, want 400", n)
	}
	if hash, ok, _ := (peerHasher{s: re}).GetChannelAccessHash(ctx, testSelf, 101); !ok || hash != 202 {
		t.Errorf("channel 101 hash = %d %v", hash, ok)
	}
}

// writeSession puts a session file in place, as a login would.
func writeSession(t *testing.T, dir string) []byte {
	t.Helper()
	data := []byte(`{"Version":1,"Data":{"DC":2}}`)
	if err := newSessionStorage(dir).StoreSession(context.Background(), data); err != nil {
		t.Fatal(err)
	}
	return data
}

func TestCorruptPeersKeepSession(t *testing.T) {
	dir := t.TempDir()
	session := writeSession(t, dir)
	if err := saveAccount(dir, Self{ID: testSelf, FirstName: "Owner"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, peersFile), []byte(`{"version":1,"peers":[{"type":`), 0o600); err != nil {
		t.Fatal(err)
	}
	var logged []string
	opts := testOptions(dir)
	opts.Logf = func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) }
	c, err := New(opts)
	if err != nil {
		t.Fatalf("a corrupt peers file stopped the client: %v", err)
	}
	if !c.IsAuthed() {
		t.Error("the account was forgotten")
	}
	if got, err := newSessionStorage(dir).LoadSession(context.Background()); err != nil || string(got) != string(session) {
		t.Errorf("session changed: %q %v", got, err)
	}
	if len(c.Peers()) != 0 {
		t.Errorf("peers from a corrupt file: %v", c.Peers())
	}
	aside, _ := filepath.Glob(filepath.Join(dir, peersFile+".corrupt-*"))
	if len(aside) != 1 || len(logged) != 1 || !strings.Contains(logged[0], "set aside") {
		t.Errorf("corrupt file not set aside and reported: %v %v", aside, logged)
	}
	// The store works again and writes a fresh file.
	if _, err := c.peers.upsert([]Peer{{PeerID: user(1), Kind: KindUser, FirstName: "Ada"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := openPeerStore(dir, nolog); err != nil {
		t.Fatal(err)
	}
}

func TestSessionStorage(t *testing.T) {
	dir := t.TempDir()
	s := newSessionStorage(dir)
	ctx := context.Background()
	if _, err := s.LoadSession(ctx); err == nil {
		t.Error("loading a missing session gave no error")
	}
	for _, data := range []string{`{"a":1}`, `{"a":2,"longer":true}`} {
		if err := s.StoreSession(ctx, []byte(data)); err != nil {
			t.Fatal(err)
		}
		got, err := s.LoadSession(ctx)
		if err != nil || string(got) != data {
			t.Fatalf("session = %q %v, want %q", got, err, data)
		}
	}
	if got := mode(t, filepath.Join(dir, sessionFile)); got != 0o600 {
		t.Errorf("session file mode %o, want 600", got)
	}
	left, _ := filepath.Glob(filepath.Join(dir, ".*"))
	if len(left) != 0 {
		t.Errorf("temporary files left behind: %v", left)
	}
}

func TestNewMakesDirPrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "account")
	if _, err := New(testOptions(dir)); err != nil {
		t.Fatal(err)
	}
	if got := mode(t, dir); got != 0o700 {
		t.Errorf("dir mode %o, want 700", got)
	}
}

func TestAccountFile(t *testing.T) {
	dir := t.TempDir()
	if _, ok := loadAccount(dir); ok {
		t.Error("an account in an empty directory")
	}
	self := Self{ID: testSelf, FirstName: "Owner", Username: "owner", Phone: "15550100"}
	if err := saveAccount(dir, self); err != nil {
		t.Fatal(err)
	}
	got, ok := loadAccount(dir)
	if !ok || got != self {
		t.Errorf("account = %+v %v", got, ok)
	}
	if got := mode(t, filepath.Join(dir, accountFile)); got != 0o600 {
		t.Errorf("account file mode %o, want 600", got)
	}
	if err := removeAccount(dir); err != nil {
		t.Fatal(err)
	}
	if err := removeAccount(dir); err != nil {
		t.Errorf("removing twice: %v", err)
	}
	if _, ok := loadAccount(dir); ok {
		t.Error("account still there after removal")
	}
}

func TestUpdateStateRoundTrip(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	s := openUpdateState(dir, nolog)
	if _, found, err := s.GetState(ctx, testSelf); err != nil || found {
		t.Fatalf("empty state: found=%v err=%v", found, err)
	}
	// gotd's contract: the counters of an account with no state cannot be set.
	if err := s.SetPts(ctx, testSelf, 5); err == nil {
		t.Error("SetPts without a state gave no error")
	}
	if err := s.SetState(ctx, testSelf, updates.State{Pts: 10, Qts: 2, Date: 1700000000, Seq: 3}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPts(ctx, testSelf, 11); err != nil {
		t.Fatal(err)
	}
	if err := s.SetQts(ctx, testSelf, 4); err != nil {
		t.Fatal(err)
	}
	if err := s.SetDateSeq(ctx, testSelf, 1700000100, 5); err != nil {
		t.Fatal(err)
	}
	if err := s.SetChannelPts(ctx, testSelf, 9, 700); err != nil {
		t.Fatal(err)
	}
	if err := s.SetChannelPts(ctx, testSelf, 8, 30); err != nil {
		t.Fatal(err)
	}
	if got := mode(t, filepath.Join(dir, updatesFile)); got != 0o600 {
		t.Errorf("update state mode %o, want 600", got)
	}

	re := openUpdateState(dir, nolog)
	state, found, err := re.GetState(ctx, testSelf)
	if err != nil || !found {
		t.Fatalf("state after reopen: found=%v err=%v", found, err)
	}
	diff(t, state, updates.State{Pts: 11, Qts: 4, Date: 1700000100, Seq: 5})
	channels := map[int64]int{}
	if err := re.ForEachChannels(ctx, testSelf, func(_ context.Context, id int64, pts int) error {
		channels[id] = pts
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	diff(t, channels, map[int64]int{9: 700, 8: 30})
	if pts, found, _ := re.GetChannelPts(ctx, testSelf, 9); !found || pts != 700 {
		t.Errorf("channel 9 pts = %d %v", pts, found)
	}
}

func TestUpdateStateConcurrent(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	s := openUpdateState(dir, nolog)
	if err := s.SetState(ctx, testSelf, updates.State{Pts: 1}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for w := range 8 {
		wg.Go(func() {
			for i := range 20 {
				if err := s.SetChannelPts(ctx, testSelf, int64(w+1), i+1); err != nil {
					t.Error(err)
				}
				if err := s.SetPts(ctx, testSelf, i+2); err != nil {
					t.Error(err)
				}
				s.GetState(ctx, testSelf)
			}
		})
	}
	wg.Wait()
	re := openUpdateState(dir, nolog)
	for ch := int64(1); ch <= 8; ch++ {
		if pts, found, err := re.GetChannelPts(ctx, testSelf, ch); err != nil || !found || pts != 20 {
			t.Errorf("channel %d pts = %d %v %v", ch, pts, found, err)
		}
	}
}

func TestCorruptUpdateStateKeepsSession(t *testing.T) {
	for name, content := range map[string]string{
		"truncated":       `{"version":1,"users":{"1000":{"state":{"Pts":`,
		"not json":        "\x00\x00\x00",
		"unknown version": `{"version":99,"users":{}}`,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			session := writeSession(t, dir)
			path := filepath.Join(dir, updatesFile)
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			var logged []string
			s := openUpdateState(dir, func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) })
			ctx := context.Background()
			// Empty, so the manager takes the state from the server, and
			// usable: without this every start would fail on the decode.
			if _, found, err := s.GetState(ctx, testSelf); err != nil || found {
				t.Fatalf("state from a corrupt file: found=%v err=%v", found, err)
			}
			if err := s.SetState(ctx, testSelf, updates.State{Pts: 1}); err != nil {
				t.Fatal(err)
			}
			aside, _ := filepath.Glob(path + ".corrupt-*")
			if len(aside) != 1 || len(logged) != 1 {
				t.Fatalf("corrupt state not set aside and reported: %v %v", aside, logged)
			}
			if kept, _ := os.ReadFile(aside[0]); string(kept) != content {
				t.Errorf("set-aside copy differs: %q", kept)
			}
			if got, err := newSessionStorage(dir).LoadSession(ctx); err != nil || string(got) != string(session) {
				t.Errorf("session changed: %q %v", got, err)
			}
		})
	}
}

func TestSignedInReadsTheAccountFileOnly(t *testing.T) {
	dir := t.TempDir()
	if _, ok := SignedIn(dir); ok {
		t.Fatal("an empty directory is signed in")
	}
	if err := saveAccount(dir, Self{ID: 7, Phone: "15550100"}); err != nil {
		t.Fatal(err)
	}
	self, ok := SignedIn(dir)
	if !ok || self.ID != 7 || self.Phone != "15550100" {
		t.Fatalf("SignedIn = %+v, %v", self, ok)
	}
	if err := removeAccount(dir); err != nil {
		t.Fatal(err)
	}
	if _, ok := SignedIn(dir); ok {
		t.Fatal("signed in after the account file was removed")
	}
}
