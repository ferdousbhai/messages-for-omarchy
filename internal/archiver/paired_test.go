package archiver

import (
	"context"
	"crypto/sha256"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/chatfile"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func shaOf(s string) []byte {
	sum := sha256.Sum256([]byte(s))
	return sum[:]
}

func sdImage(direct, caption, body string) *waE2E.Message {
	img := &waE2E.ImageMessage{
		DirectPath:    proto.String(direct),
		MediaKey:      make([]byte, 32),
		FileSHA256:    shaOf(body),
		FileEncSHA256: make([]byte, 32),
		FileLength:    proto.Uint64(uint64(len(body))),
		ContextInfo:   &waE2E.ContextInfo{PairedMediaType: waE2E.ContextInfo_SD_IMAGE_PARENT.Enum()},
	}
	if caption != "" {
		img.Caption = proto.String(caption)
	}
	return &waE2E.Message{ImageMessage: img}
}

func hdChildImage(parentID, direct, caption, body string) *waE2E.Message {
	img := &waE2E.ImageMessage{
		DirectPath:    proto.String(direct),
		MediaKey:      make([]byte, 32),
		FileSHA256:    shaOf(body),
		FileEncSHA256: make([]byte, 32),
		FileLength:    proto.Uint64(uint64(len(body))),
		ContextInfo:   &waE2E.ContextInfo{PairedMediaType: waE2E.ContextInfo_HD_IMAGE_CHILD.Enum()},
	}
	if caption != "" {
		img.Caption = proto.String(caption)
	}
	return &waE2E.Message{
		MessageContextInfo: &waE2E.MessageContextInfo{
			MessageAssociation: &waE2E.MessageAssociation{
				AssociationType:  waE2E.MessageAssociation_HD_IMAGE_DUAL_UPLOAD.Enum(),
				ParentMessageKey: &waCommon.MessageKey{ID: proto.String(parentID)},
			},
		},
		AssociatedChildMessage: &waE2E.FutureProofMessage{
			Message: &waE2E.Message{ImageMessage: img},
		},
	}
}

func deviceSentLive(chat, sender, id string, ts int64, raw *waE2E.Message) *events.Message {
	evt := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: mustJID(chat), Sender: mustJID(sender), IsFromMe: true, IsGroup: strings.HasSuffix(chat, "@g.us")},
			ID:            id,
			Timestamp:     time.Unix(ts, 0),
		},
		RawMessage: raw,
	}
	return evt.UnwrapRaw()
}

func fakeDownloader(files map[string]string) func(context.Context, string, []byte, []byte, []byte, uint64, string, string) (int64, error) {
	return func(_ context.Context, direct string, _, _, _ []byte, _ uint64, _, target string) (int64, error) {
		body, ok := files[direct]
		if !ok {
			return 0, os.ErrNotExist
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return 0, err
		}
		if err := os.WriteFile(target, []byte(body), 0o600); err != nil {
			return 0, err
		}
		return int64(len(body)), nil
	}
}

func runQueuedDownloads(a *Archiver) {
	for {
		due := a.media.take(time.Now().Add(time.Second))
		if len(due) == 0 {
			break
		}
		for _, p := range due {
			a.media.download(context.Background(), p)
			a.media.mu.Lock()
			delete(a.media.active, p.key())
			a.media.mu.Unlock()
		}
		a.media.settle()
	}
}

