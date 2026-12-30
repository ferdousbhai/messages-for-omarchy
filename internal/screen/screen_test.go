package screen

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
)

func TestAChatWaitsUntilDecided(t *testing.T) {
	dir := t.TempDir()
	l := Open(dir)
	if st := l.State("a"); st != In {
		t.Fatalf("a chat the list does not name is %s, want in", st)
	}
	if _, err := os.Stat(filepath.Join(dir, File)); err == nil {
		t.Fatal("asking wrote a file")
	}
	for _, chat := range []string{"b", "a", "a"} {
		if err := l.Arrived(chat); err != nil {
			t.Fatal(err)
		}
	}
	if got := l.Waiting(); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("waiting %v", got)
	}
	if err := l.Set("a", Out); err != nil {
		t.Fatal(err)
	}
	// Arriving again does not undo a no.
	if err := l.Arrived("a"); err != nil || l.State("a") != Out {
		t.Fatalf("a refused chat is %s after arriving again (%v)", l.State("a"), err)
	}
	// Writing to someone is a yes, also after a no.
	for _, chat := range []string{"a", "b", "c"} {
		if err := l.Answered(chat); err != nil || l.State(chat) != In {
			t.Fatalf("%s is %s after answering (%v)", chat, l.State(chat), err)
		}
	}
	if w, r := l.Waiting(), l.Refused(); len(w)+len(r) != 0 {
		t.Fatalf("left over: waiting %v, refused %v", w, r)
	}
	if err := l.Set("a", "maybe"); err == nil {
		t.Fatal("a state that is none was taken")
	}
}

// The sync and the `screener` command each have the list open: what one
// writes the other sees, and neither undoes the other's change.
func TestTwoProcessesShareTheFile(t *testing.T) {
	dir := t.TempDir()
	sync, cmd := Open(dir), Open(dir)
	if err := sync.Arrived("a"); err != nil {
		t.Fatal(err)
	}
	if st := cmd.State("a"); st != Waiting {
		t.Fatalf("the command sees %s, want waiting", st)
	}
	if err := cmd.Set("a", Out); err != nil {
		t.Fatal(err)
	}
	// The sync, which last read the file before that, adds another chat.
	if err := sync.Arrived("b"); err != nil {
		t.Fatal(err)
	}
	if a, b := cmd.State("a"), cmd.State("b"); a != Out || b != Waiting {
		t.Fatalf("a is %s and b is %s, want out and waiting", a, b)
	}
	data, err := os.ReadFile(filepath.Join(dir, File))
	if err != nil {
		t.Fatal(err)
	}
	var s stored
	if err := json.Unmarshal(data, &s); err != nil || !slices.Equal(s.Waiting, []string{"b"}) || !slices.Equal(s.Out, []string{"a"}) {
		t.Fatalf("the file holds %s (%v)", data, err)
	}
	if st, _ := os.Stat(filepath.Join(dir, File)); st.Mode().Perm() != 0o600 {
		t.Fatalf("the file's mode is %v", st.Mode().Perm())
	}
}

// A file that can't be read hides no chat, and no change is written over
// it: that would lose every decision it holds.
func TestABrokenFileIsAnEmptyListAndIsNotOverwritten(t *testing.T) {
	for name, broken := range map[string]func(path string) error{
		"bad json":   func(path string) error { return os.WriteFile(path, []byte("{not json"), 0o600) },
		"unreadable": func(path string) error { return os.Mkdir(path, 0o700) }, // reading a folder fails
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, File)
			if err := broken(path); err != nil {
				t.Fatal(err)
			}
			l := Open(dir)
			if st := l.State("a"); st != In {
				t.Fatalf("a is %s", st)
			}
			if err := l.Arrived("a"); err == nil {
				t.Fatal("a change was made on a file that can't be read")
			}
			if st := l.State("a"); st != In {
				t.Fatalf("after a change that failed, a is %s", st)
			}
			if name == "bad json" {
				if data, _ := os.ReadFile(path); string(data) != "{not json" {
					t.Fatalf("the file was written over: %q", data)
				}
			} else if st, err := os.Stat(path); err != nil || !st.IsDir() {
				t.Fatalf("the file was replaced (%v)", err)
			}
		})
	}
}

// A change that can't be written is not kept in memory either: the list is
// what the file holds.
func TestAFailedWriteLeavesTheListAsTheFileIs(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only folder")
	}
	dir := t.TempDir()
	l := Open(dir)
	if err := l.Arrived("a"); err != nil { // the file and its lock exist
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if err := l.Arrived("b"); err == nil {
		t.Fatal("a write into a read-only folder succeeded")
	}
	if a, b := l.State("a"), l.State("b"); a != Waiting || b != In {
		t.Fatalf("a is %s and b is %s, want waiting and in, as in the file", a, b)
	}
}

