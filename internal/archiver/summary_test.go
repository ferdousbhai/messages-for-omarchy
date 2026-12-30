package archiver

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/chatfile"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
)

func TestSummariesCacheHitAndInvalidation(t *testing.T) {
	root := t.TempDir()
	ar, err := archive.Open(archive.Options{Root: root, Location: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	jid := "15551234567@s.whatsapp.net"
	c, _, err := ar.EnsureChat(jid, "Dana", "dm", "")
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 5; i++ {
		ts := int64(1700000000 + i*60)
		if _, err := c.Insert(archive.Row{ID: "M" + string(rune('0'+i)), TS: ts, Sender: jid}, func(int) archive.Entry {
			return archive.Entry{Time: time.Unix(ts, 0).UTC(), Sender: "Dana", Text: "hello-" + string(rune('0'+i))}
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := ar.FlushAll(); err != nil {
		t.Fatal(err)
	}
	info, ok := ar.Info(jid)
	if !ok {
		t.Fatal("missing chat info")
	}

	// Cold read-only open populates .wacli/summaries.json.
	ro1, err := archive.Open(archive.Options{Root: root, Location: time.UTC, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	sums1 := LoadSummaries(ro1)
	sum1, dir1, err := sums1.Get(info)
	if err != nil {
		t.Fatal(err)
	}
	if sum1.Messages != 5 || sum1.LastText != "hello-5" || dir1 == "" {
		t.Fatalf("cold summary = %+v dir=%q", sum1, dir1)
	}
	sums1.Save()
	sumPath := filepath.Join(root, ".wacli", summariesFile)
	if _, err := os.Stat(sumPath); err != nil {
		t.Fatalf("summaries.json not written: %v", err)
	}

	// Warm read-only open hits summaries.json without loading the chat.
	ro2, err := archive.Open(archive.Options{Root: root, Location: time.UTC, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	sums2 := LoadSummaries(ro2)
	sum2, _, err := sums2.Get(info)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(sum2, sum1) {
		t.Fatalf("warm summary = %+v, want %+v", sum2, sum1)
	}
	if _, _, loaded := ro2.ChatIfLoaded(jid); loaded {
		t.Fatal("warm summary unexpectedly loaded full chat")
	}

	// External same-size edit to _chat.txt (changing mtime) invalidates the cache.
	chatPath := filepath.Join(c.Dir(), archive.ChatFile)
	orig, err := os.ReadFile(chatPath)
	if err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(string(orig), "hello-5", "WORLD-5", 1)
	if len(edited) != len(orig) {
		t.Fatalf("expected same size edit")
	}
	if err := os.WriteFile(chatPath, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(chatPath, future, future); err != nil {
		t.Fatal(err)
	}
	ro3, _ := archive.Open(archive.Options{Root: root, Location: time.UTC, ReadOnly: true})
	sum3, _, err := LoadSummaries(ro3).Get(info)
	if err != nil {
		t.Fatal(err)
	}
	if sum3.LastText != "WORLD-5" {
		t.Fatalf("same-size edit not seen: %+v", sum3)
	}

	// Corrupt summaries.json is ignored and rebuilt cleanly.
	if err := os.WriteFile(sumPath, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	ro4, _ := archive.Open(archive.Options{Root: root, Location: time.UTC, ReadOnly: true})
	sums4 := LoadSummaries(ro4)
	sum4, _, err := sums4.Get(info)
	if err != nil {
		t.Fatal(err)
	}
	if sum4.Messages != 5 || sum4.LastText != "WORLD-5" {
		t.Fatalf("corrupt cache fallback: %+v", sum4)
	}

	// ChatMessagesPageFast matches full watch.Page(chatfile.All(...)).
	got, err := chatfile.PageFast(ro4, jid, 0, 3)
	if err != nil {
		t.Fatal(err)
	}
	fullChat, err := ro4.Chat(jid)
	if err != nil {
		t.Fatal(err)
	}
	want := watch.Page(chatfile.All(fullChat), 0, 3)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ChatMessagesPageFast =\n%+v\nwant\n%+v", got, want)
	}

	// Deleting _chat.txt invalidates cache and yields 0 messages cleanly.
	if err := os.Remove(chatPath); err != nil {
		t.Fatal(err)
	}
	ro5, _ := archive.Open(archive.Options{Root: root, Location: time.UTC, ReadOnly: true})
	sum5, _, err := LoadSummaries(ro5).Get(info)
	if err != nil {
		t.Fatal(err)
	}
	if sum5.Messages != 0 || sum5.HasLast {
		t.Fatalf("deleted _chat.txt summary = %+v, want empty", sum5)
	}
}

func BenchmarkWacliChatsAndMessages(b *testing.B) {
	root := b.TempDir()
	ar, err := archive.Open(archive.Options{Root: root, Location: time.UTC})
	if err != nil {
		b.Fatal(err)
	}
	const numChats, msgsPerChat = 40, 400
	jids := make([]string, numChats)
	for i := range numChats {
		jid := "1555" + strings.Repeat("0", 7-len(string(rune('0'+i/10))+string(rune('0'+i%10)))) + string(rune('0'+i/10)) + string(rune('0'+i%10)) + "@s.whatsapp.net"
		jids[i] = jid
		c, _, err := ar.EnsureChat(jid, "Chat "+string(rune('A'+i%26)), "dm", "")
		if err != nil {
			b.Fatal(err)
		}
		c.Hold()
		for m := range msgsPerChat {
			ts := int64(1700000000 + m*10)
			id := "M" + string(rune('0'+m/100)) + string(rune('0'+(m/10)%10)) + string(rune('0'+m%10))
			if _, err := c.Insert(archive.Row{ID: id, TS: ts, Sender: jid}, func(int) archive.Entry {
				return archive.Entry{Time: time.Unix(ts, 0).UTC(), Sender: "Dana", Text: "message body number " + id}
			}); err != nil {
				b.Fatal(err)
			}
		}
		if err := c.Release(); err != nil {
			b.Fatal(err)
		}
		c.Unload()
	}
	// Warm summaries.json once.
	roWarm, _ := archive.Open(archive.Options{Root: root, Location: time.UTC, ReadOnly: true})
	sw := LoadSummaries(roWarm)
	for _, info := range roWarm.Chats() {
		_, _, _ = sw.Get(info)
	}
	sw.Save()

	b.Run("chats_summary_cache_40x400", func(b *testing.B) {
		for b.Loop() {
			ro, err := archive.Open(archive.Options{Root: root, Location: time.UTC, ReadOnly: true})
			if err != nil {
				b.Fatal(err)
			}
			sums := LoadSummaries(ro)
			for _, info := range ro.Chats() {
				if _, _, err := sums.Get(info); err != nil {
					b.Fatal(err)
				}
			}
		}
	})
	b.Run("chats_full_load_40x400", func(b *testing.B) {
		for b.Loop() {
			ro, err := archive.Open(archive.Options{Root: root, Location: time.UTC, ReadOnly: true})
			if err != nil {
				b.Fatal(err)
			}
			for _, info := range ro.Chats() {
				c, err := ro.Chat(info.JID)
				if err != nil {
					b.Fatal(err)
				}
				_, _ = chatfile.Last(c)
				c.Unload()
			}
		}
	})

	// Single large chat (5,000 msgs) for TailPage vs full load.
	bigJID := "15559999999@s.whatsapp.net"
	bc, _, _ := ar.EnsureChat(bigJID, "Big", "dm", "")
	bc.Hold()
	for m := range 5000 {
		ts := int64(1700000000 + m*10)
		id := string(rune('A'+m/1000)) + string(rune('0'+(m/100)%10)) + string(rune('0'+(m/10)%10)) + string(rune('0'+m%10))
		_, _ = bc.Insert(archive.Row{ID: id, TS: ts, Sender: bigJID}, func(int) archive.Entry {
			return archive.Entry{Time: time.Unix(ts, 0).UTC(), Sender: "Dana", Text: "longish chat message line " + id}
		})
	}
	_ = bc.Release()
	bc.Unload()

	b.Run("messages_tail_readat_50_of_5000", func(b *testing.B) {
		for b.Loop() {
			ro, _ := archive.Open(archive.Options{Root: root, Location: time.UTC, ReadOnly: true})
			msgs, err := chatfile.PageFast(ro, bigJID, 0, 50)
			if err != nil || len(msgs) != 50 {
				b.Fatalf("got %d err=%v", len(msgs), err)
			}
		}
	})
	b.Run("messages_full_load_50_of_5000", func(b *testing.B) {
		for b.Loop() {
			ro, _ := archive.Open(archive.Options{Root: root, Location: time.UTC, ReadOnly: true})
			c, err := ro.Chat(bigJID)
			if err != nil {
				b.Fatal(err)
			}
			msgs := chatfile.Page(c, 0, 50)
			if len(msgs) != 50 {
				b.Fatalf("got %d", len(msgs))
			}
			c.Unload()
		}
	})
}
