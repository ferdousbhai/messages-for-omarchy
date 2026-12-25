package out

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"testing"

	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
)

type row struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

var two = Result{Data: []row{{"a@x", "Maya"}, {"b@x", "Sam"}}, Summary: "2 chats", Breadcrumbs: []Crumb{{"read", "wacli messages --chat <id>", "Read a chat"}}}

func written(t *testing.T, m Mode, r Result) string {
	t.Helper()
	var b bytes.Buffer
	if err := m.Write(&b, r); err != nil {
		t.Fatalf("Write: %v", err)
	}
	return b.String()
}

func TestTheEnvelopeAndWhatTheFlagsMakeOfIt(t *testing.T) {
	got := written(t, Mode{}, two)
	want := `{"ok":true,"data":[{"id":"a@x","name":"Maya"},{"id":"b@x","name":"Sam"}],"summary":"2 chats","breadcrumbs":[{"action":"read","command":"wacli messages --chat <id>","description":"Read a chat"}]}` + "\n"
	if got != want {
		t.Errorf("the envelope:\n%s", got)
	}
	// No suggestions is an empty list, and meta is there when it says something.
	got = written(t, Mode{JSON: true}, Result{Data: map[string]any{"id": 5}, Meta: map[string]any{"more": true}})
	if got != `{"ok":true,"data":{"id":5},"summary":"","breadcrumbs":[],"meta":{"more":true}}`+"\n" {
		t.Errorf("an envelope with meta:\n%s", got)
	}
	if got := written(t, Mode{Quiet: true}, two); got != `[{"id":"a@x","name":"Maya"},{"id":"b@x","name":"Sam"}]`+"\n" {
		t.Errorf("--quiet:\n%s", got)
	}
	if got := written(t, Mode{IDsOnly: true}, two); got != "a@x\nb@x\n" {
		t.Errorf("--ids-only:\n%s", got)
	}
	if got := written(t, Mode{Count: true}, two); got != "2\n" {
		t.Errorf("--count: %q", got)
	}
	if got := written(t, Mode{Count: true}, Result{Data: []row{}}); got != "0\n" {
		t.Errorf("--count of none: %q", got)
	}
	if got := written(t, Mode{IDsOnly: true}, Result{Data: []map[string]any{{"id": 7}}}); got != "7\n" {
		t.Errorf("--ids-only of a number: %q", got)
	}
	// A result that is no list has no count, and one without ids has none.
	for _, m := range []Mode{{Count: true}, {IDsOnly: true}} {
		err := m.Write(io.Discard, Result{Data: map[string]any{"dir": "/x"}})
		if e := Describe(err); err == nil || e.Code != "usage" {
			t.Errorf("%+v of an object: %v", m, err)
		}
	}
	if err := (&Mode{IDsOnly: true}).Write(io.Discard, Result{Data: []map[string]any{{"name": "x"}}}); err == nil {
		t.Error("--ids-only of results without ids")
	}
}

func TestPipedIsForAProgramUnlessAsked(t *testing.T) {
	terminal := Terminal
	defer func() { Terminal = terminal }()
	root := &subcmd.Command{Use: "tool"}
	chats := &subcmd.Command{Use: "chats"}
	skill := &subcmd.Command{Use: "skill", Annotations: map[string]string{PlainOutput: "true"}}
	show := &subcmd.Command{Use: "show"}
	skill.AddCommand(show)
	root.AddCommand(chats, skill)
	for _, c := range []struct {
		name     string
		m        Mode
		cmd      *subcmd.Command
		terminal bool
		want     bool
	}{
		{"piped", Mode{}, chats, false, true},
		{"at a terminal", Mode{}, chats, true, false},
		{"--json at a terminal", Mode{JSON: true}, chats, true, true},
		{"--count at a terminal", Mode{Count: true}, chats, true, true},
		{"--styled when piped", Mode{Styled: true}, chats, false, false},
		{"a log, piped", Mode{}, show, false, false},
		{"a log with --json", Mode{JSON: true}, show, false, true},
	} {
		Terminal = func(io.Writer) bool { return c.terminal }
		got, err := c.m.Resolve(c.cmd, io.Discard)
		if err != nil || got != c.want {
			t.Errorf("%s: for a program %v (%v), want %v", c.name, got, err, c.want)
		}
	}
	if _, err := (&Mode{JSON: true, Styled: true}).Resolve(chats, io.Discard); Describe(err).Code != "usage" || err == nil {
		t.Errorf("two forms at once: %v", err)
	}
	// A file is no terminal.
	Terminal = terminal
	f, err := os.Create(t.TempDir() + "/out")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if Terminal(f) || Terminal(&bytes.Buffer{}) || Colour(f) || Bold(f, "x") != "x" {
		t.Error("a file was taken for a terminal")
	}
}

