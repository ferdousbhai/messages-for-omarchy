package sigexport

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/backuppb"
)

// TestMirrorNeverLeaksKeyMaterial enforces the absolute security invariant:
// zero cryptographic key material or raw account/recipient JSON lines may
// ever appear anywhere under <accountDir>/chats/.
func TestMirrorNeverLeaksKeyMaterial(t *testing.T) {
	mediaRootKey := bytes.Repeat([]byte{0x11, 0x22, 0x33, 0x44}, 8)
	acctProfileKey := bytes.Repeat([]byte{0x21, 0x32, 0x43, 0x54}, 8)
	contactProfileKey := bytes.Repeat([]byte{0x31, 0x42, 0x53, 0x64}, 8)
	contactIdentityKey := append([]byte{0x05}, bytes.Repeat([]byte{0x41, 0x52, 0x63, 0x74}, 8)...)
	groupMasterKey := bytes.Repeat([]byte{0x51, 0x62, 0x73, 0x84}, 8)
	attachmentKey := bytes.Repeat([]byte{0x61, 0x72, 0x83, 0x94}, 16)
	stickerPackKey := bytes.Repeat([]byte{0x71, 0x82, 0x93, 0xa4}, 8)
	invitePassword := []byte("INVITEPASS123456")
	usernameEntropy := bytes.Repeat([]byte{0x81, 0x92, 0xa3, 0xb4}, 8)
	usernameServerID := bytes.Repeat([]byte{0x91, 0xa2, 0xb3, 0xc4}, 4)
	keyTransparency := []byte("KEYTRANSPARENCYBLOB987654")

	info := &backuppb.BackupInfo{
		Version:            1,
		BackupTimeMs:       t0,
		MediaRootBackupKey: mediaRootKey,
		CurrentAppVersion:  "sigcli test",
	}
	sk := Skeleton(acctProfileKey, "Ada", "Lovelace")
	sk[0].GetAccount().Username = new("ada.01")
	sk[0].GetAccount().UsernameLink = &backuppb.AccountData_UsernameLink{
		Entropy:  usernameEntropy,
		ServerId: usernameServerID,
		Color:    backuppb.AccountData_UsernameLink_BLUE,
	}
	sk[2].GetChatFolder().Id = bytes.Repeat([]byte{3}, 16)

	contact := &backuppb.Contact{
		Aci:                 bytes.Repeat([]byte{2}, 16),
		ProfileGivenName:    new("Sam"),
		ProfileFamilyName:   new("Okafor"),
		ProfileKey:          contactProfileKey,
		IdentityKey:         contactIdentityKey,
		KeyTransparencyData: keyTransparency,
		ProfileSharing:      true,
		Registration:        &backuppb.Contact_Registered_{Registered: &backuppb.Contact_Registered{}},
	}
	group := &backuppb.Group{
		MasterKey:   groupMasterKey,
		Whitelisted: true,
		Snapshot: &backuppb.Group_GroupSnapshot{
			Title:              &backuppb.Group_GroupAttributeBlob{Content: &backuppb.Group_GroupAttributeBlob_Title{Title: "Harbour Crew"}},
			InviteLinkPassword: invitePassword,
			AccessControl: &backuppb.Group_AccessControl{
				Attributes:        backuppb.Group_AccessControl_MEMBER,
				Members:           backuppb.Group_AccessControl_MEMBER,
				AddFromInviteLink: backuppb.Group_AccessControl_UNSATISFIABLE,
			},
			Members: []*backuppb.Group_Member{{UserId: bytes.Repeat([]byte{2}, 16), Role: backuppb.Group_Member_DEFAULT}},
		},
	}
	frames := []*backuppb.Frame{
		sk[0],
		sk[1],
		{Item: &backuppb.Frame_Recipient{Recipient: &backuppb.Recipient{Id: 2, Destination: &backuppb.Recipient_Contact{Contact: contact}}}},
		{Item: &backuppb.Frame_Recipient{Recipient: &backuppb.Recipient{Id: 3, Destination: &backuppb.Recipient_Group{Group: group}}}},
		{Item: &backuppb.Frame_Chat{Chat: &backuppb.Chat{Id: 1, RecipientId: 2}}},
		{Item: &backuppb.Frame_Chat{Chat: &backuppb.Chat{Id: 2, RecipientId: 3}}},
		sk[2],
	}

	s := open(t, filepath.Join(testDir(t), "+15550100"), false)
	must(t, s.Create(info, frames))

	attHash := append([]byte{0xab, 0xcd}, bytes.Repeat([]byte{0xef}, 30)...)
	tmpDir, err := s.TempDir()
	must(t, err)
	tmpFile := filepath.Join(tmpDir, "photo.jpg")
	must(t, os.WriteFile(tmpFile, []byte("jpeg-bytes"), 0o600))
	_, err = s.PutMedia(tmpFile, attHash, "jpg")
	must(t, err)

	withAtt := msg(t0+1, "Look at this")
	withAtt.GetStandardMessage().Attachments = []*backuppb.MessageAttachment{{
		WasDownloaded: true,
		Pointer: &backuppb.FilePointer{
			ContentType: new("image/jpeg"),
			FileName:    new("harbour.jpg"),
			LocatorInfo: &backuppb.FilePointer_LocatorInfo{
				Key:            attachmentKey,
				Size:           10,
				IntegrityCheck: &backuppb.FilePointer_LocatorInfo_PlaintextHash{PlaintextHash: attHash},
			},
		},
	}}
	sticker := &backuppb.ChatItem{
		ChatId: 2, AuthorId: 2, DateSent: t0 + 2,
		DirectionalDetails: &backuppb.ChatItem_Incoming{Incoming: &backuppb.ChatItem_IncomingMessageDetails{DateReceived: t0 + 3, DateServerSent: new(t0 + 2)}},
		Item: &backuppb.ChatItem_StickerMessage{StickerMessage: &backuppb.StickerMessage{Sticker: &backuppb.Sticker{
			PackId:    bytes.Repeat([]byte{0x55}, 16),
			PackKey:   stickerPackKey,
			StickerId: 1,
			Emoji:     new("⛵"),
			Data: &backuppb.FilePointer{
				ContentType: new("image/webp"),
				LocatorInfo: &backuppb.FilePointer_LocatorInfo{
					Key:            attachmentKey,
					Size:           10,
					IntegrityCheck: &backuppb.FilePointer_LocatorInfo_PlaintextHash{PlaintextHash: attHash},
				},
			},
		}}},
	}
	for _, it := range []*backuppb.ChatItem{withAtt, sticker} {
		if ok, err := s.Append(it); err != nil || !ok {
			t.Fatalf("append: %v %v", ok, err)
		}
	}
	must(t, s.Flush(true))
	valid(t, s.MainPath())

	// Confirm the secrets really are in main.jsonl so the negative check below is meaningful.
	mainRaw := read(t, s)
	for _, mustExistInMain := range []string{
		"mediaRootBackupKey", "profileKey", "identityKey", "masterKey",
		"inviteLinkPassword", "usernameLink", "packKey",
		base64.StdEncoding.EncodeToString(mediaRootKey),
		base64.StdEncoding.EncodeToString(contactProfileKey),
		base64.StdEncoding.EncodeToString(groupMasterKey),
		base64.StdEncoding.EncodeToString(attachmentKey),
	} {
		if !strings.Contains(mainRaw, mustExistInMain) {
			t.Fatalf("fixture sanity check failed: main.jsonl missing %q", mustExistInMain)
		}
	}

	// Build forbidden substrings: field names, raw JSON markers, and raw/base64/hex of every secret.
	forbidden := []string{
		"mediaRootBackupKey", "profileKey", "identityKey", "masterKey",
		`"key"`, "localKey", "inviteLinkPassword", "usernameLink", "packKey",
		`"account":{`, `"recipient":{`,
	}
	for _, secret := range [][]byte{
		mediaRootKey, acctProfileKey, contactProfileKey, contactIdentityKey,
		groupMasterKey, attachmentKey, stickerPackKey, invitePassword,
		usernameEntropy, usernameServerID, keyTransparency,
	} {
		forbidden = append(forbidden,
			base64.StdEncoding.EncodeToString(secret),
			base64.RawStdEncoding.EncodeToString(secret),
			hex.EncodeToString(secret),
		)
		if len(secret) >= 8 {
			forbidden = append(forbidden, string(secret))
		}
	}

	var mirroredFiles int
	err = filepath.WalkDir(s.ChatsPath(), func(path string, d fs.DirEntry, err error) error {
		must(t, err)
		st, serr := d.Info()
		must(t, serr)
		wantMode := fs.FileMode(0o600)
		if d.IsDir() {
			wantMode = 0o700
		}
		if st.Mode().Perm() != wantMode {
			t.Errorf("%s mode = %04o, want %04o", path, st.Mode().Perm(), wantMode)
		}
		for _, bad := range forbidden {
			if strings.Contains(path, bad) {
				t.Errorf("mirror path %q leaked forbidden token %q", path, bad)
			}
		}
		if d.IsDir() {
			return nil
		}
		mirroredFiles++
		data, rerr := os.ReadFile(path)
		must(t, rerr)
		content := string(data)
		for _, bad := range forbidden {
			if strings.Contains(content, bad) {
				t.Errorf("mirror file %s leaked forbidden key material %q:\n%s", path, bad, content)
			}
		}
		return nil
	})
	must(t, err)
	if mirroredFiles != 2 {
		t.Fatalf("expected 2 mirrored chat files, got %d", mirroredFiles)
	}
}

