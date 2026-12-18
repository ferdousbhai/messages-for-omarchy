package archive

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestTailPageParityWithFullScan(t *testing.T) {
	a := openTest(t)
	jid := "15551234567@s.whatsapp.net"
	c, _, err := a.EnsureChat(jid, "Dana", "dm", "")
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 80; i++ {
		ts := int64(1700000000 + i*10)
		id := "M" + string(rune('0'+i/10)) + string(rune('0'+i%10))
		fromMe := i%3 == 0
		sender := "Dana"
		if fromMe {
			sender = "Alex"
		}
		_, err := c.Insert(Row{ID: id, TS: ts, FromMe: fromMe, Sender: jid}, func(int) Entry {
			e := Entry{Time: time.Unix(ts, 0).UTC(), Sender: sender}
			switch i % 7 {
			case 0:
				e.Text = "" // empty line (album header) - skipped by keep
			case 1:
				e.Text = "line one\nline two " + id
			case 2:
				e.Text = "edited " + id
				e.Edited = true
			case 3:
				e.Deleted = DeletedByThem
			case 4:
				e.Attachment = "photo-" + id + ".jpg"
				e.Text = "caption " + id
			case 5:
				e.Sender = ""
				e.Text = "system notice " + id
			default:
				e.Text = "hello " + id
			}
			return e
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := a.FlushAll(); err != nil {
		t.Fatal(err)
	}

	// Reopen read-only so TailPage reads from disk via ReadAt without loading Chat.
	ro, err := Open(Options{Root: a.Root(), Location: time.UTC, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	keep := func(_ Row, e Entry) bool {
		return e.Text != "" || e.Attachment != "" || e.Deleted != ""
	}

	fullChat, err := a.Chat(jid)
	if err != nil {
		t.Fatal(err)
	}
	var fullAll []Line
	for i := range fullChat.Len() {
		r, e, ok := fullChat.AtEntry(i)
		if ok {
			fullAll = append(fullAll, Line{Row: r, Entry: e})
		}
	}

	expected := func(beforeMS int64, limit int) []Line {
		var out []Line
		for _, ln := range fullAll {
			if !keep(ln.Row, ln.Entry) {
				continue
			}
			if beforeMS > 0 && ln.Row.TS*1000 > beforeMS {
				continue
			}
			out = append(out, ln)
		}
		if limit > 0 && len(out) > limit {
			out = out[len(out)-limit:]
		}
		return out
	}

	cases := []struct {
		name     string
		beforeMS int64
		limit    int
	}{
		{"last_1", 0, 1},
		{"last_10", 0, 10},
		{"last_50", 0, 50},
		{"last_all_big_limit", 0, 500},
		{"before_mid", (1700000000 + 45*10) * 1000, 12},
		{"before_exact_empty_row", (1700000000 + 35*10) * 1000, 5},
		{"before_oldest", (1700000000 + 5) * 1000, 10},
		{"before_after_newest", (1700000000 + 9999) * 1000, 7},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, total, lastTS, used, err := ro.TailPage(jid, tc.beforeMS, tc.limit, keep)
			if err != nil {
				t.Fatalf("TailPage err: %v", err)
			}
			if !used {
				t.Fatalf("expected TailPage fast path (used=true), got used=false")
			}
			if total != 80 || lastTS != 1700000000+80*10 {
				t.Fatalf("total=%d lastTS=%d, want 80, %d", total, lastTS, 1700000000+80*10)
			}
			want := expected(tc.beforeMS, tc.limit)
			if len(got) != len(want) {
				t.Fatalf("len=%d want=%d", len(got), len(want))
			}
			for i := range want {
				if !reflect.DeepEqual(got[i], want[i]) {
					t.Fatalf("entry[%d]:\ngot  %+v\nwant %+v", i, got[i], want[i])
				}
			}
		})
	}
	// Verify ReadOnly TailPage never loaded the full Chat into memory.
	if _, _, ok := ro.ChatIfLoaded(jid); ok {
		t.Fatal("TailPage unexpectedly loaded full Chat into Archive memory")
	}
}

func TestTailPageInvalidatesOnExternalEditsTruncationAndLegacyTSV(t *testing.T) {
	jid := "15550000001@s.whatsapp.net"
	setup := func(t *testing.T) (*Archive, string, string) {
		t.Helper()
		a := openTest(t)
		c, _, err := a.EnsureChat(jid, "Sam", "dm", "")
		if err != nil {
			t.Fatal(err)
		}
		for i := 1; i <= 5; i++ {
			ts := int64(1700000000 + i*60)
			if _, err := c.Insert(Row{ID: "M" + string(rune('0'+i)), TS: ts}, func(int) Entry {
				return Entry{Time: time.Unix(ts, 0).UTC(), Sender: "Sam", Text: "msg-" + string(rune('0'+i))}
			}); err != nil {
				t.Fatal(err)
			}
		}
		if err := a.FlushAll(); err != nil {
			t.Fatal(err)
		}
		return a, filepath.Join(c.Dir(), ChatFile), a.metaPath(indexDir, indexFileName(jid))
	}

	t.Run("size_change_invalidates", func(t *testing.T) {
		a, chatPath, _ := setup(t)
		data, err := os.ReadFile(chatPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(chatPath, append(data, []byte("extra\r\n")...), 0o600); err != nil {
			t.Fatal(err)
		}
		ro, _ := Open(Options{Root: a.Root(), Location: time.UTC, ReadOnly: true})
		if _, _, _, used, err := ro.TailPage(jid, 0, 2, nil); err != nil || used {
			t.Fatalf("got used=%v err=%v, want used=false err=nil", used, err)
		}
	})

	t.Run("truncation_invalidates", func(t *testing.T) {
		a, chatPath, _ := setup(t)
		data, err := os.ReadFile(chatPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(chatPath, data[:len(data)/2], 0o600); err != nil {
			t.Fatal(err)
		}
		ro, _ := Open(Options{Root: a.Root(), Location: time.UTC, ReadOnly: true})
		if _, _, _, used, err := ro.TailPage(jid, 0, 2, nil); err != nil || used {
			t.Fatalf("got used=%v err=%v, want used=false err=nil", used, err)
		}
	})

	t.Run("same_size_edit_breaking_crlf_invalidates", func(t *testing.T) {
		a, chatPath, _ := setup(t)
		data, err := os.ReadFile(chatPath)
		if err != nil {
			t.Fatal(err)
		}
		edited := append([]byte(nil), data...)
		edited[len(edited)-2] = ' '
		edited[len(edited)-1] = ' '
		if err := os.WriteFile(chatPath, edited, 0o600); err != nil {
			t.Fatal(err)
		}
		ro, _ := Open(Options{Root: a.Root(), Location: time.UTC, ReadOnly: true})
		if _, _, _, used, err := ro.TailPage(jid, 0, 2, nil); err != nil || used {
			t.Fatalf("got used=%v err=%v, want used=false err=nil", used, err)
		}
	})

	t.Run("legacy_4col_tsv_falls_back", func(t *testing.T) {
		a, _, tsvPath := setup(t)
		data, err := os.ReadFile(tsvPath)
		if err != nil {
			t.Fatal(err)
		}
		var legacy []string
		for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
			cols := strings.Split(line, "\t")
			if len(cols) >= 4 {
				legacy = append(legacy, strings.Join(cols[:4], "\t"))
			}
		}
		if err := os.WriteFile(tsvPath, []byte(strings.Join(legacy, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		ro, _ := Open(Options{Root: a.Root(), Location: time.UTC, ReadOnly: true})
		if _, _, _, used, err := ro.TailPage(jid, 0, 2, nil); err != nil || used {
			t.Fatalf("legacy 4-col TSV: got used=%v err=%v, want used=false err=nil", used, err)
		}
	})

	t.Run("deleted_chat_file_falls_back", func(t *testing.T) {
		a, chatPath, _ := setup(t)
		if err := os.Remove(chatPath); err != nil {
			t.Fatal(err)
		}
		ro, _ := Open(Options{Root: a.Root(), Location: time.UTC, ReadOnly: true})
		if _, _, _, used, err := ro.TailPage(jid, 0, 2, nil); err != nil || used {
			t.Fatalf("deleted _chat.txt: got used=%v err=%v, want used=false err=nil", used, err)
		}
	})
}
