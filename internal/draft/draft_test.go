package draft

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/sources"
)

func TestAChatHasOneDraft(t *testing.T) {
	dir := t.TempDir()
	s := Open(dir)
	if list, err := s.List(); err != nil || len(list) != 0 {
		t.Fatalf("no file: %v, %v", list, err)
	}
	if _, err := os.Stat(filepath.Join(dir, File)); err == nil {
		t.Fatal("asking wrote a file")
	}
	if replaced, err := s.Set(Draft{Chat: "a", Name: "Dana Lee", Text: "one", At: 1}); err != nil || replaced {
		t.Fatalf("the first draft: replaced %v, %v", replaced, err)
	}
	if replaced, err := s.Set(Draft{Chat: "a", Name: "Dana Lee", Text: "two", At: 2}); err != nil || !replaced {
		t.Fatalf("the second draft: replaced %v, %v", replaced, err)
	}
	if _, err := s.Set(Draft{Chat: "b", Name: "Book club", File: "/x/minutes.pdf", At: 3}); err != nil {
		t.Fatal(err)
	}
	// Another process has the same file open.
	list, err := Open(dir).List()
	if err != nil || len(list) != 2 || list[0].Chat != "b" || list[1].Text != "two" {
		t.Fatalf("listed %+v (%v)", list, err)
	}
	if ok, err := s.Delete("a"); err != nil || !ok {
		t.Fatalf("delete: %v, %v", ok, err)
	}
	if ok, err := s.Delete("a"); err != nil || ok {
		t.Fatalf("deleted twice: %v, %v", ok, err)
	}
	if _, ok, _ := s.Get("b"); !ok {
		t.Fatal("deleting one chat's draft took another's")
	}
}

