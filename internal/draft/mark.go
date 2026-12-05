package draft

import "errors"

// A draft whose send failed is put back to be sent again. Two failures are
// of a draft that must not come back, and a tool's send marks them: they
// cross to the command from the running sync as a word (Mark, Marked),
// since an error crosses as its text alone.

type marked struct {
	error
	mark string
}

func (m *marked) Unwrap() error { return m.error }

// Sent marks the failure of a send whose message went out all the same
// (delivered, and then not saved here): sent again, it would be delivered
// twice.
func Sent(err error) error { return Marked("sent", err) }

// Gone marks the failure of a send that sent nothing because the
// messenger's own draft of the chat was taken away meanwhile, on another
// device: sent there, or deleted.
func Gone(err error) error { return Marked("gone", err) }

// WasSent reports whether err is one Sent marked.
func WasSent(err error) bool { return Mark(err) == "sent" }

// IsGone reports whether err is one Gone marked.
func IsGone(err error) bool { return Mark(err) == "gone" }

// Mark is the word err was marked with: "sent", "gone", or "" for a failure
// that leaves the draft one.
func Mark(err error) string {
	var m *marked
	if errors.As(err, &m) {
		return m.mark
	}
	return ""
}

// Marked is err with the mark a word names; any other word, and no error,
// are left as they are.
func Marked(mark string, err error) error {
	if err == nil || (mark != "sent" && mark != "gone") {
		return err
	}
	return &marked{err, mark}
}
