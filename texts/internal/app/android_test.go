package app

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
	"github.com/ferdousbhai/messages-for-omarchy/texts/internal/gm"
	"github.com/ferdousbhai/messages-for-omarchy/texts/internal/smsarchiver"
)

// aPhone has a chat of five messages, a group and a sender nobody can
// answer.
func aPhone() *phone {
	p := newPhone("galaxy")
	p.chat("7", sam)
	for i, line := range []string{"Tide's at six", "See you there", "Bring the kettle", "And cups", "Will do"} {
		who := sam
		if i%2 == 1 {
			who = me
		}
		p.says("7", who, day.Add(time.Duration(i)*time.Minute), line)
	}
	p.chat("8", sam, noor)
	p.says("8", noor, day.Add(time.Hour), "Lunch on Friday?")
	bank := p.chat("9", gm.Person{ID: "4", Name: "MYBANK", Number: "MYBANK"})
	bank.ReadOnly, bank.Unread = true, true
	p.says("9", gm.Person{ID: "4", Name: "MYBANK", Number: "MYBANK"}, day.Add(2*time.Hour), "Your statement is ready")
	spam := p.chat("10", gm.Person{ID: "5", Number: "+15550666"})
	spam.Spam = true
	p.says("10", gm.Person{ID: "5", Number: "+15550666"}, day, "You won")
	return p
}

