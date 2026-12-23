package sig

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.mau.fi/mautrix-signal/pkg/libsignalgo"
	"go.mau.fi/mautrix-signal/pkg/signalmeow"
	"go.mau.fi/mautrix-signal/pkg/signalmeow/events"
	"go.mau.fi/mautrix-signal/pkg/signalmeow/protobuf/backuppb"
	"go.mau.fi/mautrix-signal/pkg/signalmeow/protobuf/signalpb"
	"go.mau.fi/mautrix-signal/pkg/signalmeow/store"
	"go.mau.fi/mautrix-signal/pkg/signalmeow/types"
	"go.mau.fi/mautrix-signal/pkg/signalmeow/web"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

var (
	ada = uuid.MustParse("0a1b2c3d-0000-4000-8000-00000000000a")
	sam = uuid.MustParse("0a1b2c3d-0000-4000-8000-00000000000b")
)

func TestConvertMessage(t *testing.T) {
	now = func() time.Time { return time.UnixMilli(1764300009000) }
	group := bytes.Repeat([]byte{7}, 32)
	gid := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{8}, 32))
	dm := &signalpb.DataMessage{
		Timestamp: new(uint64(1764300000001)), Body: new("Tide's at six, @Sam"),
		BodyRanges: []*signalpb.BodyRange{
			{Start: new(uint32(0)), Length: new(uint32(4)), AssociatedValue: &signalpb.BodyRange_Style_{Style: signalpb.BodyRange_BOLD}},
			{Start: new(uint32(15)), Length: new(uint32(4)), AssociatedValue: &signalpb.BodyRange_MentionAciBinary{MentionAciBinary: sam[:]}},
			{Start: new(uint32(1)), Length: new(uint32(1)), AssociatedValue: &signalpb.BodyRange_Style_{Style: signalpb.BodyRange_NONE}},
		},
		Attachments: []*signalpb.AttachmentPointer{{
			AttachmentIdentifier: &signalpb.AttachmentPointer_CdnKey{CdnKey: "abc"}, CdnNumber: new(uint32(3)),
			ContentType: new("audio/aac"), Key: bytes.Repeat([]byte{1}, 64), Digest: bytes.Repeat([]byte{2}, 32), Size: new(uint32(99)),
			Flags: new(uint32(signalpb.AttachmentPointer_VOICE_MESSAGE)), UploadTimestamp: new(uint64(5)), FileName: new("memo.aac"),
		}, {AttachmentIdentifier: &signalpb.AttachmentPointer_CdnId{CdnId: 42}}},
		Quote: &signalpb.DataMessage_Quote{
			Id: new(uint64(1764200000000)), AuthorAci: new(strings.ToUpper(ada.String())), Text: new("When?"),
			Attachments: []*signalpb.DataMessage_Quote_QuotedAttachment{{ContentType: new("image/jpeg")}},
		},
		Preview:     []*signalpb.Preview{{Url: new("https://tides.example"), Title: new("Tides")}},
		GroupV2:     &signalpb.GroupContextV2{MasterKey: group, Revision: new(uint32(4))},
		ExpireTimer: new(uint32(3600)), ExpireTimerVersion: new(uint32(2)),
	}
	got := convertChat(&events.ChatEvent{Info: events.MessageInfo{
		Sender: sam, ChatID: gid, ServerTimestamp: 1764300000005, GroupRevision: 4,
		ServerGUID: "0a1b2c3d-0000-4000-8000-0000000000f1", ReportingToken: []byte("token"),
	}, Event: dm})
	want := &Message{
		Chat: Chat{GroupID: gid, GroupMasterKey: group}, SenderACI: sam.String(),
		Timestamp: 1764300000001, ServerTimestamp: 1764300000005, ReceivedAt: 1764300009000, GroupRevision: 4,
		ServerGUID: "0a1b2c3d-0000-4000-8000-0000000000f1", ReportingToken: []byte("token"),
		Body:   "Tide's at six, @Sam",
		Ranges: []Range{{Start: 0, Length: 4, Style: "bold"}, {Start: 15, Length: 4, MentionACI: sam.String()}},
		Attachments: []Attachment{
			{ContentType: "audio/aac", FileName: "memo.aac", Size: 99, Voice: true, CDNKey: "abc", CDNNumber: 3,
				Key: bytes.Repeat([]byte{1}, 64), Digest: bytes.Repeat([]byte{2}, 32), UploadTimestamp: 5},
			{CDNKey: "42"},
		},
		Quote: &Quote{Target: Target{AuthorACI: ada.String(), Sent: 1764200000000}, Text: "When?",
			Attachments: []QuotedAttachment{{ContentType: "image/jpeg"}}},
		Previews:    []Preview{{URL: "https://tides.example", Title: "Tides"}},
		ExpireTimer: 3600, ExpireTimerVersion: 2,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}

	// An edit: the content of its data message, aimed at the original.
	edit := convertChat(&events.ChatEvent{Info: events.MessageInfo{Sender: sam, ChatID: sam.String()}, Event: &signalpb.EditMessage{
		TargetSentTimestamp: new(uint64(11)), DataMessage: &signalpb.DataMessage{Timestamp: new(uint64(22)), Body: new("at seven")},
	}})
	if edit.EditTarget != 11 || edit.Timestamp != 22 || edit.Body != "at seven" || edit.Chat.ACI != sam.String() || edit.Chat.IsGroup() {
		t.Errorf("edit: %+v", edit)
	}
	if convertChat(&events.ChatEvent{Event: &signalpb.TypingMessage{}}) != nil {
		t.Error("a typing message became an event")
	}
}

