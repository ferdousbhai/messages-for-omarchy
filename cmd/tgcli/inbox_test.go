package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/delegate"
	"github.com/ferdousbhai/messages-for-omarchy/internal/lock"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/screen"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
)

// chatRows is `chats --json` by chat id.
func (e *env) chatRows() map[string]map[string]any {
	e.t.Helper()
	rows := map[string]map[string]any{}
	for _, r := range e.data("chats").([]any) {
		row := r.(map[string]any)
		rows[row["id"].(string)] = row
	}
	return rows
}

// `messages` prints a chat from its folder: no connection, nothing marked
// read, the lines `watch` prints.
func TestMessagesReadsTheFolderOnly(t *testing.T) {
	e := newEnv(t)
	w := ada()
	for id := 1; id <= 5; id++ {
		w.say(samPeer, samPeer, id, "tide "+strconvI(int64(id)))
	}
	w.say(samPeer, tg.PeerID{Type: tg.PeerUser, ID: adaID}, 6, "thanks")
	e.link(w)
	// From here on Telegram cannot be reached at all.
	w.mu.Lock()
	w.runErr = os.ErrDeadlineExceeded
	w.mu.Unlock()

	rows := e.data("messages", "--chat", "Sam Lee", "--limit", "2").([]any)
	if len(rows) != 2 {
		t.Fatalf("messages --limit 2 printed %d", len(rows))
	}
	first, last := rows[0].(map[string]any), rows[1].(map[string]any)
	want := map[string]any{
		"source": "telegram", "account": "+15550100", "id": "5", "thread": "user102", "chat": "Sam Lee",
		"from": "Sam Lee", "from_me": false, "kind": "text", "text": "tide 5", "media": "",
		"ref": filepath.Join(e.dir, "+15550100", "Sam Lee", "result.json"),
	}
	for k, v := range want {
		if first[k] != v {
			t.Errorf("messages %s = %v, want %v", k, first[k], v)
		}
	}
	if _, ok := first["at"].(float64); !ok || len(first) != len(want)+1 {
		t.Errorf("a message's fields: %v", first)
	}
	if last["id"] != "6" || last["from_me"] != true || last["text"] != "thanks" {
		t.Errorf("the newest message comes last: %v", last)
	}
	// Further back: the ones sent at or before a time, by the chat's id.
	before := time.Date(2025, 3, 1, 9, 3, 0, 0, time.UTC).UnixMilli()
	older := e.data("messages", "--chat", "user102", "--before", strconvI(before), "--limit", "2").([]any)
	if len(older) != 2 || older[0].(map[string]any)["id"] != "2" || older[1].(map[string]any)["id"] != "3" {
		t.Errorf("messages --before: %v", older)
	}
	if all := e.data("messages", "--chat", "Sam Lee", "--limit", "0").([]any); len(all) != 6 {
		t.Errorf("messages --limit 0 printed %d", len(all))
	}
	if out := e.ok("messages", "--chat", "Sam Lee"); strings.Count(out, "\n") != 6 || !strings.Contains(out, "Sam Lee: tide 1") {
		t.Errorf("messages:\n%s", out)
	}
	if _, _, err := e.run("messages", "--chat", "Nobody Atall"); err == nil || !strings.Contains(err.Error(), "no saved chat") {
		t.Errorf("a chat that isn't saved: %v", err)
	}
	if _, _, err := e.run("messages"); err == nil {
		t.Error("messages without --chat")
	}
	// search reads the folders too: every chat, newest hit first.
	hits := e.data("search", "tide").([]any)
	if len(hits) != 5 || hits[0].(map[string]any)["text"] != "tide 5" || hits[0].(map[string]any)["source"] != "telegram" || hits[0].(map[string]any)["thread"] != "user102" {
		t.Errorf("search: %v", hits)
	}
	if hits := e.data("search", "--from", "me", "--chat", "Sam Lee").([]any); len(hits) != 1 || hits[0].(map[string]any)["text"] != "thanks" {
		t.Errorf("search --from me: %v", hits)
	}
	if hits := e.data("search", "TIDE", "--before", strconvI(before), "--limit", "1").([]any); len(hits) != 1 || hits[0].(map[string]any)["id"] != "3" {
		t.Errorf("search --before --limit: %v", hits)
	}
	if out := e.ok("search", "tide 2"); !strings.Contains(out, "Sam Lee  ") || !strings.Contains(out, "\n  tide 2\n") || !strings.Contains(out, "1 message.") {
		t.Errorf("search for people:\n%s", out)
	}
	if out := e.ok("search", "tide", "--count"); out != "5\n" {
		t.Errorf("search --count: %q", out)
	}
	if _, _, err := e.run("search", "x", "--chat", "Nobody Atall"); out.ExitCode(err) != out.ExitNotFound {
		t.Errorf("search in a chat that isn't saved: %v", err)
	}
	if len(w.read) != 0 {
		t.Errorf("reading marked something read: %v", w.read)
	}

	// A chat two accounts have needs --account.
	w.mu.Lock()
	w.runErr = nil
	w.mu.Unlock()
	b := newWorld(tg.Self{ID: 777, FirstName: "Bo", Phone: "15550177"})
	b.say(samPeer, samPeer, 9, "to Bo")
	e.link(b)
	if _, _, err := e.run("messages", "--chat", "Sam Lee"); err == nil || !strings.Contains(err.Error(), "--account") {
		t.Errorf("a chat in two accounts: %v", err)
	}
	if rows := e.data("messages", "--chat", "Sam Lee", "--account", "+15550177").([]any); len(rows) != 1 || rows[0].(map[string]any)["text"] != "to Bo" {
		t.Errorf("messages --account: %v", rows)
	}
}

