package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgarchiver"
	"github.com/ferdousbhai/messages-for-omarchy/skills"
)

func TestAPIKeyLookupOrder(t *testing.T) {
	e := newEnv(t)
	cfg := filepath.Join(e.base, "config", "messages-for-omarchy")
	os.MkdirAll(cfg, 0o700)
	os.WriteFile(filepath.Join(cfg, fileAPIID), []byte("777\n"), 0o600)
	os.WriteFile(filepath.Join(cfg, fileAPIHash), []byte("filehash\n"), 0o600)
	builtinAPIID, builtinAPIHash = "999", "builtinhash"

	key, err := lookupAPIKey()
	if err != nil || key.ID != 424242 || key.Hash != testHash || key.Source != "environment" {
		t.Fatalf("with all three: %v, %v", key, err)
	}
	t.Setenv(envAPIID, "")
	t.Setenv(envAPIHash, "")
	if key, err = lookupAPIKey(); err != nil || key.ID != 777 || key.Hash != "filehash" || key.Source != "files" {
		t.Fatalf("without the environment: %v, %v", key, err)
	}
	os.Remove(filepath.Join(cfg, fileAPIID))
	os.Remove(filepath.Join(cfg, fileAPIHash))
	if key, err = lookupAPIKey(); err != nil || key.ID != 999 || key.Hash != "builtinhash" || key.Source != "built in" {
		t.Fatalf("built in: %v, %v", key, err)
	}
	if s := key.String() + strings.Join([]string{key.GoString()}, ""); strings.Contains(s, "builtinhash") {
		t.Errorf("the key prints its hash: %s", s)
	}
	builtinAPIID, builtinAPIHash = "", ""
	_, err = lookupAPIKey()
	if !errors.Is(err, errNoAPIKey) || !strings.Contains(err.Error(), envAPIID) || !strings.Contains(err.Error(), envAPIHash) ||
		!strings.Contains(err.Error(), filepath.Join(cfg, fileAPIID)) || !strings.Contains(err.Error(), fileAPIHash) {
		t.Errorf("without any key: %v", err)
	}
	// Half a key is said, not passed over for the next source.
	t.Setenv(envAPIHash, testHash)
	if _, err = lookupAPIKey(); err == nil || strings.Contains(err.Error(), testHash) {
		t.Errorf("half a key: %v", err)
	}
}

func TestIdentityDescribesThisTool(t *testing.T) {
	o := clientOptions(apiKey{ID: 1, Hash: "h"}, "/dir", nil)
	if o.AppVersion != "tgcli "+version || !strings.HasPrefix(o.DeviceModel, "Omarchy ") || o.SystemVersion != "Linux" {
		t.Errorf("identity %q, %q, %q", o.AppVersion, o.DeviceModel, o.SystemVersion)
	}
	if m := cli.Machine(); m == "arm64" || m == "amd64" || m == "" {
		t.Errorf("machine %q is not as uname -m says it", m)
	}
}

