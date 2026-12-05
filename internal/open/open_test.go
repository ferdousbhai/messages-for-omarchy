package open

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
)

// An id is read as the tools print it: a chat's (and its draft's), or a
// search hit's, whose message follows the last "#".
func TestParse(t *testing.T) {
	for id, want := range map[string]Target{
		"+15551234567/14155550100@s.whatsapp.net":       {"+15551234567", "14155550100@s.whatsapp.net", ""},
		"Personal/120363041234567890@g.us#3EB0C767D26A": {"Personal", "120363041234567890@g.us", "3EB0C767D26A"},
		"My Home's é/user7#4211":                        {"My Home's é", "user7", "4211"},
		"+15550100/1#1764000000000":                     {"+15550100", "1", "1764000000000"},
		"-rf/1":                                         {"-rf", "1", ""},
	} {
		got, err := Parse(id)
		if err != nil || got != want {
			t.Errorf("Parse(%q) = %+v, %v; want %+v", id, got, err, want)
		}
	}
	for _, id := range []string{
		"", "Personal", "Personal/", "/user7", "Personal/user7#", "Personal/#4211", "#4211",
		"Personal/user7/extra", "Personal/a#b#c", "Personal/us\ner7", "Per\x00sonal/user7",
		"Personal/user7#42\t11", "Personal/" + strings.Repeat("x", 300), strings.Repeat("x", 300) + "/user7",
	} {
		got, err := Parse(id)
		var e *out.Error
		if err == nil || !errors.As(err, &e) || e.Kind != "usage" || e.Exit == 0 {
			t.Errorf("Parse(%q) = %+v, %v; want a usage error", id, got, err)
		}
	}
}

// The link is the one plugin/open.sh writes and app/src/main.rs reads, with
// a hit's message as one more part.
func TestLink(t *testing.T) {
	for want, target := range map[string]Target{
		"messages:chat/whatsapp/%2B15551234567/14155550100%40s.whatsapp.net":                 {"+15551234567", "14155550100@s.whatsapp.net", ""},
		"messages:chat/whatsapp/My%20%27Home%27%20%C3%A9/--version%3B%20touch%20%2Fpwned":    {"My 'Home' é", "--version; touch /pwned", ""},
		"messages:chat/whatsapp/Home/15550001%40s.whatsapp.net/15550001%40s.whatsapp.net-41": {"Home", "15550001@s.whatsapp.net", "15550001@s.whatsapp.net-41"},
	} {
		if got := Link("whatsapp", target); got != want {
			t.Errorf("Link(%+v) = %q, want %q", target, got, want)
		}
	}
}

// stub writes a program that only says what it was asked, into dir.
func stub(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// said waits for a stub to have written file.
func said(t *testing.T, file string) string {
	t.Helper()
	for range 200 {
		if raw, err := os.ReadFile(file); err == nil && strings.HasSuffix(string(raw), "\n") {
			return string(raw)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s was never written", file)
	return ""
}

// The app is started with the link as its one argument, and nothing else on
// the computer is looked for: the only programs are the stand-ins here.
func TestStartRunsTheApp(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	stub(t, dir, App, `printf '[%s]\n' "$@" > "`+dir+`/asked"`)
	link := "messages:chat/telegram/Personal/user7/4211"
	if err := start(link); err != nil {
		t.Fatal(err)
	}
	if got := said(t, filepath.Join(dir, "asked")); got != "["+link+"]\n" {
		t.Fatalf("the app was started with %q", got)
	}
}

// Where Hyprland and uwsm are there, the window that is open is brought
// forward first and the app starts as the session's own, as open.sh does.
func TestStartFocusesTheWindowItHas(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	stub(t, dir, App, `printf '[%s]\n' "$@" > "`+dir+`/asked"`)
	stub(t, dir, "uwsm-app", `printf '%s\n' "$1" > "`+dir+`/uwsm"; shift; exec "$@"`)
	stub(t, dir, "hyprctl", `if [ "$1" = clients ]; then
  printf '%s\n' '[{"class":"messages-helper","address":"0x1"},{"class":"messages","address":"0xab12"}]'
else
  printf '[%s]' "$@" >> "`+dir+`/focus"; printf '\n' >> "`+dir+`/focus"
fi`)
	if err := start(""); err != nil {
		t.Fatal(err)
	}
	if got := said(t, filepath.Join(dir, "asked")); got != "[]\n" {
		t.Fatalf("the app was started with %q", got)
	}
	if got := said(t, filepath.Join(dir, "uwsm")); got != "--\n" {
		t.Fatalf("uwsm-app was handed %q first", got)
	}
	if got := said(t, filepath.Join(dir, "focus")); got != `[dispatch][hl.dsp.focus({ window = "address:0xab12" })]`+"\n" {
		t.Fatalf("hyprctl was asked %q", got)
	}
}

// Without the app there is nothing to open, and the failure says so.
func TestStartWithoutTheApp(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	err := start("messages:chat/signal/Home/3")
	if !errors.Is(err, ErrNotInstalled) || out.ExitCode(err) == 0 {
		t.Fatalf("start = %v (exit %d)", err, out.ExitCode(err))
	}
}