// Without a sync running, mark-read connects by itself, as send does.
func TestMarkReadWithoutARunningSync(t *testing.T) {
	e := newEnv(t)
	w := ada()
	w.say(samPeer, tg.PeerID{Type: tg.PeerUser, ID: adaID}, 4, "when?")
	w.say(samPeer, samPeer, 5, "at six")
	w.say(samPeer, samPeer, 6, "sharp")
	w.dialogs[0].UnreadCount, w.dialogs[0].ReadInboxMaxID = 2, 4
	e.link(w)
	if row := e.chatRows()["user102"]; row["unread"] != true {
		t.Fatalf("before: %v", row)
	}
	if len(w.read) != 0 {
		t.Fatalf("linking and listing marked something read: %v", w.read)
	}
	got := e.data("mark-read", "--chat", "Sam Lee").(map[string]any)
	if got["chat"] != "user102" || got["messages"] != float64(2) || len(got) != 2 {
		t.Errorf("mark-read printed %v", got)
	}
	if !slices.Equal(w.read, []string{"user:102<=6 unmark=false"}) {
		t.Errorf("Telegram was told %q", w.read)
	}
	if row := e.chatRows()["user102"]; row["unread"] != false {
		t.Errorf("after: %v", row)
	}
	if out := e.ok("mark-read", "--chat", "user102"); !strings.Contains(out, "Marked user102 read") {
		t.Errorf("mark-read printed %q", out)
	}
	if _, _, err := e.run("mark-read", "--chat", "Nobody Atall"); err == nil || !strings.Contains(err.Error(), "no saved chat") || len(w.read) != 2 {
		t.Errorf("a chat that isn't saved: %v, %v", err, w.read)
	}
	// It is told without connecting: Telegram being out of reach does not
	// hide that the chat is not saved.
	w.mu.Lock()
	w.runErr = errors.New("network is unreachable")
	w.mu.Unlock()
	if _, _, err := e.run("mark-read", "--chat", "Nobody Atall"); err == nil || !strings.Contains(err.Error(), "no saved chat") {
		t.Errorf("a chat that isn't saved, offline: %v", err)
	}
}