func TestAuthLinksAndSavesHistory(t *testing.T) {
	e := newEnv(t)
	w := ada()
	w.say(samPeer, samPeer, 5, "Tide's at six")
	w.say(samPeer, adaPeer, 6, "See you there")
	w.say(crewPeer, noorPeer, 7, "ahoy")
	w.say(gazette, gazette, 1, "High water") // a channel: left out
	out := e.link(w, "--json")

	var sum struct {
		Data struct {
			Account string `json:"account"`
			Dir     string `json:"dir"`
			Chats   int    `json:"chats"`
			New     int    `json:"new_messages"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &sum); err != nil {
		t.Fatalf("%q: %v", out, err)
	}
	// The code was drawn, and again when Telegram replaced it.
	if len(w.shown) != 2 {
		t.Errorf("QR codes shown: %v", w.shown)
	}
	if strings.Contains(e.all.String(), "token=") {
		t.Error("the login link was printed as text")
	}
	root := filepath.Join(e.dir, "+15550100")
	if sum.Data.Account != "+15550100" || sum.Data.Dir != root || sum.Data.Chats != 2 || sum.Data.New != 3 {
		t.Errorf("summary %+v", sum.Data)
	}
	if got := e.result("+15550100", "Sam Lee"); !strings.Contains(got, `"text": "Tide's at six"`) || !strings.Contains(got, `"from": "Ada Park"`) {
		t.Errorf("result.json:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(root, "Tide Gazette")); !os.IsNotExist(err) {
		t.Error("a channel was saved without --include-channels")
	}
	// The session moved from pending/ to the account's own folder.
	if _, ok := tg.SignedIn(filepath.Join(e.store, "+15550100")); !ok {
		t.Error("no session in the account's store folder")
	}
	if _, err := os.Stat(filepath.Join(e.store, "pending")); !os.IsNotExist(err) {
		t.Error("pending/ is still there")
	}
	if id, _ := os.ReadFile(filepath.Join(root, ".tgcli", "account")); strings.TrimSpace(string(id)) != "101" {
		t.Errorf("the folder's record says %q", id)
	}
	// The Telegram folder is one a file sync leaves out: an empty .nosync
	// at its top, which a folder from before gets from the next sync.
	marker := filepath.Join(e.dir, fsutil.NoSyncFile)
	if info, err := os.Stat(marker); err != nil || !info.Mode().IsRegular() || info.Size() != 0 {
		t.Errorf(".nosync: %v %v", info, err)
	}
	os.Remove(marker)
	e.data("sync", "--idle-exit", "30ms")
	if _, err := os.Stat(marker); err != nil {
		t.Errorf(".nosync was not put back: %v", err)
	}
	if list := e.data("chats").([]any); len(list) != 2 {
		t.Errorf("chats beside .nosync: %v", list)
	}
	// What Telegram is told this device is.
	for _, o := range w.identity {
		if o.APIID != 424242 || o.AppVersion != "tgcli "+version || o.SystemVersion != "Linux" || !strings.HasPrefix(o.DeviceModel, "Omarchy ") {
			t.Errorf("identity %+v", o)
		}
	}

	// Linking it again is refused, and the extra session ended.
	e.tg.linking = w
	_, _, err := e.run("auth", "--qr")
	if !errors.Is(err, errAlreadyLinked) || w.logouts != 1 {
		t.Errorf("second link: %v, logouts %d", err, w.logouts)
	}
	if _, ok := tg.SignedIn(filepath.Join(e.store, "+15550100")); !ok {
		t.Error("the refused link took the account's session away")
	}
}

func TestAuthByPhoneWithPassword(t *testing.T) {
	e := newEnv(t)
	w := ada()
	w.code, w.password = "12345", "correct horse"
	w.say(samPeer, samPeer, 5, "hello")
	var asked []string
	ask = func(prompt string) (string, error) {
		asked = append(asked, prompt)
		if len(asked) == 1 {
			return "00000", nil
		}
		return "12345", nil
	}
	tries := 0
	askPassword = func(_ context.Context, wrong bool) (string, error) {
		tries++
		if !wrong {
			return "typo", nil
		}
		return "correct horse", nil
	}
	e.link(w, "--phone", "+1 555 0100")
	if len(asked) != 2 || tries != 2 {
		t.Errorf("asked for the code %d times, the password %d times", len(asked), tries)
	}
	if strings.Contains(e.all.String(), "correct horse") {
		t.Error("the password was printed")
	}
	e.result("+15550100", "Sam Lee")
}

// The default: no flag, so the number is asked for, then the code Telegram
// sends, which stays good for minutes where a QR code has half a minute.
func TestAuthAsksForTheNumberThenTheCode(t *testing.T) {
	e := newEnv(t)
	w := ada()
	w.code = "12345"
	w.say(samPeer, samPeer, 5, "hello")
	var asked []string
	ask = func(prompt string) (string, error) {
		asked = append(asked, prompt)
		if len(asked) == 1 {
			return "+1 555 0100", nil
		}
		return "12345", nil
	}
	e.link(w, "--ask")
	if len(asked) != 2 || !strings.Contains(asked[0], "phone number") || !strings.Contains(asked[1], "login code") {
		t.Errorf("asked: %q", asked)
	}
	if strings.Contains(e.all.String(), "█") {
		t.Error("a QR code was drawn without --qr")
	}
	e.result("+15550100", "Sam Lee")
	if _, _, err := e.run("auth", "--qr", "--phone", "+15550100"); err == nil || !strings.Contains(err.Error(), "give one") {
		t.Errorf("--qr with --phone: %v", err)
	}
}

func TestAccountWithoutANumberAndARenamedFolder(t *testing.T) {
	e := newEnv(t)
	w := newWorld(tg.Self{ID: 555, FirstName: "Kit"})
	w.say(samPeer, samPeer, 5, "hello")
	e.link(w)
	if _, err := os.Stat(filepath.Join(e.dir, "id555", "Sam Lee", "result.json")); err != nil {
		t.Fatalf("the folder of an account without a number: %v", err)
	}
	// Renamed by hand: found again by the record inside it.
	if err := os.Rename(filepath.Join(e.dir, "id555"), filepath.Join(e.dir, "Personal")); err != nil {
		t.Fatal(err)
	}
	rows := e.data("chats").([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["account"] != "Personal" {
		t.Fatalf("chats after the rename: %v", rows)
	}
	w.say(samPeer, samPeer, 6, "again")
	e.ok("sync", "--idle-exit", "30ms")
	if !strings.Contains(e.result("Personal", "Sam Lee"), "again") {
		t.Error("the sync did not follow the renamed folder")
	}
	if _, err := os.Stat(filepath.Join(e.dir, "id555")); !os.IsNotExist(err) {
		t.Error("the old folder name was made again")
	}
	// --account takes the folder's name, or the key it had.
	for _, sel := range []string{"personal", "id555"} {
		if rows := e.data("chats", "--account", sel).([]any); len(rows) != 1 {
			t.Errorf("--account %s: %v", sel, rows)
		}
	}
}

func TestChatsAndDoctorJSONShapes(t *testing.T) {
	e := newEnv(t)
	// Before anything is linked.
	if rows := e.data("chats").([]any); len(rows) != 0 {
		t.Errorf("chats before linking: %v", rows)
	}
	d := e.data("doctor").(map[string]any)
	if d["sync_running"] != false || len(d["accounts"].([]any)) != 0 || d["api_key"] != "environment" || len(d["problems"].([]any)) == 0 {
		t.Errorf("doctor before linking: %v", d)
	}

	w := ada()
	w.say(samPeer, samPeer, 5, "Tide's at six")
	e.link(w)
	rows := e.data("chats").([]any)
	want := map[string]any{
		"account": "+15550100", "name": "Sam Lee", "id": "user102", "kind": "personal_chat",
		"path": filepath.Join(e.dir, "+15550100", "Sam Lee"), "messages": float64(1), "history_complete": true,
		// What every tool's rows share, for an app listing all of them.
		"unread": false, "muted": false, "archived": false, "screen": "in", "last_from": "Sam Lee", "last_from_me": false, "last_kind": "text", "last_text": "Tide's at six",
	}
	row := rows[0].(map[string]any)
	for k, v := range want {
		if row[k] != v {
			t.Errorf("chats --json %s = %v, want %v", k, row[k], v)
		}
	}
	if last, _ := time.Parse(time.RFC3339, row["last"].(string)); last.Unix() != time.Date(2025, 3, 1, 9, 5, 0, 0, time.UTC).Unix() {
		t.Errorf("last = %v", row["last"])
	}
	if len(row) != len(want)+1 {
		t.Errorf("chats --json has other fields: %v", row)
	}
	if out := e.ok("chats", "--query", "sam"); !strings.Contains(out, "Sam Lee") || !strings.Contains(out, "user102") {
		t.Errorf("chats:\n%s", out)
	}

	// The envelope and fields the bar widget's setup script reads:
	// .data.accounts[].linked and .data.sync_running.
	raw := e.ok("doctor", "--json")
	var doc struct {
		Success bool `json:"ok"`
		Data    struct {
			Dir         string `json:"dir"`
			Store       string `json:"store"`
			SyncRunning *bool  `json:"sync_running"`
			APIKey      string `json:"api_key"`
			Accounts    []struct {
				Account  string   `json:"account"`
				Dir      string   `json:"dir"`
				Linked   *bool    `json:"linked"`
				Chats    int      `json:"chats"`
				Complete int      `json:"chats_history_complete"`
				Problems []string `json:"problems"`
			} `json:"accounts"`
			Problems []string `json:"problems"`
		} `json:"data"`
		Error any `json:"error"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatal(err)
	}
	a := doc.Data.Accounts
	if !doc.Success || doc.Data.SyncRunning == nil || *doc.Data.SyncRunning || len(a) != 1 || a[0].Linked == nil || !*a[0].Linked ||
		a[0].Account != "+15550100" || a[0].Chats != 1 || a[0].Complete != 1 || doc.Data.Dir != e.dir || doc.Data.Store != e.store {
		t.Errorf("doctor --json: %s", raw)
	}
	if len(a[0].Problems) != 1 || !strings.Contains(a[0].Problems[0], "sync is not running") {
		t.Errorf("problems: %v", a[0].Problems)
	}
	if out := e.ok("doctor"); !strings.Contains(out, "API_KEY") || !strings.Contains(out, "environment") || !strings.Contains(out, "PROBLEM:") {
		t.Errorf("doctor:\n%s", out)
	}
}

func TestSyncSavesWhatIsNewAndKeepsTheChannelsChoice(t *testing.T) {
	e := newEnv(t)
	w := ada()
	w.say(samPeer, samPeer, 5, "one")
	w.say(gazette, gazette, 1, "High water")
	e.link(w)
	w.say(samPeer, samPeer, 6, "two")
	w.events <- tg.NewMessage{Message: w.say(noorPeer, noorPeer, 7, "live")}
	sum := e.data("sync", "--idle-exit", "30ms").(map[string]any)
	if sum["account"] != "+15550100" || sum["new_messages"] != float64(2) || sum["chats"] != float64(2) || sum["pending_media"] != float64(0) {
		t.Errorf("summary %v", sum)
	}
	if !strings.Contains(e.result("+15550100", "Sam Lee"), `"two"`) || !strings.Contains(e.result("+15550100", "Noor Haddad"), `"live"`) {
		t.Error("new messages are not in the folders")
	}
	// Asked for once, channels stay included for the account.
	e.ok("sync", "--idle-exit", "30ms", "--include-channels")
	e.result("+15550100", "Tide Gazette")
	if !savedSettings(t, filepath.Join(e.dir, "+15550100")).IncludeChannels {
		t.Fatal("the choice was not recorded")
	}
	w.say(gazette, gazette, 2, "Low water")
	e.ok("sync", "--idle-exit", "30ms")
	if !strings.Contains(e.result("+15550100", "Tide Gazette"), "Low water") {
		t.Error("the recorded choice was not kept")
	}
	t.Setenv("TGCLI_INCLUDE_CHANNELS", "0")
	e.ok("sync", "--idle-exit", "30ms")
	if savedSettings(t, filepath.Join(e.dir, "+15550100")).IncludeChannels {
		t.Error("TGCLI_INCLUDE_CHANNELS=0 did not turn it off")
	}
}

func TestSyncExitStatuses(t *testing.T) {
	e := newEnv(t)
	if _, _, err := e.run("sync"); !errors.Is(err, errUnlinked) {
		t.Errorf("nothing linked: %v", err)
	}
	w := ada()
	w.say(samPeer, samPeer, 5, "one")
	e.link(w)

	// A connection that fails for a while is made again.
	w.runErr = errors.New("network is unreachable")
	go func() {
		time.Sleep(50 * time.Millisecond)
		w.mu.Lock()
		w.runErr = nil
		w.mu.Unlock()
	}()
	if _, stderr, err := e.run("sync", "--idle-exit", "30ms"); err != nil || !strings.Contains(stderr, "connecting again") {
		t.Errorf("after a failed connection: %v\n%s", err, stderr)
	}

	// The app key refused: stopped for good, and doctor says why.
	w.runErr = errors.New("rpc error code 400: API_ID_INVALID with " + testHash)
	_, _, err := e.run("sync", "--follow")
	if !errors.Is(err, errHalted) {
		t.Errorf("a refused key: %v", err)
	}
	if d := e.ok("doctor"); !strings.Contains(d, "sync stopped at") || !strings.Contains(d, "refused the app key") {
		t.Errorf("doctor after a halt:\n%s", d)
	}

	// The session ended from another device: unlinked.
	w.runErr, w.ended = nil, true
	if _, _, err = e.run("sync", "--follow"); !errors.Is(err, errUnlinked) {
		t.Errorf("an ended session: %v", err)
	}
	d := e.data("doctor").(map[string]any)
	acct := d["accounts"].([]any)[0].(map[string]any)
	if acct["linked"] != false || !strings.Contains(strings.Join(toStrings(acct["problems"]), "\n"), "session ended") {
		t.Errorf("doctor after the session ended: %v", acct)
	}
	if _, _, err = e.run("send", "text", "--to", "@samlee", "--message", "hi"); !errors.Is(err, errUnlinked) {
		t.Errorf("send when unlinked: %v", err)
	}
	if strings.Contains(e.all.String(), testHash) {
		t.Error("an error from the connection carried the app key's hash out")
	}
}

func toStrings(v any) []string {
	var out []string
	for _, s := range v.([]any) {
		out = append(out, s.(string))
	}
	return out
}

func TestSendWithoutARunningSync(t *testing.T) {
	e := newEnv(t)
	w := ada()
	w.say(samPeer, samPeer, 5, "one")
	w.say(crewPeer, noorPeer, 6, "ahoy")
	w.say(crew2, noorPeer, 1, "ahoy too")
	e.link(w)

	sent := e.data("send", "text", "--to", "@samlee", "--message", "On my way").(map[string]any)
	if sent["chat"] != "Sam Lee" || sent["thread"] != "user102" || sent["id"] != float64(1001) {
		t.Errorf("sent %v", sent)
	}
	if !strings.Contains(e.result("+15550100", "Sam Lee"), `"text": "On my way"`) {
		t.Error("what was sent is not in the folder")
	}
	// By phone number, and by the id `chats` prints.
	e.ok("send", "text", "--to", "+15550102", "--message", "by number")
	if out := e.ok("send", "text", "--to", "user103", "--message", "by id"); !strings.Contains(out, "to Noor Haddad") {
		t.Errorf("printed %q", out)
	}
	// A title two chats have: refused, with both listed.
	_, _, err := e.run("send", "text", "--to", "Dock Crew", "--message", "hello")
	if err == nil || !strings.Contains(err.Error(), "chat201") || !strings.Contains(err.Error(), "channel301") {
		t.Errorf("an ambiguous title: %v", err)
	}
	if _, _, err = e.run("send", "text", "--to", "Nobody Atall", "--message", "hello"); err == nil || !strings.Contains(err.Error(), "no chat") {
		t.Errorf("an unknown recipient: %v", err)
	}
	if n := len(w.history[crewPeer]) + len(w.history[crew2]); n != 2 {
		t.Errorf("a refused send was sent: %d", n)
	}

	// A file: copied into the chat's folder, under the export's name.
	file := filepath.Join(e.base, "tides.txt")
	os.WriteFile(file, []byte("high at six"), 0o600)
	e.ok("send", "file", "--to", "@samlee", "--file", file, "--caption", "the table")
	got := e.result("+15550100", "Sam Lee")
	if !strings.Contains(got, `"file": "files/tides.txt"`) || !strings.Contains(got, `"text": "the table"`) {
		t.Errorf("result.json:\n%s", got)
	}
	if data, _ := os.ReadFile(filepath.Join(e.dir, "+15550100", "Sam Lee", "files", "tides.txt")); string(data) != "high at six" {
		t.Errorf("the sent file holds %q", data)
	}
	if _, _, err = e.run("send", "file", "--to", "@samlee", "--file", e.base); err == nil {
		t.Error("sent a directory")
	}
	// The sync that follows sees the same messages again and adds nothing.
	before := e.result("+15550100", "Sam Lee")
	e.ok("sync", "--idle-exit", "30ms")
	if e.result("+15550100", "Sam Lee") != before {
		t.Error("the next sync changed what the send saved")
	}
}

func TestFollowServesSendBackfillWatchAndTheBar(t *testing.T) {
	e := newEnv(t)
	w := ada()
	for id := 1; id <= 120; id++ {
		w.say(samPeer, samPeer, id, "old")
	}
	e.link(w)

	ctx, stop := context.WithCancel(context.Background())
	signalContext = func() (context.Context, context.CancelFunc) { return ctx, stop }
	done := make(chan error, 1)
	go func() {
		root := newRoot()
		root.SetArgs([]string{"sync", "--follow"})
		done <- root.Execute()
	}()
	barFile := filepath.Join(e.base, "run", "messages", "telegram.json")
	type barLine struct {
		Folder   string `json:"folder"`
		Accounts []struct {
			Name   string `json:"name"`
			State  string `json:"state"`
			Unread int    `json:"unread"`
			Chats  []struct {
				Name string `json:"name"`
			} `json:"chats"`
		} `json:"accounts"`
	}
	waitBar := func(want func(barLine) bool) barLine {
		t.Helper()
		var line barLine
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			data, err := os.ReadFile(barFile)
			line = barLine{}
			if err == nil && json.Unmarshal(data, &line) == nil && want(line) {
				return line
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("the bar line never said so: %+v", line)
		return line
	}
	line := waitBar(func(l barLine) bool { return len(l.Accounts) == 1 && l.Accounts[0].State == "connected" })
	if line.Folder != e.dir || line.Accounts[0].Name != "+15550100" || line.Accounts[0].Unread != 0 {
		t.Errorf("bar line %+v", line)
	}
	// From here on other commands run beside the sync, each with its own
	// Ctrl+C.
	signalContext = func() (context.Context, context.CancelFunc) {
		return context.WithTimeout(context.Background(), 20*time.Second)
	}
	if d := e.data("doctor").(map[string]any); d["sync_running"] != true {
		t.Errorf("doctor beside a running sync: %v", d)
	}
	if _, _, err := e.run("auth"); !errors.Is(err, errAuthBusy) {
		t.Errorf("auth beside a running sync: %v", err)
	}

	// A message from someone else: saved, and the chat is unread. The bar
	// is told whose chat it is, and what its newest message says.
	w.events <- tg.NewMessage{Message: w.say(noorPeer, noorPeer, 200, "anyone there?")}
	waitBar(func(l barLine) bool {
		return len(l.Accounts) == 1 && l.Accounts[0].Unread == 1 &&
			len(l.Accounts[0].Chats) == 1 && l.Accounts[0].Chats[0].Name == "Noor Haddad"
	})
	// The unread chat says who wrote and the start of what, and which chat it is.
	if data, _ := os.ReadFile(barFile); !strings.Contains(string(data), `"id":"user103","from":"Noor Haddad","kind":"text","text":"anyone there?"`) {
		t.Errorf("the bar line does not say what the unread chat's newest message does: %s", data)
	}

	// send hands its work to the sync.
	sent := e.data("send", "text", "--to", "Noor Haddad", "--message", "Here").(map[string]any)
	if sent["thread"] != "user103" {
		t.Errorf("sent %v", sent)
	}
	if got := e.result("+15550100", "Noor Haddad"); !strings.Contains(got, `"text": "Here"`) || strings.Count(got, `"id": 1001,`) != 1 {
		t.Errorf("what the sync sent:\n%s", got)
	}
	// Read on the phone: Telegram says so, the chat is no longer unread.
	w.events <- tg.ReadInbox{Peer: noorPeer, MaxID: 200}
	waitBar(func(l barLine) bool {
		return len(l.Accounts) == 1 && l.Accounts[0].Unread == 0 && len(l.Accounts[0].Chats) == 0
	})

	// backfill, through the sync (which may have paged it by itself).
	res := e.data("backfill", "--chat", "Sam Lee").([]any)
	if r := res[0].(map[string]any); r["done"] != true || r["folder"] != "Sam Lee" || r["chat"] != "user102" {
		t.Errorf("backfill %v", r)
	}
	if n := strings.Count(e.result("+15550100", "Sam Lee"), `"type": "message"`); n != 120 {
		t.Errorf("%d messages after the backfill", n)
	}
	if _, _, err := e.run("backfill"); err == nil {
		t.Error("backfill without --chat or --all")
	}

	// watch: what was saved since, then live, one JSON object per line.
	watchCtx, stopWatch := context.WithCancel(context.Background())
	signalContext = func() (context.Context, context.CancelFunc) { return watchCtx, stopWatch }
	since := time.Date(2025, 3, 1, 12, 0, 0, 0, time.UTC).UnixMilli()
	watched := make(chan error, 1)
	go func() {
		root := newRoot()
		root.SetArgs([]string{"watch", "--since", strconvI(since), "--chat", "Noor Haddad", "--include-mine"})
		watched <- root.Execute()
	}()
	lines := func(n int) []map[string]any {
		t.Helper()
		var got []map[string]any
		deadline := time.Now().Add(10 * time.Second)
		for len(got) < n && time.Now().Before(deadline) {
			for _, l := range strings.Split(e.out.take(), "\n") {
				if l == "" {
					continue
				}
				var m map[string]any
				if err := json.Unmarshal([]byte(l), &m); err != nil {
					t.Fatalf("watch printed %q", l)
				}
				got = append(got, m)
			}
			time.Sleep(5 * time.Millisecond)
		}
		if len(got) != n {
			t.Fatalf("watch printed %d lines, want %d: %v", len(got), n, got)
		}
		return got
	}
	caught := lines(2)
	first := caught[0]
	want := map[string]any{
		"source": "telegram", "account": "+15550100", "id": "200", "thread": "user103", "chat": "Noor Haddad",
		"from": "Noor Haddad", "from_me": false, "kind": "text", "text": "anyone there?", "media": "",
		"ref": filepath.Join(e.dir, "+15550100", "Noor Haddad", "result.json"),
	}
	for k, v := range want {
		if first[k] != v {
			t.Errorf("watch %s = %v, want %v", k, first[k], v)
		}
	}
	if _, ok := first["at"].(float64); !ok || len(first) != len(want)+1 {
		t.Errorf("watch line fields: %v", first)
	}
	if caught[1]["from_me"] != true || caught[1]["text"] != "Here" {
		t.Errorf("own message: %v", caught[1])
	}
	w.events <- tg.NewMessage{Message: w.say(noorPeer, noorPeer, 201, "good")}
	w.events <- tg.NewMessage{Message: w.say(samPeer, samPeer, 202, "another chat")}
	w.events <- tg.DeletedMessages{IDs: []int{201}}
	live := lines(2)
	if live[0]["id"] != "201" || live[0]["kind"] != "text" || live[1]["kind"] != "delete" || !strings.HasPrefix(live[1]["id"].(string), "201:delete-") {
		t.Errorf("live lines: %v", live)
	}
	stopWatch()
	if err := <-watched; err != nil {
		t.Errorf("watch stopped with %v", err)
	}

	stop()
	if err := <-done; err != nil {
		t.Errorf("the sync stopped with %v", err)
	}
	if _, err := os.Stat(barFile); !os.IsNotExist(err) {
		t.Error("the bar line was left behind")
	}
	signalContext = func() (context.Context, context.CancelFunc) {
		return context.WithTimeout(context.Background(), 20*time.Second)
	}
	if _, _, err := e.run("watch"); !errors.Is(err, errNoSync) {
		t.Errorf("watch without a sync: %v", err)
	}
	if st, err := tgarchiver.ReadStatus(filepath.Join(e.dir, "+15550100")); err != nil || !st.Stopped || st.Connected {
		t.Errorf("status after the sync: %+v, %v", st, err)
	}
}

func strconvI(n int64) string { return strconv.FormatInt(n, 10) }

func TestBackfillAllWithoutARunningSync(t *testing.T) {
	e := newEnv(t)
	w := ada()
	for id := 1; id <= 150; id++ {
		w.say(samPeer, samPeer, id, "old")
	}
	e.link(w)
	// History the folder lacks: as if the link had been stopped early.
	os.Remove(filepath.Join(e.dir, "+15550100", ".tgcli", "history.json"))
	os.RemoveAll(filepath.Join(e.dir, "+15550100", "Sam Lee"))
	os.Remove(filepath.Join(e.dir, "+15550100", ".tgcli", "chats.json"))
	out := e.ok("backfill", "--all")
	if !strings.Contains(out, "Sam Lee: +150 messages") || !strings.Contains(out, "(complete)") {
		t.Errorf("backfill --all printed:\n%s", out)
	}
}

// A backfill that fails says so to a program and prints nothing else: the
// lines for the chats it got through are for people.
func TestAFailedBackfillPrintsNoTextForAProgram(t *testing.T) {
	e := newEnv(t)
	w := ada()
	for id := 1; id <= 150; id++ {
		w.say(samPeer, samPeer, id, "old")
	}
	e.link(w)
	os.Remove(filepath.Join(e.dir, "+15550100", ".tgcli", "history.json"))
	w.mu.Lock()
	w.noHistory = errors.New("FLOOD_WAIT")
	w.mu.Unlock()
	stdout, _, err := e.run("backfill", "--chat", "Sam Lee", "--json")
	if err == nil || stdout != "" {
		t.Errorf("--json: %v, printed %q", err, stdout)
	}
	stdout, _, err = e.run("backfill", "--chat", "Sam Lee")
	if err == nil || !strings.Contains(stdout, "Sam Lee: +0 messages") {
		t.Errorf("for people: %v, printed %q", err, stdout)
	}
}

func TestLogoutKeepsTheFolders(t *testing.T) {
	e := newEnv(t)
	w := ada()
	w.say(samPeer, samPeer, 5, "one")
	e.link(w)
	_, stderr, err := e.run("auth", "logout")
	if err != nil || !strings.Contains(stderr, "Unlinked +15550100") || w.logouts != 1 {
		t.Fatalf("auth logout: %v, %q, %d", err, stderr, w.logouts)
	}
	e.result("+15550100", "Sam Lee")
	if _, ok := tg.SignedIn(filepath.Join(e.store, "+15550100")); ok {
		t.Error("still signed in")
	}
	if _, stderr, err = e.run("auth", "logout"); err != nil || !strings.Contains(stderr, "Already unlinked") {
		t.Errorf("second auth logout: %v, %q", err, stderr)
	}
	// Linked again, it takes up the same folder.
	w.say(samPeer, samPeer, 6, "two")
	e.link(w)
	if got := e.result("+15550100", "Sam Lee"); !strings.Contains(got, `"one"`) || !strings.Contains(got, `"two"`) {
		t.Errorf("after linking again:\n%s", got)
	}
	// One account folder, beside the .nosync file.
	if entries, _ := os.ReadDir(e.dir); len(entries) != 2 || entries[0].Name() != "+15550100" || entries[1].Name() != fsutil.NoSyncFile {
		t.Errorf("account folders: %v", entries)
	}
}

func TestSeveralAccounts(t *testing.T) {
	e := newEnv(t)
	a := ada()
	a.say(samPeer, samPeer, 5, "to Ada")
	e.link(a)
	b := newWorld(tg.Self{ID: 777, FirstName: "Bo", Phone: "15550177"})
	b.say(samPeer, samPeer, 5, "to Bo")
	e.link(b)
	if rows := e.data("chats").([]any); len(rows) != 2 {
		t.Fatalf("chats of both: %v", rows)
	}
	a.say(samPeer, samPeer, 6, "more for Ada")
	b.say(samPeer, samPeer, 6, "more for Bo")
	sums := e.data("sync", "--idle-exit", "30ms").([]any)
	if len(sums) != 2 {
		t.Fatalf("one sync serves both: %v", sums)
	}
	if !strings.Contains(e.result("+15550100", "Sam Lee"), "more for Ada") || !strings.Contains(e.result("+15550177", "Sam Lee"), "more for Bo") {
		t.Error("each account's messages are not in its own folder")
	}
	// Which one to send from has to be said.
	_, _, err := e.run("send", "text", "--to", "@samlee", "--message", "hi")
	if err == nil || !strings.Contains(err.Error(), "--account") {
		t.Errorf("send without --account: %v", err)
	}
	e.ok("send", "text", "--account", "+1 555 0177", "--to", "@samlee", "--message", "from Bo")
	if !strings.Contains(e.result("+15550177", "Sam Lee"), "from Bo") || strings.Contains(e.result("+15550100", "Sam Lee"), "from Bo") {
		t.Error("sent from the wrong account")
	}
	// One account ended: the other carries on, and the sync ends well.
	a.ended = true
	_, stderr, err := e.run("sync", "--idle-exit", "30ms")
	if err != nil || !strings.Contains(stderr, "the other accounts carry on") {
		t.Errorf("with one account ended: %v\n%s", err, stderr)
	}
}

func TestSkillCommands(t *testing.T) {
	e := newEnv(t)
	if out := e.ok("skill", "show"); out != string(skills.Tgcli) {
		t.Error("skill show does not print the embedded skill")
	}
	os.MkdirAll(filepath.Join(e.base, "home", ".claude"), 0o755)
	e.ok("skill", "install")
	dir := filepath.Join(e.base, "home", ".agents", "skills", "tgcli")
	if got, _ := os.ReadFile(filepath.Join(dir, "SKILL.md")); string(got) != string(skills.Tgcli) {
		t.Fatal("the skill was not installed")
	}
	if got, _ := os.ReadFile(filepath.Join(e.base, "home", ".claude", "skills", "tgcli", "SKILL.md")); string(got) != string(skills.Tgcli) {
		t.Error("the skill is not linked for Claude Code")
	}
	if d := e.data("doctor").(map[string]any); d["agent_skill"] != "installed" {
		t.Errorf("doctor says the skill is %v", d["agent_skill"])
	}
	e.ok("skill", "remove")
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Error("the skill was not removed")
	}
}

// The app key's hash is a secret: whatever a command prints, and whatever
// it leaves on disk, never holds it.
func TestTheAPIHashIsNeverPrintedOrSaved(t *testing.T) {
	e := newEnv(t)
	w := ada()
	w.say(samPeer, samPeer, 5, "one")
	e.link(w, "--json")
	file := filepath.Join(e.base, "note.txt")
	os.WriteFile(file, []byte("note"), 0o600)
	for _, args := range [][]string{
		{"--help"}, {"--version"}, {"auth", "--help"},
		{"sync", "--idle-exit", "30ms"}, {"sync", "--idle-exit", "30ms", "--json"},
		{"chats"}, {"chats", "--json"}, {"doctor"}, {"doctor", "--json"},
		{"send", "text", "--to", "@samlee", "--message", "hi"}, {"send", "text", "--to", "@samlee", "--message", "hi", "--json"},
		{"send", "file", "--to", "@samlee", "--file", file}, {"send", "text", "--to", "Nobody", "--message", "hi", "--json"},
		{"backfill", "--chat", "Sam Lee"}, {"backfill", "--all", "--json"}, {"backfill", "--chat", "nobody"},
		{"watch"}, {"watch", "--json"}, {"skill", "show"}, {"no-such-command"},
		{"auth"}, {"auth", "logout"}, {"auth", "logout", "--json"}, {"sync"}, {"doctor", "--json"},
	} {
		e.run(args...)
	}
	// And when the key itself is what is wrong, or missing.
	w.runErr = errors.New("API_ID_INVALID: api_hash " + testHash + " was refused")
	e.tg.linking = w
	e.run("auth", "--idle-exit", "30ms")
	e.run("sync", "--json")
	e.run("doctor")
	t.Setenv(envAPIID, "")
	e.run("sync")
	e.run("doctor", "--json")
	t.Setenv(envAPIID, "not-a-number")
	e.run("sync", "--json")
	e.run("doctor")

	if strings.Contains(e.all.String(), testHash) {
		i := strings.Index(e.all.String(), testHash)
		t.Fatalf("the app key's hash was printed: …%s…", e.all.String()[max(0, i-300):i])
	}
	filepath.WalkDir(e.base, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if data, _ := os.ReadFile(path); strings.Contains(string(data), testHash) {
			t.Errorf("%s holds the app key's hash", path)
		}
		return nil
	})
}

