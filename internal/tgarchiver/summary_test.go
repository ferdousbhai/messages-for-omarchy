package tgarchiver

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
)

func TestSummariesCacheHitAndInvalidation(t *testing.T) {
	root := t.TempDir()
	store, err := tgexport.Open(tgexport.Options{Root: root, Location: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	peer := tgexport.PeerID("user102")
	chat, _, err := store.EnsureChat(peer, tgexport.ChatPersonal, "Sam Lee", "")
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2025, 3, 1, 9, 0, 0, 0, time.UTC)
	var batch []*tgexport.Message
	for i := int64(1); i <= 5; i++ {
		batch = append(batch, &tgexport.Message{
			ID: i, Type: tgexport.TypeMessage, Date: base.Add(time.Duration(i) * time.Minute),
			From: &tgexport.Peer{Name: "Sam Lee", ID: string(peer)},
			Text: tgexport.Plain("tide-" + string(rune('0'+i))),
		})
	}
	if _, err := chat.Change(batch, nil); err != nil {
		t.Fatal(err)
	}
	info, ok := store.Info(peer)
	if !ok {
		t.Fatal("missing peer info")
	}

	// Cold read-only open populates .tgcli/summaries.json.
	ro1, err := tgexport.Open(tgexport.Options{Root: root, Location: time.UTC, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	sums1 := LoadSummaries(ro1, 100)
	sum1, dir1, err := sums1.Get(info)
	if err != nil {
		t.Fatal(err)
	}
	if sum1.Messages != 5 || sum1.LastText != "tide-5" || dir1 == "" {
		t.Fatalf("cold summary = %+v dir=%q", sum1, dir1)
	}
	sums1.Save()
	sumPath := filepath.Join(root, metaDir, summariesFile)
	if _, err := os.Stat(sumPath); err != nil {
		t.Fatalf("summaries.json not written: %v", err)
	}

	// Verify LastMessage() matches ChatMessages last entry directly.
	c1, err := ro1.Chat(peer)
	if err != nil {
		t.Fatal(err)
	}
	lm, ok, err := c1.LastMessage()
	if err != nil || !ok || lm.ID != 5 {
		t.Fatalf("LastMessage = %+v ok=%v err=%v", lm, ok, err)
	}
	all := ChatMessages(ro1, 100, c1)
	if len(all) != 5 || all[4].Text != sum1.LastText {
		t.Fatalf("ChatMessages last=%+v summary=%+v", all, sum1)
	}

	// Warm read-only open hits cache.
	ro2, err := tgexport.Open(tgexport.Options{Root: root, Location: time.UTC, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	sum2, _, err := LoadSummaries(ro2, 100).Get(info)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(sum2, sum1) {
		t.Fatalf("warm summary = %+v, want %+v", sum2, sum1)
	}

	// External same-size edit to result.json (with bumped mtime) invalidates cache.
	resPath := filepath.Join(chat.Dir(), "result.json")
	orig, err := os.ReadFile(resPath)
	if err != nil {
		t.Fatal(err)
	}
	edited := strings.ReplaceAll(string(orig), "tide-5", "WAVE-5")
	if len(edited) != len(orig) {
		t.Fatal("expected same-size edit")
	}
	if err := os.WriteFile(resPath, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(resPath, future, future); err != nil {
		t.Fatal(err)
	}
	ro3, _ := tgexport.Open(tgexport.Options{Root: root, Location: time.UTC, ReadOnly: true})
	sum3, _, err := LoadSummaries(ro3, 100).Get(info)
	if err != nil {
		t.Fatal(err)
	}
	if sum3.LastText != "WAVE-5" {
		t.Fatalf("same-size edit not detected: %+v", sum3)
	}

	// Corrupt summaries.json falls back cleanly.
	if err := os.WriteFile(sumPath, []byte("not-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	ro4, _ := tgexport.Open(tgexport.Options{Root: root, Location: time.UTC, ReadOnly: true})
	sum4, _, err := LoadSummaries(ro4, 100).Get(info)
	if err != nil {
		t.Fatal(err)
	}
	if sum4.Messages != 5 || sum4.LastText != "WAVE-5" {
		t.Fatalf("corrupt cache fallback: %+v", sum4)
	}

	// Deleting result.json invalidates cache cleanly.
	if err := os.Remove(resPath); err != nil {
		t.Fatal(err)
	}
	ro5, _ := tgexport.Open(tgexport.Options{Root: root, Location: time.UTC, ReadOnly: true})
	sum5, _, err := LoadSummaries(ro5, 100).Get(info)
	if err != nil {
		t.Fatal(err)
	}
	if sum5.Messages != 0 || sum5.HasLast {
		t.Fatalf("deleted result.json summary = %+v, want empty", sum5)
	}
}

func BenchmarkTgcliChats(b *testing.B) {
	root := b.TempDir()
	store, err := tgexport.Open(tgexport.Options{Root: root, Location: time.UTC})
	if err != nil {
		b.Fatal(err)
	}
	base := time.Date(2025, 3, 1, 9, 0, 0, 0, time.UTC)
	const numChats, msgsPerChat = 40, 200
	for i := range numChats {
		peer := tgexport.PeerID("user" + string(rune('1'+i/10)) + string(rune('0'+i%10)))
		chat, _, err := store.EnsureChat(peer, tgexport.ChatPersonal, "User "+string(rune('A'+i%26)), "")
		if err != nil {
			b.Fatal(err)
		}
		batch := make([]*tgexport.Message, msgsPerChat)
		for m := range msgsPerChat {
			batch[m] = &tgexport.Message{
				ID: int64(m + 1), Type: tgexport.TypeMessage, Date: base.Add(time.Duration(m) * time.Second),
				From: &tgexport.Peer{Name: "User", ID: string(peer)},
				Text: tgexport.Plain("telegram message payload"),
			}
		}
		if _, err := chat.Change(batch, nil); err != nil {
			b.Fatal(err)
		}
	}
	roWarm, _ := tgexport.Open(tgexport.Options{Root: root, Location: time.UTC, ReadOnly: true})
	sw := LoadSummaries(roWarm, 100)
	for _, info := range roWarm.Chats() {
		_, _, _ = sw.Get(info)
	}
	sw.Save()

	b.Run("chats_summary_cache_40x200", func(b *testing.B) {
		for b.Loop() {
			ro, err := tgexport.Open(tgexport.Options{Root: root, Location: time.UTC, ReadOnly: true})
			if err != nil {
				b.Fatal(err)
			}
			sums := LoadSummaries(ro, 100)
			for _, info := range ro.Chats() {
				if _, _, err := sums.Get(info); err != nil {
					b.Fatal(err)
				}
			}
		}
	})
	b.Run("chats_full_open_40x200", func(b *testing.B) {
		for b.Loop() {
			ro, err := tgexport.Open(tgexport.Options{Root: root, Location: time.UTC, ReadOnly: true})
			if err != nil {
				b.Fatal(err)
			}
			for _, info := range ro.Chats() {
				c, err := ro.Chat(info.Peer)
				if err != nil {
					b.Fatal(err)
				}
				_, _ = LastMessage(ro, 100, c)
			}
		}
	})
}
