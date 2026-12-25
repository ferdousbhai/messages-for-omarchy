// Package watch is how a tool's `watch` command gets messages from its
// running `sync --follow`: the sync publishes each change once it is on
// disk (Hub), serves it to clients over the local socket as JSON frames
// (Serve), and the command prints them, one line each (Follow). The printed
// line has the same fields whatever the messenger.
package watch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/delegate"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
)

// Listed is what every tool's `chats --json` says of a chat beside its own
// fields, for an app that lists the chats of all of them: one contract,
// in this one place. (The chat's "id", which `watch` names its thread by,
// is the row's own.)
type Listed struct {
	// Unread: it holds messages you haven't read, as far as the sync saw;
	// muted and archived chats too, which the bar leaves out.
	Unread bool `json:"unread"`
	// Muted: it is unread, and muted or archived, so the bar does not count
	// it.
	Muted bool `json:"muted"`
	// Archived: it is in the messenger's archive.
	Archived bool `json:"archived"`
	// Screen is how the Screener has it: in, waiting or out.
	Screen string `json:"screen"`
	// The newest message: who wrote it, and its text ("" for a file
	// without a caption, whose kind is then "media").
	LastFrom   string `json:"last_from"`
	LastFromMe bool   `json:"last_from_me"`
	LastKind   string `json:"last_kind"`
	LastText   string `json:"last_text"`
}

// Newest fills the row from the chat's newest message m, when ok says it
// has one.
func (l *Listed) Newest(m Message, ok bool) {
	if ok {
		l.LastFrom, l.LastFromMe, l.LastKind, l.LastText = strings.Clone(m.From), m.FromMe, m.Kind, strings.Clone(m.Text)
	}
}

// Message is one saved message, or a change to one, as `watch` prints it.
// Its files are on disk when it is published.
type Message struct {
	Account string `json:"account"` // the account's folder
	ID      string `json:"id"`      // the message ID; an edit, reaction or delete adds ":edit-<ms>" / ":react-<ms>" / ":delete-<ms>"; gone is the chat's ID with ":gone-<ms>"
	Thread  string `json:"thread"`  // the chat's ID, as the tool's `chats` lists it
	Chat    string `json:"chat"`    // the chat's name
	At      int64  `json:"at"`      // unix ms: when it was sent, edited, reacted to or deleted
	From    string `json:"from"`    // sender name as written in the chat's file
	FromMe  bool   `json:"from_me"`
	Kind    string `json:"kind"` // text | media | system | edit | react | delete | gone
	Text    string `json:"text"`
	Media   string `json:"media"`            // absolute path of the attachment, or ""
	Edited  bool   `json:"edited,omitempty"` // whether the message was edited after sending
	// Reactions are the message's reactions as the chat's file has them now
	// (none kept for WhatsApp, whose export has no place for them); a
	// "react" frame carries the whole new list, empty when the last went.
	Reactions []Reaction `json:"reactions,omitempty"`
	// Quote is the message this message replies to, where the chat's file
	// holds it (Telegram and Signal; omitted for WhatsApp, whose _chat.txt
	// has no place for quoted replies).
	Quote *Quote `json:"quote,omitempty"`
	Ref   string `json:"ref"` // absolute path of the chat's file
}

// Quote is the message a reply answers, as saved in the chat's file.
type Quote struct {
	ID     string `json:"id,omitempty"`      // target message ID in the same chat, when known
	From   string `json:"from,omitempty"`    // quoted sender name, when known
	FromMe bool   `json:"from_me,omitempty"` // true when quoting your own message
	Text   string `json:"text,omitempty"`    // quoted text/caption snippet
	File   string `json:"file,omitempty"`    // quoted attachment filename or kind label
}

// Reaction is one emoji on a message: how many chose it and, as far as the
// chat's file names them, who.
type Reaction struct {
	Emoji string   `json:"emoji"`
	Count int      `json:"count"`
	From  []string `json:"from,omitempty"` // names as the file writes them; may be fewer than Count
	Mine  bool     `json:"mine,omitempty"` // you are among them, as far as the file says
}