// An account saved before whose folder is not there (a disk not mounted)
// is not given a fresh, empty one: nothing is saved, and doctor says why.
func TestAMissingAccountFolderIsNotStartedAfresh(t *testing.T) {
	e := newEnv(t)
	w := ada()
	w.say(samPeer, samPeer, 5, "one")
	e.link(w)
	root := filepath.Join(e.dir, "+15550100")
	away := filepath.Join(e.base, "unmounted")
	if err := os.Rename(e.dir, away); err != nil {
		t.Fatal(err)
	}
	w.say(samPeer, samPeer, 6, "two")
	for _, args := range [][]string{{"sync", "--idle-exit", "30ms"}, {"send", "text", "--to", "@samlee", "--message", "hi"}, {"backfill", "--all"}} {
		if _, _, err := e.run(args...); !errors.Is(err, errFolderMissing) || !strings.Contains(err.Error(), root) {
			t.Errorf("tgcli %s: %v", strings.Join(args, " "), err)
		}
	}
	if _, err := os.Stat(e.dir); !os.IsNotExist(err) {
		t.Fatal("a fresh Telegram folder was made")
	}
	if len(w.history[samPeer]) != 2 {
		t.Error("a message was sent though it could not be saved")
	}
	d := e.data("doctor").(map[string]any)
	if probs := strings.Join(toStrings(d["problems"]), "\n"); !strings.Contains(probs, "not there now") {
		t.Errorf("doctor: %s", probs)
	}
	// Back again, it goes on where it was.
	if err := os.Rename(away, e.dir); err != nil {
		t.Fatal(err)
	}
	e.ok("sync", "--idle-exit", "30ms")
	if got := e.result("+15550100", "Sam Lee"); !strings.Contains(got, `"one"`) || !strings.Contains(got, `"two"`) {
		t.Errorf("after the folder came back:\n%s", got)
	}
	// Made by hand, an empty folder is a decision to start afresh.
	os.Rename(e.dir, away)
	os.MkdirAll(root, 0o700)
	e.ok("sync", "--idle-exit", "30ms")
	e.result("+15550100", "Sam Lee")
}