// Sending an HD photo from the phone arrives as two live messages: the SD
// parent, then 2 seconds later the HD child wrapped in DeviceSentMessage +
// AssociatedChildMessage. Only one entry is written, one watch event is
// published, and the saved file is upgraded to the HD bytes in place.
func TestLiveHDDualUploadKeepsOneEntryAndUpgradesFile(t *testing.T) {
	a, ar := newTestArchiver(t)
	a.media.downloadFile = fakeDownloader(map[string]string{
		"/v/sd": "sd-576x1024",
		"/v/hd": "hd-2160x3840-full-quality",
	})
	ch, cancel := a.Subscribe()
	defer cancel()

	// SD photo sent from own phone arrives and finishes downloading first.
	sdRaw := &waE2E.Message{
		DeviceSentMessage: &waE2E.DeviceSentMessage{
			DestinationJID: proto.String(group),
			Message:        sdImage("/v/sd", "", "sd-576x1024"),
		},
	}
	a.handle(deviceSentLive(me, me, "SD1", t0, sdRaw))
	runQueuedDownloads(a)

	m := next(t, ch)
	if m.ID != "SD1" || m.Kind != "media" || m.Media == "" {
		t.Fatalf("first watch message: %+v", m)
	}
	if b, err := os.ReadFile(m.Media); err != nil || string(b) != "sd-576x1024" {
		t.Fatalf("initial file = %q err=%v", b, err)
	}

	// 2 seconds later, HD child arrives with MessageAssociation on the outer
	// DeviceSentMessage and a separate MessageContextInfo inside.
	hdRaw := &waE2E.Message{
		MessageContextInfo: &waE2E.MessageContextInfo{
			MessageAssociation: &waE2E.MessageAssociation{
				AssociationType:  waE2E.MessageAssociation_HD_IMAGE_DUAL_UPLOAD.Enum(),
				ParentMessageKey: &waCommon.MessageKey{ID: proto.String("SD1")},
			},
		},
		DeviceSentMessage: &waE2E.DeviceSentMessage{
			DestinationJID: proto.String(group),
			Message: &waE2E.Message{
				MessageContextInfo: &waE2E.MessageContextInfo{MessageSecret: []byte{7, 7, 7}},
				AssociatedChildMessage: &waE2E.FutureProofMessage{
					Message: &waE2E.Message{ImageMessage: &waE2E.ImageMessage{
						DirectPath:    proto.String("/v/hd"),
						MediaKey:      make([]byte, 32),
						FileSHA256:    shaOf("hd-2160x3840-full-quality"),
						FileEncSHA256: make([]byte, 32),
						FileLength:    proto.Uint64(uint64(len("hd-2160x3840-full-quality"))),
						ContextInfo:   &waE2E.ContextInfo{PairedMediaType: waE2E.ContextInfo_HD_IMAGE_CHILD.Enum()},
					}},
				},
			},
		},
	}
	a.handle(deviceSentLive(me, me, "HD1", t0+2, hdRaw))
	runQueuedDownloads(a)
	none(t, ch) // never published a second time

	c, _ := ar.Chat(group)
	if got := c.Len(); got != 1 {
		t.Fatalf("chat entries = %d, want 1:\n%s", got, chatFile(t, ar, group))
	}
	if b, err := os.ReadFile(m.Media); err != nil || string(b) != "hd-2160x3840-full-quality" {
		t.Fatalf("upgraded file = %q err=%v", b, err)
	}
	if a.PendingMedia() != 0 {
		t.Fatalf("pending media = %d, want 0", a.PendingMedia())
	}

	// Redelivery of the same HD child is a no-op because the HD file is already on disk.
	a.handle(deviceSentLive(me, me, "HD1", t0+2, hdRaw))
	if a.PendingMedia() != 0 {
		t.Fatalf("redelivered HD child re-queued: %d", a.PendingMedia())
	}
}

// When the HD child arrives while the SD copy is still queued (e.g. history
// sync or a slow download), the queued item is swapped in place so only the
// HD copy is ever downloaded.
func TestHDDualUploadSwapsPendingDownloadBeforeFetchingSD(t *testing.T) {
	a, ar := newTestArchiver(t)
	var fetched []string
	a.media.downloadFile = func(_ context.Context, direct string, _, _, _ []byte, _ uint64, _, target string) (int64, error) {
		fetched = append(fetched, direct)
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return 0, err
		}
		return 7, os.WriteFile(target, []byte("hd-copy"), 0o600)
	}

	// History chunks arrive newest-first; archiveHistory walks oldest-first so SD1 precedes HD1.
	a.handle(history(waHistorySync.HistorySync_RECENT, group, "Maya",
		web(group, "HD1", dana, false, t0+2, hdChildImage("SD1", "/v/hd", "receipt", "hd-copy")),
		web(group, "SD1", dana, false, t0, sdImage("/v/sd", "receipt", "sd-copy")),
	))
	if a.PendingMedia() != 1 {
		t.Fatalf("pending = %d, want 1", a.PendingMedia())
	}
	p := a.media.items[group+"|SD1"]
	if p == nil || p.Direct != "/v/hd" || p.MediaID != "HD1" || p.Upgrade {
		t.Fatalf("queued item not swapped in place: %+v", p)
	}

	runQueuedDownloads(a)
	if len(fetched) != 1 || fetched[0] != "/v/hd" {
		t.Fatalf("fetched = %v, want only [/v/hd]", fetched)
	}
	c, _ := ar.Chat(group)
	if c.Len() != 1 {
		t.Fatalf("entries = %d, want 1", c.Len())
	}
	e, _ := c.Get("SD1")
	if b, err := os.ReadFile(filepath.Join(c.Dir(), e.Attachment)); err != nil || string(b) != "hd-copy" {
		t.Fatalf("file = %q err=%v", b, err)
	}
}