type errWriter struct {
	err error
}

func (w errWriter) Write([]byte) (int, error) {
	return 0, w.err
}

func TestAReaderThatWentAwayIsNoError(t *testing.T) {
	for _, gone := range []error{syscall.EPIPE, &os.PathError{Op: "write", Path: "stdout", Err: syscall.EPIPE}} {
		if err := (&Mode{}).Write(errWriter{err: gone}, two); err != nil {
			t.Errorf("%v: %v", gone, err)
		}
	}
	want := errors.New("disk full")
	if err := (&Mode{}).Write(errWriter{err: want}, two); !errors.Is(err, want) {
		t.Fatalf("Write error = %v, want %v", err, want)
	}
}

func TestAFailureForAProgramAndForAPerson(t *testing.T) {
	var b bytes.Buffer
	WriteError(&b, true, errors.New("boom"))
	if b.String() != `{"ok":false,"error":{"code":"error","kind":"other","message":"boom"}}`+"\n" {
		t.Fatalf("a failure: %q", b.String())
	}
	b.Reset()
	notFound := fmt.Errorf("Personal: %w", NotFound(errors.New(`no saved chat is "x"`)))
	WriteError(&b, true, notFound)
	var got struct {
		OK    bool
		Error struct{ Code, Kind, Message, Hint string }
	}
	if err := json.Unmarshal(b.Bytes(), &got); err != nil || got.OK || got.Error.Code != "not_found" || got.Error.Kind != "not_found" ||
		got.Error.Message != `Personal: no saved chat is "x"` {
		t.Fatalf("a chat that is not there: %q", b.String())
	}
	for err, want := range map[error]int{
		nil: 0, errors.New("x"): 1, Usage(errors.New("x")): 1, notFound: 2, NotLinked(errors.New("x"), "run auth"): 3,
		Halted(errors.New("x"), ""): 4, NoSync(errors.New("x"), ""): 7, Ambiguous(errors.New("x")): 8,
	} {
		if got := ExitCode(err); got != want {
			t.Errorf("exit status of %v is %d, want %d", err, got, want)
		}
	}
	// A sentinel stays one through its wrapping.
	unlinked := NotLinked(errors.New("not linked"), "run auth")
	if !errors.Is(fmt.Errorf("Home: %w", unlinked), unlinked) {
		t.Error("a wrapped error is not itself")
	}

	b.Reset()
	WriteError(&b, false, errors.New("boom\x1b[31m\nbad\x7f"))
	if strings.TrimSpace(b.String()) != "boom bad" {
		t.Fatalf("unexpected text error output: %q", b.String())
	}

	// Text mode prints sanitized recovery hints too, and WithHint preserves
	// error codes, exit status, and errors.Is unwrapping.
	b.Reset()
	hinted := WithHint(NotFound(errors.New("no chat")), "Try: wacli chats\x1b[31m")
	if ExitCode(hinted) != ExitNotFound || Describe(hinted).Code != "not_found" || !errors.Is(hinted, Describe(hinted).Unwrap()) {
		t.Fatalf("WithHint broke metadata: %+v", Describe(hinted))
	}
	WriteError(&b, false, hinted)
	if got := b.String(); got != "no chat\nhint: Try: wacli chats\n" {
		t.Fatalf("hinted text error output = %q", got)
	}
}

func TestATableLinesItsColumnsUp(t *testing.T) {
	var b bytes.Buffer
	tb := NewTable(&b, "NAME\tID")
	tb.Row("%s\t%s", "Maya", "a@x")
	tb.Row("%s\t%s", "Book club", "b@x")
	if err := tb.Flush(); err != nil || b.String() != "NAME       ID\nMaya       a@x\nBook club  b@x\n" {
		t.Fatalf("%q (%v)", b.String(), err)
	}
}