func chatFile(t *testing.T, e *env, p ...string) string {
	t.Helper()
	b, err := os.ReadFile(e.dir(append(p, "_chat.txt")...))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestAuthSavesTheWholeHistory(t *testing.T) {
	e := newEnv(t)
	p := aPhone()
	var sum struct {
		Account         string
		Chats, Messages int
	}
	data(t, e.pair(p, "--name", "galaxy", "--json"), &sum)
	if sum.Account != "galaxy" || sum.Chats != 3 || sum.Messages != 7 {
		t.Errorf("summary: %+v", sum)
	}
	if !strings.Contains(testErr.String(), "🕊️") {
		t.Error("the emoji to tap was not shown")
	}
	text := chatFile(t, e, "galaxy", "Sam Okafor")
	at := -1
	for _, line := range []string{"Sam Okafor: Tide's at six", "You: See you there", "Sam Okafor: Bring the kettle", "You: And cups", "Sam Okafor: Will do"} {
		i := strings.Index(text, line)
		if i <= at {
			t.Fatalf("%q is missing or out of order in\n%s", line, text)
		}
		at = i
	}
	for path, mode := range map[string]os.FileMode{e.dir("galaxy"): 0o700, filepath.Join(e.base, "store", "galaxy", "session.json"): 0o600} {
		if st, err := os.Stat(path); err != nil || st.Mode().Perm() != mode {
			t.Errorf("%s: %v %v", path, st, err)
		}
	}
	var rows []chatRow
	data(t, e.ok("chats", "--json"), &rows)
	got := map[string]chatRow{}
	for _, r := range rows {
		got[r.ID] = r
	}
	if r := got["+15550142"]; r.Name != "Sam Okafor" || r.Kind != "dm" || r.Messages != 5 || !r.Complete || r.LastText != "Will do" || r.Unread {
		t.Errorf("Sam's chat: %+v", r)
	}
	if r := got["g8"]; r.Kind != "group" || r.Name != "Sam Okafor, Noor Haddad" {
		t.Errorf("the group: %+v", r)
	}
	if r := got["MYBANK"]; !r.ReadOnly || !r.Unread || r.Screen != "in" {
		t.Errorf("the bank: %+v", r)
	}
	if len(rows) != 3 {
		t.Errorf("spam was saved: %+v", rows)
	}
	// A second time nothing is new, and only what changed is asked for.
	p.asked = 0
	data(t, e.ok("sync", "--idle-exit", "30ms", "--json"), &sum)
	if sum.Messages != 7 || p.asked != 0 {
		t.Errorf("again: %+v, %d pages asked for", sum, p.asked)
	}
	// What came while this computer was off is added, once.
	for i, line := range []string{"One", "Two", "Three"} {
		p.says("7", sam, day.Add(3*time.Hour+time.Duration(i)*time.Second), line)
	}
	data(t, e.ok("sync", "--idle-exit", "30ms", "--json"), &sum)
	if sum.Messages != 10 {
		t.Errorf("after a gap: %+v", sum)
	}
	if text := chatFile(t, e, "galaxy", "Sam Okafor"); !strings.HasSuffix(strings.TrimSpace(text), "Sam Okafor: Three") || strings.Count(text, "Will do") != 1 {
		t.Errorf("after a gap:\n%s", text)
	}
}

func TestReadCommands(t *testing.T) {
	e := newEnv(t)
	e.pair(aPhone())
	var msgs []watch.Message
	data(t, e.ok("messages", "--chat", "sam okafor", "--limit", "2", "--json"), &msgs)
	if len(msgs) != 2 || msgs[0].Text != "And cups" || !msgs[0].FromMe || msgs[1].Text != "Will do" || msgs[1].Thread != "+15550142" {
		t.Errorf("messages: %+v", msgs)
	}
	data(t, e.ok("messages", "--chat", "+1 (555) 014-2", "--limit", "0", "--json"), &msgs)
	if len(msgs) != 5 {
		t.Errorf("all messages, by number: %d", len(msgs))
	}
	if got := e.ok("search", "kettle"); !strings.Contains(got, "Bring the kettle") {
		t.Errorf("search: %s", got)
	}
	if _, err := e.run("messages", "--chat", "Nobody"); out.ExitCode(err) != out.ExitNotFound {
		t.Errorf("no such chat: %v", err)
	}
	var doc struct{ Problems []string }
	data(t, e.ok("doctor", "--json"), &doc)
	if len(doc.Problems) != 1 || !strings.Contains(doc.Problems[0], "sync is not running") {
		t.Errorf("doctor: %+v", doc)
	}
	if _, err := e.run("watch"); out.ExitCode(err) != out.ExitUnavailable {
		t.Errorf("watch without a sync: %v", err)
	}
}

func TestSend(t *testing.T) {
	e := newEnv(t)
	p := aPhone()
	e.pair(p)
	var sent struct {
		ID, Chat, Thread string
		At               int64
	}
	data(t, e.ok("send", "text", "--to", "Sam Okafor", "--message", "On my way", "--json"), &sent)
	if sent.Thread != "+15550142" || sent.Chat != "Sam Okafor" || sent.ID == "" || sent.At == 0 {
		t.Errorf("sent: %+v", sent)
	}
	if text := chatFile(t, e, "phone", "Sam Okafor"); !strings.Contains(text, "You: On my way") {
		t.Errorf("not saved:\n%s", text)
	}
	// To a number without a chat yet.
	data(t, e.ok("send", "text", "--to", "+1 555 0177 88", "--message", "Hello", "--json"), &sent)
	if sent.Thread != "+1555017788" {
		t.Errorf("a new number: %+v", sent)
	}
	file := filepath.Join(e.base, "minutes.pdf")
	os.WriteFile(file, []byte("pdf"), 0o600)
	e.ok("send", "file", "--to", "Sam Okafor", "--file", file, "--caption", "Minutes")
	if got := p.took(); !slices.Equal(got, []string{"send|7|On my way|.|", "send|9088|Hello|.|", "send|7|Minutes|minutes.pdf|"}) {
		t.Errorf("the phone was asked: %q", got)
	}
	// What can't be sent is refused before the phone is asked.
	for _, args := range [][]string{
		{"--to", "MYBANK", "--message", "x"},
		{"--to", "Nobody", "--message", "x"},
		{"--to", "Sam Okafor", "--message", " "},
		{"--to", "Sam Okafor", "--message", "x", "--reply-to", "101"}, // not RCS
		{"--to", "555 0142", "--message", "x"},                        // no country code
	} {
		if _, err := e.run(append([]string{"send", "text"}, args...)...); err == nil {
			t.Errorf("%q was sent", args)
		}
	}
	if got := p.took(); got != nil {
		t.Errorf("the phone was asked: %q", got)
	}
}

// A message the phone may have sent is never offered again as unsent.
func TestSendThatDoesNotGoWell(t *testing.T) {
	for how, wantDraft := range map[string]bool{"failed": true, "refused": true, "uncertain": false, "silent": false} {
		t.Run(how, func(t *testing.T) {
			if how == "silent" { // the others are answered, however slowly
				old := smsarchiver.SentWait
				smsarchiver.SentWait = 50 * time.Millisecond
				t.Cleanup(func() { smsarchiver.SentWait = old })
			}
			e := newEnv(t)
			p := aPhone()
			e.pair(p)
			p.how = how
			e.ok("draft", "create", "--to", "Sam Okafor", "--message", "Hm")
			if _, err := e.run("draft", "send", "phone/+15550142"); err == nil {
				t.Fatal("no error")
			}
			var rows []map[string]any
			data(t, e.ok("draft", "list", "--json"), &rows)
			if (len(rows) == 1) != wantDraft {
				t.Errorf("drafts left: %v, want one: %v", rows, wantDraft)
			}
			if text := chatFile(t, e, "phone", "Sam Okafor"); strings.Contains(text, "Hm") {
				t.Error("a message that did not go out was saved")
			}
		})
	}
}

// An S25 confirms a text without the id it was sent under.
func TestSendThePhoneConfirmsWithoutItsID(t *testing.T) {
	e := newEnv(t)
	p := aPhone()
	p.says("7", me, day.Add(72*time.Hour), "Yes")
	e.pair(p)
	p.how = "nameless"
	var res struct{ ID string }
	data(t, e.ok("send", "text", "--to", "Sam Okafor", "--message", "Yes", "--json"), &res)
	if want := strconv.Itoa(p.next); res.ID != want {
		t.Errorf("sent as %q, want the new message %q", res.ID, want)
	}
}

// The caller is told not to send again, also when a running sync did it.
func TestUnsureSendThroughTheSync(t *testing.T) {
	old := smsarchiver.SentWait
	smsarchiver.SentWait = 50 * time.Millisecond
	t.Cleanup(func() { smsarchiver.SentWait = old })
	e := newEnv(t)
	p := aPhone()
	e.pair(p)
	stop := e.follow()
	defer stop()
	p.how = "silent"
	_, err := e.run("send", "text", "--to", "Sam Okafor", "--message", "Hm")
	if d := out.Describe(err); err == nil || d.Code != "sent" || !strings.Contains(d.Hint, "Do not send it again") {
		t.Errorf("%v: %+v", err, d)
	}
}

func TestLive(t *testing.T) {
	e := newEnv(t)
	p := aPhone()
	e.pair(p)
	e.follow()
	since := time.Now().Add(-time.Second).UnixMilli()
	got := func(want ...string) string { // watch from since until every want was printed
		t.Helper()
		var all string
		waitFor(t, strings.Join(want, ", "), func() bool {
			all += e.ok("watch", "--since", strconv.FormatInt(since, 10), "--include-mine", "--timeout", "100ms")
			return !slices.ContainsFunc(want, func(w string) bool { return !strings.Contains(all, w) })
		})
		return all
	}
	p.live("7", sam, "Are you up?", nil)
	if s := got("Are you up?"); !strings.Contains(s, `"source":"google-messages"`) || !strings.Contains(s, `"thread":"+15550142"`) {
		t.Errorf("watch: %s", s)
	}
	// Someone new waits in the Screener; writing to them lets them in.
	p.mu.Lock()
	p.chat("20", gm.Person{ID: "6", Number: "+15550999"})
	p.mu.Unlock()
	p.live("20", gm.Person{ID: "6", Number: "+15550999"}, "Parcel for you", nil)
	got("Parcel for you")
	screen := func() string {
		var rows []chatRow
		data(t, e.ok("chats", "--query", "0999", "--json"), &rows)
		return rows[0].Screen
	}
	if s := screen(); s != "waiting" {
		t.Errorf("a stranger's chat: %q", s)
	}
	e.ok("send", "text", "--to", "+15550999", "--message", "Leave it at the door")
	if s := screen(); s != "in" {
		t.Errorf("after an answer: %q", s)
	}
	// An RCS message: a photo that is uploaded when asked, a quote, a
	// reaction, then taken back.
	p.find("8").RCS = true
	m := p.live("8", noor, "Look", func(m *gm.Message) {
		m.RCS, m.ReplyTo = true, "106"
		m.Media = []gm.Media{{Part: "a", Mime: "image/png", Thumb: true, ID: "small"}}
	})
	s := got("Look", "PHOTO")
	if !strings.Contains(s, ".png") || !strings.Contains(s, "Lunch on Friday?") {
		t.Errorf("the photo: %s", s)
	}
	files, _ := filepath.Glob(e.dir("phone", "Sam Okafor, Noor Haddad", "*.png"))
	if len(files) != 1 {
		t.Fatalf("files: %v", files)
	}
	if b, _ := os.ReadFile(files[0]); string(b) != "the whole file" {
		t.Errorf("the photo is %q", b)
	}
	m.Reactions = []gm.Reaction{{Emoji: "👍", People: []string{me.ID, sam.ID}}}
	p.handle(&m)
	var msgs []watch.Message
	waitFor(t, "the reaction", func() bool {
		data(t, e.ok("messages", "--chat", "g8", "--json"), &msgs)
		last := msgs[len(msgs)-1]
		return len(last.Reactions) == 1 && last.Reactions[0].Mine && slices.Contains(last.Reactions[0].From, "Sam Okafor")
	})
	p.took()
	e.ok("react", "--chat", "g8", "--id", m.ID, "--emoji", "🎉")
	e.ok("react", "--chat", "g8", "--id", m.ID, "--remove")
	e.ok("send", "text", "--to", "g8", "--message", "Nice", "--reply-to", m.ID)
	if got := p.took(); !slices.Equal(got, []string{"react|8|" + m.ID + "|🎉|👍", "react|8|" + m.ID + "||👍", "send|8|Nice|.|" + m.ID}) {
		t.Errorf("reactions and a reply: %q", got)
	}
	if _, err := e.run("react", "--chat", "Sam Okafor", "--id", "101", "--emoji", "👍"); err == nil {
		t.Error("a text message was reacted to")
	}
	m.State, m.Text, m.Media, m.Reactions = gm.Retracted, "", nil, nil
	p.handle(&m)
	waitFor(t, "taking it back", func() bool {
		_, err := os.Stat(files[0])
		return errors.Is(err, os.ErrNotExist) && !strings.Contains(chatFile(t, e, "phone", "Sam Okafor, Noor Haddad"), "Look")
	})
	// Read on the phone, then from here.
	p.find("7").Unread = true
	c := *p.find("7")
	p.handle(&c)
	unread := func() bool {
		var rows []chatRow
		data(t, e.ok("chats", "--query", "Sam Okafor", "--json"), &rows)
		i := slices.IndexFunc(rows, func(r chatRow) bool { return r.ID == "+15550142" })
		return rows[i].Unread
	}
	waitFor(t, "unread", unread)
	e.ok("mark-read", "--chat", "Sam Okafor")
	if unread() {
		t.Error("still unread")
	}
	// Deleted on the phone.
	c.Deleted = true
	p.handle(&c)
	waitFor(t, "the chat's end", func() bool { _, err := os.Stat(e.dir("phone", "Sam Okafor")); return errors.Is(err, os.ErrNotExist) })
}

// Each file of a message is one of the chat's.
func TestAMessageWithSeveralFiles(t *testing.T) {
	e := newEnv(t)
	p := aPhone()
	p.files["one"], p.files["two"] = "first picture", "second picture"
	p.says("7", sam, day.Add(3*time.Hour), "Both sides").Media = []gm.Media{
		{Part: "a", ID: "one", Mime: "image/jpeg", Size: 13},
		{Part: "b", ID: "two", Mime: "image/jpeg", Size: 14},
	}
	e.pair(p)
	names, _ := filepath.Glob(e.dir("phone", "Sam Okafor", "*PHOTO*"))
	var got []string
	for _, name := range names {
		b, _ := os.ReadFile(name)
		got = append(got, string(b))
	}
	if !slices.Equal(got, []string{"first picture", "second picture"}) {
		t.Errorf("files %q hold %q\n%s", names, got, chatFile(t, e, "phone", "Sam Okafor"))
	}
}

func TestDeleteAndReport(t *testing.T) {
	e := newEnv(t)
	p := aPhone()
	p.find("8").RCS = true
	e.pair(p)
	e.ok("delete-chat", "--chat", "g8")
	e.ok("report-spam", "--chat", "MYBANK")
	if got := p.took(); !slices.Equal(got, []string{"leave|8", "delete|8", "block|9|true", "delete|9"}) {
		t.Errorf("the phone was asked: %q", got)
	}
	var rows []chatRow
	data(t, e.ok("chats", "--json"), &rows)
	if len(rows) != 1 || rows[0].Name != "Sam Okafor" {
		t.Errorf("left: %+v", rows)
	}
}

func TestSeveralPhones(t *testing.T) {
	e := newEnv(t)
	e.pair(aPhone(), "--name", "galaxy")
	other := newPhone("pixel")
	other.chat("1", noor)
	other.says("1", noor, day, "Work phone?")
	e.pair(other, "--name", "work")
	var rows []chatRow
	data(t, e.ok("chats", "--json"), &rows)
	if len(rows) != 4 {
		t.Errorf("both phones' chats: %d", len(rows))
	}
	data(t, e.ok("chats", "--account", "work", "--json"), &rows)
	if len(rows) != 1 || rows[0].Account != "work" {
		t.Errorf("one phone's chats: %+v", rows)
	}
	if _, err := e.run("send", "text", "--to", "Noor Haddad", "--message", "Hi"); err == nil {
		t.Error("sent without saying from which phone")
	}
	e.ok("send", "text", "--account", "work", "--to", "Noor Haddad", "--message", "Hi")
	if _, err := e.run("auth", "--name", "work"); err == nil {
		t.Error("a name was given twice")
	}
	e.ok("auth", "logout", "--account", "work")
	if isLinked(filepath.Join(e.base, "store", "work")) || !strings.Contains(chatFile(t, e, "work", "Noor Haddad"), "Work phone?") {
		t.Error("logout: the pairing stayed, or the chats went")
	}
	for _, removed := range [][]string{
		{"logout"},
		{"chats", "list"},
		{"screener", "list"},
		{"unarchive"},
	} {
		if _, err := e.run(removed...); err == nil {
			t.Errorf("removed command %v succeeded", removed)
		}
	}
}

// A phone that was replaced numbers its messages anew: they are added to
// the chats of the old one, and nothing is taken for something else.
func TestPhoneReplaced(t *testing.T) {
	e := newEnv(t)
	e.pair(aPhone(), "--name", "galaxy")
	p := newPhone("galaxy-new")
	p.chat("1", sam)
	p.says("1", sam, day.Add(4*time.Minute), "Will do")
	p.says("1", sam, day.Add(5*time.Hour), "New phone?")
	p.chat("7", noor) // the number Sam's chat had
	p.says("7", noor, day.Add(6*time.Hour), "It's Noor")
	e.pair(p, "--account", "galaxy")
	text := chatFile(t, e, "galaxy", "Sam Okafor")
	if strings.Count(text, "Will do") != 1 || !strings.Contains(text, "New phone?") || !strings.Contains(text, "Tide's at six") || strings.Contains(text, "Noor") {
		t.Errorf("Sam's chat:\n%s", text)
	}
	if text := chatFile(t, e, "galaxy", "Noor Haddad"); !strings.Contains(text, "It's Noor") {
		t.Errorf("Noor's chat:\n%s", text)
	}
	e.ok("send", "text", "--to", "Sam Okafor", "--message", "Yes")
	if got := p.took(); !slices.Equal(got, []string{"send|1|Yes|.|"}) {
		t.Errorf("sent: %q", got)
	}
	// The group is only on the old phone: gone there, it goes here alone.
	e.ok("delete-chat", "--chat", "g8")
	if got := p.took(); got != nil {
		t.Errorf("the phone was asked: %q", got)
	}
}

func TestDoctorSaysThePhoneIsSilent(t *testing.T) {
	e := newEnv(t)
	p := aPhone()
	e.pair(p)
	p.mu.Lock()
	p.silent = true
	p.mu.Unlock()
	e.follow()
	problems := func() []string {
		var doc struct{ Problems []string }
		data(t, e.ok("doctor", "--json"), &doc)
		return doc.Problems
	}
	waitFor(t, "the warning", func() bool {
		got := problems()
		return len(got) == 1 && strings.Contains(got[0], "the phone is not answering")
	})
	p.mu.Lock()
	p.silent = false
	p.mu.Unlock()
	p.handle(gm.CatchUp{})
	waitFor(t, "the all-clear", func() bool { return len(problems()) == 0 })
}

func TestPairingEnds(t *testing.T) {
	e := newEnv(t)
	p := aPhone()
	e.pair(p)
	p.kick <- gm.ErrUnpaired
	if _, err := e.run("sync", "--follow"); out.ExitCode(err) != out.ExitNotLinked {
		t.Errorf("the sync ended with %v", err)
	}
	var doc struct{ Problems []string }
	data(t, e.ok("doctor", "--json"), &doc)
	if len(doc.Problems) != 1 || !strings.Contains(doc.Problems[0], "the pairing ended") {
		t.Errorf("doctor: %+v", doc)
	}
	e.pair(p) // the same phone again: the same folder
	data(t, e.ok("doctor", "--json"), &doc)
	if len(doc.Problems) != 1 || !strings.Contains(doc.Problems[0], "sync is not running") {
		t.Errorf("doctor, paired again: %+v", doc)
	}
	if dirs, _ := os.ReadDir(e.dir()); len(slices.DeleteFunc(dirs, func(d os.DirEntry) bool { return !d.IsDir() })) != 1 {
		t.Errorf("folders: %v", dirs)
	}
}
