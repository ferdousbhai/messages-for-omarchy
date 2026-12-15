package archiver

import (
	"os"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
)

// The bar's cached "last written" time follows the chat's index: once the
// index changes (a new message, or a touch by something else), the time is
// read again.
func TestLastWrittenFollowsTheIndex(t *testing.T) {
	a, ar := newTestArchiver(t)
	jid := "14155550100@s.whatsapp.net"
	c, _, err := ar.EnsureChat(jid, "Maya", "dm", "")
	if err != nil {
		t.Fatal(err)
	}
	put := func(id string, ts int64) {
		if _, err := c.Insert(archive.Row{ID: id, TS: ts, Sender: jid}, func(int) archive.Entry {
			return archive.Entry{Time: time.Unix(ts, 0).UTC(), Sender: "Maya", Text: "hi"}
		}); err != nil {
			t.Fatal(err)
		}
		if err := c.Flush(); err != nil {
			t.Fatal(err)
		}
	}
	put("M1", 1700000000)
	info, _ := ar.Info(jid)
	for i := 0; i < 3; i++ {
		if got := a.lastWritten(jid, info.Folder); got != 1700000000 {
			t.Fatalf("lastWritten = %d, want 1700000000", got)
		}
	}
	put("M2", 1700000600)
	if got, want := a.lastWritten(jid, info.Folder), ar.LastSent(jid); got != want || got != 1700000600 {
		t.Fatalf("after a new message lastWritten = %d, LastSent = %d, want 1700000600", got, want)
	}
	idx := ar.IndexPath(jid)
	st, err := os.Stat(idx)
	if err != nil {
		t.Fatal(err)
	}
	later := st.ModTime().Add(2 * time.Second)
	if err := os.Chtimes(idx, later, later); err != nil {
		t.Fatal(err)
	}
	if got := a.lastWritten(jid, info.Folder); got != 1700000600 {
		t.Fatalf("after a touch lastWritten = %d", got)
	}
}