func TestConvertKinds(t *testing.T) {
	conv := func(dm *signalpb.DataMessage) *Message { return convertData(dm) }
	if m := conv(&signalpb.DataMessage{Reaction: &signalpb.DataMessage_Reaction{
		Emoji: new("🌊"), Remove: new(true), TargetAuthorAciBinary: ada[:], TargetSentTimestamp: new(uint64(7)),
	}}); m.Reaction == nil || *m.Reaction != (Reaction{Emoji: "🌊", Remove: true, Target: Target{AuthorACI: ada.String(), Sent: 7}}) {
		t.Errorf("reaction: %+v", m.Reaction)
	}
	if m := conv(&signalpb.DataMessage{Delete: &signalpb.DataMessage_Delete{TargetSentTimestamp: new(uint64(9))}}); m.DeleteTarget != 9 {
		t.Errorf("delete: %+v", m)
	}
	if m := conv(&signalpb.DataMessage{AdminDelete: &signalpb.DataMessage_AdminDelete{TargetAuthorAciBinary: sam[:], TargetSentTimestamp: new(uint64(9))}}); m.AdminDelete == nil || *m.AdminDelete != (Target{sam.String(), 9}) {
		t.Errorf("admin delete: %+v", m.AdminDelete)
	}
	if m := conv(&signalpb.DataMessage{Sticker: &signalpb.DataMessage_Sticker{
		PackId: []byte{1}, PackKey: []byte{2}, StickerId: new(uint32(3)), Emoji: new("🐙"), Data: &signalpb.AttachmentPointer{ContentType: new("image/webp")},
	}}); m.Sticker == nil || m.Sticker.ID != 3 || m.Sticker.Emoji != "🐙" || m.Sticker.Data.ContentType != "image/webp" {
		t.Errorf("sticker: %+v", m.Sticker)
	}
	card := conv(&signalpb.DataMessage{Contact: []*signalpb.DataMessage_Contact{{
		Name:         &signalpb.DataMessage_Contact_Name{GivenName: new("Noor"), FamilyName: new("Haddad")},
		Number:       []*signalpb.DataMessage_Contact_Phone{{Value: new("+15550101"), Type: signalpb.DataMessage_Contact_Phone_MOBILE.Enum()}},
		Email:        []*signalpb.DataMessage_Contact_Email{{Value: new("noor@example.org"), Type: signalpb.DataMessage_Contact_Email_CUSTOM.Enum(), Label: new("boat")}},
		Address:      []*signalpb.DataMessage_Contact_PostalAddress{{City: new("Port Town"), Type: signalpb.DataMessage_Contact_PostalAddress_HOME.Enum()}},
		Organization: new("Harbour"),
	}}}).Contacts
	if len(card) != 1 || card[0].Given != "Noor" || card[0].Phones[0] != (ContactValue{Value: "+15550101", Type: "mobile"}) ||
		card[0].Emails[0] != (ContactValue{Value: "noor@example.org", Label: "boat", Type: "custom"}) || card[0].Addresses[0].City != "Port Town" || card[0].Addresses[0].Type != "home" {
		t.Errorf("contact card: %+v", card)
	}
	flags := conv(&signalpb.DataMessage{
		Flags: new(uint32(signalpb.DataMessage_EXPIRATION_TIMER_UPDATE)), ExpireTimer: new(uint32(60)), IsViewOnce: new(true),
		StoryContext: &signalpb.DataMessage_StoryContext{}, RequiredProtocolVersion: new(uint32(signalpb.DataMessage_CURRENT) + 1),
		Payment:   &signalpb.DataMessage_Payment{Item: &signalpb.DataMessage_Payment_Notification_{Notification: &signalpb.DataMessage_Payment_Notification{Note: new("ferry")}}},
		GiftBadge: &signalpb.DataMessage_GiftBadge{ReceiptCredentialPresentation: []byte{5}},
	})
	if !flags.TimerChange || flags.ExpireTimer != 60 || !flags.ViewOnce || !flags.StoryReply || !flags.Unsupported || !flags.Payment || flags.PaymentNote != "ferry" || len(flags.GiftBadge) != 1 {
		t.Errorf("flags: %+v", flags)
	}
	poll := conv(&signalpb.DataMessage{PollCreate: &signalpb.DataMessage_PollCreate{Question: new("Which day?"), Options: []string{"Sat", "Sun"}, AllowMultiple: new(true)}})
	vote := conv(&signalpb.DataMessage{PollVote: &signalpb.DataMessage_PollVote{TargetAuthorAciBinary: ada[:], TargetSentTimestamp: new(uint64(3)), OptionIndexes: []uint32{1}, VoteCount: new(uint32(1))}})
	end := conv(&signalpb.DataMessage{PollTerminate: &signalpb.DataMessage_PollTerminate{TargetSentTimestamp: new(uint64(3))}})
	if poll.Poll == nil || len(poll.Poll.Options) != 2 || !poll.Poll.AllowMultiple || vote.PollVote == nil || vote.PollVote.Target.Sent != 3 || vote.PollVote.Options[0] != 1 || end.PollEnd != 3 {
		t.Errorf("polls: %+v %+v %+v", poll.Poll, vote.PollVote, end.PollEnd)
	}
}

func TestConvertOtherEvents(t *testing.T) {
	read := convertRead(&events.ReadSelf{Timestamp: 5, Messages: []*signalpb.SyncMessage_Read{
		{SenderAci: new(sam.String()), Timestamp: new(uint64(1))}, {SenderAciBinary: ada[:], Timestamp: new(uint64(2))},
	}})
	if !reflect.DeepEqual(read, &Read{Messages: []Target{{sam.String(), 1}, {ada.String(), 2}}}) {
		t.Errorf("read: %+v", read)
	}
	gid := bytes.Repeat([]byte{8}, 32)
	person := &signalpb.ConversationIdentifier{Identifier: &signalpb.ConversationIdentifier_ThreadServiceId{ThreadServiceId: sam.String()}}
	group := &signalpb.ConversationIdentifier{Identifier: &signalpb.ConversationIdentifier_ThreadGroupId{ThreadGroupId: gid}}
	del := convertDeleteForMe(&events.DeleteForMe{SyncMessage_DeleteForMe: &signalpb.SyncMessage_DeleteForMe{
		MessageDeletes: []*signalpb.SyncMessage_DeleteForMe_MessageDeletes{{Conversation: person, Messages: []*signalpb.AddressableMessage{
			{Author: &signalpb.AddressableMessage_AuthorServiceIdBinary{AuthorServiceIdBinary: sam[:]}, SentTimestamp: new(uint64(4))},
			{Author: &signalpb.AddressableMessage_AuthorE164{AuthorE164: "+15550101"}, SentTimestamp: new(uint64(5))},
		}}},
		ConversationDeletes: []*signalpb.SyncMessage_DeleteForMe_ConversationDelete{
			{Conversation: group, IsFullDelete: new(true), MostRecentMessages: []*signalpb.AddressableMessage{{SentTimestamp: new(uint64(7))}, {SentTimestamp: new(uint64(9))}},
				MostRecentNonExpiringMessages: []*signalpb.AddressableMessage{{SentTimestamp: new(uint64(8))}}},
			{Conversation: person}, // a device that named none of its messages
		},
		LocalOnlyConversationDeletes: []*signalpb.SyncMessage_DeleteForMe_LocalOnlyConversationDelete{{Conversation: person}},
	}, Timestamp: 20})
	wantGroup := Chat{GroupID: base64.StdEncoding.EncodeToString(gid)}
	if len(del.Messages) != 1 || del.Messages[0].Chat.ACI != sam.String() || del.Messages[0].Target != (Target{sam.String(), 4}) ||
		!reflect.DeepEqual(del.Conversations, []ConversationDelete{{Chat: wantGroup, UpTo: 9, Full: true}, {Chat: Chat{ACI: sam.String()}, UpTo: 20}, {Chat: Chat{ACI: sam.String()}, UpTo: 20, Full: true}}) {
		t.Errorf("delete for me: %+v", del)
	}
	no := false
	p := convertPerson(&types.Recipient{ACI: sam, E164: "+15550102", ContactName: "Sam Okafor", Nickname: "Skipper",
		Profile: types.Profile{Name: "Samuel Okafor", Key: libsignalgo.ProfileKey{1}}, Blocked: true, Whitelisted: &no})
	if p.ACI != sam.String() || p.PNI != "" || p.Number != "+15550102" || p.ProfileGiven != "Samuel" || p.ProfileFamily != "Okafor" ||
		p.ContactGiven != "Sam" || p.Nickname != "Skipper" || len(p.ProfileKey) != 32 || !p.Blocked || p.Accepted {
		t.Errorf("person: %+v", p)
	}
	if q := convertPerson(&types.Recipient{ACI: sam}); !q.Accepted || q.ProfileKey != nil {
		t.Errorf("a person nothing is known of: %+v", q)
	}
	title, timer := "Crew", uint32(60)
	gc := convertGroupChange(&signalmeow.GroupChange{
		SourceServiceID: libsignalgo.NewACIServiceID(ada), Revision: 5, ModifyTitle: &title, ModifyDisappearingMessagesDuration: &timer,
		AddMembers: []*signalmeow.AddMember{{GroupMember: signalmeow.GroupMember{ACI: sam}}}, DeleteMembers: []*uuid.UUID{&ada},
	})
	if gc.UpdaterACI != ada.String() || *gc.Title != "Crew" || *gc.Timer != 60 || gc.Added[0] != sam.String() || gc.Removed[0] != ada.String() || gc.Other {
		t.Errorf("group change: %+v", gc)
	}
	if gc := convertGroupChange(&signalmeow.GroupChange{ModifyMemberRoles: []*signalmeow.RoleMember{{ACI: sam}}}); !gc.Other {
		t.Error("a role change is not told as something else")
	}
	// An invitation names who was invited, by ACI or by PNI.
	pni := uuid.MustParse("0a1b2c3d-0000-4000-8000-0000000000aa")
	inv := convertGroupChange(&signalmeow.GroupChange{AddPendingMembers: []*signalmeow.PendingMember{
		{ServiceID: libsignalgo.NewACIServiceID(sam)}, {ServiceID: libsignalgo.NewPNIServiceID(pni)},
	}})
	if !inv.Other || !slices.Equal(inv.Invited, []string{sam.String(), "PNI:" + pni.String()}) {
		t.Errorf("an invitation: %+v", inv)
	}
	g := convertGroup(&signalmeow.Group{
		GroupIdentifier: types.GroupIdentifier(wantGroup.GroupID), GroupMasterKey: types.SerializedGroupMasterKey(base64.StdEncoding.EncodeToString(gid)),
		Title: "Crew", Revision: 5, DisappearingMessagesDuration: 60,
		AccessControl:  &signalmeow.GroupAccessControl{Members: signalmeow.AccessControl_ADMINISTRATOR, Attributes: signalmeow.AccessControl_MEMBER},
		Members:        []*signalmeow.GroupMember{{ACI: ada, Role: signalmeow.GroupMember_ADMINISTRATOR, JoinedAtRevision: 0}, {ACI: sam, JoinedAtRevision: 2}},
		PendingMembers: []*signalmeow.PendingMember{{ServiceID: libsignalgo.NewPNIServiceID(sam), AddedByUserID: ada, Timestamp: 3}},
	})
	if g.ID != wantGroup.GroupID || !bytes.Equal(g.MasterKey, gid) || g.Timer != 60 || g.AccessMembers != "administrator" || g.AccessAttributes != "member" ||
		len(g.Members) != 2 || !g.Members[0].Admin || g.Members[1].JoinedAt != 2 || g.Pending[0].ServiceID != "PNI:"+sam.String() || g.Pending[0].AddedByACI != ada.String() {
		t.Errorf("group: %+v", g)
	}
}