// A draft asked to be sent twice at once is taken once, and one that was
// not sent comes back unless the chat has another by then.
func TestADraftIsTakenOnce(t *testing.T) {
	s := Open(t.TempDir())
	if _, err := s.Set(Draft{Chat: "a", Text: "one", At: 1}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	took := make(chan Draft, 8)
	for range 8 {
		wg.Go(func() {
			if d, ok, err := s.Take("a", ""); err == nil && ok {
				took <- d
			}
		})
	}
	wg.Wait()
	close(took)
	var all []Draft
	for d := range took {
		all = append(all, d)
	}
	if len(all) != 1 || all[0].Text != "one" {
		t.Fatalf("taken %d times: %+v", len(all), all)
	}
	if err := s.Restore(all[0]); err != nil {
		t.Fatal(err)
	}
	if d, ok, _ := s.Get("a"); !ok || d.Text != "one" {
		t.Fatalf("not put back: %+v", d)
	}
	if _, err := s.Set(Draft{Chat: "a", Text: "newer", At: 5}); err != nil {
		t.Fatal(err)
	}
	if err := s.Restore(all[0]); err != nil {
		t.Fatal(err)
	}
	if d, _, _ := s.Get("a"); d.Text != "newer" {
		t.Fatalf("putting back replaced a newer draft: %+v", d)
	}
}

// A file that is not the drafts is never written over.
func TestAnUnreadableFileIsLeftAlone(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, File)
	if err := os.WriteFile(path, []byte("{half"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := Open(dir)
	if _, err := s.Set(Draft{Chat: "a", Text: "one"}); err == nil {
		t.Fatal("a draft was saved over a file that could not be read")
	}
	if data, _ := os.ReadFile(path); string(data) != "{half" {
		t.Fatalf("the file now holds %q", data)
	}
}

// What the messenger says of a chat's draft (tgcli): another device's draft
// is taken, one that went there goes here, and what was written here later,
// or with a file, stays.
func TestSeenFollowsTheMessenger(t *testing.T) {
	s := Open(t.TempDir())
	at := func(sec int64) time.Time { return time.Unix(sec, 0) }
	text := func(chat string) string {
		d, _, err := s.Get(chat)
		if err != nil {
			t.Fatal(err)
		}
		return d.Text
	}
	if changed, err := s.Seen("a", "Dana Lee", "from the phone", at(100)); err != nil || !changed {
		t.Fatalf("a draft of another device: %v, %v", changed, err)
	}
	if d, _, _ := s.Get("a"); !d.Cloud || d.Name != "Dana Lee" || d.At != 100_000 {
		t.Fatalf("saved as %+v", d)
	}
	if changed, _ := s.Seen("a", "Dana Lee", "from the phone", at(101)); changed {
		t.Fatal("the same draft was written again")
	}
	// Written here since: an older word from the messenger changes nothing.
	if _, err := s.Set(Draft{Chat: "a", Name: "Dana Lee", Text: "from here", At: 200_000, Cloud: true}); err != nil {
		t.Fatal(err)
	}
	s.Seen("a", "Dana Lee", "from the phone", at(150))
	s.Seen("a", "Dana Lee", "", at(150))
	if got := text("a"); got != "from here" {
		t.Fatalf("an older draft replaced a newer one: %q", got)
	}
	// Sent or dropped on the phone after that: gone here.
	if changed, _ := s.Seen("a", "Dana Lee", "", at(300)); !changed || text("a") != "" {
		t.Fatalf("a draft that went on the phone stayed: %q", text("a"))
	}
	// A draft with a file was never the messenger's: its saying "none"
	// does not take it, but a draft written on another device replaces it.
	if _, err := s.Set(Draft{Chat: "b", Text: "minutes", File: "/x/minutes.pdf", At: 100_000}); err != nil {
		t.Fatal(err)
	}
	if changed, _ := s.Seen("b", "Book club", "", at(400)); changed {
		t.Fatal("no draft on the messenger took a draft with a file")
	}
	if changed, _ := s.Seen("b", "Book club", "typed on the phone", at(400)); !changed || text("b") != "typed on the phone" {
		t.Fatalf("a draft of another device did not replace: %q", text("b"))
	}
	if d, _, _ := s.Get("b"); d.File != "" {
		t.Fatalf("it kept the file: %+v", d)
	}
}

// An older word of the messenger is not written over a change noted since:
// newer is asked under the file's lock, so a writer that notes its change
// and then waits for the lock is never written over. Here the phone took a
// draft away, and a chat list read before still has it, and nothing is left
// here to hold its time against.
func TestSeenUnlessAsksUnderTheLock(t *testing.T) {
	dir := t.TempDir()
	s := Open(dir)
	if _, err := s.Seen("a", "Dana Lee", "from the phone", time.Unix(100, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Seen("a", "Dana Lee", "", time.Unix(200, 0)); err != nil {
		t.Fatal(err)
	}
	held := func() bool {
		f, err := os.OpenFile(filepath.Join(dir, File+".lock"), os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		}
		return err != nil
	}
	asked := false
	changed, err := s.SeenUnless("a", "Dana Lee", "from the phone", time.Unix(100, 0), func() bool {
		asked = true
		if !held() {
			t.Error("asked without the file's lock")
		}
		return true
	})
	if err != nil || changed || !asked {
		t.Fatalf("changed %v, asked %v: %v", changed, asked, err)
	}
	if d, ok, _ := s.Get("a"); ok {
		t.Fatalf("the older word was written over the newer: %+v", d)
	}
	// With nothing newer, what the messenger says is written.
	if changed, _ := s.SeenUnless("a", "Dana Lee", "typed again", time.Unix(300, 0), func() bool { return false }); !changed {
		t.Fatal("a draft with nothing newer was not written")
	}
}

// fake is a tool with two accounts, each with a saved chat, and a send that
// only writes down what it was asked.
type fake struct {
	cmd    Command
	out    bytes.Buffer
	json   bool
	mode   out.Mode
	stores map[string]*Store
	sent   []string
	fail   error
}

func newFake(t *testing.T) *fake {
	t.Helper()
	dir := t.TempDir()
	f := &fake{stores: map[string]*Store{"Home": Open(filepath.Join(dir, "Home")), "Work": Open(filepath.Join(dir, "Work"))}}
	chats := map[string]map[string]Chat{
		"Home": {"dana lee": {ID: "user7", Name: "Dana Lee"}, "user7": {ID: "user7", Name: "Dana Lee"}, "book club": {ID: "chat9", Name: "Book club"}},
		"Work": {"riley park": {ID: "user8", Name: "Riley Park"}, "user7": {ID: "user7", Name: "Dana at work"}},
	}
	f.cmd = Command{
		Tool: "tgcli", Messenger: "Telegram", AccountEnv: "DRAFT_TEST_ACCOUNT", JSON: &f.json, Mode: &f.mode, Out: &f.out,
		Accounts: func(sel string) ([]Account, error) {
			var accts []Account
			for _, name := range []string{"Home", "Work"} {
				if sel == "" || sel == name {
					accts = append(accts, Account{Name: name, Store: f.stores[name]})
				}
			}
			if len(accts) == 0 {
				return nil, out.NotFound(errors.New("no such account"))
			}
			return accts, nil
		},
		Find: func(sel, to string) (string, Chat, error) {
			var in []string
			for _, name := range []string{"Home", "Work"} {
				if _, ok := chats[name][strings.ToLower(to)]; ok && (sel == "" || sel == name) {
					in = append(in, name)
				}
			}
			switch len(in) {
			case 0:
				return "", Chat{}, out.NotFound(errors.New("no saved chat is " + to))
			case 1:
				return in[0], chats[in[0]][strings.ToLower(to)], nil
			}
			return "", Chat{}, out.Ambiguous(errors.New("a chat in several accounts"))
		},
		Send: func(account string, d Draft) (any, error) {
			if f.fail != nil {
				return nil, f.fail
			}
			f.sent = append(f.sent, account+"|"+d.Chat+"|"+d.Text+"|"+d.File)
			return map[string]any{"id": "M1", "chat": d.Chat}, nil
		},
	}
	return f
}

// run runs `draft <args>` and returns what it printed.
func (f *fake) run(args ...string) (string, error) {
	f.out.Reset()
	f.json, f.mode = false, out.Mode{}
	var rest []string
	for _, a := range args {
		switch a {
		case "--json":
			f.json, f.mode.JSON = true, true
		case "--ids-only":
			f.json, f.mode.IDsOnly = true, true
		case "--count":
			f.json, f.mode.Count = true, true
		default:
			rest = append(rest, a)
		}
	}
	cmd := f.cmd.Cmd()
	cmd.SetArgs(rest)
	err := cmd.Execute()
	return f.out.String(), err
}

func data[T any](t *testing.T, printed string) T {
	t.Helper()
	var env struct {
		OK   bool `json:"ok"`
		Data T    `json:"data"`
	}
	if err := json.Unmarshal([]byte(printed), &env); err != nil || !env.OK {
		t.Fatalf("printed %q (%v)", printed, err)
	}
	return env.Data
}

func TestCreateListShowEditDelete(t *testing.T) {
	f := newFake(t)
	printed, err := f.run("create", "--to", "Dana Lee", "--message", "Lunch at one?", "--json")
	if err != nil {
		t.Fatal(err)
	}
	made := data[saved](t, printed)
	if made.ID != "Home/user7" || made.Account != "Home" || made.Chat != "user7" || made.Name != "Dana Lee" ||
		made.Text != "Lunch at one?" || made.File != "" || made.Replaced || made.At == 0 {
		t.Fatalf("created %+v", made)
	}
	// A second draft for the chat replaces the first, and says so.
	printed, err = f.run("create", "--to", "user7", "--account", "Home", "--message", "Lunch at two?")
	if err != nil || !strings.Contains(printed, "It replaced the draft the chat had.") || !strings.Contains(printed, "Nothing was sent") ||
		!strings.Contains(printed, "on this computer only") {
		t.Fatalf("printed %q (%v)", printed, err)
	}
	if printed, _ = f.run("create", "--to", "Dana Lee", "--message", "Lunch at two?", "--json"); !data[saved](t, printed).Replaced {
		t.Fatalf("not said to have replaced: %s", printed)
	}
	// A chat two accounts have needs --account; an unknown one is refused.
	if _, err := f.run("create", "--to", "user7", "--message", "x"); out.ExitCode(err) != out.ExitAmbiguous {
		t.Fatalf("a chat in two accounts: %v", err)
	}
	if _, err := f.run("create", "--to", "Nobody", "--message", "x"); out.ExitCode(err) != out.ExitNotFound {
		t.Fatalf("an unknown chat: %v", err)
	}
	if _, err := f.run("create", "--to", "Dana Lee"); err == nil {
		t.Fatal("a draft with nothing in it was saved")
	}
	if _, err := f.run("create", "--to", "Dana Lee", "--message", "a", "--caption", "b"); err == nil {
		t.Fatal("a message and a caption were both taken")
	}

	// A file, with its caption; a file that is not there is refused.
	file := filepath.Join(t.TempDir(), "minutes.pdf")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.run("create", "--to", "Book club", "--file", file+".none"); err == nil {
		t.Fatal("a file that is not there was drafted")
	}
	if _, err := f.run("create", "--to", "Book club", "--file", file, "--caption", "Minutes"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.run("create", "--to", "Riley Park", "--message", "At work"); err != nil {
		t.Fatal(err)
	}

	printed, _ = f.run("list", "--json")
	rows := map[string]Row{}
	for _, r := range data[[]Row](t, printed) {
		rows[r.ID] = r
	}
	if len(rows) != 3 || rows["Work/user8"].Name != "Riley Park" || rows["Home/chat9"].File != file || rows["Home/chat9"].Text != "Minutes" || rows["Home/user7"].Text != "Lunch at two?" {
		t.Fatalf("listed %+v", rows)
	}
	printed, _ = f.run("list", "--account", "Home", "--ids-only")
	if ids := strings.Fields(printed); len(ids) != 2 || !slices.Contains(ids, "Home/chat9") || !slices.Contains(ids, "Home/user7") {
		t.Fatalf("ids %q", printed)
	}
	if printed, _ = f.run("list", "--count"); printed != "3\n" {
		t.Fatalf("count %q", printed)
	}
	if printed, _ = f.run("list"); !strings.Contains(printed, "[minutes.pdf] Minutes") || !strings.Contains(printed, "Dana Lee") {
		t.Fatalf("the table: %q", printed)
	}

	printed, _ = f.run("show", "Home/user7", "--json")
	if got := data[Row](t, printed); got.Text != "Lunch at two?" || got.Cloud {
		t.Fatalf("shown %+v", got)
	}
	// The chat's id alone names its draft where one account has one.
	if printed, err = f.run("show", "chat9"); err != nil || !strings.Contains(printed, "Draft for Book club") || !strings.Contains(printed, "File: "+file) {
		t.Fatalf("shown %q (%v)", printed, err)
	}
	if _, err := f.run("show", "Home/nobody"); out.ExitCode(err) != out.ExitNotFound {
		t.Fatalf("no such draft: %v", err)
	}

	if _, err := f.run("edit", "Home/user7"); err == nil {
		t.Fatal("an edit that changes nothing was taken")
	}
	if printed, err = f.run("edit", "Home/user7", "--message", "Lunch at three?", "--json"); err != nil || data[saved](t, printed).Text != "Lunch at three?" {
		t.Fatalf("edited %q (%v)", printed, err)
	}
	// Only the caption, and only the file: the other stays.
	f.run("edit", "Home/chat9", "--caption", "The minutes")
	if d, _, _ := f.stores["Home"].Get("chat9"); d.Text != "The minutes" || d.File != file {
		t.Fatalf("after --caption: %+v", d)
	}
	other := filepath.Join(filepath.Dir(file), "minutes-v2.pdf")
	os.WriteFile(other, []byte("y"), 0o600)
	f.run("edit", "Home/chat9", "--file", other)
	if d, _, _ := f.stores["Home"].Get("chat9"); d.Text != "The minutes" || d.File != other {
		t.Fatalf("after --file: %+v", d)
	}
	if _, err := f.run("edit", "Home/user7", "--message", "  "); err == nil {
		t.Fatal("a draft was emptied by an edit")
	}

	// One wrong id deletes nothing.
	if _, err := f.run("delete", "Home/user7", "Home/nobody"); err == nil {
		t.Fatal("a wrong id was deleted")
	}
	if _, ok, _ := f.stores["Home"].Get("user7"); !ok {
		t.Fatal("a draft went with a wrong id beside it")
	}
	if printed, err = f.run("delete", "Home/user7", "Work/user8"); err != nil || !strings.Contains(printed, "Deleted the draft for Dana Lee.") {
		t.Fatalf("deleted %q (%v)", printed, err)
	}
	if printed, _ = f.run("list", "--count"); printed != "1\n" {
		t.Fatalf("left: %q", printed)
	}
	if len(f.sent) != 0 {
		t.Fatalf("something was sent: %v", f.sent)
	}
}

func TestSendGoesOnceAndAFailureKeepsTheDraft(t *testing.T) {
	f := newFake(t)
	f.run("create", "--to", "Dana Lee", "--message", "Lunch at one?")
	f.fail = errors.New("not connected")
	if _, err := f.run("send", "Home/user7"); err == nil || !strings.Contains(err.Error(), "still a draft") {
		t.Fatalf("a send that failed: %v", err)
	}
	if d, ok, _ := f.stores["Home"].Get("user7"); !ok || d.Text != "Lunch at one?" {
		t.Fatalf("the draft after a send that failed: %+v", d)
	}
	f.fail = nil
	printed, err := f.run("send", "Home/user7", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if got := data[map[string]any](t, printed); got["id"] != "M1" || got["chat"] != "user7" {
		t.Fatalf("answered %v", got)
	}
	if len(f.sent) != 1 || f.sent[0] != "Home|user7|Lunch at one?|" {
		t.Fatalf("sent %v", f.sent)
	}
	if _, ok, _ := f.stores["Home"].Get("user7"); ok {
		t.Fatal("the draft stayed after it was sent")
	}
	if _, err := f.run("send", "Home/user7"); out.ExitCode(err) != out.ExitNotFound || len(f.sent) != 1 {
		t.Fatalf("sent again: %v, %v", err, f.sent)
	}
}

// A draft is sent by the revision that was shown (the app's message box):
// one written anew since (by the sync, another device, another program) is
// neither sent nor changed in its place. An edit of the one shown answers
// the revision a send then takes; the same words and file are the same
// revision.
func TestASendByRevisionSendsOnlyTheDraftShown(t *testing.T) {
	f := newFake(t)
	f.run("create", "--to", "Dana Lee", "--message", "Lunch at one?")
	printed, _ := f.run("show", "Home/user7", "--json")
	shown := data[Row](t, printed)
	if shown.Rev == "" || shown.Rev != (Draft{Chat: "user7", Text: "Lunch at one?", At: 1}).Rev() ||
		shown.Rev == (Draft{Chat: "user7", Text: "Lunch at one!"}).Rev() || shown.Rev == (Draft{Chat: "user7", Text: "Lunch at one?", File: "/x"}).Rev() {
		t.Fatalf("revision %q", shown.Rev)
	}
	// Written anew while it is shown: the same words, and a file now.
	file := filepath.Join(t.TempDir(), "menu.pdf")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.run("create", "--to", "Dana Lee", "--file", file, "--caption", "Lunch at one?"); err != nil {
		t.Fatal(err)
	}
	_, err := f.run("send", "Home/user7", "--rev", shown.Rev)
	if e := out.Describe(err); err == nil || e.Code != "changed" || e.Exit != out.ExitError ||
		!strings.HasPrefix(err.Error(), "not sent: the draft Home/user7 changed since it was read") || !strings.Contains(e.Hint, "draft show") {
		t.Fatalf("a send of a draft written anew: %v (%+v)", err, e)
	}
	if len(f.sent) != 0 {
		t.Fatalf("sent %v", f.sent)
	}
	if _, err := f.run("edit", "Home/user7", "--rev", shown.Rev, "--message", "Lunch at two?"); out.Describe(err).Code != "changed" {
		t.Fatalf("an edit of a draft written anew: %v", err)
	}
	if d, ok, _ := f.stores["Home"].Get("user7"); !ok || d.File != file || d.Text != "Lunch at one?" {
		t.Fatalf("the draft written anew is not as it was written: %+v", d)
	}
	// Shown again, changed and sent: the edit answers the revision to send,
	// and the one before it no longer sends.
	printed, _ = f.run("show", "Home/user7", "--json")
	now := data[Row](t, printed)
	printed, err = f.run("edit", "Home/user7", "--rev", now.Rev, "--caption", "Lunch at two?", "--json")
	if err != nil {
		t.Fatal(err)
	}
	edited := data[saved](t, printed)
	if edited.Rev == now.Rev || edited.File != file || edited.Text != "Lunch at two?" {
		t.Fatalf("edited %+v", edited)
	}
	if _, err := f.run("send", "Home/user7", "--rev", now.Rev); out.Describe(err).Code != "changed" || len(f.sent) != 0 {
		t.Fatalf("a send by the revision before the edit: %v, sent %v", err, f.sent)
	}
	if _, err := f.run("send", "Home/user7", "--rev", edited.Rev); err != nil {
		t.Fatal(err)
	}
	if len(f.sent) != 1 || f.sent[0] != "Home|user7|Lunch at two?|"+file {
		t.Fatalf("sent %v", f.sent)
	}
	// The store: a revision that is not the draft's takes nothing.
	s := f.stores["Home"]
	if _, err := s.Set(Draft{Chat: "a", Text: "one", At: 1}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.Take("a", (Draft{Chat: "a", Text: "two"}).Rev()); ok || !errors.Is(err, ErrChanged) {
		t.Fatalf("taken by another revision: %v %v", ok, err)
	}
	if d, ok, err := s.Take("a", (Draft{Chat: "a", Text: "one"}).Rev()); !ok || err != nil || d.Text != "one" {
		t.Fatalf("not taken by its revision: %+v %v %v", d, ok, err)
	}
}

// An edit by revision is checked again as it is saved (Store.SetIf): a
// draft written between the edit's read and its save, by the sync or
// another program, stays as it was written, and the edit fails "changed".
func TestAnEditByRevisionLeavesADraftWrittenMeanwhile(t *testing.T) {
	f := newFake(t)
	f.run("create", "--to", "Dana Lee", "--message", "Lunch at one?")
	printed, _ := f.run("show", "Home/user7", "--json")
	shown := data[Row](t, printed)
	// The edit asks for the accounts to read the draft, then to save it:
	// the sync writes the chat's draft anew in between.
	accounts, calls := f.cmd.Accounts, 0
	f.cmd.Accounts = func(sel string) ([]Account, error) {
		if calls++; calls == 2 {
			if _, err := f.stores["Home"].Set(Draft{Chat: "user7", Name: "Dana Lee", Text: "Lunch at noon?", At: 2}); err != nil {
				t.Fatal(err)
			}
		}
		return accounts(sel)
	}
	_, err := f.run("edit", "Home/user7", "--rev", shown.Rev, "--message", "Lunch at two?")
	if e := out.Describe(err); calls != 2 || e.Code != "changed" || !strings.HasPrefix(err.Error(), "not changed: the draft Home/user7 changed since it was read") {
		t.Fatalf("an edit over a draft written meanwhile (accounts asked %d times): %v (%+v)", calls, err, e)
	}
	if d, _, _ := f.stores["Home"].Get("user7"); d.Text != "Lunch at noon?" {
		t.Fatalf("the draft written meanwhile became %+v", d)
	}
	// The store: by revision, a draft is saved over that revision alone,
	// never over another or over none, and answers the one it replaced.
	s := f.stores["Work"]
	one := Draft{Chat: "a", Text: "one", At: 1}
	if _, err := s.Set(one); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.SetIf(Draft{Chat: "a", Text: "three"}, (Draft{Chat: "a", Text: "two"}).Rev()); !errors.Is(err, ErrChanged) {
		t.Fatalf("saved over another revision: %v", err)
	}
	if _, _, err := s.SetIf(Draft{Chat: "b", Text: "three"}, one.Rev()); !errors.Is(err, ErrChanged) {
		t.Fatalf("saved where there was no draft: %v", err)
	}
	if was, replaced, err := s.SetIf(Draft{Chat: "a", Text: "three", At: 3}, one.Rev()); err != nil || !replaced || was != one {
		t.Fatalf("not saved over its revision: %+v %v %v", was, replaced, err)
	}
	if list, err := s.List(); err != nil || len(list) != 1 || list[0].Text != "three" {
		t.Fatalf("drafts %+v (%v)", list, err)
	}
}

// A send that failed after the message went out, and one that found the
// messenger's own draft taken away, leave no draft to send again: as the
// tool's send said it, and as a running sync's answer carries it (a word
// beside the error's text).
func TestASendThatWentOrFoundNoDraftIsNotPutBack(t *testing.T) {
	for _, c := range []struct {
		fail             error
		says, code, hint string
		exit             int
	}{
		{Sent(errors.New("sent as message 5, but not saved: disk full")), "sent, and no longer a draft: sent as message 5", "sent", "do not send it again", out.ExitError},
		{Marked(Mark(fmt.Errorf("in the sync: %w", Sent(errors.New("x")))), errors.New("sent at 7, but not saved")), "sent, and no longer a draft: sent at 7", "sent", "do not send it again", out.ExitError},
		{Gone(errors.New("the chat's draft was taken away on another device")), "not sent, and no longer a draft: ", "not_found", "", out.ExitNotFound},
	} {
		f := newFake(t)
		f.run("create", "--to", "Dana Lee", "--message", "Lunch at one?")
		f.fail = c.fail
		_, err := f.run("send", "Home/user7")
		if e := out.Describe(err); err == nil || !strings.HasPrefix(err.Error(), c.says) || e.Code != c.code || !strings.Contains(e.Hint, c.hint) || e.Exit != c.exit {
			t.Fatalf("%v: answered %v (%+v)", c.fail, err, e)
		}
		if d, ok, _ := f.stores["Home"].Get("user7"); ok {
			t.Fatalf("%v: the draft is back, to be sent again: %+v", c.fail, d)
		}
		// Asked again, there is nothing to send.
		f.fail = nil
		if _, err := f.run("send", "Home/user7"); out.ExitCode(err) != out.ExitNotFound || len(f.sent) != 0 {
			t.Fatalf("%v: a second send: %v, sent %v", c.fail, err, f.sent)
		}
	}
	if Mark(errors.New("x")) != "" || Marked("sent", nil) != nil || Mark(Marked("other", errors.New("x"))) != "" {
		t.Fatal("a mark where there is none")
	}
}

// `draft list` says each draft's chat as listed, and `draft show` as read.
func TestSources(t *testing.T) {
	f := newFake(t)
	file := filepath.Join(t.TempDir(), "sources.jsonl")
	t.Setenv(sources.Env, file)
	f.run("create", "--to", "Dana Lee", "--message", "Lunch at one?")
	if _, err := os.Stat(file); err == nil {
		t.Fatal("writing a draft said a source")
	}
	f.run("list")
	f.run("show", "Home/user7", "--json")
	f.run("delete", "Home/user7")
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 2 {
		t.Fatalf("lines: %q", raw)
	}
	for i, how := range []string{"listed", "read"} {
		var l struct {
			App, ID, How, Title, Text string
			At                        int64
		}
		if err := json.Unmarshal([]byte(lines[i]), &l); err != nil {
			t.Fatal(err)
		}
		if l.App != "tgcli" || l.ID != "Home/user7" || l.How != how || l.Title != "Dana Lee" || l.Text != "Lunch at one?" || l.At == 0 {
			t.Fatalf("line %d: %+v", i, l)
		}
	}
}

// A tool whose draft is the messenger's too writes and removes it through
// its own calls, and the answer says where the draft is.
func TestSaveAndRemoveCanBeTheTools(t *testing.T) {
	f := newFake(t)
	var asked []string
	f.cmd.Save = func(account string, d Draft, rev string) (Draft, bool, error) {
		asked = append(asked, "save "+account+" "+d.Chat+" "+d.Text)
		d.Cloud = true
		_, replaced, err := f.stores[account].SetIf(d, rev)
		return d, replaced, err
	}
	f.cmd.Remove = func(account string, d Draft) error {
		asked = append(asked, "remove "+account+" "+d.Chat)
		_, err := f.stores[account].Delete(d.Chat)
		return err
	}
	printed, err := f.run("create", "--to", "Dana Lee", "--message", "Lunch?")
	if err != nil || !strings.Contains(printed, "on Telegram too") {
		t.Fatalf("printed %q (%v)", printed, err)
	}
	f.run("edit", "Home/user7", "--message", "Dinner?")
	f.run("delete", "Home/user7")
	if got := strings.Join(asked, "; "); got != "save Home user7 Lunch?; save Home user7 Dinner?; remove Home user7" {
		t.Fatalf("asked %q", got)
	}
}

func TestReplyToDraftLifecycleAndRevStability(t *testing.T) {
	// Without ReplyTo, Rev() matches the legacy hash (chat\0file\0text); with ReplyTo, it changes.
	base := Draft{Chat: "user7", Text: "Hello"}
	withReply := Draft{Chat: "user7", Text: "Hello", ReplyTo: "M1"}
	withOther := Draft{Chat: "user7", Text: "Hello", ReplyTo: "M2"}
	if base.Rev() == withReply.Rev() || withReply.Rev() == withOther.Rev() {
		t.Fatalf("revs did not distinguish reply_to: base=%s r1=%s r2=%s", base.Rev(), withReply.Rev(), withOther.Rev())
	}

	// Without CheckReplyTo, --reply-to is not offered on create/edit.
	fNo := newFake(t)
	if _, err := fNo.run("create", "--to", "Dana Lee", "--message", "Hi", "--reply-to", "M1"); err == nil {
		t.Fatal("expected unknown flag error when CheckReplyTo is nil")
	}

	// With CheckReplyTo enabled, create/show/edit/clear/send propagate ReplyTo and validate targets.
	f := newFake(t)
	var gotReply []string
	f.cmd.CheckReplyTo = func(account, chat, id string) error {
		if id == "BAD" {
			return out.NotFound(errors.New("no message BAD"))
		}
		return nil
	}
	f.cmd.Send = func(account string, d Draft) (any, error) {
		gotReply = append(gotReply, d.ReplyTo)
		return map[string]any{"id": "M9", "chat": d.Chat}, nil
	}
	if _, err := f.run("create", "--to", "Dana Lee", "--message", "Hi", "--reply-to", "BAD"); out.ExitCode(err) != out.ExitNotFound {
		t.Fatalf("bad reply target on create: %v", err)
	}
	printed, err := f.run("create", "--to", "Dana Lee", "--message", "Hi", "--reply-to", "M1", "--json")
	if err != nil {
		t.Fatal(err)
	}
	created := data[saved](t, printed)
	if created.ReplyTo != "M1" || created.Rev != (Draft{Chat: "user7", Text: "Hi", ReplyTo: "M1"}).Rev() || created.Rev == (Draft{Chat: "user7", Text: "Hi"}).Rev() {
		t.Fatalf("created = %+v", created)
	}
	if tty, err := f.run("show", "Home/user7"); err != nil || !strings.Contains(tty, "Reply to: M1") {
		t.Fatalf("show tty = %q (%v)", tty, err)
	}
	// Editing only --reply-to succeeds, changes rev, and rejects bad target.
	if _, err := f.run("edit", "Home/user7", "--reply-to", "BAD"); out.ExitCode(err) != out.ExitNotFound {
		t.Fatalf("bad reply target on edit: %v", err)
	}
	printed, err = f.run("edit", "Home/user7", "--rev", created.Rev, "--reply-to", "M2", "--json")
	if err != nil {
		t.Fatal(err)
	}
	edited := data[saved](t, printed)
	if edited.ReplyTo != "M2" || edited.Rev == created.Rev {
		t.Fatalf("edited = %+v", edited)
	}
	// Clearing with --reply-to "" works and preserves text.
	printed, err = f.run("edit", "Home/user7", "--rev", edited.Rev, "--reply-to", "", "--json")
	if err != nil {
		t.Fatal(err)
	}
	cleared := data[saved](t, printed)
	if cleared.ReplyTo != "" || cleared.Text != "Hi" {
		t.Fatalf("cleared = %+v", cleared)
	}
	// Set again and send.
	printed, err = f.run("edit", "Home/user7", "--rev", cleared.Rev, "--reply-to", "M3", "--json")
	if err != nil {
		t.Fatal(err)
	}
	reapplied := data[saved](t, printed)
	if _, err := f.run("send", "Home/user7", "--rev", reapplied.Rev, "--json"); err != nil {
		t.Fatal(err)
	}
	if len(gotReply) != 1 || gotReply[0] != "M3" {
		t.Fatalf("sent reply_to = %v", gotReply)
	}
}
