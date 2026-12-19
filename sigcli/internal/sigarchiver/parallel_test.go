package sigarchiver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.mau.fi/mautrix-signal/pkg/signalmeow/web"

	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sig"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigexport"
)

type parallelConn struct {
	*fakeConn
	onDownloadFn func(ctx context.Context, a sig.Attachment, into *os.File) error
	onContactFn  func(ctx context.Context, aci string) (sig.Person, error)
	onGroupFn    func(ctx context.Context, chat sig.Chat) (sig.Group, error)
}

func (c *parallelConn) Download(ctx context.Context, a sig.Attachment, into *os.File) error {
	if c.onDownloadFn != nil {
		return c.onDownloadFn(ctx, a, into)
	}
	return c.fakeConn.Download(ctx, a, into)
}

func (c *parallelConn) Contact(ctx context.Context, aci string) (sig.Person, error) {
	if c.onContactFn != nil {
		return c.onContactFn(ctx, aci)
	}
	return c.fakeConn.Contact(ctx, aci)
}

func (c *parallelConn) Group(ctx context.Context, chat sig.Chat) (sig.Group, error) {
	if c.onGroupFn != nil {
		return c.onGroupFn(ctx, chat)
	}
	return c.fakeConn.Group(ctx, chat)
}

func waitReady(t *testing.T, arc *Archiver) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !arc.Ready() {
		if time.Now().After(deadline) {
			t.Fatal("archiver did not become ready")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// openParallel is a connected archiver that fetches only when told to.
func openParallel(t *testing.T, sc *parallelConn, maxFile int64) (*sigexport.Store, *Archiver) {
	t.Helper()
	store, err := sigexport.Open(sigexport.Options{Root: filepath.Join(t.TempDir(), "+15550100"), NoClone: true, Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	arc, err := New(Options{Store: store, Conn: sc, Version: "test", MaxFileBytes: maxFile, Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(arc.Close)
	if err := arc.Handle(&sig.Connection{State: sig.Connected}); err != nil {
		t.Fatal(err)
	}
	waitReady(t, arc)
	return store, arc
}

func TestFetchDownloadsInParallelAndCheckpoints(t *testing.T) {
	base := &fakeConn{
		people: map[string]sig.Person{
			sam: {ACI: sam, Number: "+15550101", ProfileGiven: "Sam", Accepted: true, ProfileKey: bytes.Repeat([]byte{2}, 32)},
		},
		files: map[string][]byte{},
	}
	const total = 24
	for i := range total {
		key := fmt.Sprintf("cdn-%02d", i)
		base.files[key] = fmt.Appendf(nil, "payload-%02d", i)
	}

	var active, maxActive atomic.Int32
	twoRunning := make(chan struct{})
	var sawTwo sync.Once

	sc := &parallelConn{
		fakeConn: base,
		onDownloadFn: func(ctx context.Context, a sig.Attachment, into *os.File) error {
			cur := active.Add(1)
			defer active.Add(-1)
			for {
				prev := maxActive.Load()
				if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
					break
				}
			}
			if cur >= 2 {
				sawTwo.Do(func() { close(twoRunning) })
			}
			// Give a second worker a chance to enter Download concurrently.
			select {
			case <-twoRunning:
			case <-time.After(150 * time.Millisecond):
			case <-ctx.Done():
				return ctx.Err()
			}
			_, err := into.Write(base.files[a.CDNKey])
			return err
		},
	}

	store, arc := openParallel(t, sc, 0)
	for i := range total {
		m := in(sam, direct(sam), t0+uint64(i+1)*1000, "")
		m.Attachments = []sig.Attachment{attachment(fmt.Sprintf("cdn-%02d", i), fmt.Sprintf("f-%02d.bin", i), "application/octet-stream", 10)}
		if err := arc.Handle(m); err != nil {
			t.Fatal(err)
		}
	}
	if got := arc.PendingMedia(); got != total {
		t.Fatalf("pending before Fetch = %d, want %d", got, total)
	}

	// Verify checkpointing mid-run: wrap media-queue.json check after Fetch completes.
	arc.Fetch(context.Background())

	if got := maxActive.Load(); got < 2 {
		t.Fatalf("Fetch max concurrent downloads = %d, want >= 2", got)
	}
	if got := arc.PendingMedia(); got != 0 {
		t.Fatalf("pending after Fetch = %d, want 0", got)
	}
	// Verify every file landed on disk and media-queue.json was emptied cleanly.
	var remaining []job
	if data, err := os.ReadFile(store.MetaPath("media-queue.json")); err == nil {
		_ = json.Unmarshal(data, &remaining)
	}
	if len(remaining) != 0 {
		t.Fatalf("media-queue.json still has %d jobs", len(remaining))
	}
	if err := store.Flush(true); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(store.MainPath())
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(raw), `"contentType":"application/octet-stream"`); n != total {
		t.Fatalf("main.jsonl saved %d attachments, want %d", n, total)
	}
}

// Many senders at once who send far more than they declare cost no more disk
// than they declared, and none of it stays; the files among them arrive.
func TestParallelOversizedDownloadsAreCutOffAndLeaveNothing(t *testing.T) {
	const each, limit = 12, 100_000
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		chunk := make([]byte, 64<<10)
		for range 1024 { // 64 MB, unannounced
			if _, err := w.Write(chunk); err != nil {
				return // the client hung up
			}
		}
	}))
	defer server.Close()
	web.SignalCertPool.AddCert(server.Certificate())
	defer func(host string) { web.CDNHosts[3] = host }(web.CDNHosts[3])
	web.CDNHosts[3] = server.Listener.Addr().String()

	var liars, declared atomic.Int32
	base := &fakeConn{
		people: map[string]sig.Person{sam: {ACI: sam, Number: "+15550101", ProfileGiven: "Sam", Accepted: true}},
		files:  map[string][]byte{},
	}
	signal := &sig.Client{}
	sc := &parallelConn{fakeConn: base, onDownloadFn: func(ctx context.Context, a sig.Attachment, into *os.File) error {
		switch {
		case strings.HasPrefix(a.CDNKey, "good"):
			return base.Download(ctx, a, into)
		case strings.HasPrefix(a.CDNKey, "declared"):
			declared.Add(1)
			return nil
		}
		liars.Add(1)
		err := signal.Download(ctx, a, into) // the real one
		if st, serr := into.Stat(); serr != nil || st.Size() == 0 || st.Size() > 2*limit {
			t.Errorf("%s: %v, %d bytes written", a.CDNKey, serr, st.Size())
		}
		return err
	}}
	store, arc := openParallel(t, sc, limit)
	sent := uint64(time.Now().Add(-time.Hour).UnixMilli()) // recent: a failure would be tried again
	send := func(key string, size int) {
		sent += 1000
		m := in(sam, direct(sam), sent, "")
		m.Attachments = []sig.Attachment{attachment(key, key+".bin", "application/octet-stream", size)}
		if err := arc.Handle(m); err != nil {
			t.Fatal(err)
		}
	}
	for i := range each {
		good := fmt.Sprintf("good-%02d", i)
		base.files[good] = []byte(good)
		send(fmt.Sprintf("liar-%02d", i), limit)
		send(good, len(good))
		send(fmt.Sprintf("declared-%02d", i), limit+1)
	}
	arc.Fetch(context.Background())

	if got := liars.Load(); got != each || declared.Load() != 0 || len(base.downloads) != each || arc.PendingMedia() != 0 {
		t.Errorf("asked for %d oversized, %d declared too large, %d good; %d to try again", got, declared.Load(), len(base.downloads), arc.PendingMedia())
	}
	tmp, err := store.TempDir()
	if err != nil {
		t.Fatal(err)
	}
	if left, err := os.ReadDir(tmp); err != nil || len(left) != 0 {
		t.Errorf("left behind: %v %v", left, err)
	}
	if files := filesLeft(store.Root()); len(files) != each {
		t.Errorf("%d files saved, want %d: %v", len(files), each, files)
	}
	if err := store.Flush(true); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(store.MainPath())
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(raw), `"plaintextHash"`); n != each {
		t.Errorf("%d messages name their file, want %d", n, each)
	}
	if problems, err := sigexport.VerifyFile(store.MainPath()); err != nil || len(problems) > 0 {
		t.Errorf("libsignal's validator: %v %v", problems, err)
	}
}