// archive builds a transfer archive as a phone does.
func archive(t *testing.T, aesKey, hmacKey [32]byte, info *backuppb.BackupInfo, frames [][]byte, padding []byte) []byte {
	t.Helper()
	var plain bytes.Buffer
	zw := gzip.NewWriter(&plain)
	infoBytes, _ := proto.Marshal(info)
	zw.Write(protowire.AppendBytes(nil, infoBytes))
	for _, f := range frames {
		zw.Write(protowire.AppendBytes(nil, f))
	}
	zw.Close()
	plain.Write(padding)
	pad := aes.BlockSize - plain.Len()%aes.BlockSize
	plain.Write(bytes.Repeat([]byte{byte(pad)}, pad))
	iv := make([]byte, ivLen)
	rand.Read(iv)
	block, _ := aes.NewCipher(aesKey[:])
	enc := plain.Bytes()
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(enc, enc)
	out := append(iv, enc...)
	mac := hmac.New(sha256.New, hmacKey[:])
	mac.Write(out)
	return mac.Sum(out)
}

func TestTransferArchive(t *testing.T) {
	key := libsignalgo.GenerateRandomBackupKey()
	aesKey, hmacKey, err := transferKeys(key, libsignalgo.NewACIServiceID(ada))
	if err != nil {
		t.Fatal(err)
	}
	media := bytes.Repeat([]byte{9}, 32)
	info := &backuppb.BackupInfo{Version: 1, BackupTimeMs: 1764300000000, MediaRootBackupKey: media}
	var frames [][]byte
	for i := 0; i < 3000; i++ { // enough to span many cipher blocks and read buffers
		f, _ := proto.Marshal(&backuppb.Frame{Item: &backuppb.Frame_Recipient{Recipient: &backuppb.Recipient{Id: uint64(i + 1)}}})
		frames = append(frames, f)
	}
	write := func(data []byte) *os.File {
		f, err := os.Create(filepath.Join(t.TempDir(), "archive"))
		if err != nil {
			t.Fatal(err)
		}
		f.Write(data)
		t.Cleanup(func() { f.Close() })
		return f
	}
	read := func(data []byte, mediaKey []byte) (got [][]byte, gotInfo []byte, err error) {
		err = readArchive(write(data), aesKey, hmacKey, mediaKey, func(info []byte, next func() ([]byte, error)) error {
			gotInfo = info
			for {
				f, err := next()
				if errors.Is(err, io.EOF) {
					return nil
				}
				if err != nil {
					return err
				}
				got = append(got, f)
			}
		})
		return
	}
	good := archive(t, aesKey, hmacKey, info, frames, make([]byte, 1000))
	got, gotInfo, err := read(good, media)
	if err != nil || !reflect.DeepEqual(got, frames) {
		t.Fatalf("read back %d frames of %d: %v", len(got), len(frames), err)
	}
	if want, _ := proto.Marshal(info); !bytes.Equal(gotInfo, want) {
		t.Error("the BackupInfo did not come through as it was")
	}
	// Damaged anywhere: refused before a single frame is handed out.
	bad := bytes.Clone(good)
	bad[len(bad)/2] ^= 1
	if got, _, err := read(bad, media); err == nil || len(got) != 0 || !strings.Contains(err.Error(), "integrity") {
		t.Errorf("a damaged archive: %d frames, %v", len(got), err)
	}
	if _, _, err := read(good[:len(good)-48], media); err == nil {
		t.Error("a cut-off archive was read")
	}
	if _, _, err := read(good[:10], media); err == nil {
		t.Error("a stub of an archive was read")
	}
	if got, _, err := read(good, bytes.Repeat([]byte{1}, 32)); err == nil || len(got) != 0 || !strings.Contains(err.Error(), "another account") {
		t.Errorf("another account's archive: %v", err)
	}
	if _, _, err := read(archive(t, aesKey, hmacKey, info, frames, []byte{0, 0, 1, 0}), media); err == nil || !strings.Contains(err.Error(), "after its end") {
		t.Errorf("data after the end: %v", err)
	}
	info.Version = 2
	if _, _, err := read(archive(t, aesKey, hmacKey, info, frames, nil), media); err == nil || !strings.Contains(err.Error(), "version 2") {
		t.Errorf("a newer archive version: %v", err)
	}
	other, _, _ := transferKeys(libsignalgo.GenerateRandomBackupKey(), libsignalgo.NewACIServiceID(ada))
	if err := readArchive(write(good), other, hmacKey, media, func([]byte, func() ([]byte, error)) error { return nil }); err == nil {
		t.Error("an archive decrypted with the wrong key was read")
	}
	// What is wrong with the archive is told apart from what failed while
	// its frames were saved: only the first is the same at every try.
	if _, _, err := read(bad, media); !errors.Is(err, ErrBadArchive) {
		t.Errorf("a damaged archive is not a bad one: %v", err)
	}
	disk := &os.PathError{Op: "write", Path: "main.jsonl", Err: syscall.ENOSPC}
	err = readArchive(write(good), aesKey, hmacKey, media, func([]byte, func() ([]byte, error)) error { return disk })
	if !errors.Is(err, syscall.ENOSPC) || errors.Is(err, ErrBadArchive) {
		t.Errorf("a full disk while saving a good archive: %v", err)
	}
}

