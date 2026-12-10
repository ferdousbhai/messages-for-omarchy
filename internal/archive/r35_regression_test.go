package archive

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func r35realign(t *testing.T, zone string, fallUTC time.Time, step int64, dateFormat string) {
	loc, err := time.LoadLocation(zone)
	if err != nil {
		t.Skip(err)
	}
	root := t.TempDir()
	a, _ := Open(Options{Root: root, Location: loc, DateFormat: dateFormat})
	c, _, _ := a.EnsureChat("1@s.whatsapp.net", "Dana", "dm", "")
	base := fallUTC.Unix()
	c.Insert(Row{ID: "A", TS: base - 3600}, text("a"))
	c.Insert(Row{ID: "B", TS: base - step/2}, text("b"))
	c.Insert(Row{ID: "C", TS: base + step/2}, text("c")) // same wall time as B
	c.Insert(Row{ID: "D", TS: base + 3*3600}, text("d"))
	c.Insert(Row{ID: "E", TS: base + 4*3600}, text("e"))
	f, _ := os.OpenFile(filepath.Join(root, metaDir, indexDir, indexFileName(c.JID())), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(formatRow(Row{ID: "F", TS: base + 5*3600}))
	f.Close()
	b, _ := Open(Options{Root: root, Location: loc, DateFormat: dateFormat})
	c2, _ := b.Chat(c.JID())
	for _, id := range []string{"A", "B", "C", "D", "E"} {
		if !c2.Has(id) {
			t.Errorf("%s: %s lost its ID after realign; rows=%v\n%s", zone, id, c2.Rows(), chatText(t, c2))
		}
	}
}

func TestDSTRealign(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		zone       string
		fallUTC    time.Time
		step       int64
		dateFormat string
	}{
		{"Berlin", "Europe/Berlin", time.Date(2026, 10, 25, 1, 0, 0, 0, time.UTC), 3600, ""},
		{"Santiago", "America/Santiago", time.Date(2026, 4, 5, 3, 0, 0, 0, time.UTC), 3600, ""},
		{"LordHowe", "Australia/Lord_Howe", time.Date(2026, 4, 4, 15, 0, 0, 0, time.UTC), 1800, ""},
		{"BerlinDotted", "Europe/Berlin", time.Date(2026, 10, 25, 1, 0, 0, 0, time.UTC), 3600, "02.01.06, 15:04:05"},
		{"Berlin12h", "Europe/Berlin", time.Date(2026, 10, 25, 1, 0, 0, 0, time.UTC), 3600, "1/2/06, 3:04:05 PM"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r35realign(t, tc.zone, tc.fallUTC, tc.step, tc.dateFormat)
		})
	}
}

func TestDSTImport(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		zone string
		ts   int64
	}{
		{"BerlinFirstHour", "Europe/Berlin", time.Date(2026, 10, 25, 0, 30, 0, 0, time.UTC).Unix()},
		{"NewYorkSecondHour", "America/New_York", time.Date(2025, 11, 2, 6, 30, 0, 0, time.UTC).Unix()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			loc, err := time.LoadLocation(tc.zone)
			if err != nil {
				t.Skip(err)
			}
			a, _ := Open(Options{Root: t.TempDir(), Location: loc})
			c, _, _ := a.EnsureChat("1@s.whatsapp.net", "Dana", "dm", "")
			c.Insert(Row{ID: "C", TS: tc.ts}, text("c"))
			dir := t.TempDir()
			os.WriteFile(filepath.Join(dir, ChatFile), []byte(chatText(t, c)), 0o600)
			in, err := a.ReadExport(dir)
			if err != nil {
				t.Fatal(err)
			}
			res, err := c.Merge(context.Background(), in, dir, false)
			if err != nil || res.Added != 0 || res.Matched != 1 {
				t.Errorf("res=%+v err=%v\n%s", res, err, chatText(t, c))
			}
		})
	}
}
