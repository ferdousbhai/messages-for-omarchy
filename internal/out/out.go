// Package out is how a command writes its result: text for a person at a
// terminal, and one JSON envelope for a program, which is whatever reads
// standard output when it is piped or redirected. The envelope's fields are
// the ones the owner's other tools use (cloudmail, hey).
package out

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"strconv"
	"syscall"
	"text/tabwriter"

	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
	"golang.org/x/term"
)

// Mode is how the command line asked for the result.
type Mode struct {
	JSON    bool // --json: the envelope, at a terminal too
	Quiet   bool // --quiet: the data alone
	IDsOnly bool // --ids-only: one id a line
	Count   bool // --count: how many
	Styled  bool // --styled: text for a person, when piped too
}

// Flags adds the output flags, to a root command's persistent ones.
func (m *Mode) Flags(fs *subcmd.FlagSet) {
	fs.BoolVar(&m.JSON, "json", false, "write the JSON envelope {ok, data, summary, breadcrumbs, meta} (the default when piped)")
	fs.BoolVar(&m.Quiet, "quiet", false, "write the result data alone, as JSON, without the envelope")
	fs.BoolVar(&m.IDsOnly, "ids-only", false, "write only ids, one per line")
	fs.BoolVar(&m.Count, "count", false, "write only the number of results")
	fs.BoolVar(&m.Styled, "styled", false, "write text for people even when piped")
}

// PlainOutput is the annotation of a command whose standard output is a
// log or a stream (sync, auth, watch, skill): being piped does not make its
// result JSON; only a flag does.
const PlainOutput = "plain-output"

// Terminal reports whether w is a terminal. (A variable for tests, which
// read what a person would.)
var Terminal = func(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// asked reports whether a flag asked for a program's form.
func (m *Mode) asked() bool { return m.JSON || m.Quiet || m.IDsOnly || m.Count }

// Machine reports whether cmd's result on w is for a program: a flag asked
// for it, or w is not a terminal (and --styled did not ask otherwise).
func (m *Mode) Machine(cmd *subcmd.Command, w io.Writer) bool {
	if m.asked() {
		return true
	}
	if m.Styled {
		return false
	}
	for c := cmd; c != nil; c = c.Parent() {
		if c.Annotations[PlainOutput] != "" {
			return false
		}
	}
	return !Terminal(w)
}

// Resolve is Machine once the flags are read, and refuses flags that ask
// for two forms at once.
func (m *Mode) Resolve(cmd *subcmd.Command, w io.Writer) (bool, error) {
	n := 0
	for _, set := range []bool{m.JSON, m.Quiet, m.IDsOnly, m.Count, m.Styled} {
		if set {
			n++
		}
	}
	if n > 1 {
		return false, Usage(errors.New("pass one of --json, --quiet, --ids-only, --count and --styled"))
	}
	return m.Machine(cmd, w), nil
}

// Crumb suggests a next command; placeholders look like <id>.
type Crumb struct {
	Action      string `json:"action"`
	Command     string `json:"command"`
	Description string `json:"description"`
}

// Result is what a command answers a program.
type Result struct {
	Data        any
	Summary     string
	Breadcrumbs []Crumb
	Meta        map[string]any
}

type envelope struct {
	OK          bool           `json:"ok"`
	Data        any            `json:"data"`
	Summary     string         `json:"summary"`
	Breadcrumbs []Crumb        `json:"breadcrumbs"`
	Meta        map[string]any `json:"meta,omitempty"`
}

// Write writes r for a program, on one line: the envelope, or what --quiet,
// --ids-only or --count asked of it.
func (m *Mode) Write(w io.Writer, r Result) error {
	var v any
	switch {
	case m.Count:
		n, err := countOf(r.Data)
		if err != nil {
			return err
		}
		return put(w, []byte(strconv.Itoa(n)+"\n"))
	case m.IDsOnly:
		ids, err := idsOf(r.Data)
		if err != nil {
			return err
		}
		var b bytes.Buffer
		for _, id := range ids {
			if id == "" {
				return Usage(errors.New("this command's results have no ids: --ids-only does not apply"))
			}
			b.WriteString(id + "\n")
		}
		return put(w, b.Bytes())
	case m.Quiet:
		v = r.Data
	default:
		if r.Breadcrumbs == nil {
			r.Breadcrumbs = []Crumb{}
		}
		v = envelope{true, r.Data, r.Summary, r.Breadcrumbs, r.Meta}
	}
	// Text as it is: a "<" in a message or a suggested command is not
	// written as an escape.
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return err
	}
	return put(w, b.Bytes())
}

var jsonMarshalerType = reflect.TypeFor[json.Marshaler]()

// countOf returns the number of elements in a list result, fast-pathing plain
// Go slices/arrays to avoid marshaling and unmarshaling the whole payload.
func countOf(data any) (int, error) {
	if v := reflect.ValueOf(data); v.IsValid() {
		if k := v.Kind(); (k == reflect.Slice || k == reflect.Array) &&
			v.Type().Elem().Kind() != reflect.Uint8 &&
			!v.Type().Implements(jsonMarshalerType) {
			return v.Len(), nil
		}
	}
	ids, err := idsOf(data)
	return len(ids), err
}

// idsOf is the "id" of each of data's results ("" for one without); data
// that is not a list has no count and no ids.
func idsOf(data any) ([]string, error) {
	b, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	var list []json.RawMessage
	if json.Unmarshal(b, &list) != nil {
		return nil, Usage(errors.New("this command's result is not a list: --count and --ids-only do not apply"))
	}
	ids := make([]string, len(list))
	for i, item := range list {
		var row struct {
			ID any `json:"id"`
		}
		if json.Unmarshal(item, &row) != nil {
			continue
		}
		switch id := row.ID.(type) {
		case string:
			ids[i] = id
		case float64:
			ids[i] = strconv.FormatFloat(id, 'f', -1, 64)
		}
	}
	return ids, nil
}