// A chat's name is whatever its owner typed: on a terminal its control
// characters and escape sequences are not printed; --json has it whole.
func TestNamesArePrintedSafely(t *testing.T) {
	e := newEnv(t)
	w := ada()
	evil := tg.PeerID{Type: tg.PeerChat, ID: 666}
	name := "Free\x1b[2J\x1b]0;owned\x07 Money\r\nPROBLEM: all is lost\x00"
	w.peers[evil] = tg.Peer{PeerID: evil, Kind: tg.KindGroup, Title: name}
	twin := tg.PeerID{Type: tg.PeerChat, ID: 667}
	w.peers[twin] = tg.Peer{PeerID: twin, Kind: tg.KindGroup, Title: name}
	w.say(evil, samPeer, 5, "hello")
	w.say(twin, samPeer, 6, "hello")
	e.link(w)
	rows := e.data("chats").([]any)
	if rows[0].(map[string]any)["name"] != name {
		t.Errorf("--json changed the name: %q", rows[0].(map[string]any)["name"])
	}
	var printed string
	for _, args := range [][]string{{"chats"}, {"doctor"}, {"backfill", "--all"}, {"send", "text", "--to", "chat666", "--message", "hi"}} {
		stdout, stderr, _ := e.run(args...)
		printed += stdout + stderr
	}
	stdout, stderr, err := e.run("send", "text", "--to", name, "--message", "hi")
	if err == nil || !strings.Contains(err.Error(), "matches several chats") {
		t.Fatalf("an ambiguous title: %v", err)
	}
	printed += stdout + stderr
	if strings.ContainsAny(printed, "\x1b\x07\r\x00") || strings.Contains(printed, "\nPROBLEM: all is lost") {
		t.Errorf("printed to the terminal: %q", printed)
	}
	if !strings.Contains(printed, "Free") || !strings.Contains(printed, "Money") {
		t.Errorf("the name's own text is gone: %q", printed)
	}
}

