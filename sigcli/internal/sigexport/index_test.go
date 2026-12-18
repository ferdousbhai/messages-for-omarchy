package sigexport

import (
	"bytes"
	"os"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/backuppb"
)

func TestIndexCacheHitAndInvalidation(t *testing.T) {
	s := newStore(t, true)
	root := s.Root()
	// Add a second chat so we verify multi-chat spans and lazy loading.
	c2Recip := &backuppb.Recipient{
		Destination: &backuppb.Recipient_Contact{Contact: &backuppb.Contact{
			Aci: bytes.Repeat([]byte{4}, 16), ProfileGivenName: new("Noor"), ProfileSharing: true,
			Registration: &backuppb.Contact_Registered_{Registered: &backuppb.Contact_Registered{}},
		}},
	}
	rid2, err := s.AddRecipient(c2Recip)
	must(t, err)
	cid2, err := s.AddChat(&backuppb.Chat{RecipientId: rid2})
	must(t, err)

	for i := uint64(1); i <= 25; i++ {
		_, err := s.Append(msg(t0+i*1000, "sam-"+string(rune('A'+(i%26)))))
		must(t, err)
		if i%3 == 0 {
			it := msg(t0+i*1000+500, "noor-"+string(rune('A'+(i%26))))
			it.ChatId, it.AuthorId = cid2, rid2
			_, err := s.Append(it)
			must(t, err)
		}
	}
	// Edit one message so OrigSent != DateSent, then flush & close to write .sigcli/index.
	_, err = s.UpdateItem(ItemKey{Author: 2, Sent: t0 + 5000}, func(it *backuppb.ChatItem) (*backuppb.ChatItem, error) {
		ed := msg(t0+99000, "sam-edited")
		ed.Revisions = []*backuppb.ChatItem{it}
		return ed, nil
	})
	must(t, err)
	must(t, s.Flush(true))
	must(t, s.Close())

	idxPath := s.MetaPath(indexFile)
	if _, err := os.Stat(idxPath); err != nil {
		t.Fatalf(".sigcli/index not written on close: %v", err)
	}

	// Reopen read-only: must hit .sigcli/index without eagerly loading Section 2 (items map).
	ro, err := Open(Options{Root: root, ReadOnly: true})
	must(t, err)
	defer ro.Close()
	if ro.itemsLoaded {
		t.Fatal("ReadOnly Open eagerly loaded items map instead of using .sigcli/index lazy path")
	}
	chats := ro.Chats()
	if len(chats) != 2 {
		t.Fatalf("got %d chats, want 2", len(chats))
	}
	last, err := ro.LastItems()
	must(t, err)
	if len(last) != 2 || last[1].GetStandardMessage().GetText().GetBody() != "sam-edited" {
		t.Fatalf("LastItems from index: %+v", last)
	}

	// Corrupt .sigcli/index (truncated + bad magic): transparent fallback to full scan.
	if err := os.WriteFile(idxPath, []byte("BADINDEX"), 0o600); err != nil {
		t.Fatal(err)
	}
	roCorrupt, err := Open(Options{Root: root, ReadOnly: true})
	must(t, err)
	defer roCorrupt.Close()
	if !roCorrupt.itemsLoaded {
		t.Fatal("corrupt .sigcli/index should have fallen back to full scan")
	}
	if len(roCorrupt.Chats()) != 2 {
		t.Fatalf("corrupt index fallback chats=%d", len(roCorrupt.Chats()))
	}

	// Rebuild index via rw open + close.
	rw, err := Open(Options{Root: root, NoClone: true})
	must(t, err)
	must(t, rw.Close())

	// External same-size edit to main.jsonl (bumped mtime) must invalidate .sigcli/index.
	mainPath := ro.MainPath()
	orig, err := os.ReadFile(mainPath)
	must(t, err)
	modified := bytes.Replace(orig, []byte("sam-edited"), []byte("sam-EDITED"), 1)
	if len(modified) != len(orig) {
		t.Fatal("expected same-size edit")
	}
	must(t, os.WriteFile(mainPath, modified, 0o600))
	future := time.Now().Add(2 * time.Second)
	must(t, os.Chtimes(mainPath, future, future))

	roEdited, err := Open(Options{Root: root, ReadOnly: true})
	must(t, err)
	defer roEdited.Close()
	if !roEdited.itemsLoaded {
		t.Fatal("same-size edit with bumped mtime should have invalidated .sigcli/index")
	}
	lastEdited, err := roEdited.LastItems()
	must(t, err)
	if lastEdited[1].GetStandardMessage().GetText().GetBody() != "sam-EDITED" {
		t.Fatalf("same-size edit not visible: %v", lastEdited[1])
	}

	// Truncating main.jsonl invalidates index cleanly too.
	idx := bytes.LastIndexByte(modified[:len(modified)-1], '\n')
	must(t, os.WriteFile(mainPath, modified[:idx+1], 0o600))
	roTrunc, err := Open(Options{Root: root, ReadOnly: true})
	must(t, err)
	defer roTrunc.Close()
	if !roTrunc.itemsLoaded {
		t.Fatal("truncation should have invalidated .sigcli/index")
	}
}