// Another process's change is seen even when the file it wrote has the same
// size and time as the one read before: every write is a new file.
func TestAChangeOfTheSameSizeAndTimeIsSeen(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, File)
	l := Open(dir)
	if err := l.Arrived("a"); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// Another process refuses a: as long, and given the same time.
	tmp := filepath.Join(dir, "other")
	if err := os.WriteFile(tmp, []byte(`{"waiting":[],"out":["a"]}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if other, _ := os.Stat(tmp); other.Size() != st.Size() {
		t.Fatalf("sizes differ: %d, %d", other.Size(), st.Size())
	}
	if err := os.Chtimes(tmp, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
	if got := l.State("a"); got != Out {
		t.Fatalf("a is %s, want out", got)
	}
}

func testCommand(t *testing.T, accts []Account, block func(string, string) error, args ...string) (string, error) {
	t.Helper()
	var buf bytes.Buffer
	asJSON := false
	c := Command{
		Tool: "tool", JSON: &asJSON, Mode: &out.Mode{}, Out: &buf, Block: block,
		Accounts: func(sel string) ([]Account, error) {
			var out []Account
			for _, a := range accts {
				if sel == "" || sel == a.Name {
					out = append(out, a)
				}
			}
			return out, nil
		},
	}.Cmd()
	c.PersistentFlags().BoolVar(&asJSON, "json", false, "")
	c.SetArgs(args)
	err := c.Execute()
	return buf.String(), err
}

func testAccount(t *testing.T, name string, chats map[string]string) Account {
	t.Helper()
	return Account{
		Name: name, List: Open(t.TempDir()),
		Find: func(arg string) (Chat, bool, error) {
			for id, n := range chats {
				if arg == id || strings.EqualFold(arg, n) {
					return Chat{ID: id, Name: n}, true, nil
				}
			}
			return Chat{}, false, nil
		},
		Named: func(id string) string { return chats[id] },
	}
}

func TestCommandListsAndDecides(t *testing.T) {
	home := testAccount(t, "Home", map[string]string{"1": "Dana Lee", "2": "Book club", "3": "Sam"})
	work := testAccount(t, "Work", map[string]string{"9": "Sam"})
	accts := []Account{home, work}
	for _, id := range []string{"1", "2", "3", "gone"} {
		if err := home.List.Arrived(id); err != nil {
			t.Fatal(err)
		}
	}
	if err := work.List.Arrived("9"); err != nil {
		t.Fatal(err)
	}

	got, err := testCommand(t, accts, nil, "--json")
	if err != nil {
		t.Fatal(err)
	}
	var env struct{ Data []Row }
	if err := json.Unmarshal([]byte(got), &env); err != nil {
		t.Fatal(err)
	}
	// A chat whose folder is gone is not listed.
	want := []Row{{"Home", "1", "Dana Lee", Waiting}, {"Home", "2", "Book club", Waiting}, {"Home", "3", "Sam", Waiting}, {"Work", "9", "Sam", Waiting}}
	if !slices.Equal(env.Data, want) {
		t.Fatalf("listed %+v", env.Data)
	}

	if _, err := testCommand(t, accts, nil, "approve", "dana lee"); err != nil || home.List.State("1") != In {
		t.Fatalf("approve: %v, state %s", err, home.List.State("1"))
	}
	// A name two accounts have needs --account, and a wrong name changes nothing.
	if _, err := testCommand(t, accts, nil, "refuse", "Book club", "Sam"); err == nil || home.List.State("2") != Waiting {
		t.Fatalf("an ambiguous name: %v, and the chat before it is %s", err, home.List.State("2"))
	}
	if _, err := testCommand(t, accts, nil, "refuse", "Sam", "--account", "Work"); err != nil || work.List.State("9") != Out || home.List.State("3") != Waiting {
		t.Fatalf("refuse --account: %v", err)
	}
	if _, err := testCommand(t, accts, nil, "approve", "Nobody"); err == nil {
		t.Fatal("a chat that isn't saved was approved")
	}
	if got, err := testCommand(t, accts, nil, "--refused"); err != nil || !strings.Contains(got, "Sam") || strings.Contains(got, "Book") {
		t.Fatalf("--refused: %q, %v", got, err)
	}
	if _, err := testCommand(t, accts, nil, "list"); err == nil {
		t.Fatal("removed `screener list` succeeded")
	}

	// block refuses only once the messenger has blocked.
	if _, err := testCommand(t, accts, nil, "block", "Book club"); err == nil || home.List.State("2") != Waiting {
		t.Fatalf("block without a way to block: %v, state %s", err, home.List.State("2"))
	}
	var blocked []string
	block := func(account, id string) error { blocked = append(blocked, account+"/"+id); return nil }
	if got, err := testCommand(t, accts, block, "block", "Book club"); err != nil || home.List.State("2") != Out || !slices.Equal(blocked, []string{"Home/2"}) {
		t.Fatalf("block: %q, %v, state %s, blocked %v", got, err, home.List.State("2"), blocked)
	}
}