// Gone is the frame that says a chat was deleted, here or on another
// device (`delete-chat`, `report-spam`): its folder is no more, and Ref
// names where its file was. It carries no message: its ID is the chat's
// with ":gone-<ms>", so that each is new, and From and Text are empty.
func Gone(account, thread, chat, ref string, at time.Time) Message {
	ms := at.UnixMilli()
	return Message{Account: account, ID: fmt.Sprintf("%s:gone-%d", thread, ms), Thread: thread, Chat: chat, At: ms, Kind: "gone", Ref: ref}
}

// Buffer is how many messages a subscriber may be behind before it is
// dropped.
const Buffer = 1024

// Hub fans live changes out to subscribers, and holds back messages whose
// attachment is still downloading.
type Hub struct {
	mu      sync.Mutex
	subs    map[chan Message]bool
	waiting map[string]*time.Timer // key → a message held back
	closed  bool
}

func NewHub() *Hub {
	return &Hub{subs: map[chan Message]bool{}, waiting: map[string]*time.Timer{}}
}

// Subscribe returns live changes from now on, until cancel. The channel is
// closed if the subscriber falls too far behind (or the hub closes).
func (h *Hub) Subscribe() (<-chan Message, func()) {
	ch := make(chan Message, Buffer)
	h.mu.Lock()
	if h.closed {
		close(ch)
	} else {
		h.subs[ch] = true
	}
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.subs[ch] {
			delete(h.subs, ch)
			close(ch)
		}
	}
}

// Watched reports whether anyone is subscribed.
func (h *Hub) Watched() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs) > 0
}

// Send publishes m. It never blocks: a subscriber that is full is dropped.
func (h *Hub) Send(m Message) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs {
		select {
		case ch <- m:
		default: // never hold up saving: drop the subscriber
			delete(h.subs, ch)
			close(ch)
		}
	}
}

// Hold starts waiting for key (a message whose file is on its way): after
// wait, fire is called unless Release came first. A key already held keeps
// its first timer.
func (h *Hub) Hold(key string, wait time.Duration, fire func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.waiting[key]; !ok && !h.closed {
		h.waiting[key] = time.AfterFunc(wait, fire)
	}
}

// Release ends the wait for key and reports whether it was held: the
// caller then publishes the message.
func (h *Hub) Release(key string) bool {
	h.mu.Lock()
	t, ok := h.waiting[key]
	delete(h.waiting, key)
	h.mu.Unlock()
	if ok {
		t.Stop()
	}
	return ok
}

// Close ends every subscription and wait.
func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	for ch := range h.subs {
		close(ch)
	}
	h.subs = map[chan Message]bool{}
	for _, t := range h.waiting {
		t.Stop()
	}
	h.waiting = map[string]*time.Timer{}
}

// Source is what a running sync streams from: one account, or several.
type Source interface {
	Subscribe() (<-chan Message, func())
	MessagesSince(since int64) []Message
}

// Multi merges several accounts' changes.
type Multi []Source

// Subscribe merges the accounts' streams; it closes when any of them does
// (that subscriber fell behind, or the sync is stopping).
func (m Multi) Subscribe() (<-chan Message, func()) {
	out := make(chan Message)
	done := make(chan struct{})
	var once sync.Once
	stop := func() { once.Do(func() { close(done) }) }
	var wg sync.WaitGroup
	var cancels []func()
	for _, a := range m {
		ch, cancel := a.Subscribe()
		cancels = append(cancels, cancel)
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-done:
					return
				case msg, ok := <-ch:
					if !ok {
						stop()
						return
					}
					select {
					case out <- msg:
					case <-done:
						return
					}
				}
			}
		}()
	}
	go func() {
		wg.Wait()
		close(out)
	}()
	return out, func() {
		stop()
		for _, c := range cancels {
			c()
		}
	}
}

// MessagesSince is every account's, oldest first.
func (m Multi) MessagesSince(since int64) []Message {
	var out []Message
	for _, a := range m {
		out = append(out, a.MessagesSince(since)...)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At < out[j].At })
	return out
}

// Frame is one line from the sync: ready once, then messages, or an error
// (an older sync answers "unknown op").
type Frame struct {
	Ready   bool     `json:"ready,omitempty"`
	Message *Message `json:"message,omitempty"`
	Error   string   `json:"error,omitempty"`
}