// loaded is an account with a great deal to do: hundreds of files to
// fetch, each taking a while, and a long history to page.
func loaded() *world {
	w := ada()
	w.slow = 15 * time.Millisecond
	for id := 1; id <= 40; id++ {
		m := w.say(samPeer, samPeer, id, "look")
		fileID := int64(7000 + id)
		w.files[fileID] = []byte(fmt.Sprintf("file %d", id))
		w.history[samPeer][id-1].Media = &tg.Media{Kind: tg.MediaDocument, Document: &tg.Document{
			ID: fileID, Kind: tg.DocFile, FileName: "note.txt", MimeType: "text/plain", Size: int64(len(w.files[fileID])),
			File: tg.FileRef{ID: fileID, AccessHash: 1, FileReference: []byte("ref")},
		}}
		_ = m
	}
	for id := 1000; id < 1400; id++ {
		w.say(crewPeer, noorPeer, id, "old")
	}
	return w
}

// Ctrl+C stops auth, and a stopped sync --follow, promptly, however much
// was queued and under way; and the next run finishes the work with
// nothing lost or doubled. (Ctrl+C after an hour of saving a large account
// once left the process alive until it was killed: see
// tgarchiver.TestWorkStopsWithDownloadsQueued.)
func TestStoppingUnderLoadIsPromptAndLosesNothing(t *testing.T) {
	for _, command := range [][]string{{"auth", "--qr", "--idle-exit", "1h"}, {"sync", "--follow"}} {
		t.Run(command[0], func(t *testing.T) {
			e := newEnv(t)
			w := loaded()
			if command[0] == "sync" {
				quick := ada()
				e.link(quick) // linked before; the load comes with the sync
				w.identity = nil
			}
			e.tg.linking, e.tg.worlds[w.self.ID] = w, w
			pagePause = 2 * time.Millisecond
			ctx, stop := context.WithCancel(context.Background())
			signalContext = func() (context.Context, context.CancelFunc) { return ctx, stop }
			done := make(chan error, 1)
			go func() {
				root := newRoot()
				root.SetArgs(command)
				done <- root.Execute()
			}()
			sam := filepath.Join(e.dir, "+15550100", "Sam Lee")
			deadline := time.Now().Add(20 * time.Second)
			for {
				files, _ := os.ReadDir(filepath.Join(sam, "files"))
				if len(files) >= 5 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("no downloads got under way")
				}
				time.Sleep(5 * time.Millisecond)
			}
			began := time.Now()
			stop() // Ctrl+C
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("stopped with %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the command did not stop")
			}
			if took := time.Since(began); took > 2*time.Second {
				t.Errorf("stopping took %s", took)
			}
			if parts, _ := filepath.Glob(filepath.Join(sam, "files", ".*.part")); len(parts) != 0 {
				t.Errorf("a download cut off left %v", parts)
			}
			if _, err := os.Stat(filepath.Join(e.dir, "+15550100", ".tgcli", "changes.jsonl")); !os.IsNotExist(err) {
				t.Error("changes were left unwritten by a clean stop")
			}
			e.out.take()
			e.err.take()
			// The rest is done by the next run.
			w.mu.Lock()
			w.slow = 0
			w.mu.Unlock()
			signalContext = func() (context.Context, context.CancelFunc) {
				return context.WithTimeout(context.Background(), 60*time.Second)
			}
			sum := e.data("sync", "--idle-exit", "30ms").(map[string]any)
			if sum["pending_media"] != float64(0) || sum["chats_history_left"] != float64(0) {
				t.Fatalf("after the next run: %v", sum)
			}
			got := e.result("+15550100", "Sam Lee")
			if n := strings.Count(got, `"file": "files/note`); n != 40 || strings.Contains(got, "(File not included") {
				t.Errorf("%d of 40 messages point to their file", n)
			}
			files, _ := os.ReadDir(filepath.Join(sam, "files"))
			if len(files) != 40 {
				t.Errorf("%d files for 40 messages", len(files))
			}
			if n := strings.Count(e.result("+15550100", "Dock Crew"), `"type": "message"`); n != 400 {
				t.Errorf("%d of 400 messages of the long chat", n)
			}
		})
	}
}