// If the SD download is actively running when the HD child arrives, the HD
// upgrade waits until the SD copy finishes and settles before replacing it.
func TestHDUpgradeWaitsForActiveSDDownload(t *testing.T) {
	a, ar := newTestArchiver(t)
	a.media.downloadFile = fakeDownloader(map[string]string{
		"/v/sd": "sd-bytes",
		"/v/hd": "hd-bytes",
	})

	a.handle(live(group, dana, "SD1", false, t0, sdImage("/v/sd", "", "sd-bytes")))
	sdJobs := a.media.take(time.Now().Add(time.Second))
	if len(sdJobs) != 1 {
		t.Fatalf("sdJobs = %d", len(sdJobs))
	}

	// HD arrives while SD1 is active.
	a.handle(live(group, dana, "HD1", false, t0+1, hdChildImage("SD1", "/v/hd", "", "hd-bytes")))
	if got := a.media.take(time.Now().Add(time.Second)); len(got) != 0 {
		t.Fatalf("upgrade started while SD was still active: %+v", got)
	}

	// SD finishes downloading (now placed, waiting for settle): upgrade still waits.
	a.media.download(context.Background(), sdJobs[0])
	a.media.mu.Lock()
	delete(a.media.active, sdJobs[0].key())
	a.media.mu.Unlock()
	if got := a.media.take(time.Now().Add(time.Second)); len(got) != 0 {
		t.Fatalf("upgrade started while SD was waiting for settle: %+v", got)
	}

	// Settle flushes SD, then upgrade runs and replaces the file with HD.
	a.media.settle()
	runQueuedDownloads(a)
	c, _ := ar.Chat(group)
	e, _ := c.Get("SD1")
	if b, err := os.ReadFile(filepath.Join(c.Dir(), e.Attachment)); err != nil || string(b) != "hd-bytes" {
		t.Fatalf("file = %q err=%v", b, err)
	}
	if a.PendingMedia() != 0 {
		t.Fatalf("pending = %d, want 0", a.PendingMedia())
	}
}

// An album of 3 HD photos saves 3 HD photos (not 6).
func TestAlbumOfHDPhotosSavesEachPhotoOnceInHD(t *testing.T) {
	a, ar := newTestArchiver(t)
	a.media.downloadFile = fakeDownloader(map[string]string{
		"/sd1": "sd1", "/sd2": "sd2", "/sd3": "sd3",
		"/hd1": "hd1", "/hd2": "hd2", "/hd3": "hd3",
	})

	albumChild := func(direct, body string) *waE2E.Message {
		return &waE2E.Message{
			MessageContextInfo: &waE2E.MessageContextInfo{
				MessageAssociation: &waE2E.MessageAssociation{
					AssociationType:  waE2E.MessageAssociation_MEDIA_ALBUM.Enum(),
					ParentMessageKey: &waCommon.MessageKey{ID: proto.String("ALB0")},
				},
			},
			AssociatedChildMessage: &waE2E.FutureProofMessage{Message: sdImage(direct, "", body)},
		}
	}
	a.handle(live(dana, dana, "ALB0", false, t0, &waE2E.Message{AlbumMessage: &waE2E.AlbumMessage{ExpectedImageCount: proto.Uint32(3)}}))
	for i, id := range []string{"P1", "P2", "P3"} {
		n := string(rune('1' + i))
		a.handle(live(dana, dana, id, false, t0+int64(i), albumChild("/sd"+n, "sd"+n)))
	}
	for i, id := range []string{"P1", "P2", "P3"} {
		n := string(rune('1' + i))
		a.handle(live(dana, dana, "H"+n, false, t0+3+int64(i), hdChildImage(id, "/hd"+n, "", "hd"+n)))
	}
	runQueuedDownloads(a)

	c, _ := ar.Chat(dana)
	// Album header (empty line) + 3 photos = 4 rows; ChatMessages omits the empty album header -> 3 messages.
	if got := len(chatfile.All(c)); got != 3 {
		t.Fatalf("messages = %d, want 3:\n%s", got, chatFile(t, ar, dana))
	}
	for i, id := range []string{"P1", "P2", "P3"} {
		n := string(rune('1' + i))
		e, ok := c.Get(id)
		if !ok || e.Attachment == "" {
			t.Fatalf("%s missing attachment: %+v", id, e)
		}
		if b, _ := os.ReadFile(filepath.Join(c.Dir(), e.Attachment)); string(b) != "hd"+n {
			t.Errorf("%s bytes = %q, want hd%s", id, b, n)
		}
	}
}

