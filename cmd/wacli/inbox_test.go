package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/accounts"
	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/archiver"
	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/screen"
	watchpkg "github.com/ferdousbhai/messages-for-omarchy/internal/watch"
)

const (
	maya     = "14155550100@s.whatsapp.net"
	bookClub = "120363000000000009@g.us"
)

// savedAccount is a linked account with two saved chats, as a sync left
// them: Maya wrote last in hers, and the book club's newest message is a
// photo of yours.
func savedAccount(t *testing.T) *rootFlags {
	t.Helper()
	f := testFlags(t)
	reg, err := accounts.Load(f.storeDir, f.archiveDir)
	if err != nil {
		t.Fatal(err)
	}
	a := reg.Add("15551234567@s.whatsapp.net", "+15551234567")
	fakeSession(t, reg.SessionPath(*a), "15551234567:7@s.whatsapp.net")
	if err := reg.Save(); err != nil {
		t.Fatal(err)
	}
	ar, err := archive.Open(archive.Options{Root: reg.ArchiveRoot(*a), Location: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	add := func(jid, name, kind string, rows ...archive.Line) {
		c, _, err := ar.EnsureChat(jid, name, kind, "")
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range rows {
			if _, err := c.Insert(l.Row, func(int) archive.Entry { return l.Entry }); err != nil {
				t.Fatal(err)
			}
		}
	}
	at := func(s int64) time.Time { return time.Unix(1700000000+s, 0).UTC() }
	add(maya, "Maya", "dm",
		archive.Line{Row: archive.Row{ID: "M1", TS: at(0).Unix(), FromMe: true}, Entry: archive.Entry{Time: at(0), Sender: "Alex", Text: "lunch?"}},
		archive.Line{Row: archive.Row{ID: "M2", TS: at(60).Unix(), Sender: maya}, Entry: archive.Entry{Time: at(60), Sender: "Maya", Text: "yes"}},
		archive.Line{Row: archive.Row{ID: "M3", TS: at(120).Unix(), Sender: maya}, Entry: archive.Entry{Time: at(120), Sender: "Maya", Text: "at one"}},
	)
	add(bookClub, "Book club", "group",
		archive.Line{Row: archive.Row{ID: "B1", TS: at(30).Unix(), Sender: maya}, Entry: archive.Entry{Time: at(30), Sender: "Maya", Text: "next week"}},
		archive.Line{Row: archive.Row{ID: "B2", TS: at(90).Unix(), FromMe: true}, Entry: archive.Entry{Time: at(90), Sender: "Alex", Omitted: "image omitted"}},
	)
	if err := ar.FlushAll(); err != nil {
		t.Fatal(err)
	}
	// What the sync keeps beside the chats: Maya's is unread, and the book
	// club waits in the Screener.
	if err := os.WriteFile(filepath.Join(ar.Root(), ".wacli", "unread.json"), []byte(`["`+maya+`"]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := archiver.OpenScreener(ar.Root()).Arrived(bookClub); err != nil {
		t.Fatal(err)
	}
	return f
}

// run runs wacli with args on f's folders and returns what it printed.
func run(t *testing.T, f *rootFlags, args ...string) (string, error) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = stdout }()
	got := make(chan string)
	go func() {
		data, _ := io.ReadAll(r)
		got <- string(data)
	}()
	root := newRoot()
	root.SetArgs(append([]string{"--store", f.storeDir, "--dir", f.archiveDir}, args...))
	err = root.Execute()
	w.Close()
	return <-got, err
}

func decode[T any](t *testing.T, printed string) T {
	t.Helper()
	var env struct {
		Success bool `json:"ok"`
		Data    T
	}
	if err := json.Unmarshal([]byte(printed), &env); err != nil || !env.Success {
		t.Fatalf("printed %q (%v)", printed, err)
	}
	return env.Data
}

func TestMessagesPrintsAChatAsWatchWould(t *testing.T) {
	f := savedAccount(t)
	printed, err := run(t, f, "messages", "--chat", "maya", "--json")
	if err != nil {
		t.Fatal(err)
	}
	msgs := decode[[]watchpkg.Line](t, printed)
	if len(msgs) != 3 || msgs[0].ID != "M1" || msgs[2].ID != "M3" {
		t.Fatalf("messages %+v: the three, oldest first", msgs)
	}
	m := msgs[2]
	if m.Source != "whatsapp" || m.Account != "+15551234567" || m.Thread != maya || m.Chat != "Maya" || m.From != "Maya" ||
		m.FromMe || m.Kind != "text" || m.Text != "at one" || m.At != 1700000120000 || !strings.HasSuffix(m.Ref, "WhatsApp Chat - Maya/_chat.txt") {
		t.Fatalf("the newest message is %+v", m)
	}
	if !msgs[0].FromMe {
		t.Fatalf("your own message is %+v", msgs[0])
	}

	// The newest two, then further back from the older one's time: that
	// one comes again, to be told by its ID.
	printed, _ = run(t, f, "messages", "--chat", maya, "--limit", "2", "--json")
	if page := decode[[]watchpkg.Line](t, printed); len(page) != 2 || page[0].ID != "M2" {
		t.Fatalf("--limit 2: %+v", page)
	}
	printed, _ = run(t, f, "messages", "--chat", maya, "--limit", "2", "--before", "1700000060000", "--json")
	if page := decode[[]watchpkg.Line](t, printed); len(page) != 2 || page[0].ID != "M1" || page[1].ID != "M2" {
		t.Fatalf("--before: %+v", page)
	}

	// For people: a line each, and a file that was not saved says so.
	printed, err = run(t, f, "messages", "--chat", "Book club")
	if err != nil || !strings.Contains(printed, "Maya: next week") || !strings.Contains(printed, "Alex: (media not saved)") {
		t.Fatalf("printed %q (%v)", printed, err)
	}
	if _, err := run(t, f, "messages", "--chat", "Nobody"); err == nil {
		t.Fatal("a chat that isn't saved was printed")
	}
}

func TestChatsSayWhatAnInboxNeeds(t *testing.T) {
	f := savedAccount(t)
	printed, err := run(t, f, "chats", "--json")
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]chatRow{}
	for _, r := range decode[[]chatRow](t, printed) {
		rows[r.Name] = r
	}
	if rows["Maya"].Muted {
		t.Fatalf("Maya's row is muted with nothing written down: %+v", rows["Maya"])
	}
	// The sync wrote down that her chat is muted on the phone: unread still, and said to be quiet.
	root := filepath.Join(f.archiveDir, "+15551234567")
	if err := os.WriteFile(filepath.Join(root, ".wacli", "unread-quiet.json"), []byte(`["`+maya+`","`+bookClub+`"]`), 0o600); err != nil {
		t.Fatal(err)
	}
	printed, _ = run(t, f, "chats", "--json")
	for _, r := range decode[[]chatRow](t, printed) {
		// A chat that is not unread is not a muted unread one, whatever the file says.
		if r.Muted != (r.Name == "Maya") || (r.Name == "Maya" && !r.Unread) {
			t.Fatalf("%s: unread %v, muted %v", r.Name, r.Unread, r.Muted)
		}
	}
	m, b := rows["Maya"], rows["Book club"]
	if m.ID != maya || m.JID != maya || !m.Unread || m.Screen != screen.In || m.LastFrom != "Maya" || m.LastFromMe || m.LastKind != "text" || m.LastText != "at one" {
		t.Fatalf("Maya's row: %+v", m)
	}
	if b.ID != bookClub || b.Unread || b.Screen != screen.Waiting || !b.LastFromMe || b.LastKind != "media" || b.LastText != "" {
		t.Fatalf("the book club's row: %+v", b)
	}
}

func TestScreenerCommandDecidesBesideTheSync(t *testing.T) {
	f := savedAccount(t)
	printed, err := run(t, f, "screener", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if rows := decode[[]screen.Row](t, printed); len(rows) != 1 || rows[0] != (screen.Row{Account: "+15551234567", ID: bookClub, Name: "Book club", State: screen.Waiting}) {
		t.Fatalf("waiting: %+v", rows)
	}
	if _, err := run(t, f, "screener", "refuse", "book club"); err != nil {
		t.Fatal(err)
	}
	printed, _ = run(t, f, "chats", "--json")
	for _, r := range decode[[]chatRow](t, printed) {
		if r.Name == "Book club" && r.Screen != screen.Out {
			t.Fatalf("after refuse it is %s", r.Screen)
		}
	}
	if _, err := run(t, f, "screener", "approve", bookClub); err != nil {
		t.Fatal(err)
	}
	if printed, _ = run(t, f, "screener"); !strings.Contains(printed, "Nobody is waiting") {
		t.Fatalf("after approve: %q", printed)
	}
}

// Where an agent's harness asked (GHOST_SOURCES), `chats` says each chat it
// lists and `messages` the chat it prints, for people and as JSON alike.
func TestCommandsSayTheChatsTheyShow(t *testing.T) {
	f := savedAccount(t)
	file := filepath.Join(t.TempDir(), "sources.jsonl")
	t.Setenv("GHOST_SOURCES", file)
	if _, err := run(t, f, "chats", "--query", "maya"); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, f, "messages", "--chat", "maya", "--limit", "2", "--json"); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, f, "messages", "--chat", "Nobody"); err == nil {
		t.Fatal("a chat that isn't saved was printed")
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	type line struct {
		App, ID, How, Title, From, Text string
		At                              int64
	}
	var lines []line
	for _, l := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var said line
		if err := json.Unmarshal([]byte(l), &said); err != nil {
			t.Fatalf("line %q: %v", l, err)
		}
		lines = append(lines, said)
	}
	listed := line{App: "wacli", ID: "+15551234567/" + maya, How: "listed", Title: "Maya", Text: "at one", At: 1700000120000}
	read := listed
	read.How = "read"
	if len(lines) != 2 || lines[0] != listed || lines[1] != read {
		t.Fatalf("said %+v", lines)
	}
}

// search reads the folders: every chat or one, newest hit first, and says
// each hit where an agent's harness asked.
func TestSearchReadsTheFolders(t *testing.T) {
	f := savedAccount(t)
	file := filepath.Join(t.TempDir(), "sources.jsonl")
	t.Setenv("GHOST_SOURCES", file)
	printed, err := run(t, f, "search", "AT", "one", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if hits := decode[[]watchpkg.Line](t, printed); len(hits) != 1 || hits[0].ID != "M3" || hits[0].Source != "whatsapp" || hits[0].Thread != maya || hits[0].At != 1700000120000 {
		t.Fatalf("search: %+v", hits)
	}
	printed, _ = run(t, f, "search", "--from", "maya", "--json")
	if hits := decode[[]watchpkg.Line](t, printed); len(hits) != 3 || hits[0].ID != "M3" || hits[2].ID != "B1" {
		t.Fatalf("search --from, newest first over both chats: %+v", hits)
	}
	printed, _ = run(t, f, "search", "--chat", "Book club", "--from", "me", "--ids-only")
	if printed != "B2\n" {
		t.Fatalf("search --chat --from me --ids-only: %q", printed)
	}
	printed, err = run(t, f, "search", "next", "week")
	if err != nil || !strings.Contains(printed, "Book club · Maya  ") || !strings.Contains(printed, "\n  next week\n") {
		t.Fatalf("search for people: %q (%v)", printed, err)
	}
	if _, err := run(t, f, "search", "x", "--chat", "Nobody"); out.ExitCode(err) != out.ExitNotFound || out.Describe(err).Code != "not_found" {
		t.Fatalf("search in a chat that isn't saved: %v", err)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Split(strings.TrimSpace(string(data)), "\n"); len(lines) != 6 ||
		!strings.HasPrefix(lines[0], `{"app":"wacli","id":"+15551234567/`+maya+`#M3","how":"listed","title":"Maya","at":1700000120000,"text":"at one"}`) {
		t.Fatalf("said:\n%s", data)
	}
}

// search puts the chats in order from the ends of their indexes and reads
// them one at a time, newest first, so a chat older than the hits it has is
// never read: a long history is not loaded whole for 25 hits.
func TestSearchReadsNoChatOlderThanItsHits(t *testing.T) {
	f := savedAccount(t)
	ar, err := archive.Open(archive.Options{Root: filepath.Join(f.archiveDir, "+15551234567"), Location: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := ar.EnsureChat("14155550199@s.whatsapp.net", "Old friend", "dm", "")
	if err != nil {
		t.Fatal(err)
	}
	old := time.Unix(1600000000, 0).UTC()
	if _, err := c.Insert(archive.Row{ID: "O1", TS: old.Unix(), Sender: "14155550199@s.whatsapp.net"}, func(int) archive.Entry {
		return archive.Entry{Time: old, Sender: "Old friend", Text: "at one, years ago"}
	}); err != nil {
		t.Fatal(err)
	}
	if err := ar.FlushAll(); err != nil {
		t.Fatal(err)
	}
	// That chat cannot be read at all: a search that read it would say so.
	file := filepath.Join(c.Dir(), archive.ChatFile)
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(file, 0o700); err != nil {
		t.Fatal(err)
	}
	var logged []string
	logf = func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) }
	t.Cleanup(func() { logf = cli.Logf })

	printed, err := run(t, f, "search", "at", "one", "--limit", "1", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if hits := decode[[]watchpkg.Line](t, printed); len(hits) != 1 || hits[0].ID != "M3" {
		t.Fatalf("search --limit 1: %+v", hits)
	}
	if len(logged) != 0 {
		t.Fatalf("search read a chat older than its hit: %q", logged)
	}
	// Asked for every hit, it reads that chat too, and goes on without it.
	printed, err = run(t, f, "search", "at", "one", "--all", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if hits := decode[[]watchpkg.Line](t, printed); len(hits) != 1 || hits[0].ID != "M3" {
		t.Fatalf("search --all: %+v", hits)
	}
	if len(logged) != 1 || !strings.HasPrefix(logged[0], "skipping WhatsApp Chat - Old friend: ") {
		t.Fatalf("logged: %q", logged)
	}
}

// `commands` is the catalogue of every command.
func TestCommandsListsEveryCommand(t *testing.T) {
	printed, err := run(t, &rootFlags{}, "commands", "--json")
	if err != nil {
		t.Fatal(err)
	}
	cat := decode[cli.Catalogue](t, printed)
	var search *cli.CommandInfo
	for i, c := range cat.Commands {
		if c.Name == "search" {
			search = &cat.Commands[i]
		}
	}
	if search == nil || search.Usage != "wacli search [words] [flags]" || len(search.Examples) < 3 || len(search.Flags) != 10 || len(cat.GlobalFlags) < 5 {
		t.Fatalf("the catalogue's search: %+v", search)
	}
}
