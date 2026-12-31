package sigarchiver

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sig"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigexport"
)

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// A bookkeeping file that can't be read stops the start and stays as it is:
// taken for an empty one, it would be written over.
func TestUnreadableBookkeepingIsNotTakenForNone(t *testing.T) {
	for name, content := range map[string]string{
		keysFile:           `{"group_master_keys":{"3":"AAAA`,
		"media-queue.json": `[{"author":2,`,
		"unread.json":      `{"2":`,
		tokensFile:         `{"2":`,
		"retry.jsonl":      "{\"message\":{\n{\"read\":{}}\n",
		"spool.jsonl":      "{\"message\":{\n{\"read\":{}}\n",
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, "", nil)
			e.connect()
			e.close()
			path := e.store.MetaPath(name)
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			store, err := sigexport.Open(sigexport.Options{Root: e.store.Root(), Logf: t.Logf})
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			if _, err := New(Options{Store: store, Conn: e.conn, Version: "test"}); err == nil || !strings.Contains(err.Error(), path) {
				t.Errorf("err = %v, want one naming %s", err, path)
			}
			if got, _ := os.ReadFile(path); string(got) != content {
				t.Errorf("the file was changed to %q", got)
			}
		})
	}
}

// A group's key the disk refused is written once it can be, before anything
// more of a group is saved, and the group is not added twice.
func TestAGroupKeyTheDiskRefusedIsWrittenLater(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	id := must(sig.GroupID(key))
	e := newEnv(t, "", &fakeConn{groups: map[string]sig.Group{id: {MasterKey: key, Title: "Trip"}}})
	e.connect()
	path := e.store.MetaPath(keysFile)
	os.Remove(path)
	if err := os.MkdirAll(path+"/in-the-way", 0o700); err != nil { // the file can't be put there
		t.Fatal(err)
	}
	e.arc.mu.Lock()
	defer e.arc.mu.Unlock()
	chat := sig.Chat{GroupID: id, GroupMasterKey: key}
	for range 2 {
		if _, err := e.arc.groupID(chat); err == nil {
			t.Fatal("a group whose key was not saved is said to be")
		}
	}
	os.RemoveAll(path)
	got, err := e.arc.groupID(chat)
	if err != nil {
		t.Fatal(err)
	}
	if k := must(loadKeys(path)).group(got, nil); !bytes.Equal(k, key) {
		t.Errorf("the key on disk is %x", k)
	}
	n := 0
	for _, r := range e.store.Recipients() {
		if r.GetGroup() != nil {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d groups in the file, want 1", n)
	}
}

// Bookkeeping the disk refuses is said, once, and written when it can be.
func TestBookkeepingThatIsNotSavedIsSaid(t *testing.T) {
	e := newEnv(t, "", nil)
	e.connect()
	e.close() // no background work
	var logged []string
	e.arc.logf = func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) }
	path := e.store.MetaPath("media-queue.json")
	os.Remove(path)
	if err := os.MkdirAll(path+"/in-the-way", 0o700); err != nil {
		t.Fatal(err)
	}
	e.arc.media.add(job{Author: 2, Sent: 1})
	e.arc.saveState()
	e.arc.saveState()
	if len(logged) != 1 || !strings.Contains(logged[0], "media-queue.json") {
		t.Errorf("logged %q, want the failure once", logged)
	}
	os.RemoveAll(path)
	e.arc.saveState()
	if q := must(loadMediaQueue(path)); len(q.jobs) != 1 {
		t.Errorf("%d jobs saved, want 1", len(q.jobs))
	}
}
