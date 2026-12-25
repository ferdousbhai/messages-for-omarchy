package search

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
)

const t0 = int64(1700000000000)

func msg(id, chat, from, text string, at int64) watch.Message {
	return watch.Message{Account: "Home", ID: id, Thread: chat + "@x", Chat: chat, From: from, Kind: "text", Text: text, At: at}
}

func TestWhatAHitIs(t *testing.T) {
	m := msg("1", "Book club", "Maya Chen", "The ferry tickets are booked, see you at ONE", t0)
	mine := m
	mine.FromMe, mine.From = true, "Alex"
	direct := watch.Message{Thread: "14155550100@s.whatsapp.net", Chat: "+1 415 555 0100", From: "+1 415 555 0100", Kind: "text", Text: "hi", At: t0}
	group := watch.Message{Thread: "14155550100-1500000000@g.us", Chat: "Trip", From: "Sam", Kind: "text", Text: "hi", At: t0}
	file := watch.Message{Chat: "Maya", From: "Maya", Kind: "media", At: t0}
	for _, c := range []struct {
		name string
		q    Query
		m    watch.Message
		want bool
	}{
		{"every word, any case, any order", Query{Words: []string{"TICKETS", "ferry"}}, m, true},
		{"a word that is not there", Query{Words: []string{"ferry", "train"}}, m, false},
		{"part of a word", Query{Words: []string{"ticket"}}, m, true},
		{"an exact phrase", Query{Exact: "See you at one"}, m, true},
		{"its words apart", Query{Exact: "see you one"}, m, false},
		{"any of", Query{Any: []string{"train", "ferry"}}, m, true},
		{"none of any", Query{Any: []string{"train", "bus"}}, m, false},
		{"none of", Query{Words: []string{"ferry"}, None: []string{"booked"}}, m, false},
		{"none of, absent", Query{Words: []string{"ferry"}, None: []string{"cancelled"}}, m, true},
		{"from part of a name", Query{From: "maya"}, m, true},
		{"from someone else", Query{From: "sam"}, m, false},
		{"from me", Query{From: "me"}, mine, true},
		{"from me, of someone else's", Query{From: "me"}, m, false},
		{"from a number, however written", Query{From: "+1 (415) 555-0100"}, direct, true},
		{"from a number, in a group of that id", Query{From: "4155550100"}, group, false},
		{"since, at that very time", Query{Since: t0}, m, true},
		{"since, later", Query{Since: t0 + 1}, m, false},
		{"before, at that very time", Query{Before: t0}, m, true},
		{"before, earlier", Query{Before: t0 - 1}, m, false},
		{"no words: everything said", Query{}, m, true},
		{"a file without a caption, by who sent it", Query{From: "maya"}, file, true},
		{"a file without a caption, by a word", Query{Words: []string{"maya"}}, file, false},
		{"a system line", Query{}, watch.Message{Kind: "system", Text: "Maya joined"}, false},
		{"a deleted message", Query{}, watch.Message{Kind: "delete"}, false},
	} {
		if got := c.q.normal().Match(c.m); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func chatOf(read *[]string, name string, last int64, msgs ...watch.Message) Chat {
	return Chat{Last: last, Each: func(yield func(watch.Message) bool) error {
		*read = append(*read, name)
		for _, m := range msgs {
			if !yield(m) {
				break
			}
		}
		return nil
	}}
}

func idsOf(hits []watch.Message) string {
	var ids []string
	for _, m := range hits {
		ids = append(ids, m.ID)
	}
	return strings.Join(ids, " ")
}

func TestTheNewestHitsAndNoChatReadForNothing(t *testing.T) {
	var read []string
	chats := func() []Chat {
		read = nil
		return []Chat{
			chatOf(&read, "old", t0+10, msg("o1", "Old", "Sam", "ferry", t0+5), msg("o2", "Old", "Sam", "ferry", t0+10)),
			chatOf(&read, "new", t0+100, msg("n1", "New", "Maya", "ferry", t0+50), msg("n2", "New", "Maya", "bus", t0+90), msg("n3", "New", "Maya", "ferry", t0+100)),
			// A file whose newest message is not known is always read.
			chatOf(&read, "file", 0, msg("f1", "File", "Kim", "ferry", t0+20)),
			chatOf(&read, "mid", t0+60, msg("m1", "Mid", "Kim", "ferry", t0+60)),
		}
	}
	q := Query{Words: []string{"ferry"}}
	hits, more, err := Run(chats(), q, 0)
	if err != nil || more || idsOf(hits) != "n3 m1 n1 f1 o2 o1" {
		t.Fatalf("every hit, newest first: %s (more %v, %v)", idsOf(hits), more, err)
	}
	// Two hits are had once the newest chats are read; the old one is not opened.
	hits, more, _ = Run(chats(), q, 2)
	if idsOf(hits) != "n3 m1" || !more || !slices.Equal(read, []string{"file", "new", "mid"}) {
		t.Fatalf("the newest two: %s (more %v), having read %v", idsOf(hits), more, read)
	}
	// Three: the chat between is read, the old one still is not.
	hits, _, _ = Run(chats(), q, 3)
	if idsOf(hits) != "n3 m1 n1" || !slices.Equal(read, []string{"file", "new", "mid"}) {
		t.Fatalf("the newest three: %s, having read %v", idsOf(hits), read)
	}
	// Nothing older than --since is read.
	hits, more, _ = Run(chats(), Query{Words: []string{"ferry"}, Since: t0 + 55}, 0)
	if idsOf(hits) != "n3 m1" || more || !slices.Equal(read, []string{"file", "new", "mid"}) {
		t.Fatalf("since: %s (more %v), having read %v", idsOf(hits), more, read)
	}
	// A chat that gives its newest first is left once it gave enough.
	seen := 0
	newest := Chat{Last: t0 + 300, NewestFirst: true, Each: func(yield func(watch.Message) bool) error {
		for i := int64(300); i > 0; i-- {
			if seen++; !yield(msg("x", "Big", "Sam", "ferry", t0+i)) {
				break
			}
		}
		return nil
	}}
	hits, more, _ = Run([]Chat{newest}, q, 2)
	if len(hits) != 2 || hits[0].At != t0+300 || hits[1].At != t0+299 || !more || seen != 2 {
		t.Fatalf("newest first: %+v (more %v), having read %d", hits, more, seen)
	}
	seen = 0
	if hits, _, _ = Run([]Chat{newest}, Query{Since: t0 + 298}, 0); len(hits) != 3 || seen != 4 {
		t.Fatalf("newest first, since: %d hits, having read %d", len(hits), seen)
	}
	// Many more hits than asked for: still the newest, in order.
	var many []watch.Message
	for i := range 1000 {
		many = append(many, msg(time.UnixMilli(int64(i)).Format("05.000"), "Big", "Sam", "ferry", t0+int64(i)))
	}
	hits, more, _ = Run([]Chat{chatOf(&read, "big", t0+999, many...)}, q, 3)
	if !more || len(hits) != 3 || hits[0].At != t0+999 || hits[2].At != t0+997 {
		t.Fatalf("of a thousand: %+v", hits)
	}
}

func TestATimeAFlagGave(t *testing.T) {
	day := time.Date(2026, 11, 30, 0, 0, 0, 0, time.Local).UnixMilli()
	for s, want := range map[string]int64{
		"2026-11-30": day, "1700000060000": 1700000060000, "2026-11-30T14:00:00Z": time.Date(2026, 11, 30, 14, 0, 0, 0, time.UTC).UnixMilli(),
		"2026-11-30T14:00:00+02:00": time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC).UnixMilli(),
	} {
		if got, err := ParseTime(s); err != nil || got != want {
			t.Errorf("%s: %d (%v), want %d", s, got, err, want)
		}
	}
	for _, s := range []string{"", "yesterday", "30/11/2026", "-5"} {
		if _, err := ParseTime(s); err == nil || out.Describe(err).Code != "usage" {
			t.Errorf("%q was taken for a time (%v)", s, err)
		}
	}
}

func TestALineIsRuledOutOnlyWhenItSurelyIsNoHit(t *testing.T) {
	plain := []byte(`{"id": 5, "from": "Sam Lee", "text": "The FERRY leaves at one", "text_entities": []}`)
	parts := []byte(`{"id": 6, "text": [ "the fer", {"type": "bold", "text": "ry"} ]}`)
	for _, c := range []struct {
		name string
		q    Query
		raw  []byte
		want bool
	}{
		{"a word that is there, in another case", Query{Words: []string{"ferry"}}, plain, true},
		{"a word that is not", Query{Words: []string{"train"}}, plain, false},
		{"one of two that is not", Query{Words: []string{"ferry", "train"}}, plain, false},
		{"a word JSON may write otherwise is never ruled out", Query{Words: []string{"café"}}, plain, true},
		{"a text in parts is never ruled out", Query{Words: []string{"ferry"}}, parts, true},
		{"a phrase", Query{Exact: "leaves at two"}, plain, false},
		{"any of, none there", Query{Any: []string{"train", "bus"}}, plain, false},
		{"any of, one there", Query{Any: []string{"train", "one"}}, plain, true},
		{"no words", Query{From: "sam"}, plain, true},
	} {
		if got := c.q.normal().Maybe(c.raw); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestTheCommandPrintsHitsAndSaysThem(t *testing.T) {
	sources := filepath.Join(t.TempDir(), "sources.jsonl")
	t.Setenv("GHOST_SOURCES", sources)
	var read []string
	var asked string
	closed := 0
	run := func(args ...string) (string, error) {
		var buf bytes.Buffer
		mode, asJSON := &out.Mode{}, false
		cmd := Command{
			Tool: "wacli", Source: "whatsapp", JSON: &asJSON, Mode: mode, Out: &buf,
			Chats: func(chat string, _ func([]byte) bool) ([]Chat, func(), error) {
				asked = chat
				return []Chat{chatOf(&read, "club", t0+100,
					msg("B1", "Book club", "Maya", "ferry tickets", t0+60_000),
					msg("B2", "Book club", "Alex", "which ferry?", t0+120_000),
					watch.Message{Account: "Home", Thread: "Book club@x", Chat: "Book club", From: "Maya", Kind: "text", Text: "the ferry at one", At: t0 + 180_000},
				)}, func() { closed++ }, nil
			},
		}.Cmd()
		mode.Flags(cmd.Flags())
		cmd.PreRun = func(*subcmd.Command, []string) { asJSON = mode.JSON }
		cmd.SetArgs(args)
		err := cmd.Execute()
		return buf.String(), err
	}

	got, err := run("ferry", "--limit", "2", "--chat", "Book club")
	when := time.UnixMilli(t0 + 180_000).Format("2006-01-02 15:04")
	if err != nil || asked != "Book club" || closed != 1 ||
		!strings.HasPrefix(got, "Book club · Maya  "+when+"  Home  Book club@x  at 1700000180000\n  the ferry at one\nBook club · Alex  ") ||
		!strings.Contains(got, "2 messages, and there may be more: --all, or --before 1700000120000.") {
		t.Fatalf("printed (%v):\n%s", err, got)
	}
	if got, err := run("train"); err != nil || got != "No matches (0).\n" {
		t.Fatalf("no hit: %q (%v)", got, err)
	}

	got, err = run("ferry tickets", "--json")
	var env struct {
		OK          bool
		Data        []watch.Line
		Summary     string
		Breadcrumbs []out.Crumb
		Meta        struct {
			More  bool
			Limit int
		}
	}
	if err := json.Unmarshal([]byte(got), &env); err != nil || !env.OK || len(env.Data) != 1 || env.Data[0].ID != "B1" ||
		env.Data[0].Source != "whatsapp" || env.Summary != "1 message" || env.Meta.More || env.Meta.Limit != 25 || len(env.Breadcrumbs) != 1 {
		t.Fatalf("for a program (%v): %s", err, got)
	}
	// A day leaves itself out of --before, and a time that is none is refused.
	day := time.UnixMilli(t0).Format("2006-01-02")
	if got, _ := run("ferry", "--before", day); got != "No matches (0).\n" {
		t.Fatalf("before the day they were sent: %s", got)
	}
	if got, _ := run("ferry", "--since", day, "--all", "--json"); strings.Count(got, `"id":`) != 3 {
		t.Fatalf("since the day they were sent: %s", got)
	}
	if _, err := run("ferry", "--since", "soon"); err == nil {
		t.Fatal("a time that is none")
	}
	if _, err := run("ferry", "--limit", "0"); err == nil {
		t.Fatal("--limit 0 must be refused without --all")
	}
	if _, err := run(); err == nil || out.Describe(err).Code != "usage" || !strings.Contains(out.Describe(err).Hint, "Try: wacli search") {
		t.Fatalf("search with no words or filters: err=%v hint=%q", err, out.Describe(err).Hint)
	}

	// Each hit listed is a line for the harness: the chat, then the message.
	data, err := os.ReadFile(sources)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	var first, third map[string]any
	_ = json.Unmarshal([]byte(lines[0]), &first)
	_ = json.Unmarshal([]byte(lines[2]), &third)
	if len(lines) != 6 || first["id"] != "Home/Book club@x#1700000180000" || first["how"] != "listed" || first["title"] != "Book club" ||
		first["from"] != "Maya" || first["text"] != "the ferry at one" || first["at"] != float64(t0+180_000) || third["id"] != "Home/Book club@x#B1" {
		t.Fatalf("said:\n%s", data)
	}
}
