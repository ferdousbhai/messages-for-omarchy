package sigexport

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/backuppb"
)

const benchItems = 100_000

// benchStore is an account folder with 100,000 messages of ordinary length.
func benchStore(b *testing.B, noClone bool) *Store {
	b.Helper()
	s := newStore(b, noClone)
	must(b, s.Bulk(func() error {
		for i := uint64(1); i <= benchItems; i++ {
			body := fmt.Sprintf("Message %d: the ferry leaves at six, bring the lamp and the good rope, and tell Noor we will be late for supper again.", i)
			if _, err := s.Append(msg(t0+i, body)); err != nil {
				return err
			}
		}
		return nil
	}))
	st, _ := os.Stat(s.MainPath())
	b.Logf("%d items, main.jsonl %.1f MB", benchItems, float64(st.Size())/1e6)
	return s
}

func markRead(b *testing.B, s *Store, sent uint64, on bool) {
	found, err := s.UpdateItem(ItemKey{2, sent}, func(it *backuppb.ChatItem) (*backuppb.ChatItem, error) {
		it.GetIncoming().Read = on
		return it, nil
	})
	if err != nil || !found {
		b.Fatal(found, err)
	}
}

// BenchmarkFold is one change queued and folded into a file of 100,000
// messages: to one of the newest 100 lines (a reaction or read flag on a
// recent message, the common case), to a line in the middle, and to a head
// frame (which rewrites the whole file); with a reflink clone where the
// filesystem has them, and with the plain copy.
func BenchmarkFold(b *testing.B) {
	for _, noClone := range []bool{false, true} {
		mode := "clone"
		if noClone {
			mode = "copy"
		}
		s := benchStore(b, noClone)
		b.Run("recent/"+mode, func(b *testing.B) {
			for i := 0; b.Loop(); i++ {
				markRead(b, s, t0+benchItems-uint64(i%100), i%200 < 100)
				must(b, s.Flush(false))
			}
		})
		b.Run("middle/"+mode, func(b *testing.B) {
			for i := 0; b.Loop(); i++ {
				markRead(b, s, t0+benchItems/2+uint64(i%100), i%200 < 100)
				must(b, s.Flush(false))
			}
		})
		b.Run("head/"+mode, func(b *testing.B) {
			for i := 0; b.Loop(); i++ {
				must(b, s.UpdateRecipient(2, func(r *backuppb.Recipient) bool {
					r.GetContact().ProfileGivenName = new(fmt.Sprintf("Sam %d", i))
					return true
				}))
				must(b, s.Flush(true))
			}
		})
		b.Logf("%s: the last fold cloned: %v", mode, s.cloned)
		if !noClone {
			b.Run("append", func(b *testing.B) {
				for i := 0; b.Loop(); i++ {
					if _, err := s.Append(msg(t0+benchItems*2+uint64(i), "one more line, synced to disk")); err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run("queue", func(b *testing.B) { // the durable part of a change, before any fold
				for i := 0; b.Loop(); i++ {
					markRead(b, s, t0+benchItems-uint64(i%100), i%200 < 100)
				}
			})
			must(b, s.Flush(true))
			b.Run("open", func(b *testing.B) { // reading the file and building the index
				for b.Loop() {
					r, err := Open(Options{Root: s.Root(), ReadOnly: true})
					must(b, err)
					r.Close()
				}
			})
			start := time.Now()
			valid(b, s.MainPath())
			b.Logf("libsignal's validator over the file: %s", time.Since(start).Round(time.Millisecond))
		}
		s.Close()
		os.RemoveAll(filepath.Dir(s.Root()))
	}
}