func TestMirrorFormatEditsReactionsAttachmentsAndDeletes(t *testing.T) {
	s := newStore(t, false)
	t1 := t0 + 1000
	t2 := t0 + 2000
	t3 := t0 + 3000
	t4 := t0 + 4000
	t5 := t0 + 5000
	t6 := t0 + 6000

	// Incoming, outgoing, attachment (initially omitted), view-once (never mirrored), disappearing (never mirrored).
	in1 := msg(t1, "Hello there")
	out2 := &backuppb.ChatItem{
		ChatId: 1, AuthorId: 1, DateSent: t2,
		DirectionalDetails: &backuppb.ChatItem_Outgoing{Outgoing: &backuppb.ChatItem_OutgoingMessageDetails{DateReceived: t2}},
		Item:               &backuppb.ChatItem_StandardMessage{StandardMessage: &backuppb.StandardMessage{Text: &backuppb.Text{Body: "Hi Sam"}}},
	}
	attMsg := msg(t3, "Invoice attached")
	attKey := bytes.Repeat([]byte{0xaa}, 64)
	attMsg.GetStandardMessage().Attachments = []*backuppb.MessageAttachment{{
		Pointer: &backuppb.FilePointer{
			ContentType: new("application/pdf"),
			FileName:    new("invoice.pdf"),
			LocatorInfo: &backuppb.FilePointer_LocatorInfo{
				Key:            attKey,
				Size:           4,
				IntegrityCheck: &backuppb.FilePointer_LocatorInfo_EncryptedDigest{EncryptedDigest: bytes.Repeat([]byte{0x12}, 32)},
			},
		},
	}}
	forMe := msg(t4, "Delete for me soon")
	viewOnce := &backuppb.ChatItem{
		ChatId: 1, AuthorId: 2, DateSent: t5,
		DirectionalDetails: &backuppb.ChatItem_Incoming{Incoming: &backuppb.ChatItem_IncomingMessageDetails{DateReceived: t5, DateServerSent: new(t5)}},
		Item:               &backuppb.ChatItem_ViewOnceMessage{ViewOnceMessage: &backuppb.ViewOnceMessage{}},
	}
	disappearing := msg(t6, "Secret disappearing")
	disappearing.ExpiresInMs = new(uint64(60_000))

	for _, it := range []*backuppb.ChatItem{in1, out2, attMsg, forMe, viewOnce} {
		if ok, err := s.Append(it); err != nil || !ok {
			t.Fatalf("append %d: %v %v", it.DateSent, ok, err)
		}
	}
	if ok, err := s.Append(disappearing); err != nil || ok {
		t.Fatalf("disappearing append: %v %v", ok, err)
	}

	mirrorPath := s.ChatMirrorPath(1)
	if !strings.HasSuffix(mirrorPath, filepath.Join("chats", "Sam", "_chat.txt")) {
		t.Fatalf("mirror path = %q", mirrorPath)
	}
	readMirror := func() string {
		t.Helper()
		b, err := os.ReadFile(mirrorPath)
		must(t, err)
		return string(b)
	}

	ts1 := time.UnixMilli(int64(t1)).In(time.Local).Format(mirrorDateFormat)
	ts2 := time.UnixMilli(int64(t2)).In(time.Local).Format(mirrorDateFormat)
	got := readMirror()
	for _, want := range []string{
		"[" + ts1 + "] Sam: Hello there",
		"[" + ts2 + "] You: Hi Sam",
		"Invoice attached <attachment omitted: invoice.pdf>",
		"Delete for me soon",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("mirror missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Secret disappearing") || strings.Contains(got, time.UnixMilli(int64(t5)).In(time.Local).Format(mirrorDateFormat)) {
		t.Errorf("view-once or disappearing message leaked into mirror:\n%s", got)
	}

	// Download attachment and update frame: mirror points to files/<h[0:2]>/<file>.
	hash := append([]byte{0xde, 0xad}, bytes.Repeat([]byte{0x01}, 30)...)
	tmpDir, err := s.TempDir()
	must(t, err)
	tmpFile := filepath.Join(tmpDir, "inv")
	must(t, os.WriteFile(tmpFile, []byte("%PDF"), 0o600))
	_, err = s.PutMedia(tmpFile, hash, "pdf")
	must(t, err)
	_, err = s.UpdateItem(ItemKey{2, t3}, func(it *backuppb.ChatItem) (*backuppb.ChatItem, error) {
		at := it.GetStandardMessage().Attachments[0]
		at.WasDownloaded = true
		at.Pointer.LocatorInfo.IntegrityCheck = &backuppb.FilePointer_LocatorInfo_PlaintextHash{PlaintextHash: hash}
		return it, nil
	})
	must(t, err)
	wantRel := "files/de/dead" + strings.Repeat("01", 30) + ".pdf"
	if got = readMirror(); !strings.Contains(got, "Invoice attached <attached: "+wantRel+">") {
		t.Errorf("attachment pointer not updated in mirror:\n%s", got)
	}

	// Edit + react on in1.
	_, err = s.UpdateItem(ItemKey{2, t1}, func(it *backuppb.ChatItem) (*backuppb.ChatItem, error) {
		old := msg(it.DateSent, it.GetStandardMessage().GetText().GetBody())
		it.Revisions = append(it.Revisions, old)
		it.DateSent = t0 + 9000
		it.GetStandardMessage().Text.Body = "Hello edited"
		it.GetStandardMessage().Reactions = []*backuppb.Reaction{
			{Emoji: "👍", AuthorId: 1, SentTimestamp: t0 + 9100, SortOrder: 1},
			{Emoji: "👍", AuthorId: 2, SentTimestamp: t0 + 9200, SortOrder: 2},
		}
		return it, nil
	})
	must(t, err)
	if got = readMirror(); !strings.Contains(got, "["+ts1+"] Sam: Hello edited <This message was edited> [reactions: 👍 (You, Sam)]") || strings.Contains(got, "Hello there") {
		t.Errorf("edit/reaction not reflected in mirror:\n%s", got)
	}

	// Remote delete out2 -> "This message was deleted."
	_, err = s.UpdateItem(ItemKey{1, t2}, func(it *backuppb.ChatItem) (*backuppb.ChatItem, error) {
		it.Item = &backuppb.ChatItem_RemoteDeletedMessage{RemoteDeletedMessage: &backuppb.RemoteDeletedMessage{}}
		return it, nil
	})
	must(t, err)
	if got = readMirror(); !strings.Contains(got, "["+ts2+"] You: This message was deleted.") || strings.Contains(got, "Hi Sam") {
		t.Errorf("remote delete not reflected in mirror:\n%s", got)
	}

	// Delete-for-me removes the line completely.
	_, err = s.UpdateItem(ItemKey{2, t4}, func(*backuppb.ChatItem) (*backuppb.ChatItem, error) { return nil, nil })
	must(t, err)
	if got = readMirror(); strings.Contains(got, "Delete for me soon") {
		t.Errorf("delete-for-me line still present in mirror:\n%s", got)
	}

	// Fold and reopen: mirror and main.jsonl stay valid and consistent.
	must(t, s.Flush(true))
	valid(t, s.MainPath())
	afterFold := readMirror()
	root := s.Root()
	must(t, s.Close())
	r := open(t, root, false)
	if got, err := os.ReadFile(r.ChatMirrorPath(1)); err != nil || string(got) != afterFold {
		t.Fatalf("mirror changed across reopen: %v\n%s", err, got)
	}
}

func TestMirrorCollisionsSanitizationAndDeleteChat(t *testing.T) {
	s := newStore(t, false)
	addContactChat := func(seed byte, name string) (uint64, uint64) {
		t.Helper()
		rid, err := s.AddRecipient(&backuppb.Recipient{Destination: &backuppb.Recipient_Contact{Contact: &backuppb.Contact{
			Aci: bytes.Repeat([]byte{seed}, 16), ProfileGivenName: new(name), ProfileSharing: true,
			Registration: &backuppb.Contact_Registered_{Registered: &backuppb.Contact_Registered{}},
		}}})
		must(t, err)
		cid, err := s.AddChat(&backuppb.Chat{RecipientId: rid})
		must(t, err)
		return rid, cid
	}

	// Two chats named "Sam" (id 1 already exists as "Sam"), plus adversarial names.
	rSam2, cSam2 := addContactChat(10, "Sam")
	rTrav, cTrav := addContactChat(11, "../../../etc/passwd")
	rDot, cDot := addContactChat(12, "...")
	rLong, cLong := addContactChat(13, strings.Repeat("α", 150))

	appendTo := func(cid, rid uint64, sent uint64, text string) {
		it := msg(sent, text)
		it.ChatId, it.AuthorId = cid, rid
		if ok, err := s.Append(it); err != nil || !ok {
			t.Fatalf("append chat %d: %v %v", cid, ok, err)
		}
	}
	appendTo(1, 2, t0+1, "first sam")
	appendTo(cSam2, rSam2, t0+2, "second sam")
	appendTo(cTrav, rTrav, t0+3, "traversal attempt")
	appendTo(cDot, rDot, t0+4, "dots only")
	appendTo(cLong, rLong, t0+5, "long name")

	// Deterministic collision naming: lowest ID keeps "Sam", colliding ID gets "Sam (<chatId>)".
	p1, p2 := s.ChatMirrorPath(1), s.ChatMirrorPath(cSam2)
	if filepath.Base(filepath.Dir(p1)) != "Sam" || filepath.Base(filepath.Dir(p2)) != "Sam (2)" {
		t.Fatalf("collision folders: %q, %q", p1, p2)
	}
	// Traversal & dotfile & length safety.
	for _, cid := range []uint64{cTrav, cDot, cLong} {
		p := s.ChatMirrorPath(cid)
		rel, err := filepath.Rel(s.ChatsPath(), p)
		must(t, err)
		parts := strings.Split(filepath.ToSlash(rel), "/")
		if len(parts) != 2 || parts[1] != ChatMirrorFile || strings.HasPrefix(parts[0], ".") || strings.Contains(parts[0], "..") || len(parts[0]) > 255 {
			t.Fatalf("unsafe mirror path for chat %d: %q (rel %q)", cid, p, rel)
		}
		b, err := os.ReadFile(p)
		must(t, err)
		if len(b) == 0 {
			t.Fatalf("empty mirror for chat %d", cid)
		}
	}

	// Renaming contact updates folder name and reconciles colliding sibling.
	must(t, s.UpdateRecipient(2, func(r *backuppb.Recipient) bool {
		r.GetContact().ProfileGivenName = new("Samira")
		return true
	}))
	newP1 := s.ChatMirrorPath(1)
	if filepath.Base(filepath.Dir(newP1)) != "Samira" {
		t.Fatalf("renamed folder = %q", newP1)
	}
	if b, err := os.ReadFile(newP1); err != nil || !strings.Contains(string(b), "] Samira: first sam") {
		t.Fatalf("renamed mirror content: %v %s", err, b)
	}
	// cSam2 now takes "Sam" since chat 1 was renamed, and no stale "Sam (2)" dir remains.
	if b, err := os.ReadFile(s.ChatMirrorPath(cSam2)); err != nil || !strings.Contains(string(b), "second sam") || strings.Contains(string(b), "first sam") {
		t.Fatalf("reconciled sibling mirror: %v %s", err, b)
	}
	if _, err := os.Stat(filepath.Join(s.ChatsPath(), "Sam (2)")); !os.IsNotExist(err) {
		t.Errorf("stale collision folder remained: %v", err)
	}

	// Deleting a chat removes its mirror folder completely.
	delDir := filepath.Dir(s.ChatMirrorPath(cTrav))
	_, err := s.RemoveItems([]ItemKey{{rTrav, t0 + 3}})
	must(t, err)
	must(t, s.RemoveChat(cTrav))
	if _, err := os.Stat(delDir); !os.IsNotExist(err) {
		t.Errorf("deleted chat mirror directory %s still exists: %v", delDir, err)
	}
	must(t, s.Flush(true))
	valid(t, s.MainPath())
}

// TestMirrorCleanupPreservesUnrelatedFilesAndRejectsSymlinks verifies that
// mirror cleanup only removes entries previously created by the mirror, never
// deletes unrelated files (outside or inside a mirror folder), and refuses
// symlinked or non-directory mirror paths.
func TestMirrorCleanupPreservesUnrelatedFilesAndRejectsSymlinks(t *testing.T) {
	s := newStore(t, false)
	if ok, err := s.Append(msg(t0+1, "hello sam")); err != nil || !ok {
		t.Fatalf("append: %v %v", ok, err)
	}
	must(t, s.Flush(true))
	root := s.Root()
	chatsDir := s.ChatsPath()
	outside := filepath.Join(testDir(t), "outside")
	must(t, os.MkdirAll(outside, 0o700))
	outsideFile := filepath.Join(outside, "keep.txt")
	must(t, os.WriteFile(outsideFile, []byte("precious"), 0o600))

	// Place unrelated entries directly in chats/ and an unrelated file inside
	// a mirror-created chat folder before reopening writable.
	userFile := filepath.Join(chatsDir, "notes.txt")
	userSubdir := filepath.Join(chatsDir, "personal")
	userSubfile := filepath.Join(userSubdir, "keep.md")
	userSymlink := filepath.Join(chatsDir, "outside-link")
	samUserNote := filepath.Join(chatsDir, "Sam", "my-note.txt")
	must(t, os.WriteFile(userFile, []byte("my notes"), 0o600))
	must(t, os.MkdirAll(userSubdir, 0o700))
	must(t, os.WriteFile(userSubfile, []byte("keep me"), 0o600))
	must(t, os.Symlink(outside, userSymlink))
	must(t, os.WriteFile(samUserNote, []byte("keep inside sam"), 0o600))

	must(t, s.Close())

	// Reopening writable must preserve all unrelated entries under chats/.
	s = open(t, root, false)
	for _, p := range []string{userFile, userSubfile, samUserNote, outsideFile} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("unrelated file %s was removed on open: %v", p, err)
		}
	}
	if fi, err := os.Lstat(userSymlink); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("unrelated symlink %s was altered on open: %v", userSymlink, err)
	}

	// Renaming Sam -> Samira removes Sam/_chat.txt, but preserves Sam/my-note.txt
	// (non-recursive rmdir leaves the non-empty directory intact).
	must(t, s.UpdateRecipient(2, func(r *backuppb.Recipient) bool {
		r.GetContact().ProfileGivenName = new("Samira")
		return true
	}))
	if _, err := os.Stat(filepath.Join(chatsDir, "Sam", ChatMirrorFile)); !os.IsNotExist(err) {
		t.Errorf("old mirror _chat.txt still exists after rename: %v", err)
	}
	if got, err := os.ReadFile(samUserNote); err != nil || string(got) != "keep inside sam" {
		t.Fatalf("unrelated file inside renamed chat folder lost: %v %q", err, got)
	}

	// Deleting Samira with an unrelated file inside also removes only _chat.txt.
	samiraUserNote := filepath.Join(chatsDir, "Samira", "extra.txt")
	must(t, os.WriteFile(samiraUserNote, []byte("stay"), 0o600))
	_, err := s.RemoveItems([]ItemKey{{2, t0 + 1}})
	must(t, err)
	must(t, s.RemoveChat(1))
	if _, err := os.Stat(filepath.Join(chatsDir, "Samira", ChatMirrorFile)); !os.IsNotExist(err) {
		t.Errorf("deleted chat _chat.txt still exists: %v", err)
	}
	if got, err := os.ReadFile(samiraUserNote); err != nil || string(got) != "stay" {
		t.Fatalf("unrelated file inside deleted chat folder lost: %v %q", err, got)
	}

	// All top-level unrelated entries and outside target remain intact.
	for _, p := range []string{userFile, userSubfile, outsideFile} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("unrelated file %s lost after rename/delete: %v", p, err)
		}
	}
	must(t, s.Close())

	// Replace chats/ with a symlink to outside: opening writable must refuse
	// cleanup/writes and leave outside completely untouched.
	must(t, os.RemoveAll(chatsDir))
	must(t, os.Symlink(outside, chatsDir))
	s = open(t, root, false)
	must(t, s.Close())
	if got, err := os.ReadFile(outsideFile); err != nil || string(got) != "precious" {
		t.Fatalf("symlinked chats/ target modified: %v %q", err, got)
	}
	entries, err := os.ReadDir(outside)
	must(t, err)
	if len(entries) != 1 || entries[0].Name() != "keep.txt" {
		t.Fatalf("unexpected entries written into symlinked chats/ target: %v", entries)
	}

	// Replace a previously tracked mirror folder with a symlink to outside:
	// reopening must not follow or delete through it.
	must(t, os.Remove(chatsDir))
	must(t, os.Mkdir(chatsDir, 0o700))
	must(t, os.WriteFile(filepath.Join(root, MetaDir, mirrorManifestFile), []byte(`["TrackedLink"]`+"\n"), 0o600))
	must(t, os.Symlink(outside, filepath.Join(chatsDir, "TrackedLink")))
	s = open(t, root, false)
	must(t, s.Close())
	if got, err := os.ReadFile(outsideFile); err != nil || string(got) != "precious" {
		t.Fatalf("symlinked tracked folder target modified: %v %q", err, got)
	}
	if fi, err := os.Lstat(filepath.Join(chatsDir, "TrackedLink")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("symlinked tracked folder was removed or altered: %v", err)
	}

	// Replace _chat.txt inside a tracked folder with a symlink to outsideFile:
	// cleanup must not remove the symlink or touch outsideFile.
	symlinkChatDir := filepath.Join(chatsDir, "TrackedFileLink")
	must(t, os.Mkdir(symlinkChatDir, 0o700))
	must(t, os.Symlink(outsideFile, filepath.Join(symlinkChatDir, ChatMirrorFile)))
	must(t, os.WriteFile(filepath.Join(root, MetaDir, mirrorManifestFile), []byte(`["TrackedFileLink"]`+"\n"), 0o600))
	s = open(t, root, false)
	must(t, s.Close())
	if got, err := os.ReadFile(outsideFile); err != nil || string(got) != "precious" {
		t.Fatalf("symlinked _chat.txt target modified: %v %q", err, got)
	}
	if fi, err := os.Lstat(filepath.Join(symlinkChatDir, ChatMirrorFile)); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("symlinked _chat.txt was removed or altered: %v", err)
	}

	// Missing manifest (upgrade from pre-manifest store): unrecognized folders
	// under chats/ are preserved when opening writable.
	must(t, os.Remove(filepath.Join(root, MetaDir, mirrorManifestFile)))
	legacyDir := filepath.Join(chatsDir, "UnrelatedLegacy")
	legacyFile := filepath.Join(legacyDir, "doc.txt")
	must(t, os.MkdirAll(legacyDir, 0o700))
	must(t, os.WriteFile(legacyFile, []byte("legacy"), 0o600))
	s = open(t, root, false)
	must(t, s.Close())
	if got, err := os.ReadFile(legacyFile); err != nil || string(got) != "legacy" {
		t.Fatalf("unrecognized folder removed when manifest absent: %v %q", err, got)
	}

	// Regular file at chats/ path: opening writable refuses and preserves it.
	must(t, os.RemoveAll(chatsDir))
	must(t, os.WriteFile(chatsDir, []byte("not a dir"), 0o600))
	s = open(t, root, false)
	must(t, s.Close())
	if got, err := os.ReadFile(chatsDir); err != nil || string(got) != "not a dir" {
		t.Fatalf("regular file at chats/ path was altered: %v %q", err, got)
	}
}