// Motion photo clips and alternate-codec videos (HEVC/AV1/streamed) never add
// a second message and never overwrite the parent's photo or H.264 video.
func TestNonUpgradePairedChildrenAreIgnoredWithoutOverwritingParent(t *testing.T) {
	a, ar := newTestArchiver(t)
	a.media.downloadFile = fakeDownloader(map[string]string{
		"/v/photo": "still-jpeg",
		"/v/clip":  "motion-mp4",
		"/v/hevc":  "hevc-mp4",
	})
	a.handle(live(dana, dana, "P1", false, t0, sdImage("/v/photo", "", "still-jpeg")))
	runQueuedDownloads(a)

	for _, assocType := range []waE2E.MessageAssociation_AssociationType{
		waE2E.MessageAssociation_MOTION_PHOTO,
		waE2E.MessageAssociation_HEVC_VIDEO_DUAL_UPLOAD,
		waE2E.MessageAssociation_AV1_VIDEO_DUAL_UPLOAD,
		waE2E.MessageAssociation_STREAMED_HD_VIDEO_DUAL_UPLOAD,
	} {
		child := &waE2E.Message{
			MessageContextInfo: &waE2E.MessageContextInfo{
				MessageAssociation: &waE2E.MessageAssociation{
					AssociationType:  assocType.Enum(),
					ParentMessageKey: &waCommon.MessageKey{ID: proto.String("P1")},
				},
			},
			AssociatedChildMessage: &waE2E.FutureProofMessage{
				Message: &waE2E.Message{VideoMessage: &waE2E.VideoMessage{
					DirectPath: proto.String("/v/clip"), MediaKey: make([]byte, 32), FileSHA256: shaOf("motion-mp4"),
				}},
			},
		}
		a.handle(live(dana, dana, "C-"+assocType.String(), false, t0+1, child))
	}
	runQueuedDownloads(a)

	c, _ := ar.Chat(dana)
	if c.Len() != 1 {
		t.Fatalf("entries = %d, want 1", c.Len())
	}
	e, _ := c.Get("P1")
	if b, _ := os.ReadFile(filepath.Join(c.Dir(), e.Attachment)); string(b) != "still-jpeg" {
		t.Fatalf("parent overwritten with %q", b)
	}
}