// A name several chats have is told apart from a chat that isn't there by
// what the error is, not by its words: a name may hold those words.
func TestSeveralMatchIsTheErrorNotItsWords(t *testing.T) {
	store, err := tgexport.Open(tgexport.Options{Root: filepath.Join(t.TempDir(), "+15550100"), Location: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{201, 202} {
		if _, _, err := store.EnsureChat(tgexport.GroupPeer(id), tgexport.ChatPrivateGroup, "Dock Crew", fmt.Sprintf("chat%d", id)); err != nil {
			t.Fatal(err)
		}
	}
	_, err = resolveChat(store, "Dock Crew")
	if !errors.Is(err, errSeveral) || !strings.Contains(err.Error(), `"Dock Crew" matches several chats: `) {
		t.Errorf("a name two chats have: %v", err)
	}
	if _, err := resolveChat(store, "x matches several"); err == nil || errors.Is(err, errSeveral) {
		t.Errorf("a name no chat has, holding the words: %v", err)
	}
}

// A name two chats of one account have is not taken for another account's
// chat of that name: both accounts are named, and --account then tells
// which chat is meant.
func TestFindSavedDoesNotPassOverANameAmbiguousInAnAccount(t *testing.T) {
	e := newEnv(t)
	a := ada()
	a.say(samPeer, samPeer, 5, "to Ada")
	e.link(a)
	e.link(newWorld(tg.Self{ID: 777, FirstName: "Bo", Phone: "15550177"}))
	store, err := tgexport.Open(tgexport.Options{Root: filepath.Join(e.dir, "+15550177"), Location: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{201, 202} {
		if _, _, err := store.EnsureChat(tgexport.GroupPeer(id), tgexport.ChatPrivateGroup, "Sam Lee", fmt.Sprintf("chat%d", id)); err != nil {
			t.Fatal(err)
		}
	}
	_, _, err = e.run("messages", "--chat", "Sam Lee")
	if err == nil || !strings.Contains(err.Error(), "several accounts") ||
		!strings.Contains(err.Error(), "+15550100") || !strings.Contains(err.Error(), "+15550177") {
		t.Fatalf("Sam Lee in both accounts: %v", err)
	}
	if _, _, err := e.run("messages", "--chat", "Sam Lee", "--account", "+15550177"); !errors.Is(err, errSeveral) {
		t.Fatalf("two chats named Sam Lee in one account: %v", err)
	}
	if _, _, err := e.run("messages", "--chat", "Sam Lee", "--account", "+15550100"); err != nil {
		t.Fatalf("the one Sam Lee of the first account: %v", err)
	}
}

// Beside a running sync: a stranger's chat waits in the Screener, the bar
// and `chats` say so, `screener` decides, and mark-read and block go through
// the sync.
func TestFollowServesTheScreenerAndMarkRead(t *testing.T) {
	e := newEnv(t)
	w := ada()
	w.say(samPeer, samPeer, 5, "Tide's at six")
	e.link(w)

	ctx, stop := context.WithCancel(context.Background())
	signalContext = func() (context.Context, context.CancelFunc) { return ctx, stop }
	done := make(chan error, 1)
	go func() {
		root := newRoot()
		root.SetArgs([]string{"sync", "--follow"})
		done <- root.Execute()
	}()
	type barChat struct {
		Name string `json:"name"`
		At   int64  `json:"at"`
	}
	type barAccount struct {
		State    string    `json:"state"`
		Unread   int       `json:"unread"`
		Chats    []barChat `json:"chats"`
		Waiting  int       `json:"waiting"`
		Screener []barChat `json:"screener"`
	}
	barFile := filepath.Join(e.base, "run", "messages", "telegram.json")
	waitBar := func(what string, want func(barAccount) bool) barAccount {
		t.Helper()
		var line struct {
			Accounts []barAccount `json:"accounts"`
		}
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			data, err := os.ReadFile(barFile)
			line.Accounts = nil
			if err == nil && json.Unmarshal(data, &line) == nil && len(line.Accounts) == 1 && want(line.Accounts[0]) {
				return line.Accounts[0]
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("the bar line never said %s: %+v", what, line)
		return barAccount{}
	}
	waitBar("connected", func(a barAccount) bool { return a.State == "connected" })
	signalContext = func() (context.Context, context.CancelFunc) {
		return context.WithTimeout(context.Background(), 20*time.Second)
	}
	if out := e.ok("screener"); !strings.Contains(out, "Nobody is waiting.") {
		t.Errorf("screener with nobody waiting printed %q", out)
	}

	// A contact's message lights the bar; a stranger's, and a group the
	// account was added to, wait instead.
	fromSam := w.say(samPeer, samPeer, 200, "anyone there?")
	fromPat := w.say(patPeer, patPeer, 201, "hello, is this Ada?")
	added := w.say(lantern, patPeer, 202, "welcome aboard")
	for _, m := range []tg.Message{fromSam, fromPat, added} {
		w.events <- tg.NewMessage{Message: m}
	}
	// A chat waits from just before its first message is saved: the line is read once that message is in it too.
	line := waitBar("one unread and two waiting", func(a barAccount) bool {
		return a.Unread == 1 && a.Waiting == 2 && len(a.Screener) == 2 && a.Screener[0].At == added.Date.Unix()
	})
	if len(line.Chats) != 1 || line.Chats[0] != (barChat{"Sam Lee", fromSam.Date.Unix()}) {
		t.Errorf("the bar's unread chats: %+v", line.Chats)
	}
	if want := []barChat{{"Lantern Walk", added.Date.Unix()}, {"Pat Okafor", fromPat.Date.Unix()}}; !slices.Equal(line.Screener, want) {
		t.Errorf("the bar's waiting chats: %+v, want %+v", line.Screener, want)
	}
	// The unread chat says the start of its newest message; one that waits is named and no more.
	data, _ := os.ReadFile(barFile)
	if !strings.Contains(string(data), `"kind":"text","text":"anyone there?"`) {
		t.Errorf("the bar line does not say what the unread chat's newest message does: %s", data)
	}
	if strings.Contains(string(data), "is this Ada") || strings.Contains(string(data), "welcome aboard") {
		t.Errorf("the bar line holds what a waiting chat said: %s", data)
	}
	// It is saved like any other chat, and `chats` says how it stands; what
	// is unread is on disk within moments of the change.
	if got := e.resultWith("+15550100", "Pat Okafor", "is this Ada"); !strings.Contains(got, "is this Ada") {
		t.Errorf("the waiting chat was not saved:\n%s", got)
	}
	var rows map[string]map[string]any
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if rows = e.chatRows(); rows["user104"]["unread"] == true && rows["user102"]["unread"] == true {
			break
		}
	}
	if r := rows["user104"]; r["unread"] != true || r["screen"] != "waiting" || r["last_from"] != "Pat Okafor" || r["last_text"] != "hello, is this Ada?" {
		t.Errorf("chats row of a waiting chat: %v", r)
	}
	if r := rows["user102"]; r["unread"] != true || r["screen"] != "in" {
		t.Errorf("chats row of a contact's chat: %v", r)
	}

	// screener lists who waits, and decides.
	waiting := e.data("screener").([]any)
	want := []any{
		map[string]any{"account": "+15550100", "id": "chat202", "name": "Lantern Walk", "state": "waiting"},
		map[string]any{"account": "+15550100", "id": "user104", "name": "Pat Okafor", "state": "waiting"},
	}
	if len(waiting) != 2 || !sameRow(waiting[0], want[0]) || !sameRow(waiting[1], want[1]) {
		t.Errorf("screener --json: %v", waiting)
	}
	if out := e.ok("screener", "approve", "Pat Okafor"); !strings.Contains(out, "Let Pat Okafor in.") {
		t.Errorf("approve printed %q", out)
	}
	waitBar("the approved chat unread", func(a barAccount) bool {
		return a.Unread == 2 && a.Waiting == 1 && len(a.Chats) == 2 && a.Chats[0].Name == "Pat Okafor"
	})

	// mark-read, through the sync: Telegram is told, and the bar stops
	// counting the chat.
	got := e.data("mark-read", "--chat", "Pat Okafor").(map[string]any)
	if got["chat"] != "user104" || got["messages"] != float64(1) {
		t.Errorf("mark-read printed %v", got)
	}
	if !slices.Equal(w.read, []string{"user:104<=201 unmark=false"}) {
		t.Errorf("Telegram was told %q", w.read)
	}
	waitBar("one unread again", func(a barAccount) bool { return a.Unread == 1 && len(a.Chats) == 1 && a.Chats[0].Name == "Sam Lee" })

	// archive, through the sync: Telegram is told, and the bar stops
	// counting the chat, as for one archived on the phone; --undo
	// brings it back.
	got = e.data("archive", "--chat", "Sam Lee").(map[string]any)
	if got["archived"] != true || !strings.HasPrefix(fmt.Sprint(got["chat"]), "user") {
		t.Errorf("archive printed %v", got)
	}
	waitBar("nothing unread while archived", func(a barAccount) bool { return a.Unread == 0 })
	if out := e.ok("archive", "--chat", "Sam Lee", "--undo"); !strings.Contains(out, "Unarchived") {
		t.Errorf("archive --undo printed %q", out)
	}
	waitBar("unread again once unarchived", func(a barAccount) bool { return a.Unread == 1 })
	if len(w.archived) != 2 || !strings.HasSuffix(w.archived[0], " true") || !strings.HasSuffix(w.archived[1], " false") {
		t.Errorf("Telegram was told %q", w.archived)
	}
	if _, _, err := e.run("archive", "--chat", "Nobody Atall"); err == nil || !strings.Contains(err.Error(), "no saved chat") || len(w.archived) != 2 {
		t.Errorf("archiving an unsaved chat: %v, %q", err, w.archived)
	}

	// block: a group has nobody to block, and is not refused by the try.
	if _, _, err := e.run("screener", "block", "Lantern Walk"); err == nil || !strings.Contains(err.Error(), "can't be blocked") {
		t.Errorf("blocking a group: %v", err)
	}
	if st := screen.Open(filepath.Join(e.dir, "+15550100", ".tgcli")).State("chat202"); st != screen.Waiting {
		t.Errorf("the group is %s after the refused block", st)
	}
	e.ok("screener", "refuse", "chat202")
	if out := e.ok("screener", "block", "Pat Okafor"); !strings.Contains(out, "Blocked and refused Pat Okafor.") {
		t.Errorf("block printed %q", out)
	}
	if !slices.Equal(w.blocked, []tg.PeerID{patPeer}) {
		t.Errorf("Telegram blocked %v", w.blocked)
	}
	if refused := e.data("screener", "--refused").([]any); len(refused) != 2 {
		t.Errorf("screener --refused: %v", refused)
	}
	// A refused chat is saved all the same, and never lights the bar.
	w.events <- tg.NewMessage{Message: w.say(lantern, patPeer, 203, "still here")}
	again := w.say(samPeer, samPeer, 204, "and me")
	w.events <- tg.NewMessage{Message: again}
	waitBar("nothing of the refused chats", func(a barAccount) bool {
		return a.Unread == 1 && a.Waiting == 0 && len(a.Screener) == 0 && len(a.Chats) == 1 && a.Chats[0].At == again.Date.Unix()
	})
	if got := e.result("+15550100", "Lantern Walk"); !strings.Contains(got, "still here") {
		t.Errorf("a refused chat is no longer saved:\n%s", got)
	}

	stop()
	if err := <-done; err != nil {
		t.Errorf("the sync stopped with %v", err)
	}
}

func sameRow(got, want any) bool {
	g, ok := got.(map[string]any)
	w := want.(map[string]any)
	if !ok || len(g) != len(w) {
		return false
	}
	for k, v := range w {
		if g[k] != v {
			return false
		}
	}
	return true
}

// A sync from before mark-read and the Screener (the package was updated,
// the service not restarted) answers "unknown op": the command says what to
// do about it.
func TestAnOlderRunningSyncIsNamed(t *testing.T) {
	e := newEnv(t)
	w := ada()
	w.say(patPeer, patPeer, 5, "hello")
	e.link(w)
	held, err := lock.Acquire(e.store)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()
	stop, err := delegate.Serve(e.store, func(conn net.Conn, _ <-chan struct{}) {
		var r request
		if json.NewDecoder(conn).Decode(&r) == nil {
			_ = json.NewEncoder(conn).Encode(cli.Response{Error: `unknown op "` + r.Op + `"`})
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	for what, args := range map[string][]string{
		"mark-read":      {"mark-read", "--chat", "Pat Okafor"},
		"screener block": {"screener", "block", "Pat Okafor"},
	} {
		_, _, err := e.run(args...)
		if err == nil || !strings.Contains(err.Error(), "older tgcli without "+what) || !strings.Contains(err.Error(), "systemctl --user restart tgcli-sync") {
			t.Errorf("%s beside an older sync: %v", what, err)
		}
	}
	// Nothing was decided for a block that did not happen.
	if st := screen.Open(filepath.Join(e.dir, "+15550100", ".tgcli")).State("user104"); st != screen.In {
		t.Errorf("the chat is %s after a block that failed", st)
	}
}

func TestReadRPCsServeLiveSyncAndFallbackOnDirMismatch(t *testing.T) {
	e := newEnv(t)
	w := ada()
	w.say(samPeer, samPeer, 1, "hello via ipc")
	e.link(w)

	ctx, cancel := context.WithCancel(context.Background())
	oldSig := signalContext
	var syncUsed atomic.Bool
	signalContext = func() (context.Context, context.CancelFunc) {
		if syncUsed.CompareAndSwap(false, true) {
			return ctx, cancel
		}
		return context.WithTimeout(context.Background(), 10*time.Second)
	}
	t.Cleanup(func() { signalContext = oldSig })

	done := make(chan error, 1)
	go func() {
		root := newRoot()
		root.SetArgs([]string{"sync", "--follow"})
		done <- root.Execute()
	}()
	stopped := false
	t.Cleanup(func() {
		if !stopped {
			cancel()
			<-done
		}
	})
	// Wait until .send.sock is listening.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(filepath.Join(e.store, ".send.sock")); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// chats, messages, and draft list over live .send.sock.
	rows := e.data("chats").([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["name"] != "Sam Lee" {
		t.Fatalf("chats over IPC: %v", rows)
	}
	msgs := e.data("messages", "--chat", "Sam Lee", "--limit", "5").([]any)
	if len(msgs) != 1 || msgs[0].(map[string]any)["text"] != "hello via ipc" {
		t.Fatalf("messages over IPC: %v", msgs)
	}
	drafts := e.data("draft", "list").([]any)
	if len(drafts) != 0 {
		t.Fatalf("drafts over IPC: %v", drafts)
	}

	// Different --dir must fall back cleanly on dir_mismatch rather than returning the sync's chats.
	otherDir := t.TempDir()
	out, _, err := e.run("--dir", otherDir, "chats", "--json")
	if err != nil || strings.Contains(out, "Sam Lee") {
		t.Fatalf("dir mismatch fallback: err=%v out=%s", err, out)
	}

	cancel()
	stopped = true
	if err := <-done; err != nil {
		t.Fatalf("sync --follow: %v", err)
	}
}
