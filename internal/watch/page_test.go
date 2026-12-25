package watch

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
)

const at0 = int64(1761280773000)

func ids(msgs []Message) []string {
	var out []string
	for _, m := range msgs {
		out = append(out, m.ID)
	}
	return out
}

func TestPage(t *testing.T) {
	msgs := []Message{
		{ID: "a", At: at0},
		{ID: "b", At: at0 + 1000},
		{ID: "c", At: at0 + 1000},
		{ID: "d", At: at0 + 1000},
		{ID: "e", At: at0 + 2000},
	}
	for _, tc := range []struct {
		name   string
		before int64
		limit  int
		want   []string
	}{
		{"no bounds", 0, 0, []string{"a", "b", "c", "d", "e"}},
		{"the newest limit", 0, 2, []string{"d", "e"}},
		{"before is inclusive", at0 + 1000, 0, []string{"a", "b", "c", "d"}},
		{"before the oldest one's time", at0, 1, []string{"a"}},
		{"before them all", at0 - 1, 5, nil},
		{"before after them all", at0 + 9000, 1, []string{"e"}},
		// More messages in one millisecond than the limit: the newest of
		// them, and asking from that millisecond again gives the same ones.
		{"one millisecond holds more than limit", at0 + 1000, 2, []string{"c", "d"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ids(Page(msgs, tc.before, tc.limit)); !slices.Equal(got, tc.want) {
				t.Fatalf("Page(before %d, limit %d) = %v, want %v", tc.before, tc.limit, got, tc.want)
			}
		})
	}
	if got := Page(nil, 0, 10); len(got) != 0 {
		t.Fatalf("no messages: %v", got)
	}
}

func TestPrint(t *testing.T) {
	msgs := []Message{
		{ID: "1", At: at0, From: "Maya", Kind: "text", Text: "hi"},
		{ID: "2:delete-1", At: at0, From: "Maya", Kind: "delete"},
		{ID: "3", At: at0, From: "Maya", Kind: "media"},
		{ID: "4", At: at0, From: "Maya", Kind: "media", Text: "the beach"},
		{ID: "5", At: at0, From: "Maya", Kind: "media", Media: "/x/IMG-1.jpg", Text: "the beach"},
		{ID: "6", At: at0, From: "Maya", Kind: "media", Media: "/x/IMG-2.jpg"},
		{ID: "7", At: at0, From: "Book club", Kind: "system", Text: "Maya joined"},
	}
	var buf bytes.Buffer
	if err := Print(&buf, msgs); err != nil {
		t.Fatal(err)
	}
	when := time.UnixMilli(at0).Format("2006-01-02 15:04") + "  "
	want := []string{
		when + "Maya: hi",
		when + "Maya: (deleted)",
		when + "Maya: (media not saved)",
		when + "Maya: the beach", // a caption whose file was not saved
		when + "Maya: /x/IMG-1.jpg  the beach",
		when + "Maya: /x/IMG-2.jpg",
		when + "*: Maya joined",
	}
	if got := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n"); !slices.Equal(got, want) {
		t.Fatalf("printed\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	buf.Reset()
	msgs[0].Account, msgs[0].Chat = "My Home", "Maya"
	r := Result("wacli", "whatsapp", "1@s.whatsapp.net", msgs[:2], false, 50)
	if err := (&out.Mode{}).Write(&buf, r); err != nil {
		t.Fatal(err)
	}
	var env struct {
		OK          bool
		Data        []Line
		Summary     string
		Breadcrumbs []out.Crumb
	}
	if err := json.Unmarshal(buf.Bytes(), &env); err != nil || !env.OK || len(env.Data) != 2 ||
		env.Data[0].Source != "whatsapp" || env.Data[1].Kind != "delete" || env.Data[1].Text != "" {
		t.Fatalf("printed %s (%v)", buf.Bytes(), err)
	}
	// How to go further back, as a command that can be run as it is.
	if env.Summary != "2 messages of Maya" || len(env.Breadcrumbs) != 2 ||
		env.Breadcrumbs[0].Command != fmt.Sprintf("wacli messages --chat 1@s.whatsapp.net --account 'My Home' --before %d", at0) {
		t.Fatalf("summary %q, breadcrumbs %+v", env.Summary, env.Breadcrumbs)
	}

	// Empty state is explicit, never silent empty stdout.
	buf.Reset()
	if err := Print(&buf, nil); err != nil || buf.String() != "No messages (0).\n" {
		t.Fatalf("empty Print: %q (%v)", buf.String(), err)
	}

	// Pagination footer in text and meta.more/before in JSON when older messages exist.
	buf.Reset()
	if err := PrintPage(&buf, "wacli", "1@s.whatsapp.net", msgs[:2], true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "Showing 2 newest messages (older available).") || !strings.Contains(buf.String(), "--before ") {
		t.Fatalf("PrintPage footer missing: %q", buf.String())
	}
	rMore := Result("wacli", "whatsapp", "1@s.whatsapp.net", msgs[:2], true, 2)
	if rMore.Meta["more"] != true || rMore.Meta["limit"] != 2 || rMore.Meta["before"] != at0 || !strings.Contains(rMore.Summary, "older messages available") {
		t.Fatalf("Result(more=true): summary=%q meta=%+v", rMore.Summary, rMore.Meta)
	}
}

func TestListedNewestDetachesStrings(t *testing.T) {
	big := strings.Repeat("x", 4096) + "Maya" + "hello"
	from := big[4096:4100]
	text := big[4100:4105]
	var l Listed
	l.Newest(Message{From: from, FromMe: true, Kind: "text", Text: text}, true)
	if l.LastFrom != "Maya" || l.LastText != "hello" || !l.LastFromMe || l.LastKind != "text" {
		t.Fatalf("Listed = %+v", l)
	}
	if unsafe.StringData(l.LastFrom) == unsafe.StringData(from) {
		t.Error("LastFrom still points into the caller's backing string")
	}
	if unsafe.StringData(l.LastText) == unsafe.StringData(text) {
		t.Error("LastText still points into the caller's backing string")
	}
}