// Security and lifecycle guards: forged sender in a group, wrong media type,
// view-once, deleted parent, expired disappearing parent, and missing parent.
func TestPairedMediaGuards(t *testing.T) {
	a, ar := newTestArchiver(t)
	a.media.downloadFile = fakeDownloader(map[string]string{
		"/v/sd":   "sd",
		"/v/hd":   "hd",
		"/v/evil": "evil",
	})

	// 1. Unknown chat / missing parent creates nothing.
	a.handle(live(dana, dana, "ORPHAN", false, t0, hdChildImage("MISSING", "/v/hd", "", "hd")))
	if _, ok := ar.Info(dana); ok {
		t.Fatalf("orphan paired child created chat folder")
	}

	// 2. Forged HD child from another participant in a group cannot replace Dana's photo.
	other := "6282222222222@s.whatsapp.net"
	a.handle(live(group, dana, "P1", false, t0, sdImage("/v/sd", "", "sd")))
	runQueuedDownloads(a)
	a.handle(live(group, other, "EVIL1", false, t0+1, hdChildImage("P1", "/v/evil", "", "evil")))
	runQueuedDownloads(a)
	c, _ := ar.Chat(group)
	e, _ := c.Get("P1")
	if c.Len() != 1 {
		t.Fatalf("forged child added entry: %d", c.Len())
	}
	if b, _ := os.ReadFile(filepath.Join(c.Dir(), e.Attachment)); string(b) != "sd" {
		t.Fatalf("forged child replaced file: %q", b)
	}

	// 3. Mismatched media type (HD image targeting a text message) is ignored.
	a.handle(live(group, dana, "T1", false, t0+2, text("plain text")))
	a.handle(live(group, dana, "BADTYPE", false, t0+3, hdChildImage("T1", "/v/hd", "", "hd")))
	if a.PendingMedia() != 0 || c.Len() != 2 {
		t.Fatalf("mismatched type queued=%d entries=%d", a.PendingMedia(), c.Len())
	}

	// 4. View-once parent is never given a file by an HD child.
	vo := &waE2E.Message{ViewOnceMessageV2: &waE2E.FutureProofMessage{Message: sdImage("/v/sd", "", "sd")}}
	a.handle(live(group, dana, "VO1", false, t0+4, vo))
	a.handle(live(group, dana, "VOHD", false, t0+5, hdChildImage("VO1", "/v/hd", "", "hd")))
	if a.PendingMedia() != 0 || c.Len() != 3 {
		t.Fatalf("view-once upgraded: queued=%d entries=%d", a.PendingMedia(), c.Len())
	}

	// 5. Revoke on an HD child never creates a tombstone.
	revokeChild := &waE2E.Message{
		MessageContextInfo: &waE2E.MessageContextInfo{
			MessageAssociation: &waE2E.MessageAssociation{
				AssociationType:  waE2E.MessageAssociation_HD_IMAGE_DUAL_UPLOAD.Enum(),
				ParentMessageKey: &waCommon.MessageKey{ID: proto.String("P1")},
			},
		},
		ProtocolMessage: &waE2E.ProtocolMessage{
			Type: waE2E.ProtocolMessage_REVOKE.Enum(),
			Key:  &waCommon.MessageKey{ID: proto.String("H1")},
		},
	}
	a.handle(live(group, dana, "R1", false, t0+6, revokeChild))
	if c.Len() != 3 {
		t.Fatalf("child revoke created tombstone: %d", c.Len())
	}

	// 6. Caption edit on an HD child edits the parent entry without adding a second row.
	editChild := &waE2E.Message{
		MessageContextInfo: &waE2E.MessageContextInfo{
			MessageAssociation: &waE2E.MessageAssociation{
				AssociationType:  waE2E.MessageAssociation_HD_IMAGE_DUAL_UPLOAD.Enum(),
				ParentMessageKey: &waCommon.MessageKey{ID: proto.String("P1")},
			},
		},
		ProtocolMessage: &waE2E.ProtocolMessage{
			Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(),
			Key:  &waCommon.MessageKey{ID: proto.String("H1")},
			EditedMessage: &waE2E.Message{
				AssociatedChildMessage: &waE2E.FutureProofMessage{
					Message: &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Caption: proto.String("fixed caption")}},
				},
			},
		},
	}
	a.handle(live(group, dana, "E1", false, t0+7, editChild))
	if c.Len() != 3 {
		t.Fatalf("child edit added row: %d", c.Len())
	}
	if got, _ := c.Get("P1"); got.Text != "fixed caption" || !got.Edited {
		t.Fatalf("parent not edited: %+v", got)
	}

	// 7. Deleting the parent cancels any queued HD upgrade and ignores late HD arrivals.
	a.handle(live(group, dana, "P2", false, t0+8, sdImage("/v/sd", "", "sd")))
	runQueuedDownloads(a)
	a.handle(live(group, dana, "H2", false, t0+9, hdChildImage("P2", "/v/hd", "", "hd")))
	if a.PendingMedia() != 1 {
		t.Fatalf("expected queued upgrade, got %d", a.PendingMedia())
	}
	revokeParent := &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Type: waE2E.ProtocolMessage_REVOKE.Enum(),
		Key:  &waCommon.MessageKey{ID: proto.String("P2")},
	}}
	a.handle(live(group, dana, "R2", false, t0+10, revokeParent))
	if a.PendingMedia() != 0 {
		t.Fatalf("deleting parent did not cancel queued HD upgrade: %d", a.PendingMedia())
	}
	a.handle(live(group, dana, "H2B", false, t0+11, hdChildImage("P2", "/v/hd", "", "hd")))
	if a.PendingMedia() != 0 {
		t.Fatalf("late HD child queued for deleted parent")
	}

	// 8. Disappearing parent: HD upgrade preserves expiry removal and late HD child after expiry is ignored.
	now := time.Unix(t0+100, 0)
	a.now = func() time.Time { return now }
	expSD := sdImage("/v/sd", "", "sd")
	expSD.ImageMessage.ContextInfo.Expiration = proto.Uint32(60)
	a.handle(live(group, dana, "D1", false, t0+100, expSD))
	runQueuedDownloads(a)
	a.handle(live(group, dana, "DH1", false, t0+101, hdChildImage("D1", "/v/hd", "", "hd")))
	runQueuedDownloads(a)
	if !c.AttachmentMatches("D1", shaOf("hd")) {
		t.Fatalf("disappearing photo not upgraded to HD")
	}
	now = time.Unix(t0+200, 0)
	a.expire()
	if c.Has("D1") {
		t.Fatalf("expired disappearing HD photo was not removed")
	}
	a.handle(live(group, dana, "DH2", false, t0+201, hdChildImage("D1", "/v/hd", "", "hd")))
	if c.Has("D1") || a.PendingMedia() != 0 {
		t.Fatalf("late HD child after expiry resurrected or queued")
	}
}