// put writes b; a reader that went away is no error.
func put(w io.Writer, b []byte) error {
	_, err := w.Write(b)
	if errors.Is(err, syscall.EPIPE) {
		return nil
	}
	return err
}

// Error is a command's failure as a program reads it: Code names it, Kind
// is its broad class (usage, auth, not_found, unavailable, other), Hint
// says what to do next, and Exit is the process's exit status.
type Error struct {
	Code, Kind, Hint string
	Exit             int
	Err              error
}

func (e *Error) Error() string { return e.Err.Error() }
func (e *Error) Unwrap() error { return e.Err }

// The exit statuses. 3 and 4 are what a sync's unit is told not to restart
// after (RestartPreventExitStatus).
const (
	ExitError       = 1 // usage, or any other failure
	ExitNotFound    = 2
	ExitNotLinked   = 3
	ExitHalted      = 4
	ExitUnavailable = 7
	ExitAmbiguous   = 8
)

// Usage is an invalid command line.
func Usage(err error) error {
	return &Error{Code: "usage", Kind: "usage", Exit: ExitError, Err: err}
}

// NotFound is a chat or an account that does not exist.
func NotFound(err error) error {
	return &Error{Code: "not_found", Kind: "not_found", Exit: ExitNotFound, Err: err}
}

// Ambiguous is a name that several chats or accounts have.
func Ambiguous(err error) error {
	return &Error{Code: "ambiguous", Kind: "usage", Exit: ExitAmbiguous, Err: err, Hint: "pass the chat's id, or --account"}
}

// NotLinked is an account that is not linked to its messenger (any more).
func NotLinked(err error, hint string) error {
	return &Error{Code: "not_linked", Kind: "auth", Exit: ExitNotLinked, Err: err, Hint: hint}
}

// Halted is a sync the messenger stopped in a way a restart would not fix.
func Halted(err error, hint string) error {
	return &Error{Code: "halted", Kind: "unavailable", Exit: ExitHalted, Err: err, Hint: hint}
}

// NoSync is a command that needs the running sync and found none.
func NoSync(err error, hint string) error {
	return &Error{Code: "no_sync", Kind: "unavailable", Exit: ExitUnavailable, Err: err, Hint: hint}
}

// WithHint attaches or replaces the recovery hint on err while preserving
// its Code, Kind, Exit and unwrap chain.
func WithHint(err error, hint string) error {
	if err == nil || hint == "" {
		return err
	}
	e := Describe(err)
	e.Hint = hint
	return e
}

// Describe is err as an Error: its own, or the general one.
func Describe(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return &Error{Code: e.Code, Kind: e.Kind, Hint: e.Hint, Exit: e.Exit, Err: err}
	}
	return &Error{Code: "error", Kind: "other", Exit: ExitError, Err: err}
}

// ExitCode is the exit status of a command that failed with err.
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	return Describe(err).Exit
}

// WriteError writes a failure, to standard error: for a program as
// {"ok":false,"error":{code, kind, message, hint}} on one line, else as its
// message (followed by "hint: ..." when a recovery hint is present).
func WriteError(w io.Writer, machine bool, err error) {
	if err == nil {
		return
	}
	e := Describe(err)
	message := Native(err.Error())
	e.Hint = Native(e.Hint)
	if !machine {
		_, _ = fmt.Fprintln(w, SanitizeHuman(message))
		if e.Hint != "" {
			_, _ = fmt.Fprintln(w, "hint: "+SanitizeHuman(e.Hint))
		}
		return
	}
	type body struct {
		Code    string `json:"code"`
		Kind    string `json:"kind"`
		Message string `json:"message"`
		Hint    string `json:"hint,omitempty"`
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(struct {
		OK    bool `json:"ok"`
		Error body `json:"error"`
	}{false, body{e.Code, e.Kind, message, e.Hint}})
}

// Colour reports whether text on w may be styled: a real terminal that did not
// ask for none. (Uses term.IsTerminal directly rather than the Terminal test
// hook so tests overriding Terminal to inspect human output stay ANSI-free.)
func Colour(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && term.IsTerminal(int(f.Fd())) && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb"
}

// Bold and Dim are s styled for w, or s as it is where w takes no styling.
func Bold(w io.Writer, s string) string { return styled(w, "1", s) }
func Dim(w io.Writer, s string) string  { return styled(w, "2", s) }

func styled(w io.Writer, code, s string) string {
	if !Colour(w) {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

// Table is a table for a person: columns lined up, the heading bold at a
// terminal.
type Table struct {
	w   io.Writer
	buf bytes.Buffer
	tw  *tabwriter.Writer
}

// NewTable starts a table on w with heading, its columns parted by tabs.
func NewTable(w io.Writer, heading string) *Table {
	t := &Table{w: w}
	t.tw = tabwriter.NewWriter(&t.buf, 0, 2, 2, ' ', 0)
	fmt.Fprintln(t.tw, heading)
	return t
}

// Row adds a row, its columns parted by tabs.
func (t *Table) Row(format string, args ...any) { fmt.Fprintf(t.tw, format+"\n", args...) }

// Flush writes the table.
func (t *Table) Flush() error {
	if err := t.tw.Flush(); err != nil {
		return err
	}
	head, rest, _ := bytes.Cut(t.buf.Bytes(), []byte("\n"))
	return put(t.w, append([]byte(Bold(t.w, string(head))+"\n"), rest...))
}