func TestChatItemsPageAndEachChatItemNewestParity(t *testing.T) {
	s := newStore(t, true)
	root := s.Root()
	// Append 40 items including out-of-order timestamps and an edited message.
	for i := uint64(1); i <= 40; i++ {
		sent := t0 + i*1000
		if i == 20 {
			sent = t0 + 5500 // out-of-order insertion
		}
		_, err := s.Append(msg(sent, "body-"+string(rune('0'+i/10))+string(rune('0'+i%10))))
		must(t, err)
	}
	// Edit item originally sent at t0+10000 with newer DateSent t0+99000.
	_, err := s.UpdateItem(ItemKey{Author: 2, Sent: t0 + 10000}, func(it *backuppb.ChatItem) (*backuppb.ChatItem, error) {
		ed := msg(t0+99000, "edited-10")
		ed.Revisions = []*backuppb.ChatItem{it}
		return ed, nil
	})
	must(t, err)
	// Also delete item at t0+15000 (overlay pending!).
	_, err = s.RemoveItems([]ItemKey{{Author: 2, Sent: t0 + 15000}})
	must(t, err)

	checkParity := func(t *testing.T, st *Store) {
		t.Helper()
		// Reference: full ScanItems + sort by OrigSent.
		var all []*backuppb.ChatItem
		must(t, st.ScanItems(nil, func(it *backuppb.ChatItem) error {
			if it.ChatId == 1 {
				all = append(all, it)
			}
			return nil
		}))
		origOf := func(it *backuppb.ChatItem) uint64 {
			if len(it.Revisions) > 0 {
				return it.Revisions[0].DateSent
			}
			return it.DateSent
		}
		sort.SliceStable(all, func(i, j int) bool { return origOf(all[i]) < origOf(all[j]) })

		bodies := func(items []*backuppb.ChatItem) []string {
			out := make([]string, len(items))
			for i, it := range items {
				out[i] = it.GetStandardMessage().GetText().GetBody()
			}
			return out
		}

		for _, tc := range []struct {
			before int64
			limit  int
		}{
			{0, 1},
			{0, 10},
			{0, 50},
			{0, 0},
			{int64(t0 + 12000), 5},
			{int64(t0 + 10000), 3},
			{int64(t0 + 500), 5},
		} {
			got, err := st.ChatItemsPage(1, tc.before, tc.limit)
			must(t, err)
			var want []*backuppb.ChatItem
			for _, it := range all {
				if tc.before > 0 && int64(origOf(it)) > tc.before {
					continue
				}
				want = append(want, it)
			}
			if tc.limit > 0 && len(want) > tc.limit {
				want = want[len(want)-tc.limit:]
			}
			if !reflect.DeepEqual(bodies(got), bodies(want)) {
				t.Fatalf("ChatItemsPage(before=%d, limit=%d):\ngot  %v\nwant %v", tc.before, tc.limit, bodies(got), bodies(want))
			}
		}

		// EachChatItemNewest visits items in exact reverse OrigSent order and supports early stop.
		var revGot []string
		must(t, st.EachChatItemNewest(1, nil, func(it *backuppb.ChatItem) bool {
			revGot = append(revGot, it.GetStandardMessage().GetText().GetBody())
			return len(revGot) < 7
		}))
		var revWant []string
		for i := len(all) - 1; i >= 0 && len(revWant) < 7; i-- {
			revWant = append(revWant, all[i].GetStandardMessage().GetText().GetBody())
		}
		if !reflect.DeepEqual(revGot, revWant) {
			t.Fatalf("EachChatItemNewest:\ngot  %v\nwant %v", revGot, revWant)
		}
	}

	// 1. With pending overlays (before flush): ChatItemsPage must already reflect edited-10 and omit deleted body-15.
	preFlush, err := s.ChatItemsPage(1, 0, 50)
	must(t, err)
	if len(preFlush) != 39 {
		t.Fatalf("pre-flush ChatItemsPage len=%d, want 39", len(preFlush))
	}
	foundEdited := false
	for _, it := range preFlush {
		body := it.GetStandardMessage().GetText().GetBody()
		if body == "edited-10" {
			foundEdited = true
		}
		if body == "body-15" {
			t.Fatal("deleted body-15 still visible in pre-flush ChatItemsPage")
		}
	}
	if !foundEdited {
		t.Fatal("edited-10 not visible in pre-flush ChatItemsPage")
	}

	// 2. After folding & flushing + reopening ReadOnly from .sigcli/index: full parity with ScanItems!
	must(t, s.Flush(true))
	checkParity(t, s)
	must(t, s.Close())
	ro, err := Open(Options{Root: root, ReadOnly: true})
	must(t, err)
	defer ro.Close()
	if ro.itemsLoaded {
		t.Fatal("expected index hit on ReadOnly reopen")
	}
	checkParity(t, ro)
}

