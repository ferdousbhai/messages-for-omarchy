package sigjson

import (
	"bytes"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"go.mau.fi/mautrix-signal/pkg/libsignalgo"

	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/backuppb"
)

func canonical(t *testing.T) (bin []byte, want []string) {
	t.Helper()
	bin, err := os.ReadFile("testdata/canonical-backup.binproto")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("testdata/canonical-backup.takeout-export.expected.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	return bin, strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
}

// libsignal's own test vector: the same bytes must give the same lines.
func TestCanonicalBackupMatchesLibsignalExpectedOutput(t *testing.T) {
	bin, want := canonical(t)
	n, w := binary.Uvarint(bin)
	info, frames := bin[w:w+int(n)], bin[w+int(n):]
	x, err := newExporter(info, true)
	if err != nil {
		t.Fatal(err)
	}
	defer x.close()
	got := []string{x.first}
	lines, err := x.frames(frames)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range lines {
		if l.Problem != "" {
			t.Errorf("validation: %s", l.Problem)
		}
		got = append(got, l.Text)
	}
	if err := x.finish(); err != nil {
		t.Errorf("finish: %v", err)
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("lines differ\n got: %s\nwant: %s", got, want)
	}
}

// A line libsignal wrote can be read back with this module's Go types,
// re-encoded and rendered again: every line comes out byte for byte. The
// types are generated from the pinned libsignal's backup.proto, so this
// also shows they know every frame kind the vector has.
func TestLinesSurviveReadingBack(t *testing.T) {
	_, lines := canonical(t)
	info, err := ParseInfo([]byte(lines[0]))
	if err != nil {
		t.Fatal(err)
	}
	if first, err := InfoLine(info); err != nil || first != lines[0] {
		t.Errorf("info line: %v\n got: %s\nwant: %s", err, first, lines[0])
	}
	for i, line := range lines[1:] {
		f, err := Parse([]byte(line))
		if err != nil {
			t.Fatalf("line %d: %v", i+2, err)
		}
		got, err := Line(f)
		if err != nil || got != line {
			t.Errorf("line %d: %v\n got: %.300s\nwant: %.300s", i+2, err, got, line)
		}
	}
}

func item(sent uint64, edit func(*backuppb.ChatItem)) *backuppb.Frame {
	it := &backuppb.ChatItem{
		ChatId: 1, AuthorId: 1, DateSent: sent,
		DirectionalDetails: &backuppb.ChatItem_Outgoing{Outgoing: &backuppb.ChatItem_OutgoingMessageDetails{}},
		Item: &backuppb.ChatItem_StandardMessage{StandardMessage: &backuppb.StandardMessage{
			Text: &backuppb.Text{Body: "low tide at six"},
		}},
	}
	if edit != nil {
		edit(it)
	}
	return &backuppb.Frame{Item: &backuppb.Frame_ChatItem{ChatItem: it}}
}

// The export's policy is libsignal's, not sigcli's: a message with a
// disappearing timer gives no line (whether or not the timer has started),
// a revision with one is dropped, and a view-once message keeps its item
// but never its attachment.
func TestPolicyLeavesOutDisappearingAndViewOnce(t *testing.T) {
	plain, err := Line(item(1764300000001, nil))
	if err != nil || !strings.Contains(plain, `"body":"low tide at six"`) {
		t.Fatalf("plain message: %q, %v", plain, err)
	}
	expiring, err := Line(item(1764300000002, func(it *backuppb.ChatItem) { it.ExpiresInMs = new(uint64(3600_000)) }))
	if err != nil || expiring != "" {
		t.Errorf("a disappearing message was written: %q, %v", expiring, err)
	}
	started, err := Line(item(1764300000003, func(it *backuppb.ChatItem) {
		it.ExpiresInMs, it.ExpireStartDate = new(uint64(3600_000)), new(uint64(1764300000003))
	}))
	if err != nil || started != "" {
		t.Errorf("a disappearing message whose timer runs was written: %q, %v", started, err)
	}
	revised, err := Line(item(1764300000005, func(it *backuppb.ChatItem) {
		old := item(1764300000004, func(o *backuppb.ChatItem) { o.ExpiresInMs = new(uint64(1000)) }).GetChatItem()
		it.Revisions = []*backuppb.ChatItem{old}
	}))
	if err != nil || strings.Contains(revised, "revisions") {
		t.Errorf("a disappearing revision was written: %q, %v", revised, err)
	}
	once, err := Line(item(1764300000006, func(it *backuppb.ChatItem) {
		it.Item = &backuppb.ChatItem_ViewOnceMessage{ViewOnceMessage: &backuppb.ViewOnceMessage{
			Attachment: &backuppb.MessageAttachment{Pointer: &backuppb.FilePointer{
				ContentType: new("image/jpeg"),
				LocatorInfo: &backuppb.FilePointer_LocatorInfo{Key: bytes.Repeat([]byte{7}, 64), Size: 10},
			}},
			Reactions: []*backuppb.Reaction{{Emoji: "👍", AuthorId: 1, SentTimestamp: 5}},
		}}
	}))
	if err != nil || !strings.Contains(once, `"viewOnceMessage":{"reactions"`) || strings.Contains(once, "attachment") || strings.Contains(once, "image/jpeg") {
		t.Errorf("view-once: %q, %v", once, err)
	}
}

func TestValidate(t *testing.T) {
	_, lines := canonical(t)
	whole := strings.Join(lines, "\n") + "\n"
	problems, err := Validate(strings.NewReader(whole))
	if err != nil || len(problems) != 0 {
		t.Fatalf("libsignal's own vector: %v, %v", problems, err)
	}
	// A second frame for the same recipient is not a valid export.
	var dup string
	for _, l := range lines {
		if strings.HasPrefix(l, `{"recipient":`) {
			dup = l
			break
		}
	}
	problems, err = Validate(strings.NewReader(whole + dup + "\n"))
	if err != nil || len(problems) == 0 {
		t.Errorf("a repeated recipient passed: %v, %v", problems, err)
	}
	// Nor is a file cut off in the middle of a line.
	if _, err = Validate(strings.NewReader(whole[:len(whole)-5])); err == nil {
		t.Error("a torn last line passed")
	}
}

// libsignal >= v0.107 strips secret keys from every rendered JSON line;
// Validate still accepts the sanitized output.
func TestSanitizerStripsSecrets(t *testing.T) {
	info, err := InfoLine(&backuppb.BackupInfo{Version: 1, BackupTimeMs: 1764300000000, MediaRootBackupKey: bytes.Repeat([]byte{9}, 32)})
	if err != nil || strings.Contains(info, "mediaRootBackupKey") {
		t.Fatalf("info leaked key: %q, %v", info, err)
	}
	acct, err := Line(&backuppb.Frame{Item: &backuppb.Frame_Account{Account: &backuppb.AccountData{
		ProfileKey: bytes.Repeat([]byte{1}, 32), SvrPin: "1234",
		AccountSettings: &backuppb.AccountData_AccountSettings{
			PhoneNumberSharingMode:  backuppb.AccountData_NOBODY,
			DefaultSentMediaQuality: backuppb.AccountData_STANDARD,
			AppTheme:                backuppb.AccountData_SYSTEM,
			CallsUseLessDataSetting: backuppb.AccountData_NEVER,
			UnreadBadgeType:         backuppb.AccountData_AccountSettings_UNREAD_MESSAGES,
		},
	}}})
	if err != nil || strings.Contains(acct, "profileKey") || strings.Contains(acct, "svrPin") {
		t.Fatalf("account leaked secret: %q, %v", acct, err)
	}
	self, err := Line(&backuppb.Frame{Item: &backuppb.Frame_Recipient{Recipient: &backuppb.Recipient{
		Id: 1, Destination: &backuppb.Recipient_Self{Self: &backuppb.Self{}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	grp, err := Line(&backuppb.Frame{Item: &backuppb.Frame_Recipient{Recipient: &backuppb.Recipient{
		Id: 2, Destination: &backuppb.Recipient_Group{Group: &backuppb.Group{
			MasterKey: bytes.Repeat([]byte{2}, 32), Whitelisted: true,
			Snapshot: &backuppb.Group_GroupSnapshot{
				Title:              &backuppb.Group_GroupAttributeBlob{Content: &backuppb.Group_GroupAttributeBlob_Title{Title: "Crew"}},
				InviteLinkPassword: []byte("secret-link-pw"),
			},
		}},
	}}})
	if err != nil || strings.Contains(grp, "masterKey") || strings.Contains(grp, "inviteLinkPassword") {
		t.Fatalf("group leaked key: %q, %v", grp, err)
	}
	chat, err := Line(&backuppb.Frame{Item: &backuppb.Frame_Chat{Chat: &backuppb.Chat{Id: 1, RecipientId: 2}}})
	if err != nil {
		t.Fatal(err)
	}
	att, err := Line(item(1764300000001, func(it *backuppb.ChatItem) {
		cdn := "cdn-key"
		num := uint32(3)
		it.Item = &backuppb.ChatItem_StandardMessage{StandardMessage: &backuppb.StandardMessage{
			Attachments: []*backuppb.MessageAttachment{{
				Flag: backuppb.MessageAttachment_NONE,
				Pointer: &backuppb.FilePointer{
					ContentType: new("image/png"),
					LocatorInfo: &backuppb.FilePointer_LocatorInfo{
						Key:              bytes.Repeat([]byte{3}, 64),
						LocalKey:         bytes.Repeat([]byte{4}, 32),
						Size:             12,
						TransitCdnKey:    &cdn,
						TransitCdnNumber: &num,
						IntegrityCheck:   &backuppb.FilePointer_LocatorInfo_PlaintextHash{PlaintextHash: bytes.Repeat([]byte{5}, 32)},
					},
				},
			}},
		}}
	}))
	if err != nil || strings.Contains(att, `"key":`) || strings.Contains(att, `"localKey":`) {
		t.Fatalf("attachment leaked key: %q, %v", att, err)
	}
	export := strings.Join([]string{info, acct, self, grp, chat, att}, "\n") + "\n"
	if problems, err := Validate(strings.NewReader(export)); err != nil || len(problems) != 0 {
		t.Errorf("sanitized export failed Validate: %v, %v", problems, err)
	}
}

// PINS, go.mod and the linked library must name the same versions.
func TestPinsAgree(t *testing.T) {
	pins := map[string]string{}
	raw, err := os.ReadFile("../../PINS")
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(string(raw), "\n") {
		if k, v, ok := strings.Cut(l, "="); ok && !strings.HasPrefix(l, "#") {
			pins[k] = v
		}
	}
	if pins["LIBSIGNAL_VERSION"] != libsignalgo.Version {
		t.Errorf("PINS says libsignal %s, signalmeow is built for %s: run `make bump`", pins["LIBSIGNAL_VERSION"], libsignalgo.Version)
	}
	mod, err := os.ReadFile("../../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	commit := pins["MAUTRIX_SIGNAL_COMMIT"]
	if len(commit) != 40 || !strings.Contains(string(mod), "-"+commit[:12]+"\n") {
		t.Errorf("go.mod does not require mautrix-signal at PINS' commit %s", commit)
	}
	if len(pins["LIBSIGNAL_COMMIT"]) != 40 {
		t.Errorf("LIBSIGNAL_COMMIT %q", pins["LIBSIGNAL_COMMIT"])
	}
	// The library this test binary is linked with is of that version, or
	// it would not have linked: libsignalgo's init calls a function named
	// after the version (signal_ffi_version_0_106_1), which only a
	// libsignal_ffi.a of that version has. What the pinned mautrix-signal
	// expects is that same name, in the header it ships:
	ffi := "signal_ffi_version_" + strings.NewReplacer("v", "", ".", "_").Replace(pins["LIBSIGNAL_VERSION"]) + "("
	out, err := exec.Command(goTool(), "list", "-m", "-f", "{{.Dir}}", "go.mau.fi/mautrix-signal").Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	header, err := os.ReadFile(filepath.Join(strings.TrimSpace(string(out)), "pkg", "libsignalgo", "libsignal-ffi.h"))
	if err != nil || !bytes.Contains(header, []byte(ffi)) {
		t.Errorf("the pinned mautrix-signal's libsignal-ffi.h does not declare %s…): PINS' LIBSIGNAL_VERSION is not the libsignal it is written for (%v)", ffi, err)
	}
	// And the checkout the library is built from is PINS' commit, clean,
	// and calls itself that version.
	dir, err := exec.Command("bash", "../../build-libsignal.sh", "--dir").Output()
	if err != nil {
		t.Fatalf("build-libsignal.sh --dir: %v", err)
	}
	src := filepath.Join(filepath.Dir(strings.TrimSpace(string(dir))), "src")
	if _, err := os.Stat(filepath.Join(src, ".git")); err != nil {
		t.Logf("no libsignal checkout at %s (the library came from elsewhere): its commit is not checked here", src)
		return
	}
	git := func(args ...string) string {
		out, err := exec.Command("git", append([]string{"-C", src}, args...)...).Output()
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return strings.TrimSpace(string(out))
	}
	if head := git("rev-parse", "HEAD"); head != pins["LIBSIGNAL_COMMIT"] {
		t.Errorf("the libsignal checkout is at %s, PINS says %s", head, pins["LIBSIGNAL_COMMIT"])
	}
	if dirty := git("status", "--porcelain", "--untracked-files=no"); dirty != "" {
		t.Errorf("the libsignal checkout has changes: %s", dirty)
	}
	cargo, _ := os.ReadFile(filepath.Join(src, "Cargo.toml"))
	if want := `version = "` + strings.TrimPrefix(pins["LIBSIGNAL_VERSION"], "v") + `"`; !bytes.Contains(cargo, []byte(want)) {
		t.Errorf("libsignal at PINS' commit does not call itself %s", pins["LIBSIGNAL_VERSION"])
	}
}

// goTool is the go that runs this test.
func goTool() string {
	if p := filepath.Join(runtime.GOROOT(), "bin", "go"); fileExists(p) {
		return p
	}
	return "go"
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
