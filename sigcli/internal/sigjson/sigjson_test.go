package sigjson

import (
	"bytes"
	"encoding/binary"
	"os"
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
}