// Queued HD upgrades survive saving and reloading pending-media.json.
func TestQueuedHDUpgradeSurvivesRestart(t *testing.T) {
	a, ar := newTestArchiver(t)
	a.media.downloadFile = fakeDownloader(map[string]string{"/v/sd": "sd", "/v/hd": "hd"})

	a.handle(live(dana, dana, "P1", false, t0, sdImage("/v/sd", "", "sd")))
	runQueuedDownloads(a)
	a.handle(live(dana, dana, "H1", false, t0+1, hdChildImage("P1", "/v/hd", "", "hd")))
	a.media.flush()

	// Reopen archiver (simulating sync restart) and complete the upgrade.
	b, err := New(ar, a.wa, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	b.media.downloadFile = fakeDownloader(map[string]string{"/v/hd": "hd"})
	p := b.media.items[dana+"|P1|hd"]
	if p == nil || !p.Upgrade || p.MediaID != "H1" {
		t.Fatalf("reloaded upgrade item = %+v", p)
	}
	runQueuedDownloads(b)
	c, _ := ar.Chat(dana)
	if !c.AttachmentMatches("P1", shaOf("hd")) {
		t.Fatalf("reloaded HD upgrade did not replace file")
	}
	// Reloading after upgrade did not leave stale entries behind.
	if b.PendingMedia() != 0 || c.Len() != 1 {
		t.Fatalf("after restart upgrade: pending=%d entries=%d", b.PendingMedia(), c.Len())
	}
}

// Verify that when an SD download failed and is omitted, a later HD upgrade
// places the HD file as a new attachment and drops the stale SD queue entry.
func TestHDUpgradeRecoversOmittedSD(t *testing.T) {
	a, ar := newTestArchiver(t)
	ch, cancel := a.Subscribe()
	defer cancel()

	// SD arrives; download fails (404/error) and backs off.
	a.handle(live(dana, dana, "P1", false, t0, sdImage("/v/sd", "", "sd")))
	sd := a.media.items[dana+"|P1"]
	a.media.mu.Lock()
	a.media.active[sd.key()] = true
	a.media.mu.Unlock()
	// HD arrives while SD is active -> queued as upgrade.
	a.handle(live(dana, dana, "H1", false, t0+1, hdChildImage("P1", "/v/hd", "", "hd")))
	// SD fails and leaves active.
	a.media.failed(sd, os.ErrNotExist, false)
	a.media.mu.Lock()
	delete(a.media.active, sd.key())
	a.media.mu.Unlock()

	// Now HD runs, places the attachment, settles, clears both queue entries, and publishes watch.
	a.media.downloadFile = fakeDownloader(map[string]string{"/v/hd": "hd"})
	runQueuedDownloads(a)

	m := next(t, ch)
	if m.ID != "P1" || m.Kind != "media" || m.Media == "" {
		t.Fatalf("watch after HD recovery: %+v", m)
	}
	c, _ := ar.Chat(dana)
	if !c.AttachmentMatches("P1", shaOf("hd")) {
		t.Fatalf("HD file not placed")
	}
	if len(a.media.items) != 0 {
		t.Fatalf("stale queue items left: %+v", a.media.items)
	}
	if _, ok := archive.Open(archive.Options{Root: ar.Root(), ReadOnly: true}); ok != nil {
		t.Fatalf("reopen failed: %v", ok)
	}
}

const photoName = "00000000-PHOTO-2025-10-24-04-39-33.jpg"

// savedPhoto archives a photo under row with body as its file, as a history
// sync or an import left it.
func savedPhoto(t *testing.T, ar *archive.Archive, jid string, row archive.Row, body string) *archive.Chat {
	t.Helper()
	c, _, err := ar.EnsureChat(jid, "Maya", "group", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Insert(row, func(int) archive.Entry {
		return archive.Entry{Time: time.Unix(row.TS, 0).UTC(), Sender: "Dana", Omitted: "image omitted"}
	}); err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(ar.TmpDir(), "saved")
	if err := os.WriteFile(tmp, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.PlaceAttachment(row.ID, tmp, photoName); err != nil {
		t.Fatal(err)
	}
	if err := c.Flush(); err != nil {
		t.Fatal(err)
	}
	return c
}

// An HD copy replaces a saved photo only when the photo is known to be from
// the same sender, whether the copy comes live or in history.
func TestHDCopyReplacesOnlyItsOwnSendersPhoto(t *testing.T) {
	const (
		other   = "6282222222222@s.whatsapp.net"
		lid     = "99887766554433@lid"
		unknown = "11223344556677@lid"
	)
	for _, tt := range []struct {
		name         string
		chat, saved  string // the photo's sender, as indexed
		savedMine    bool
		from         string // the copy's sender
		mine         bool
		wantReplaced bool
	}{
		{name: "nobody's photo", chat: group, from: dana},
		{name: "nobody's photo, a copy of yours", chat: group, from: me, mine: true},
		{name: "nobody's photo in a one-to-one chat", chat: dana, from: dana},
		{name: "a photo under the group's own ID", chat: group, saved: group, from: dana},
		{name: "a photo and a copy under the group's own ID", chat: group, saved: group, from: group},
		{name: "an unreadable sender", chat: group, saved: "@", from: "@s.whatsapp.net"},
		{name: "someone else's photo", chat: group, saved: dana, from: other},
		{name: "someone else's photo, a copy of yours", chat: group, saved: dana, from: me, mine: true},
		{name: "your photo, someone else's copy", chat: group, saved: me, savedMine: true, from: other},
		{name: "a hidden ID with no known number", chat: group, saved: dana, from: unknown},
		{name: "the same sender", chat: group, saved: dana, from: dana, wantReplaced: true},
		{name: "the same sender in a one-to-one chat", chat: dana, saved: dana, from: dana, wantReplaced: true},
		{name: "the same sender by hidden ID", chat: group, saved: dana, from: lid, wantReplaced: true},
		{name: "the same sender, saved by hidden ID", chat: group, saved: lid, from: dana, wantReplaced: true},
		{name: "both yours", chat: group, saved: me, savedMine: true, from: me, mine: true, wantReplaced: true},
	} {
		for _, how := range []string{"live", "history"} {
			t.Run(tt.name+", "+how, func(t *testing.T) {
				a, ar := newTestArchiver(t)
				a.wa.StoreLIDMapping(context.Background(), lid, dana)
				a.media.downloadFile = fakeDownloader(map[string]string{"/v/hd": "hd"})
				c := savedPhoto(t, ar, tt.chat, archive.Row{ID: "P1", TS: t0, FromMe: tt.savedMine, Sender: tt.saved}, "original")

				copied := hdChildImage("P1", "/v/hd", "", "hd")
				if how == "live" {
					a.handle(live(tt.chat, tt.from, "HD1", tt.mine, t0+2, copied))
				} else {
					a.handle(history(waHistorySync.HistorySync_RECENT, tt.chat, "Maya", web(tt.chat, "HD1", tt.from, tt.mine, t0+2, copied)))
				}
				if got := a.PendingMedia() == 1; got != tt.wantReplaced {
					t.Errorf("queued = %v, want %v", got, tt.wantReplaced)
				}
				runQueuedDownloads(a)

				want := "original"
				if tt.wantReplaced {
					want = "hd"
				}
				e, _ := c.Get("P1")
				if b, err := os.ReadFile(filepath.Join(c.Dir(), e.Attachment)); err != nil || string(b) != want || c.Len() != 1 || a.PendingMedia() != 0 {
					t.Errorf("file = %q err=%v, want %q; %d entries, %d pending", b, err, want, c.Len(), a.PendingMedia())
				}
			})
		}
	}
}

// A photo that came from a phone's export is never replaced, by the ID the
// import gave it either.
func TestHDCopyNeverReplacesAnImportedPhoto(t *testing.T) {
	a, ar := newTestArchiver(t)
	a.media.downloadFile = fakeDownloader(map[string]string{"/v/hd": "hd"})
	export := t.TempDir()
	if err := os.WriteFile(filepath.Join(export, photoName), []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, _, err := ar.EnsureChat(group, "Maya", "group", "")
	if err != nil {
		t.Fatal(err)
	}
	in := []archive.Entry{{Time: time.Unix(t0, 0).UTC(), Sender: "Dana", Attachment: photoName}}
	if res, err := c.Merge(context.Background(), in, export, false); err != nil || res.Added != 1 {
		t.Fatalf("import: %+v %v", res, err)
	}
	row, _ := c.At(0)
	if row.Sender != "" {
		t.Fatalf("the import says who sent it: %+v", row)
	}
	a.handle(live(group, dana, "HD1", false, t0+2, hdChildImage(row.ID, "/v/hd", "", "hd")))
	a.handle(history(waHistorySync.HistorySync_RECENT, group, "Maya", web(group, "HD2", dana, false, t0+2, hdChildImage(row.ID, "/v/hd", "", "hd"))))
	if a.PendingMedia() != 0 {
		t.Errorf("%d copies queued", a.PendingMedia())
	}
	runQueuedDownloads(a)
	if !c.AttachmentMatches(row.ID, shaOf("original")) || c.Len() != 1 {
		t.Errorf("the imported photo was replaced; %d entries", c.Len())
	}
}

// What a version that didn't check senders left in the queue is checked, too.
func TestQueuedHDCopyIsCheckedAgain(t *testing.T) {
	a, ar := newTestArchiver(t)
	a.media.downloadFile = fakeDownloader(map[string]string{"/v/hd": "hd"})
	c := savedPhoto(t, ar, group, archive.Row{ID: "P1", TS: t0}, "original")
	if _, err := c.Insert(archive.Row{ID: "P2", TS: t0 + 1}, func(int) archive.Entry {
		return archive.Entry{Time: time.Unix(t0+1, 0).UTC(), Sender: "Dana", Omitted: "image omitted"}
	}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []*pendingMedia{
		{ID: "P1", MediaID: "HD1", Upgrade: true},
		{ID: "P2", MediaID: "HD2"}, // swapped into the photo's own download
	} {
		p.Chat, p.WAChat, p.Sender, p.Type, p.Direct = group, group, dana, "image", "/v/hd"
		a.media.items[p.key()] = p
	}
	runQueuedDownloads(a)
	if e, _ := c.Get("P2"); !c.AttachmentMatches("P1", shaOf("original")) || e.Attachment != "" || len(a.media.items) != 0 {
		t.Errorf("photo %+v, queue %v", e, a.media.items)
	}
}