// Serve streams changes to a `watch` until it leaves, the sync stops
// (quit), or it falls too far behind.
func Serve(ctx context.Context, quit <-chan struct{}, src Source, conn net.Conn, since int64) {
	ch, cancel := src.Subscribe()
	defer cancel()
	enc := json.NewEncoder(conn)
	send := func(fr Frame) bool {
		_ = conn.SetWriteDeadline(time.Now().Add(30 * time.Second)) // a client that stops reading
		return enc.Encode(fr) == nil
	}
	if !send(Frame{Ready: true}) {
		return
	}
	caught := map[string]bool{} // account/ID printed by the catch-up; live may repeat them
	if since > 0 {
		for _, m := range src.MessagesSince(since) {
			caught[m.Account+"/"+m.ID] = true
			if !send(Frame{Message: &m}) {
				return
			}
		}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-quit:
			return
		case m, ok := <-ch:
			if !ok {
				send(Frame{Error: "fell behind, or the sync is stopping"})
				return
			}
			if caught[m.Account+"/"+m.ID] { // two accounts in a chat share IDs
				continue
			}
			if !send(Frame{Message: &m}) {
				return
			}
		}
	}
}

// Line is the printed form: the contract shared by every `… watch`.
type Line struct {
	Source string `json:"source"`
	Message
}

// Client is one tool's `watch` command.
type Client struct {
	Tool    string // "wacli": the command and its "<tool>-sync" service, for messages
	Source  string // "whatsapp": every line's "source"
	Request any    // what asks the sync to start streaming
	NoSync  error  // returned (wrapped) when no sync is listening

	Thread      string // only this chat; "" for all
	IncludeMine bool
	ExitOnFirst bool          // exit 0 after printing the first matching incoming text or media message
	Timeout     time.Duration // stop cleanly (exit 0) after this long; 0 for no limit
	Logf        func(format string, args ...any)
}

// CheckTimeout rejects negative --timeout values as usage errors.
func CheckTimeout(d time.Duration) error {
	if d < 0 {
		return out.Usage(errors.New("--timeout must not be negative"))
	}
	return nil
}

func isIncomingMessage(m Message) bool {
	return !m.FromMe && (m.Kind == "text" || m.Kind == "media")
}

// Follow prints the sync's messages to w, one JSON line each, until ctx
// ends (nil), Timeout elapses (nil), ExitOnFirst matches an incoming text
// or media message (nil), or the sync stops.
func (c Client) Follow(ctx context.Context, storeDir string, w io.Writer) error {
	if err := CheckTimeout(c.Timeout); err != nil {
		return err
	}
	conn, err := delegate.Dial(ctx, storeDir)
	if err != nil {
		return fmt.Errorf("%w: %v", c.NoSync, err)
	}
	defer conn.Close()
	if c.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.Timeout)
		defer cancel()
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if err := json.NewEncoder(conn).Encode(c.Request); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	dec := json.NewDecoder(conn)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	var last int64
	for {
		var fr Frame
		if err := dec.Decode(&fr); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return stopped(last, err)
		}
		switch {
		case fr.Error != "":
			if strings.HasPrefix(fr.Error, "unknown op") {
				return fmt.Errorf("the running sync is an older %[1]s without watch; update the %[1]s it runs, then systemctl --user restart %[1]s-sync", c.Tool)
			}
			return stopped(last, errors.New(fr.Error))
		case fr.Ready:
			if c.Logf != nil {
				c.Logf("Watching for new messages; Ctrl+C to stop.")
			}
		case fr.Message != nil:
			m := *fr.Message
			last = max(last, m.At)
			// A reaction is anyone's, on whosever message: from_me says who wrote the message.
			mine := m.FromMe && m.Kind != "react"
			if (mine && !c.IncludeMine) || (c.Thread != "" && m.Thread != c.Thread) {
				continue
			}
			if err := enc.Encode(Line{Source: c.Source, Message: m}); err != nil {
				if errors.Is(err, syscall.EPIPE) {
					return nil
				}
				return err // stdout closed
			}
			if c.ExitOnFirst && isIncomingMessage(m) {
				return nil
			}
		}
	}
}

