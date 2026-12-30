package archiver

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/waapp"
	"go.mau.fi/whatsmeow/types"
)

const (
	danaJID = "6281111111111@s.whatsapp.net"
	appOld  = 1700000000 // 2023-11-14 22:13:20 UTC
)

// makeApp writes a made-up WhatsApp app folder, last used when newest was sent.
func makeApp(t *testing.T, newest int64) *waapp.Store {
	t.Helper()
	dir := t.TempDir()
	at := func(unix int64) int64 { return unix - 978307200 }
	exec := func(name, script string) {
		db, err := sql.Open("sqlite3", filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Exec(script); err != nil {
			t.Fatal(err)
		}
	}
	exec(waapp.File, fmt.Sprintf(`
		PRAGMA journal_mode=WAL;
		CREATE TABLE ZWACHATSESSION (Z_PK INTEGER PRIMARY KEY, ZCONTACTJID TEXT, ZPARTNERNAME TEXT, ZREMOVED INTEGER);
		CREATE TABLE ZWAMESSAGE (Z_PK INTEGER PRIMARY KEY, ZCHATSESSION INTEGER, ZSTANZAID TEXT, ZISFROMME INTEGER, ZMESSAGEDATE REAL, ZTEXT TEXT, ZMESSAGETYPE INTEGER, ZFROMJID TEXT, ZGROUPMEMBER INTEGER, ZMEDIAITEM INTEGER);
		CREATE TABLE ZWAGROUPMEMBER (Z_PK INTEGER PRIMARY KEY, ZMEMBERJID TEXT);
		CREATE TABLE ZWAMEDIAITEM (Z_PK INTEGER PRIMARY KEY, ZTITLE TEXT, ZMEDIALOCALPATH TEXT, ZLATITUDE REAL, ZLONGITUDE REAL);
		CREATE TABLE ZWAPROFILEPUSHNAME (ZJID TEXT, ZPUSHNAME TEXT);
		INSERT INTO ZWACHATSESSION VALUES (1,'%[1]s','Dana Putri',0), (2,'120363000000000009@g.us','Ferry crew',0), (3,'status@broadcast','',0), (4,'6289999999999@s.whatsapp.net','Quiet',0);
		INSERT INTO ZWAGROUPMEMBER VALUES (1,'777@lid');
		INSERT INTO ZWAPROFILEPUSHNAME VALUES ('6285555555555@s.whatsapp.net','Rio');
		INSERT INTO ZWAMEDIAITEM VALUES (1,'The pier','Media/a/pier.jpg',0,0), (2,'timetable.pdf','Media/a/x.pdf',0,0), (3,NULL,'../ChatStorage.sqlite',0,0);
		INSERT INTO ZWAMESSAGE VALUES
			(1,1,'A1',1,%[2]d,'Which pier?',0,NULL,NULL,NULL),
			(2,1,'A2',0,%[2]d+5,NULL,1,'%[1]s',NULL,1),
			(3,1,'A3',0,%[2]d+6,NULL,8,'%[1]s',NULL,2),
			(4,1,'A4',0,%[2]d+7,NULL,1,'%[1]s',NULL,3),
			(5,1,'A5',0,%[2]d+8,'x',38,'%[1]s',NULL,NULL),
			(6,1,'A6',0,%[3]d,'See you there',0,'%[1]s',NULL,NULL),
			(7,2,'B1',0,%[2]d+9,'Boat leaves at 9:10',0,NULL,1,NULL),
			(8,3,'C1',0,%[2]d,'a status',0,NULL,NULL,NULL),
			(9,4,'D1',0,%[2]d,'%[1]s',10,NULL,NULL,NULL);`, danaJID, at(appOld), at(newest)))
	exec("ContactsV2.sqlite", `CREATE TABLE ZWAADDRESSBOOKCONTACT (ZWHATSAPPID TEXT, ZLID TEXT);
		INSERT INTO ZWAADDRESSBOOKCONTACT VALUES ('6285555555555@s.whatsapp.net','777');`)
	exec("Axolotl.sqlite", `CREATE TABLE ZWAZMDACCOUNT (ZUSERJIDSTRING TEXT);
		INSERT INTO ZWAZMDACCOUNT VALUES ('15550000000@s.whatsapp.net');`)
	media := filepath.Join(dir, "Message", "Media", "a")
	if err := os.MkdirAll(media, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"pier.jpg": "a photo", "x.pdf": "a timetable"} {
		if err := os.WriteFile(filepath.Join(media, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s, err := waapp.Open(context.Background(), filepath.Join(dir, waapp.File), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	if _, err := os.Stat(filepath.Join(dir, waapp.File+"-shm")); err == nil {
		t.Error("the app's own folder was written to")
	}
	return s
}

func TestImportFromTheAppAddsWhatIsMissingOnce(t *testing.T) {
	a, ar := newTestArchiver(t)
	now := time.Unix(appOld, 0).Add(200 * 24 * time.Hour)
	a.now = func() time.Time { return now }
	// Already here: one message by its ID, and one a phone's export brought.
	c, _, err := ar.EnsureChat(danaJID, "Dana Putri", "dm", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Merge(context.Background(), []archive.Entry{{Time: time.Unix(appOld, 0).UTC(), Sender: "Alex", Text: "Which pier?"}}, t.TempDir(), false); err != nil {
		t.Fatal(err)
	}
	app := makeApp(t, now.Unix()-3600)
	if len(app.Accounts) != 1 || app.Accounts[0] != "15550000000@s.whatsapp.net" {
		t.Errorf("accounts: %v", app.Accounts)
	}
	res, err := a.ImportApp(context.Background(), app)
	if err != nil {
		t.Fatal(err)
	}
	if res.Added != 4 || res.Saved != 1 || res.Files != 2 || res.Chats != 2 || res.Unread != 1 {
		t.Errorf("first import: %+v", res)
	}
	got := chatFile(t, ar, danaJID)
	for _, want := range []string{"Alex: Which pier?", "The pier", "PHOTO-2023-11-14", "timetable.pdf", "image omitted"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
	// Less than the longest timer ago: it may be one that disappears.
	if strings.Contains(got, "See you there") {
		t.Error("a message of the last 90 days was imported")
	}
	if strings.Count(got, "Which pier?") != 1 {
		t.Errorf("the exported message was added again:\n%s", got)
	}
	if crew := chatFile(t, ar, "120363000000000009@g.us"); !strings.Contains(crew, "Rio: Boat leaves at 9:10") {
		t.Errorf("group: %s", crew)
	}
	if _, ok := ar.Info("6289999999999@s.whatsapp.net"); ok {
		t.Error("a chat with nothing to save got a folder")
	}
	if res, err = a.ImportApp(context.Background(), app); err != nil || res.Added != 0 || res.Files != 0 || res.Saved != 5 {
		t.Errorf("second import: %+v %v", res, err)
	}
	if again := chatFile(t, ar, danaJID); again != got {
		t.Errorf("the second import changed the chat:\n%s", again)
	}
}

// The app removes what is due only while it runs: what it holds from before
// it was last used may be past its time.
func TestImportGoesByWhenTheAppLastRan(t *testing.T) {
	a, _ := newTestArchiver(t)
	a.now = func() time.Time { return time.Unix(appOld, 0).Add(400 * 24 * time.Hour) }
	res, err := a.ImportApp(context.Background(), makeApp(t, appOld+30*24*3600))
	if err != nil || res.Added != 0 {
		t.Errorf("%+v %v", res, err)
	}
}

func TestImportLeavesOutWhatWasRemovedForGood(t *testing.T) {
	a, _ := newTestArchiver(t)
	now := time.Unix(appOld, 0).Add(200 * 24 * time.Hour)
	a.now = func() time.Time { return now }
	jid, _ := types.ParseJID(danaJID)
	a.expiry.drop(a.chatKey(context.Background(), jid).String(), "A1", now)
	res, err := a.ImportApp(context.Background(), makeApp(t, now.Unix()))
	if err != nil || res.Added != 4 {
		t.Errorf("%+v %v", res, err)
	}
}