// device stores a made-up linked device, as linking would.
func device(t *testing.T, c *Client, transfer bool) {
	t.Helper()
	pair, err := libsignalgo.GenerateIdentityKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	d := &store.DeviceData{
		ACIIdentityKeyPair: pair, ACIRegistrationID: 1234, ACI: ada, DeviceID: 2,
		Number: "+15550100", Password: "not-a-real-password", MediaRootBackupKey: libsignalgo.GenerateRandomBackupKey(),
	}
	if transfer {
		d.EphemeralBackupKey = libsignalgo.GenerateRandomBackupKey()
	}
	if err := c.container.PutDevice(context.Background(), d); err != nil {
		t.Fatal(err)
	}
}

func TestStoreAndSelf(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "+15550100")
	c, err := Open(Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := c.Self(); ok {
		t.Error("an empty store is linked")
	}
	if _, ok := Linked(dir); ok {
		t.Error("an empty folder is linked")
	}
	if err := c.Run(context.Background(), nil); !errors.Is(err, ErrLoggedOut) {
		t.Errorf("Run without a device: %v", err)
	}
	if c.IsConnected() || c.TransferPending() {
		t.Error("an empty store is connected, or waits for history")
	}
	if _, err := c.Send(context.Background(), Chat{ACI: sam.String()}, Outgoing{Text: "x"}); !errors.Is(err, ErrNotConnected) {
		t.Errorf("Send unconnected: %v", err)
	}
	if err := c.Transfer(context.Background(), nil); !errors.Is(err, ErrNoTransfer) {
		t.Errorf("Transfer with nothing pending: %v", err)
	}
	for path, want := range map[string]os.FileMode{dir: 0o700, filepath.Join(dir, sessionFile): 0o600} {
		if st, err := os.Stat(path); err != nil || st.Mode().Perm() != want {
			t.Errorf("%s: %v, %v", path, st.Mode().Perm(), err)
		}
	}
	device(t, c, true)
	c.Close()

	c, err = Open(Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	self, ok := c.Self()
	if !ok || self.ACI != ada.String() || self.Number != "+15550100" || self.DeviceID != 2 || len(self.MediaRootBackupKey) != 32 {
		t.Errorf("self: %+v %v", self, ok)
	}
	if !c.TransferPending() {
		t.Error("the pending history transfer was not kept")
	}
	if err := c.writePeek(); err != nil {
		t.Fatal(err)
	}
	peeked, ok := Linked(dir)
	if !ok || peeked.ACI != ada.String() || peeked.Number != "+15550100" || peeked.ProfileKey != nil || peeked.MediaRootBackupKey != nil {
		t.Errorf("peek: %+v %v", peeked, ok)
	}
	if raw, _ := os.ReadFile(filepath.Join(dir, selfFile)); strings.Contains(string(raw), "password") || strings.Contains(strings.ToLower(string(raw)), "key") {
		t.Errorf("self.json holds more than who: %s", raw)
	}
	if p, err := c.Contact(context.Background(), sam.String()); err != nil || p.ACI != sam.String() {
		t.Errorf("an unknown contact, offline: %+v %v", p, err)
	}
}

// One refusal is not believed: Signal has to refuse the device on several
// connections in a row before Run reports it unlinked, and even then
// nothing of the session is deleted.
func TestUnlinkedIsOnlyConcludedFromRepeatedAnswers(t *testing.T) {
	defer func(c func(context.Context, *signalmeow.Client) (chan signalmeow.SignalConnectionStatus, func(), error), n int, d time.Duration) {
		connect, unlinkedAnswers, unlinkedPause = c, n, d
	}(connect, unlinkedAnswers, unlinkedPause)
	unlinkedPause = time.Millisecond
	dir := filepath.Join(t.TempDir(), "+15550100")
	c, err := Open(Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	device(t, c, false)
	c.Close()
	if c, err = Open(Options{Dir: dir}); err != nil {
		t.Fatal(err)
	}
	if _, ok := Linked(dir); !ok {
		t.Fatal("opening a store with a device in it did not record who it is linked as")
	}
	// The answers of each connection, in turn.
	script := [][]signalmeow.SignalConnectionStatus{
		{{Event: signalmeow.SignalConnectionEventLoggedOut}},
		{{Event: signalmeow.SignalConnectionEventConnected}, {Event: signalmeow.SignalConnectionEventDisconnected}, {Event: signalmeow.SignalConnectionEventFatalError, Err: io.EOF}},
	}
	connections := 0
	connect = func(context.Context, *signalmeow.Client) (chan signalmeow.SignalConnectionStatus, func(), error) {
		answers := []signalmeow.SignalConnectionStatus{{Event: signalmeow.SignalConnectionEventLoggedOut}}
		if connections < len(script) {
			answers = script[connections]
		}
		connections++
		ch := make(chan signalmeow.SignalConnectionStatus, len(answers))
		for _, a := range answers {
			ch <- a
		}
		return ch, func() {}, nil
	}
	var seen []ConnState
	handle := func(ev Event) error {
		if cn, ok := ev.(*Connection); ok {
			seen = append(seen, cn.State)
		}
		return nil
	}
	// A refusal, then a connection that works and later breaks: not unlinked.
	if err := c.Run(context.Background(), handle); err == nil || errors.Is(err, ErrLoggedOut) || connections != 2 {
		t.Fatalf("one refusal was believed: %v after %d connections", err, connections)
	}
	if len(seen) != 2 || seen[0] != Connected || seen[1] != Disconnected {
		t.Errorf("connection events: %v", seen)
	}
	// Refused three times running: unlinked.
	if err := c.Run(context.Background(), handle); !errors.Is(err, ErrLoggedOut) || connections != 5 {
		t.Fatalf("three refusals: %v after %d connections", err, connections)
	}
	// And still nothing was thrown away: the keys, the password, the record.
	if self, ok := c.Self(); !ok || self.ACI != ada.String() {
		t.Error("the session was wiped on Signal's say-so")
	}
	if _, ok := Linked(dir); !ok {
		t.Error("the folder no longer says who it is linked as")
	}
}

func TestVerdictAndLinkErrors(t *testing.T) {
	for _, c := range []struct {
		st   signalmeow.SignalConnectionStatus
		want error
		stop bool
	}{
		{signalmeow.SignalConnectionStatus{Event: signalmeow.SignalConnectionEventConnected}, nil, false},
		{signalmeow.SignalConnectionStatus{Event: signalmeow.SignalConnectionEventDisconnected, Err: io.ErrUnexpectedEOF}, nil, false},
		{signalmeow.SignalConnectionStatus{Event: signalmeow.SignalConnectionEventLoggedOut}, ErrLoggedOut, true},
		// How a version Signal no longer serves is told: 499 when opening the websocket.
		{signalmeow.SignalConnectionStatus{Event: signalmeow.SignalConnectionEventError,
			Err: fmt.Errorf("unexpected status opening websocket: %w", web.HTTPStatusError{StatusCode: 499})}, ErrOutdated, true},
		{signalmeow.SignalConnectionStatus{Event: signalmeow.SignalConnectionEventError,
			Err: fmt.Errorf("unexpected status opening websocket: %w", web.HTTPStatusError{StatusCode: 400})}, nil, false},
	} {
		if err, stop := verdict(c.st); !errors.Is(err, c.want) || stop != c.stop || (c.want == nil && err != nil) {
			t.Errorf("%v: %v, %v", c.st, err, stop)
		}
	}
	if err, stop := verdict(signalmeow.SignalConnectionStatus{Event: signalmeow.SignalConnectionEventFatalError, Err: io.EOF}); !stop || err == nil || errors.Is(err, ErrOutdated) || errors.Is(err, ErrLoggedOut) {
		t.Errorf("fatal: %v %v", err, stop)
	}
	for code, say := range map[int]string{409: "update sigcli", 411: "as many linked devices", 403: "refused the code", 429: "limiting"} {
		if err := linkError(fmt.Errorf("x: %w", signalmeow.DeviceLinkError{StatusCode: code})); !strings.Contains(err.Error(), say) {
			t.Errorf("%d: %v", code, err)
		}
	}
	if err := linkError(io.EOF); err != io.EOF {
		t.Errorf("another error: %v", err)
	}
}

// Linking shows each code, asks for a new one when a code grows old, and
// ends when the phone has scanned one.
func TestLinkRedrawsTheCode(t *testing.T) {
	defer func(p func(context.Context, store.DeviceStore, string, bool) chan signalmeow.ProvisioningResponse, d time.Duration) {
		provision, qrRefresh = p, d
	}(provision, qrRefresh)
	qrRefresh = 30 * time.Millisecond
	dir := filepath.Join(t.TempDir(), "pending")
	c, err := Open(Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	calls := 0
	provision = func(ctx context.Context, ds store.DeviceStore, name string, allowBackup bool) chan signalmeow.ProvisioningResponse {
		calls++
		if name != "sigcli (Omarchy test)" || !allowBackup {
			t.Errorf("provisioning as %q, history offered: %v", name, allowBackup)
		}
		ch := make(chan signalmeow.ProvisioningResponse, 4)
		ch <- signalmeow.ProvisioningResponse{State: signalmeow.StateProvisioningURLReceived, ProvisioningURL: fmt.Sprintf("sgnl://linkdevice?uuid=%d", calls)}
		if calls == 3 { // scanned on the third code
			device(t, c, false)
			ch <- signalmeow.ProvisioningResponse{State: signalmeow.StateProvisioningDataReceived, ProvisioningData: &store.DeviceData{ACI: ada}}
		}
		return ch
	}
	var shown []string
	self, err := c.Link(context.Background(), LinkOptions{DeviceName: "sigcli (Omarchy test)", ShowQR: func(u string) { shown = append(shown, u) }})
	if err != nil || self.ACI != ada.String() || self.Number != "+15550100" {
		t.Fatalf("link: %+v %v", self, err)
	}
	if len(shown) != 3 || shown[2] != "sgnl://linkdevice?uuid=3" {
		t.Errorf("codes shown: %v", shown)
	}
	if _, ok := Linked(dir); !ok {
		t.Error("the folder does not say linked")
	}
	// A refusal is said in words.
	provision = func(context.Context, store.DeviceStore, string, bool) chan signalmeow.ProvisioningResponse {
		ch := make(chan signalmeow.ProvisioningResponse, 1)
		ch <- signalmeow.ProvisioningResponse{State: signalmeow.StateProvisioningError, Err: signalmeow.DeviceLinkError{StatusCode: 411}}
		return ch
	}
	if _, err := c.Link(context.Background(), LinkOptions{}); err == nil || !strings.Contains(err.Error(), "as many linked devices") {
		t.Errorf("device limit: %v", err)
	}
}

func TestDownloadPassesThePointer(t *testing.T) {
	defer func(d func(context.Context, uint64, string, uint32, []byte, []byte, bool, uint32, *os.File) ([]byte, error)) {
		download = d
	}(download)
	c := &Client{}
	var gotKey string
	var gotDigest []byte
	var gotPlain bool
	download = func(_ context.Context, id uint64, key string, cdn uint32, _, digest []byte, plain bool, size uint32, into *os.File) ([]byte, error) {
		gotKey, gotDigest, gotPlain = fmt.Sprintf("%d %s %d %d", id, key, cdn, size), digest, plain
		if key == "gone" {
			return nil, signalmeow.ErrAttachmentNotFound
		}
		return nil, nil
	}
	if err := c.Download(context.Background(), Attachment{CDNKey: "k", CDNNumber: 3, Size: 9, Digest: []byte{1}, PlaintextHash: []byte{2}}, nil); err != nil || gotKey != "0 k 3 9" || gotPlain || gotDigest[0] != 1 {
		t.Errorf("with a digest: %v %s %v %v", err, gotKey, gotPlain, gotDigest)
	}
	// A history frame names its file by the hash of its content only.
	if err := c.Download(context.Background(), Attachment{CDNKey: "k", PlaintextHash: []byte{2}}, nil); err != nil || !gotPlain || gotDigest[0] != 2 {
		t.Errorf("with a plaintext hash: %v %v %v", err, gotPlain, gotDigest)
	}
	if err := c.Download(context.Background(), Attachment{CDNKey: "gone"}, nil); !errors.Is(err, ErrGone) {
		t.Errorf("gone: %v", err)
	}
}

// On one answer (422 to a key upload) signalmeow clears the device's
// password by itself. sigcli puts it back, so that the link is not gone on
// a single answer.
func TestThePasswordSignalmeowClearsIsPutBack(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "+15550100")
	c, err := Open(Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	device(t, c, false)
	c.Close()
	if c, err = Open(Options{Dir: dir}); err != nil {
		t.Fatal(err)
	}
	password := c.dev.Password
	if err := c.dev.ClearPassword(context.Background()); err != nil { // what signalmeow does
		t.Fatal(err)
	}
	if _, ok := c.Self(); ok {
		t.Fatal("the device still counts as linked without a password")
	}
	c.keepPassword(context.Background(), password)
	c.Close()
	if c, err = Open(Options{Dir: dir}); err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, ok := c.Self(); !ok || c.dev.Password != password {
		t.Error("the password was not put back in the store")
	}
	// A password that is there is left alone, and none is invented.
	c.keepPassword(context.Background(), "another")
	if c.dev.Password != password {
		t.Error("a password that was there was replaced")
	}
	// Asking for a group without a connection is not an answer about it.
	if _, err := c.FreshGroup(context.Background(), Chat{GroupID: "x"}); !errors.Is(err, ErrUnreachable) {
		t.Errorf("FreshGroup unconnected: %v", err)
	}
}

// A connection that held for a while was a working link: refusals before
// it are forgotten, and it takes three in a row again.
func TestAGoodConnectionResetsTheRefusals(t *testing.T) {
	defer func(c func(context.Context, *signalmeow.Client) (chan signalmeow.SignalConnectionStatus, func(), error), d, g time.Duration) {
		connect, unlinkedPause, goodConnection = c, d, g
	}(connect, unlinkedPause, goodConnection)
	unlinkedPause, goodConnection = time.Millisecond, 40*time.Millisecond
	dir := filepath.Join(t.TempDir(), "+15550100")
	c, err := Open(Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	device(t, c, false)
	c.Close()
	if c, err = Open(Options{Dir: dir}); err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	connections := 0
	connect = func(context.Context, *signalmeow.Client) (chan signalmeow.SignalConnectionStatus, func(), error) {
		connections++
		ch := make(chan signalmeow.SignalConnectionStatus, 2)
		if connections == 3 { // the third holds for a while before it is refused
			ch <- signalmeow.SignalConnectionStatus{Event: signalmeow.SignalConnectionEventConnected}
			go func() {
				time.Sleep(60 * time.Millisecond)
				ch <- signalmeow.SignalConnectionStatus{Event: signalmeow.SignalConnectionEventLoggedOut}
			}()
			return ch, func() {}, nil
		}
		ch <- signalmeow.SignalConnectionStatus{Event: signalmeow.SignalConnectionEventLoggedOut}
		return ch, func() {}, nil
	}
	if err := c.Run(context.Background(), func(Event) error { return nil }); !errors.Is(err, ErrLoggedOut) || connections != 5 {
		t.Errorf("%v after %d connections: two refusals, a good connection, then three were needed again", err, connections)
	}
}

// When signalmeow has cleared the device's keys (its answer to a rejected
// key upload), the device could still connect but would decrypt nothing:
// it is halted for good, across restarts, and never connected like that.
func TestClearedKeysHaltTheDeviceForGood(t *testing.T) {
	defer func(c func(context.Context, *signalmeow.Client) (chan signalmeow.SignalConnectionStatus, func(), error)) {
		connect = c
	}(connect)
	connections := 0
	connect = func(context.Context, *signalmeow.Client) (chan signalmeow.SignalConnectionStatus, func(), error) {
		connections++
		return make(chan signalmeow.SignalConnectionStatus), func() {}, nil
	}
	dir := filepath.Join(t.TempDir(), "+15550100")
	c, err := Open(Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	device(t, c, false)
	c.Close()
	if c, err = Open(Options{Dir: dir}); err != nil {
		t.Fatal(err)
	}
	password := c.dev.Password
	// An ordinary refusal: the keys are as they were.
	if err := c.refused(context.Background(), password); !errors.Is(err, ErrLoggedOut) {
		t.Fatalf("a refusal with the keys intact: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, keysClearedFile)); err == nil {
		t.Fatal("marked as cleared without cause")
	}
	// signalmeow's 422 path: keys and sessions deleted, password emptied.
	if err := c.dev.ClearDeviceKeys(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := c.dev.ClearPassword(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := c.refused(context.Background(), password); !errors.Is(err, ErrKeysCleared) {
		t.Fatalf("after the keys were cleared: %v", err)
	}
	c.Close()
	// After a restart: still halted, without a single connection made, and
	// with the password there for `logout` to remove the device with.
	if c, err = Open(Options{Dir: dir}); err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Run(context.Background(), func(Event) error { return nil }); !errors.Is(err, ErrKeysCleared) || connections != 0 {
		t.Errorf("Run after a restart: %v, %d connections", err, connections)
	}
	if _, ok := c.Self(); !ok || c.dev.Password != password {
		t.Error("the password was not kept for logout")
	}
}

// When signalmeow clears the keys it stops the connection first and says
// "logged out" after: whichever of the two is seen, or neither, the device
// is found cleared by its state, marked, and halted.
func TestClearedKeysAreFoundWhateverSignalComesFirst(t *testing.T) {
	defer func(c func(context.Context, *signalmeow.Client) (chan signalmeow.SignalConnectionStatus, func(), error)) {
		connect = c
	}(connect)
	for _, order := range []string{"closed first", "event first", "closed, no event", "status says logged out", "context ended"} {
		dir := filepath.Join(t.TempDir(), "+15550100")
		c, err := Open(Options{Dir: dir})
		if err != nil {
			t.Fatal(err)
		}
		device(t, c, false)
		c.Close()
		if c, err = Open(Options{Dir: dir}); err != nil {
			t.Fatal(err)
		}
		password := c.dev.Password
		ctx, cancel := context.WithCancel(context.Background())
		connect = func(_ context.Context, cli *signalmeow.Client) (chan signalmeow.SignalConnectionStatus, func(), error) {
			ch := make(chan signalmeow.SignalConnectionStatus, 1)
			// What signalmeow's key check does on a 422, in its order.
			_ = c.dev.ClearDeviceKeys(context.Background())
			_ = c.dev.ClearPassword(context.Background())
			switch order {
			case "closed first":
				close(ch)
				go func() { time.Sleep(20 * time.Millisecond); cli.EventHandler(&events.LoggedOut{}) }() // as signalmeow: after
			case "event first":
				go func() { time.Sleep(20 * time.Millisecond); close(ch) }()
				cli.EventHandler(&events.LoggedOut{})
			case "closed, no event":
				close(ch)
			case "status says logged out":
				ch <- signalmeow.SignalConnectionStatus{Event: signalmeow.SignalConnectionEventLoggedOut}
			case "context ended":
				cancel()
			}
			return ch, func() {}, nil
		}
		if err := c.runOnce(ctx, func(Event) error { return nil }); !errors.Is(err, ErrKeysCleared) {
			t.Errorf("%s: %v", order, err)
		}
		cancel()
		if _, err := os.Stat(filepath.Join(dir, keysClearedFile)); err != nil {
			t.Errorf("%s: not marked", order)
		}
		if c.dev.Password != password {
			t.Errorf("%s: the password was not kept for logout", order)
		}
		if err := c.Run(context.Background(), func(Event) error { return nil }); !errors.Is(err, ErrKeysCleared) {
			t.Errorf("%s: Run afterwards: %v", order, err)
		}
		c.Close()
	}
}

// Who is a stranger to the account is what Signal's records say, and
// nothing is concluded from records that were never read.
func TestStrangerIsWhatSignalsRecordsSay(t *testing.T) {
	yes, no := true, false
	for _, c := range []struct {
		accepted    *bool
		recordsRead bool
		want        bool
	}{
		{&yes, true, false}, {&yes, false, false}, // accepted
		{&no, true, true}, {&no, false, true}, // a message request
		{nil, true, true},   // the records were read and hold nothing of them
		{nil, false, false}, // nothing read yet: nothing is known
	} {
		if got := stranger(c.accepted, c.recordsRead); got != c.want {
			t.Errorf("stranger(%v, %v) = %v", c.accepted, c.recordsRead, got)
		}
	}
	// A store that never read the account's records makes nobody a stranger.
	c := &Client{}
	if p := c.person(&types.Recipient{ACI: sam}); p.Stranger || p.ACI != sam.String() {
		t.Errorf("a person nothing is known of, before the records are read: %+v", p)
	}
	if p := c.person(&types.Recipient{ACI: sam, Whitelisted: &no}); !p.Stranger {
		t.Errorf("a message request: %+v", p)
	}
	// A message request accepted on another device arrives as that person,
	// known now; one answered with delete, or spam, as the chat deleted up
	// to then; a block alone is not sigcli's to act on.
	ev := c.convert(context.Background(), &events.MessageRequestResponse{ThreadACI: sam, Type: signalpb.SyncMessage_MessageRequestResponse_ACCEPT})
	if got, ok := ev.(*Contacts); !ok || len(got.People) != 1 || got.People[0].ACI != sam.String() || got.People[0].Stranger {
		t.Errorf("an accepted message request: %+v", ev)
	}
	for _, answer := range []signalpb.SyncMessage_MessageRequestResponse_Type{
		signalpb.SyncMessage_MessageRequestResponse_DELETE, signalpb.SyncMessage_MessageRequestResponse_BLOCK_AND_DELETE,
		signalpb.SyncMessage_MessageRequestResponse_SPAM, signalpb.SyncMessage_MessageRequestResponse_BLOCK_AND_SPAM,
	} {
		ev := c.convert(context.Background(), &events.MessageRequestResponse{Timestamp: 30, ThreadACI: sam, Type: answer})
		if got, ok := ev.(*DeleteForMe); !ok || !reflect.DeepEqual(got.Conversations, []ConversationDelete{{Chat: Chat{ACI: sam.String()}, UpTo: 30, Full: true}}) {
			t.Errorf("a message request answered %s: %+v", answer, ev)
		}
	}
	for _, answer := range []signalpb.SyncMessage_MessageRequestResponse_Type{signalpb.SyncMessage_MessageRequestResponse_BLOCK, signalpb.SyncMessage_MessageRequestResponse_UNKNOWN} {
		if ev := c.convert(context.Background(), &events.MessageRequestResponse{ThreadACI: sam, Type: answer}); ev != nil {
			t.Errorf("a message request answered %s: %+v", answer, ev)
		}
	}
	if ev := c.convert(context.Background(), &events.MessageRequestResponse{Type: signalpb.SyncMessage_MessageRequestResponse_DELETE}); ev != nil {
		t.Errorf("a deleted message request of nobody: %+v", ev)
	}
	// A group's, the same, as the group.
	gid := libsignalgo.GroupIdentifier(bytes.Repeat([]byte{4}, 32))
	ev = c.convert(context.Background(), &events.MessageRequestResponse{GroupID: &gid, Type: signalpb.SyncMessage_MessageRequestResponse_ACCEPT})
	if got, ok := ev.(*GroupAccepted); !ok || got.GroupID != base64.StdEncoding.EncodeToString(gid[:]) {
		t.Errorf("an accepted group: %+v", ev)
	}
	ev = c.convert(context.Background(), &events.MessageRequestResponse{Timestamp: 31, GroupID: &gid, Type: signalpb.SyncMessage_MessageRequestResponse_SPAM})
	if got, ok := ev.(*DeleteForMe); !ok || !reflect.DeepEqual(got.Conversations, []ConversationDelete{{Chat: Chat{GroupID: base64.StdEncoding.EncodeToString(gid[:])}, UpTo: 31, Full: true}}) {
		t.Errorf("a group reported as spam: %+v", ev)
	}
}

// What tells the account's other devices that messages were read, and that
// someone is blocked.
func TestReadAndBlockSyncMessages(t *testing.T) {
	read := readSync(sam, []uint64{4, 7})
	if len(read.Read) != 2 || read.Read[0].GetSenderAci() != sam.String() || !bytes.Equal(read.Read[0].GetSenderAciBinary(), sam[:]) ||
		read.Read[0].GetTimestamp() != 4 || read.Read[1].GetTimestamp() != 7 || read.GetContent() != nil {
		t.Errorf("read sync: %+v", read)
	}
	block := blockSync(sam).GetMessageRequestResponse()
	if block.GetType() != signalpb.SyncMessage_MessageRequestResponse_BLOCK || !bytes.Equal(block.GetThreadAciBinary(), sam[:]) || block.GetGroupId() != nil {
		t.Errorf("block sync: %+v", block)
	}
	// Neither is sent without a connection.
	c := &Client{}
	if err := c.MarkRead(context.Background(), sam.String(), []uint64{4}); !errors.Is(err, ErrNotConnected) {
		t.Errorf("MarkRead without a connection: %v", err)
	}
	if err := c.Block(context.Background(), sam.String()); !errors.Is(err, ErrNotConnected) {
		t.Errorf("Block without a connection: %v", err)
	}
}

// What has the account's other devices delete a chat, and what tells them
// it was reported as spam.
func TestDeleteAndSpamSyncMessages(t *testing.T) {
	gid := bytes.Repeat([]byte{8}, 32)
	group := Chat{GroupID: base64.StdEncoding.EncodeToString(gid)}
	msg, err := conversationDelete(Chat{ACI: sam.String()}, []Target{{sam.String(), 9}, {ada.String(), 7}, {"not an aci", 5}})
	if err != nil {
		t.Fatal(err)
	}
	del := msg.GetDeleteForMe().GetConversationDeletes()
	if len(del) != 1 || !del[0].GetIsFullDelete() || !bytes.Equal(del[0].GetConversation().GetThreadServiceIdBinary(), sam[:]) ||
		len(del[0].GetMostRecentMessages()) != 2 || !bytes.Equal(del[0].GetMostRecentMessages()[1].GetAuthorServiceIdBinary(), ada[:]) ||
		del[0].GetMostRecentMessages()[0].GetSentTimestamp() != 9 || len(msg.GetDeleteForMe().GetMessageDeletes()) != 0 {
		t.Errorf("a chat's delete: %+v", msg)
	}
	msg, err = conversationDelete(group, nil)
	if err != nil || !bytes.Equal(msg.GetDeleteForMe().GetConversationDeletes()[0].GetConversation().GetThreadGroupId(), gid) {
		t.Errorf("a group's delete: %+v %v", msg, err)
	}
	if _, err := conversationDelete(Chat{GroupID: "short"}, nil); err == nil {
		t.Error("a group id that is none")
	}
	person, err := spamSync(Chat{ACI: sam.String()})
	if a := person.GetMessageRequestResponse(); err != nil || a.GetType() != signalpb.SyncMessage_MessageRequestResponse_BLOCK_AND_SPAM || !bytes.Equal(a.GetThreadAciBinary(), sam[:]) || a.GetGroupId() != nil {
		t.Errorf("a person reported: %+v %v", person, err)
	}
	crew, err := spamSync(group)
	if a := crew.GetMessageRequestResponse(); err != nil || a.GetType() != signalpb.SyncMessage_MessageRequestResponse_SPAM || !bytes.Equal(a.GetGroupId(), gid) || a.GetThreadAciBinary() != nil {
		t.Errorf("a group reported: %+v %v", crew, err)
	}
	// The only administrator of a group others are in does not leave it.
	admin := func(aci uuid.UUID, yes bool) GroupMember { return GroupMember{ServiceID: aci.String(), Admin: yes} }
	if err := mayLeave(Group{Members: []GroupMember{admin(ada, true), admin(sam, false)}}, ada.String()); !errors.Is(err, ErrLastAdmin) {
		t.Errorf("the only administrator: %v", err)
	}
	for _, g := range []Group{
		{Members: []GroupMember{admin(ada, true), admin(sam, true)}}, {Members: []GroupMember{admin(ada, true)}}, {Members: []GroupMember{admin(ada, false), admin(sam, true)}},
	} {
		if err := mayLeave(g, ada.String()); err != nil {
			t.Errorf("%+v: %v", g, err)
		}
	}
	// Not one of them without a connection.
	c, ctx := &Client{}, context.Background()
	if _, err := c.LeaveGroup(ctx, group); !errors.Is(err, ErrNotConnected) {
		t.Errorf("LeaveGroup without a connection: %v", err)
	}
	if err := c.DeleteChat(ctx, group, nil); !errors.Is(err, ErrNotConnected) {
		t.Errorf("DeleteChat without a connection: %v", err)
	}
	if err := c.ReportSpam(ctx, sam.String(), sam.String(), nil); !errors.Is(err, ErrNotConnected) {
		t.Errorf("ReportSpam without a connection: %v", err)
	}
	if err := c.Spam(ctx, group); !errors.Is(err, ErrNotConnected) {
		t.Errorf("Spam without a connection: %v", err)
	}
	if !notMember(fmt.Errorf("fetching: %w", signalmeow.AuthorizationFailedError)) || !notMember(signalmeow.NotFoundError) || notMember(errors.New("offline")) {
		t.Error("not a member is not told apart")
	}
}

// A read receipt goes only to someone the account knows: whose message
// request it accepted, or whom its contact list names. A stranger whose
// request was never answered is not told.
func TestWhoIsSentAReadReceipt(t *testing.T) {
	yes, no := true, false
	for _, c := range []struct {
		r           *types.Recipient
		recordsRead bool
		want        bool
	}{
		{&types.Recipient{ACI: sam, Whitelisted: &yes}, true, true},
		{&types.Recipient{ACI: sam, ContactName: "Sam Okafor"}, true, true},
		{&types.Recipient{ACI: sam, Nickname: "Sammy"}, true, true},
		{&types.Recipient{ACI: sam}, true, false},                     // a request never answered
		{&types.Recipient{ACI: sam, Whitelisted: &no}, true, false},   // a request not accepted
		{&types.Recipient{ACI: sam, Whitelisted: &yes}, false, false}, // the settings not read yet
		{&types.Recipient{ACI: sam, Whitelisted: &yes, Blocked: true}, true, false},
		{nil, true, false},
	} {
		if got := sendsReceipt(c.r, c.recordsRead); got != c.want {
			t.Errorf("sendsReceipt(%+v, %v) = %v", c.r, c.recordsRead, got)
		}
	}
}

// React uses the cached group (reactions carry no disappearing timer), while
// Send and Edit strictly ask Signal's servers anew via FreshGroup.
func TestReactUsesCachedGroupWhileSendAndEditAskFresh(t *testing.T) {
	defer func(lg func(*Client, context.Context, Chat, bool) (Group, error), d func(context.Context, *signalmeow.Client, Chat, *signalpb.Content, string, string) error) {
		lookupGroup, deliver = lg, d
	}(lookupGroup, deliver)

	dir := filepath.Join(t.TempDir(), "+15550100")
	c, err := Open(Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	device(t, c, false)
	c.Close()
	if c, err = Open(Options{Dir: dir}); err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.cli = &signalmeow.Client{}
	c.up = true

	masterKey := bytes.Repeat([]byte{7}, 32)
	groupChat := Chat{GroupID: base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{8}, 32)), GroupMasterKey: masterKey}
	var calls []bool
	var timer uint32
	lookupGroup = func(_ *Client, _ context.Context, chat Chat, fresh bool) (Group, error) {
		calls = append(calls, fresh)
		return Group{ID: chat.GroupID, MasterKey: masterKey, Revision: 5, Timer: timer}, nil
	}
	var sentContents []*signalpb.Content
	deliver = func(_ context.Context, _ *signalmeow.Client, _ Chat, content *signalpb.Content, _, _ string) error {
		sentContents = append(sentContents, content)
		return nil
	}

	ctx := context.Background()
	if _, err := c.React(ctx, groupChat, Target{AuthorACI: sam.String(), Sent: 100}, "👍", false); err != nil {
		t.Fatalf("React: %v", err)
	}
	if len(calls) != 1 || calls[0] {
		t.Fatalf("React lookupGroup fresh flags = %v, want [false]", calls)
	}
	if got := sentContents[0].GetDataMessage().GetGroupV2(); got == nil || got.GetRevision() != 5 {
		t.Fatalf("React GroupV2 = %+v, want revision 5", got)
	}

	// Send must still ask Signal fresh and carry the group's disappearing timer.
	timer = 3600
	sent, err := c.Send(ctx, groupChat, Outgoing{Text: "hello"})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if len(calls) != 2 || !calls[1] {
		t.Fatalf("Send lookupGroup fresh flags = %v, want [false true]", calls)
	}
	if sent.ExpireTimer != 3600 || sentContents[1].GetDataMessage().GetExpireTimer() != 3600 {
		t.Fatalf("Send timer = %d / %d, want 3600", sent.ExpireTimer, sentContents[1].GetDataMessage().GetExpireTimer())
	}

	// Edit must still ask Signal fresh and refuse a disappearing group.
	if _, err := c.Edit(ctx, groupChat, 100, Outgoing{Text: "edited"}); !errors.Is(err, ErrDisappearing) {
		t.Fatalf("Edit in disappearing group = %v, want ErrDisappearing", err)
	}
	if len(calls) != 3 || !calls[2] {
		t.Fatalf("Edit lookupGroup fresh flags = %v, want [false true true]", calls)
	}

	// Send with Quote populates DataMessage.Quote (id, authorAci, authorAciBinary, text, attachments).
	timer = 0
	if _, err := c.Send(ctx, Chat{ACI: sam.String()}, Outgoing{
		Text: "See attached",
		Quote: &Quote{
			Target:      Target{AuthorACI: sam.String(), Sent: 1764200000000},
			Text:        "Send the itinerary?",
			Attachments: []QuotedAttachment{{ContentType: "application/pdf", FileName: "itinerary.pdf"}},
		},
	}); err != nil {
		t.Fatalf("Send with quote: %v", err)
	}
	gotQ := sentContents[len(sentContents)-1].GetDataMessage().GetQuote()
	if gotQ == nil || gotQ.GetId() != 1764200000000 || gotQ.GetAuthorAci() != sam.String() || !bytes.Equal(gotQ.GetAuthorAciBinary(), sam[:]) ||
		gotQ.GetText() != "Send the itinerary?" || len(gotQ.GetAttachments()) != 1 ||
		gotQ.GetAttachments()[0].GetFileName() != "itinerary.pdf" || gotQ.GetAttachments()[0].GetContentType() != "application/pdf" {
		t.Fatalf("DataMessage.Quote = %+v", gotQ)
	}
}