func stopped(last int64, err error) error {
	if errors.Is(err, io.EOF) {
		err = errors.New("the sync stopped")
	}
	if last == 0 {
		return fmt.Errorf("watch ended: %v", err)
	}
	return fmt.Errorf("watch ended: %v; run again with --since %d to catch up", err, last)
}

// Page is the newest limit of msgs (oldest first) that were sent at or
// before the time before (unix ms; 0 for no such bound): what a tool's
// `messages` prints of a chat. Asking again with before set to the oldest
// one's time goes further back; the messages of that very millisecond come
// again, and are told apart by their IDs.
func Page(msgs []Message, before int64, limit int) []Message {
	if before > 0 {
		end := len(msgs)
		for end > 0 && msgs[end-1].At > before {
			end--
		}
		msgs = msgs[:end]
	}
	if limit > 0 && len(msgs) > limit {
		msgs = msgs[len(msgs)-limit:]
	}
	return msgs
}

// Result is what a tool's `messages` answers a program: the lines `watch`
// prints, oldest first, and how to go further back. tool is the command's
// name, source the messenger's, and chat the chat's id.
func Result(tool, source, chat string, msgs []Message, more bool, limit int) out.Result {
	lines := make([]Line, len(msgs))
	for i, m := range msgs {
		lines[i] = Line{Source: source, Message: m}
	}
	meta := map[string]any{"more": more, "limit": limit}
	r := out.Result{Data: lines, Summary: out.Plural(len(msgs), "message"), Meta: meta}
	if len(msgs) > 0 {
		r.Summary += " of " + msgs[0].Chat
		if more {
			r.Summary += " (older messages available)"
			meta["before"] = msgs[0].At
		}
		r.Breadcrumbs = []out.Crumb{
			{Action: "earlier", Command: fmt.Sprintf("%s messages --chat %s --account %s --before %d", tool, out.Quote(chat), out.Quote(msgs[0].Account), msgs[0].At), Description: "The messages before these"},
			{Action: "search", Command: fmt.Sprintf("%s search <words> --chat %s --account %s", tool, out.Quote(chat), out.Quote(msgs[0].Account)), Description: "Search this chat"},
		}
	}
	return r
}

// Print writes msgs as a tool's `messages` does for people: a line each, or an
// explicit empty state when none exist.
func Print(w io.Writer, msgs []Message) error {
	if len(msgs) == 0 {
		_, err := fmt.Fprintln(w, "No messages (0).")
		return err
	}
	for _, m := range msgs {
		what := m.Text
		switch {
		case m.Kind == "delete":
			what = "(deleted)"
		case m.Media != "" && what != "":
			what = m.Media + "  " + what
		case m.Media != "":
			what = m.Media
		case m.Kind == "media" && what == "":
			what = "(media not saved)"
		}
		from := m.From
		if m.Kind == "system" {
			from = "*"
		}
		line := time.UnixMilli(m.At).Format("2006-01-02 15:04") + "  " + from + ": " + what
		if len(m.Reactions) > 0 {
			each := make([]string, len(m.Reactions))
			for i, r := range m.Reactions {
				each[i] = r.Emoji + " " + strconv.Itoa(r.Count)
			}
			line += "  [" + strings.Join(each, "  ") + "]"
		}
		if _, err := fmt.Fprintln(w, out.SanitizeHuman(line)); err != nil {
			return err
		}
	}
	return nil
}

// PrintPage writes msgs for people and, when older messages exist beyond the
// page limit, adds a dim pagination footer with the exact --before command.
func PrintPage(w io.Writer, tool, chat string, msgs []Message, more bool) error {
	if err := Print(w, msgs); err != nil {
		return err
	}
	if more && len(msgs) > 0 {
		note := fmt.Sprintf("Showing %d newest messages (older available). Earlier: %s messages --chat %s --account %s --before %d",
			len(msgs), tool, out.Quote(chat), out.Quote(msgs[0].Account), msgs[0].At)
		_, err := fmt.Fprintln(w, out.Dim(w, note))
		return err
	}
	return nil
}