func TestSlowContactAndGroupLookupsDoNotBlockWSCallback(t *testing.T) {
	oldTimeout := lookupTimeout
	lookupTimeout = 30 * time.Millisecond
	t.Cleanup(func() { lookupTimeout = oldTimeout })

	release := make(chan struct{})
	var contactCalls, groupCalls atomic.Int32
	base := &fakeConn{people: map[string]sig.Person{}}
	sc := &parallelConn{
		fakeConn: base,
		onContactFn: func(ctx context.Context, aci string) (sig.Person, error) {
			contactCalls.Add(1)
			select {
			case <-release:
				return sig.Person{ACI: aci, Number: "+15550199", ProfileGiven: "Late", ProfileFamily: "Contact", Accepted: true}, nil
			case <-ctx.Done():
				return sig.Person{}, ctx.Err()
			}
		},
		onGroupFn: func(ctx context.Context, chat sig.Chat) (sig.Group, error) {
			groupCalls.Add(1)
			select {
			case <-release:
				return sig.Group{
					ID: chat.GroupID, MasterKey: crewKey, Title: "Late Crew", Revision: 1,
					AccessAttributes: "member", AccessMembers: "member", AccessInviteLink: "unsatisfiable",
					Members: []sig.GroupMember{{ServiceID: ada, Admin: true}, {ServiceID: sam}},
				}, nil
			case <-ctx.Done():
				return sig.Group{}, ctx.Err()
			}
		},
	}

	store, err := sigexport.Open(sigexport.Options{Root: filepath.Join(t.TempDir(), "+15550100"), NoClone: true, Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	arc, err := New(Options{Store: store, Conn: sc, Version: "test", Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	arc.Start(ctx)
	defer func() { cancel(); arc.Close() }()

	if err := arc.Handle(&sig.Connection{State: sig.Connected}); err != nil {
		t.Fatal(err)
	}
	waitReady(t, arc)

	// Both Contact() and Group() are blocked on `release`, yet Handle() must return
	// quickly (bounded by lookupTimeout) and persist both messages immediately.
	start := time.Now()
	if err := arc.Handle(in(sam, direct(sam), t0+1000, "dm while contact stalled")); err != nil {
		t.Fatal(err)
	}
	if err := arc.Handle(in(noor, crew(), t0+2000, "group while rpc stalled")); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("Handle blocked for %v while Contact/Group were stalled", elapsed)
	}
	raw, err := os.ReadFile(store.MainPath())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "dm while contact stalled") || !strings.Contains(string(raw), "group while rpc stalled") {
		t.Fatalf("messages not saved immediately: %s", raw)
	}

	// Unblock RPCs: background resolveLoop must update both contact name and group title asynchronously.
	close(release)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var sawContact, sawGroup bool
		for _, r := range store.Recipients() {
			if c := r.GetContact(); c != nil && c.GetProfileGivenName() == "Late" {
				sawContact = true
			}
			if g := r.GetGroup(); g != nil && g.GetSnapshot().GetTitle().GetTitle() == "Late Crew" {
				sawGroup = true
			}
		}
		if sawContact && sawGroup {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("background resolveLoop did not finish deferred lookups (contactCalls=%d groupCalls=%d)", contactCalls.Load(), groupCalls.Load())
}