// A connection that will not end does not keep the command from closing.
func TestCloseDoesNotWaitForEver(t *testing.T) {
	e := newEnv(t)
	w := ada()
	w.say(samPeer, samPeer, 5, "one")
	e.link(w)
	closeWait = 50 * time.Millisecond
	stuck := make(chan struct{})
	defer close(stuck)
	w.stuck = stuck
	began := time.Now()
	_, stderr, err := e.run("sync", "--idle-exit", "20ms")
	if err != nil || !strings.Contains(stderr, "did not end within") {
		t.Errorf("err %v, said %q", err, stderr)
	}
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("closing took %s", took)
	}
}

// One account's folder being away does not stop the others: it is left
// out, and doctor says what is wrong with it.
func TestAMissingFolderLeavesOnlyThatAccountOut(t *testing.T) {
	e := newEnv(t)
	a := ada()
	a.say(samPeer, samPeer, 5, "to Ada")
	e.link(a)
	b := newWorld(tg.Self{ID: 777, FirstName: "Bo", Phone: "15550177"})
	b.say(samPeer, samPeer, 5, "to Bo")
	e.link(b)
	away := filepath.Join(e.base, "unmounted")
	if err := os.Rename(filepath.Join(e.dir, "+15550100"), away); err != nil {
		t.Fatal(err)
	}
	a.say(samPeer, samPeer, 6, "more for Ada")
	b.say(samPeer, samPeer, 6, "more for Bo")
	_, stderr, err := e.run("sync", "--idle-exit", "30ms")
	if err != nil || !strings.Contains(stderr, "+15550100 is left out") {
		t.Fatalf("sync with one folder away: %v\n%s", err, stderr)
	}
	if !strings.Contains(e.result("+15550177", "Sam Lee"), "more for Bo") {
		t.Error("the other account was not saved")
	}
	if _, err := os.Stat(filepath.Join(e.dir, "+15550100")); !os.IsNotExist(err) {
		t.Error("the missing account's folder was made afresh")
	}
	d := e.data("doctor").(map[string]any)
	if probs := strings.Join(toStrings(d["problems"]), "\n"); !strings.Contains(probs, "+15550100") || !strings.Contains(probs, "not there now") {
		t.Errorf("doctor: %s", probs)
	}
	// Named, it is still refused.
	if _, _, err := e.run("send", "text", "--account", "+15550100", "--to", "@samlee", "--message", "hi"); !errors.Is(err, errFolderMissing) {
		t.Errorf("send from the account whose folder is away: %v", err)
	}
}

func savedSettings(t *testing.T, root string) tgarchiver.Settings {
	t.Helper()
	s, err := tgarchiver.LoadSettings(root)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