func BenchmarkSigcliIndexAndTailRead(b *testing.B) {
	s := newStore(b, true)
	root := s.Root()
	// 20 chats x 500 messages = 10,000 lines in main.jsonl.
	chatIDs := []uint64{1}
	for i := 1; i < 20; i++ {
		r := &backuppb.Recipient{
			Destination: &backuppb.Recipient_Contact{Contact: &backuppb.Contact{
				Aci: bytes.Repeat([]byte{byte(10 + i)}, 16), ProfileGivenName: new("Peer"), ProfileSharing: true,
				Registration: &backuppb.Contact_Registered_{Registered: &backuppb.Contact_Registered{}},
			}},
		}
		rid, err := s.AddRecipient(r)
		must(b, err)
		cid, err := s.AddChat(&backuppb.Chat{RecipientId: rid})
		must(b, err)
		chatIDs = append(chatIDs, cid)
	}
	must(b, s.Bulk(func() error {
		for m := range 10000 {
			cid := chatIDs[m%len(chatIDs)]
			it := msg(t0+uint64(m+1)*1000, "signal message body payload text")
			it.ChatId = cid
			if _, err := s.Append(it); err != nil {
				return err
			}
		}
		return nil
	}))
	must(b, s.Close())
	idxPath := s.MetaPath(indexFile)

	b.Run("open_and_chats_with_index_10k", func(b *testing.B) {
		for b.Loop() {
			ro, err := Open(Options{Root: root, ReadOnly: true})
			must(b, err)
			_ = ro.Chats()
			_, err = ro.LastItems()
			must(b, err)
			ro.Close()
		}
	})
	b.Run("open_and_page50_with_index_10k", func(b *testing.B) {
		for b.Loop() {
			ro, err := Open(Options{Root: root, ReadOnly: true})
			must(b, err)
			items, err := ro.ChatItemsPage(1, 0, 50)
			if err != nil || len(items) != 50 {
				b.Fatalf("got %d err=%v", len(items), err)
			}
			ro.Close()
		}
	})
	b.Run("open_and_page50_without_index_10k", func(b *testing.B) {
		for b.Loop() {
			b.StopTimer()
			_ = os.Remove(idxPath)
			b.StartTimer()
			ro, err := Open(Options{Root: root, ReadOnly: true})
			must(b, err)
			items, err := ro.ChatItemsPage(1, 0, 50)
			if err != nil || len(items) != 50 {
				b.Fatalf("got %d err=%v", len(items), err)
			}
			ro.Close()
		}
	})
}
