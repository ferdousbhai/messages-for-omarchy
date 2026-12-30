package main

import (
	"archive/zip"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/ferdousbhai/messages-for-omarchy/internal/accounts"
	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/waapp"
)

func TestExportChatName(t *testing.T) {
	for in, want := range map[string]string{
		"/x/WhatsApp Chat - Maya.zip":   "Maya",
		"/x/WhatsApp Chat - Dr. Smith":  "Dr. Smith",
		"/x/WhatsApp Chat - Acme Inc./": "Acme Inc.",
		"WhatsApp Chat - Dr. Smith.ZIP": "Dr. Smith",
	} {
		if got := exportChatName(in); got != want {
			t.Errorf("%q → %q, want %q", in, got, want)
		}
	}
}

func TestNumberLikeGroupNameIsFound(t *testing.T) {
	ar, err := archive.Open(archive.Options{Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	ar.EnsureChat("120363000000000001@g.us", "2024", "group", "")
	if jid, err := resolveChat(ar, "2024", nil); err != nil || jid.String() != "120363000000000001@g.us" {
		t.Errorf("got %v %v", jid, err)
	}
	if jid, _ := resolveChat(ar, "+1 (415) 555-1212", nil); jid.String() != "14155551212@s.whatsapp.net" {
		t.Errorf("number: %v", jid)
	}
}

func TestUnzipLimits(t *testing.T) {
	zpath := filepath.Join(t.TempDir(), "x.zip")
	f, _ := os.Create(zpath)
	zw := zip.NewWriter(f)
	for _, name := range []string{"a", "b"} {
		w, _ := zw.Create(name)
		w.Write([]byte("12345678"))
	}
	zw.Close()
	f.Close()
	defer func(total int64, files int) { maxImportTotal, maxImportFiles = total, files }(maxImportTotal, maxImportFiles)
	maxImportTotal = 10
	if err := unzipFlat(context.Background(), zpath, t.TempDir()); err == nil {
		t.Error("a zip larger than the total was unpacked")
	}
	maxImportTotal, maxImportFiles = 1<<20, 1
	if err := unzipFlat(context.Background(), zpath, t.TempDir()); err == nil {
		t.Error("a zip with too many files was unpacked")
	}
}

func TestTheAppsDatabaseNeedsNaming(t *testing.T) {
	if runtime.GOOS != "darwin" {
		if _, err := appPath(nil); err == nil {
			t.Error("an import of nothing was accepted")
		}
	}
	if got, err := appPath([]string{"/x/ChatStorage.sqlite"}); err != nil || got != "/x/ChatStorage.sqlite" {
		t.Errorf("%q %v", got, err)
	}
}

// Another account's chats must never land in this one's folder.
func TestTheAppsAccountMustBeThisOne(t *testing.T) {
	f := testFlags(t)
	reg, err := settleRegistry(f)
	if err != nil {
		t.Fatal(err)
	}
	own := accounts.Account{JID: "15550000000@s.whatsapp.net", Folder: "+15550000000", Store: "+15550000000"}
	a, err := openAccount(f, reg, own, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.wa.Close()
	app := func(linked string) string {
		dir := t.TempDir()
		for name, script := range map[string]string{
			waapp.File: `CREATE TABLE ZWACHATSESSION (Z_PK INTEGER, ZCONTACTJID TEXT, ZPARTNERNAME TEXT, ZREMOVED INTEGER);
				CREATE TABLE ZWAMESSAGE (Z_PK INTEGER, ZCHATSESSION INTEGER, ZSTANZAID TEXT, ZISFROMME INTEGER, ZMESSAGEDATE REAL, ZTEXT TEXT, ZMESSAGETYPE INTEGER, ZFROMJID TEXT, ZGROUPMEMBER INTEGER, ZMEDIAITEM INTEGER);
				CREATE TABLE ZWAGROUPMEMBER (Z_PK INTEGER, ZMEMBERJID TEXT);
				CREATE TABLE ZWAMEDIAITEM (Z_PK INTEGER, ZTITLE TEXT, ZMEDIALOCALPATH TEXT);
				INSERT INTO ZWACHATSESSION VALUES (1,'6281111111111@s.whatsapp.net','Dana Putri',0);
				INSERT INTO ZWAMESSAGE VALUES (1,1,'A1',1,600000000,'Which pier?',0,NULL,NULL,NULL), (2,1,'A2',1,700000000,'Now?',0,NULL,NULL,NULL);`,
			"Axolotl.sqlite": `CREATE TABLE ZWAZMDACCOUNT (ZUSERJIDSTRING TEXT);`,
		} {
			db, err := sql.Open("sqlite3", filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(script); err != nil {
				t.Fatal(err)
			}
			if name != waapp.File && linked != "" {
				if _, err := db.Exec(`INSERT INTO ZWAZMDACCOUNT VALUES (?)`, linked); err != nil {
					t.Fatal(err)
				}
			}
			db.Close()
		}
		return filepath.Join(dir, waapp.File)
	}
	ctx := context.Background()
	for _, refused := range []struct {
		linked string
		named  bool
	}{{"16660000000@s.whatsapp.net", false}, {"16660000000@s.whatsapp.net", true}, {"", false}} {
		if res, err := a.importApp(ctx, app(refused.linked), refused.named); err == nil || res.Added != 0 {
			t.Errorf("%+v: %+v %v", refused, res, err)
		}
	}
	if len(a.ar.Chats()) != 0 {
		t.Error("a refused import left a chat")
	}
	if res, err := a.importApp(ctx, app("15550000000:7@s.whatsapp.net"), false); err != nil || res.Added != 1 {
		t.Errorf("its own: %+v %v", res, err)
	}
	if res, err := a.importApp(ctx, app(""), true); err != nil || res.Saved != 1 {
		t.Errorf("named: %+v %v", res, err)
	}
}
