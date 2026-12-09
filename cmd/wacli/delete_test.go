package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archiver"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
)

// deleting is a live session (liveSession) whose delete-chat and
// report-spam run in it as the sync runs them, with the archiver's message
// to WhatsApp noted instead of sent: a group is left, and a person blocked.
func deleting(t *testing.T) (s *session, asked *[]string) {
	t.Helper()
	s, _, _ = liveSession(t)
	asked = &[]string{}
	oldRun, oldDelete, oldSpam := runChatRequest, deleteChat, reportSpam
	t.Cleanup(func() { runChatRequest, deleteChat, reportSpam = oldRun, oldDelete, oldSpam })
	runChatRequest = func(_ *rootFlags, r request) (any, error) { return r.run(context.Background(), s) }
	deleteChat = func(_ *archiver.Archiver, _ context.Context, chat string) (bool, error) {
		*asked = append(*asked, "delete "+chat)
		return strings.HasSuffix(chat, "@g.us"), nil
	}
	reportSpam = func(_ *archiver.Archiver, _ context.Context, chat string) (bool, bool, error) {
		*asked = append(*asked, "spam "+chat)
		group := strings.HasSuffix(chat, "@g.us")
		return !group, group, nil
	}
	return s, asked
}

// delete-chat and report-spam, through the sync: the saved chat a number
// names is the one deleted; the account's own chat, what wacli doesn't
// save, and a chat that isn't saved are refused before WhatsApp is asked.
func TestDeleteChatOverIPCFindsTheSavedChat(t *testing.T) {
	s, asked := deleting(t)
	ctx := context.Background()
	res, err := request{Op: "delete-chat", Chat: "+1 555 000 1111"}.run(ctx, s)
	if m, ok := res.(map[string]any); err != nil || !ok || m["chat"] != rinaLID || m["deleted"] != true || m["left"] != false {
		t.Fatalf("delete Rina: %v, %v", res, err)
	}
	res, err = request{Op: "delete-chat", Chat: "Book club"}.run(ctx, s)
	if m, ok := res.(map[string]any); err != nil || !ok || m["chat"] != bookClub || m["left"] != true {
		t.Fatalf("delete the book club: %v, %v", res, err)
	}
	res, err = request{Op: "report-spam", Chat: rinaPN}.run(ctx, s)
	if m, ok := res.(map[string]any); err != nil || !ok || m["chat"] != rinaLID || m["reported"] != false || m["blocked"] != true || m["deleted"] != true || m["left"] != false {
		t.Fatalf("report Rina: %v, %v", res, err)
	}
	if want := []string{"delete " + rinaLID, "delete " + bookClub, "spam " + rinaLID}; !slices.Equal(*asked, want) {
		t.Fatalf("asked %v, want %v", *asked, want)
	}
	for _, op := range []string{"delete-chat", "report-spam"} {
		for _, chat := range []string{"+1 555 123 4567", "15551234567@s.whatsapp.net", "status@broadcast", "120363000000000003@newsletter"} {
			if _, err := (request{Op: op, Chat: chat}).run(ctx, s); out.Describe(err).Code != "usage" {
				t.Errorf("%s %s: %v", op, chat, err)
			}
		}
		if _, err := (request{Op: op, Chat: "+1 555 999 0000"}).run(ctx, s); out.ExitCode(err) != out.ExitNotFound || !strings.Contains(err.Error(), "+1 555 999 0000") {
			t.Errorf("%s of an unsaved chat: %v", op, err)
		}
		// Refused before anything connects, too.
		a := s.accounts[0]
		if err := a.checkChat(ctx, request{Op: op, Chat: "+1 555 123 4567"}); err == nil {
			t.Errorf("%s of your own chat would connect", op)
		}
		if err := a.checkChat(ctx, request{Op: op, Chat: "Nobody"}); err == nil {
			t.Errorf("%s of an unsaved chat would connect", op)
		}
		if err := a.checkChat(ctx, request{Op: op, Chat: "Rina"}); err != nil {
			t.Errorf("%s of Rina: %v", op, err)
		}
	}
	if len(*asked) != 3 {
		t.Fatalf("asked %v", *asked)
	}
}

// What a person reads and what a program does, as the other chat commands.
func TestDeleteChatAndReportSpamSayWhatTheyDid(t *testing.T) {
	s, _ := deleting(t)
	f := s.f
	printed, err := run(t, f, "delete-chat", "--chat", "Rina")
	if err != nil || printed != "Deleted "+rinaLID+"\n" {
		t.Fatalf("delete-chat: %q %v", printed, err)
	}
	printed, err = run(t, f, "delete-chat", "--chat", "Book club", "--json")
	if got := decode[map[string]any](t, printed); err != nil || got["chat"] != bookClub || got["deleted"] != true || got["left"] != true {
		t.Fatalf("delete-chat --json: %q %v", printed, err)
	}
	printed, err = run(t, f, "report-spam", "--chat", "Rina")
	if want := "Blocked and deleted " + rinaLID + "; WhatsApp was not told it was spam\n"; err != nil || printed != want {
		t.Fatalf("report-spam: %q %v", printed, err)
	}
	printed, err = run(t, f, "report-spam", "--chat", "Book club")
	if want := "Left and deleted " + bookClub + "; WhatsApp was not told it was spam\n"; err != nil || printed != want {
		t.Fatalf("report-spam a group: %q %v", printed, err)
	}
	printed, err = run(t, f, "report-spam", "--chat", "Rina", "--json")
	got := decode[map[string]any](t, printed)
	if err != nil || got["chat"] != rinaLID || got["reported"] != false || got["blocked"] != true || got["deleted"] != true || got["left"] != false {
		t.Fatalf("report-spam --json: %q %v", printed, err)
	}
	if _, err := run(t, f, "delete-chat"); err == nil {
		t.Fatal("delete-chat without --chat")
	}
}

// Neither says anything to GHOST_SOURCES.
func TestDeleteChatSaysNoSources(t *testing.T) {
	s, _ := deleting(t)
	file := filepath.Join(t.TempDir(), "sources.jsonl")
	t.Setenv("GHOST_SOURCES", file)
	for _, cmd := range []string{"delete-chat", "report-spam"} {
		if _, err := run(t, s.f, cmd, "--chat", "Rina", "--json"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
		data, _ := os.ReadFile(file)
		t.Fatalf("said %q", data)
	}
}
