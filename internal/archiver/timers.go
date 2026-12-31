package archiver

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
	"github.com/ferdousbhai/messages-for-omarchy/internal/wa"
	"go.mau.fi/whatsmeow/types"
)

// chatTimer is a chat's disappearing-messages timer as last seen.
type chatTimer struct {
	Secs  uint32 `json:"secs"`             // 0: off
	SetAt int64  `json:"set_at,omitempty"` // when the phones say it was set (unix), if told
	At    int64  `json:"at"`               // the time of what told it (unix)
}

// chatTimers is .wacli/timers.json: each chat's
// disappearing-messages timer as last told: by the phone's record of the
// chat at linking, a notice of a change, or a message carrying one. A message wacli sends must carry it, or it would stay
// on the other phone for good; a chat not listed is one whose timer isn't
// known yet. A group's is only for ImportApp: before a message is sent there,
// WhatsApp is asked.
type chatTimers struct {
	path, tmp string
	logf      func(string, ...any)

	mu    sync.Mutex
	chats map[string]*chatTimer
	dirty bool
}

func loadChatTimers(root, tmp string, logf func(string, ...any)) (*chatTimers, error) {
	t := &chatTimers{path: filepath.Join(root, ".wacli", "timers.json"), tmp: tmp, logf: logf, chats: map[string]*chatTimer{}}
	data, err := os.ReadFile(t.path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err == nil && json.Unmarshal(data, &t.chats) != nil {
		// Unreadable: every chat's timer is unknown again, and sends wait
		// for the next message in the chat rather than guess.
		logf("warning: %s unreadable; chats' disappearing-messages timers are learnt again from their next messages", t.path)
		t.chats = map[string]*chatTimer{}
	}
	return t, nil
}

// observe records the chat's timer as told at time at; what was told later
// stands. It reports whether the timer became known or changed, which is
// worth saving at once.
func (t *chatTimers) observe(chat string, secs uint32, setAt, at int64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	cur, ok := t.chats[chat]
	if ok && at < cur.At {
		return false
	}
	changed := !ok || cur.Secs != secs
	t.chats[chat] = &chatTimer{Secs: secs, SetAt: setAt, At: at}
	t.dirty = true
	return changed
}

func (t *chatTimers) get(chat string) (chatTimer, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	cur, ok := t.chats[chat]
	if !ok {
		return chatTimer{}, false
	}
	return *cur, true
}

func (t *chatTimers) flush() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.dirty {
		return
	}
	err := fsutil.WriteAtomic(t.path, t.tmp, 0o600, func(w *bufio.Writer) error {
		return json.NewEncoder(w).Encode(t.chats)
	})
	if err != nil {
		t.logf("warning: saving %s: %v", t.path, err)
		return
	}
	t.dirty = false
}

// timerEvidence is what a message may tell about its chat's timer.
type timerEvidence int

const (
	// tellsNothing: sent by wacli itself, carrying the timer as wacli knew
	// it and this computer's time.
	tellsNothing timerEvidence = iota
	// tellsIfCarried: a timer on it is the chat's; none tells nothing
	// (business senders and other clients leave it off in chats with one).
	tellsIfCarried
	// tellsEither: sent just now from your own phone, the official app on
	// the primary device, which always puts the chat's timer on what it
	// sends: none means the chat has none. This is what brings a timer
	// wacli knew back in step when the notice of its change never came.
	tellsEither
)

// observeTimer learns a chat's timer from a message in it, as
// far as it tells (see timerEvidence). Edits and deletes carry another
// message's time; kinds the timer doesn't apply to, and messages wacli
// can't read, tell nothing.
func (a *Archiver) observeTimer(ctx context.Context, pm wa.ParsedMessage, tells timerEvidence) {
	if tells == tellsNothing || pm.Edited || pm.Revoked {
		return
	}
	if pm.Timer <= 0 && (tells != tellsEither || !carriesTimer(pm)) {
		return
	}
	a.sawTimer(ctx, pm.Chat, pm.Timer, pm.TimerSetAt, pm.Timestamp.Unix())
}

// carriesTimer reports the kinds of message the phone's app certainly puts
// the chat's timer on, so that one without it means the chat has none: a
// text, a photo, a video, a voice note or audio, a document. Whether it
// does on every other kind (a location, a contact, a sticker, a poll, an
// album) isn't known, so those say "on" when they carry one and nothing
// when they don't.
func carriesTimer(pm wa.ParsedMessage) bool {
	if pm.TimerExempt || pm.ViewOnce || pm.Call != nil || pm.Location != nil || pm.Poll != nil || pm.VCard != nil || pm.IsAlbum || pm.HasButtons {
		return false
	}
	if pm.Media == nil {
		return strings.TrimSpace(pm.Text) != ""
	}
	switch pm.Media.Type {
	case "image", "video", "audio", "document":
		return true
	}
	return false
}

func (a *Archiver) sawTimer(ctx context.Context, chat types.JID, timer time.Duration, setAt, at int64) {
	if a.timers.observe(a.chatKey(ctx, chat).String(), uint32(timer/time.Second), setAt, at) {
		a.timers.flush()
	}
}

// ErrTimerUnknown is why a message into a one-to-one chat isn't sent yet.
var ErrTimerUnknown = errors.New("wacli doesn't know yet whether disappearing messages are turned on in this chat, and a message sent without the chat's timer would stay on the other phone for good")

// SendTimer is the disappearing-messages timer a message sent to chat now
// must carry (0: none), and when it was set, if known. A group's is asked
// from WhatsApp each time; a one-to-one chat's is the one last seen in it,
// and an error (ErrTimerUnknown) if none was seen yet.
func (a *Archiver) SendTimer(ctx context.Context, to types.JID) (time.Duration, int64, error) {
	switch to.Server {
	case types.GroupServer:
		info, err := a.groupInfo(ctx, to)
		if err != nil || info == nil {
			return 0, 0, fmt.Errorf("WhatsApp didn't tell whether the group's messages disappear (%v), and a message sent without the group's timer would stay on the others' phones for good; try again", err)
		}
		return time.Duration(info.DisappearingTimer) * time.Second, 0, nil
	case types.DefaultUserServer, types.HiddenUserServer:
		cur, ok := a.timers.get(a.chatKey(ctx, to).String())
		if !ok {
			return 0, 0, fmt.Errorf("%w. It learns this when the account is linked (`wacli auth`), from a message there that carries a timer, and from the timer being changed: turn disappearing messages on or off in that chat on your phone (setting it to what it already is works too) while `wacli sync --follow` runs, then send again", ErrTimerUnknown)
		}
		return time.Duration(cur.Secs) * time.Second, cur.SetAt, nil
	}
	return 0, 0, nil
}
