package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
)

func runWithStderr(t *testing.T, f *rootFlags, terminal bool, args ...string) (string, string, error) {
	t.Helper()
	prevTerm := out.Terminal
	out.Terminal = func(io.Writer) bool { return terminal }
	defer func() { out.Terminal = prevTerm }()

	rOut, wOut, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	rErr, wErr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	oldOut, oldErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = wOut, wErr
	defer func() { os.Stdout, os.Stderr = oldOut, oldErr }()

	outCh := make(chan string, 1)
	errCh := make(chan string, 1)
	go func() { b, _ := io.ReadAll(rOut); outCh <- string(b) }()
	go func() { b, _ := io.ReadAll(rErr); errCh <- string(b) }()

	root := newRoot()
	root.SetArgs(append([]string{"--store", f.storeDir, "--dir", f.archiveDir}, args...))
	execErr := root.Execute()
	if execErr != nil {
		cli.PrintUnprinted(execErr, os.Stdout, os.Stderr)
	}
	wOut.Close()
	wErr.Close()
	return <-outCh, <-errCh, execErr
}

func TestWacliEmpathySelfHealingErrors(t *testing.T) {
	f := savedAccount(t)
	cases := []struct {
		name     string
		args     []string
		wantCode string
		wantMsg  string
		wantHint string
	}{
		{"unknown list", []string{"list"}, "usage", `unknown command "list"`, "Try: wacli chats"},
		{"unknown read", []string{"read"}, "usage", `unknown command "read"`, `Try: wacli messages --chat "<name>"`},
		{"unknown show", []string{"show"}, "usage", `unknown command "show"`, `Try: wacli messages --chat "<name>"`},
		{"unknown history", []string{"history"}, "usage", `unknown command "history"`, `Try: wacli messages --chat "<name>"`},
		{"unknown status", []string{"status"}, "usage", `unknown command "status"`, "Try: wacli doctor"},
		{"draft add", []string{"draft", "add"}, "usage", `unknown command "add"`, `Try: wacli draft create --to "<name>" --message "..."`},
		{"send without subcommand", []string{"send"}, "usage", `missing subcommand for "wacli send"`, `Try: wacli send text --to "<name>" --message "..."`},
		{"send --to without subcommand", []string{"send", "--to", "Maya", "--message", "hi"}, "usage", "unknown flag: --to", `Try: wacli send text --to "<name>" --message "..."`},
		{"search --roaming", []string{"search", "--roaming"}, "usage", "unknown flag: --roaming", "valid flags for wacli search:"},
		{"search empty", []string{"search"}, "usage", "search needs words", "Try: wacli search <words>"},
		{"messages missing --chat", []string{"messages"}, "usage", `required flag(s) "chat" not set`, `Try: wacli messages --chat "<name>"`},
		{"messages positional arg", []string{"messages", "Maya"}, "usage", `unknown command "Maya"`, "Try: wacli messages --chat Maya"},
		{"chats missing chat not found", []string{"messages", "--chat", "Nobody"}, "not_found", "no chat named", "Try: wacli chats"},
		{"chats negative limit", []string{"chats", "--limit", "-1"}, "usage", "--limit must be 0", "Try: wacli chats --limit 20"},
		{"messages negative limit", []string{"messages", "--chat", "Maya", "--limit", "-1"}, "usage", "--limit must be 0", `Try: wacli messages --chat "<name>" --limit 20`},
		{"removed chats list", []string{"chats", "list"}, "usage", `unknown command "list"`, "Try: wacli chats"},
		{"removed screener list", []string{"screener", "list"}, "usage", `unknown command "list"`, "Try: wacli screener"},
		{"removed unarchive", []string{"unarchive"}, "usage", `unknown command "unarchive"`, `Try: wacli archive --chat "<name>" --undo`},
		{"removed unarchive with chat", []string{"unarchive", "--chat", "Maya"}, "usage", "unknown flag: --chat", `Try: wacli archive --chat "<name>" --undo`},
		{"removed logout", []string{"logout"}, "usage", `unknown command "logout"`, "Try: wacli auth logout"},
		{"removed logout with account", []string{"logout", "--account", "Home"}, "usage", "unknown flag: --account", "Try: wacli auth logout"},
		{"removed --archive flag", []string{"--archive", "/tmp"}, "usage", "unknown flag: --archive", "did you mean --dir? Try: wacli --help"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Piped -> JSON error envelope with hint.
			stdout, stderr, err := runWithStderr(t, f, false, tc.args...)
			if err == nil {
				t.Fatalf("expected error for %v", tc.args)
			}
			if stdout != "" {
				t.Fatalf("unexpected stdout on error: %q", stdout)
			}
			var env struct {
				OK    bool `json:"ok"`
				Error struct {
					Code    string `json:"code"`
					Message string `json:"message"`
					Hint    string `json:"hint"`
				} `json:"error"`
			}
			if jerr := json.Unmarshal([]byte(stderr), &env); jerr != nil {
				t.Fatalf("bad JSON stderr: %v\nraw: %q", jerr, stderr)
			}
			if env.OK || env.Error.Code != tc.wantCode || !strings.Contains(env.Error.Message, tc.wantMsg) || !strings.Contains(env.Error.Hint, tc.wantHint) {
				t.Fatalf("JSON error = %+v, want code=%q msg~%q hint~%q", env.Error, tc.wantCode, tc.wantMsg, tc.wantHint)
			}

			// Text mode -> prints error + hint line, zero ANSI.
			stdout, stderr, err = runWithStderr(t, f, true, tc.args...)
			if err == nil || stdout != "" {
				t.Fatalf("text mode err=%v stdout=%q", err, stdout)
			}
			if !strings.Contains(stderr, tc.wantMsg) || !strings.Contains(stderr, "hint: ") || !strings.Contains(stderr, tc.wantHint) {
				t.Fatalf("text stderr = %q, want msg~%q hint~%q", stderr, tc.wantMsg, tc.wantHint)
			}
			if strings.Contains(stderr, "\x1b") {
				t.Fatalf("ANSI escape leaked into stderr: %q", stderr)
			}
		})
	}
}

func TestWacliEmpathyBoundedOutputAndEmptyStates(t *testing.T) {
	// Empty account: explicit empty states (never silent stdout) and zero ANSI.
	empty := testFlags(t)
	if stdout, _, err := runWithStderr(t, empty, true, "chats"); err != nil || stdout != "No chats (0).\n" {
		t.Fatalf("empty chats text = %q (%v)", stdout, err)
	}
	if stdout, _, err := runWithStderr(t, empty, true, "chats", "--query", "ghost"); err != nil || stdout != "No matching chats (0).\n" {
		t.Fatalf("empty chats query text = %q (%v)", stdout, err)
	}
	if stdout, _, err := runWithStderr(t, empty, true, "draft", "list"); err != nil || stdout != "No drafts (0).\n" {
		t.Fatalf("empty drafts text = %q (%v)", stdout, err)
	}
	if stdout, _, err := runWithStderr(t, empty, true, "search", "nonexistent"); err != nil || stdout != "No matches (0).\n" {
		t.Fatalf("empty search text = %q (%v)", stdout, err)
	}

	// Saved account with 2 chats (Maya is newest at +120s, Book club at +90s) and 3 messages in Maya.
	f := savedAccount(t)

	// chats --limit 1 returns newest chat only with explicit truncation notice in text and meta in JSON.
	txt, _, err := runWithStderr(t, f, true, "chats", "--limit", "1")
	if err != nil || !strings.Contains(txt, "Maya") || strings.Contains(txt, "Book club") || !strings.Contains(txt, "Showing 1 of 2 chats") {
		t.Fatalf("chats --limit 1 text:\n%s (%v)", txt, err)
	}
	if strings.Contains(txt, "\x1b") {
		t.Fatalf("ANSI leaked into non-TTY text output: %q", txt)
	}
	raw, _, err := runWithStderr(t, f, false, "chats", "--limit", "1")
	if err != nil {
		t.Fatalf("chats --limit 1 json: %v", err)
	}
	var chatsEnv struct {
		OK      bool           `json:"ok"`
		Data    []chatRow      `json:"data"`
		Summary string         `json:"summary"`
		Meta    map[string]any `json:"meta"`
	}
	if err := json.Unmarshal([]byte(raw), &chatsEnv); err != nil || !chatsEnv.OK || len(chatsEnv.Data) != 1 || chatsEnv.Data[0].Name != "Maya" ||
		chatsEnv.Summary != "showing 1 of 2 chats" || chatsEnv.Meta["more"] != true || chatsEnv.Meta["total"] != float64(2) {
		t.Fatalf("chats --limit 1 json = %s (%v)", raw, err)
	}

	// chats --limit 0 returns all chats without truncation meta.
	rawAll, _, err := runWithStderr(t, f, false, "chats", "--limit", "0")
	if err != nil {
		t.Fatalf("chats --limit 0: %v", err)
	}
	if rows := decode[[]chatRow](t, rawAll); len(rows) != 2 {
		t.Fatalf("chats --limit 0 len=%d, want 2", len(rows))
	}

	// messages --limit 1 returns newest message with pagination notice in text and meta.more in JSON.
	msgTxt, _, err := runWithStderr(t, f, true, "messages", "--chat", "Maya", "--limit", "1")
	if err != nil || !strings.Contains(msgTxt, "Maya: at one") || !strings.Contains(msgTxt, "Showing 1 newest messages (older available).") || !strings.Contains(msgTxt, "--before 1700000120000") {
		t.Fatalf("messages --limit 1 text:\n%s (%v)", msgTxt, err)
	}
	msgJSON, _, err := runWithStderr(t, f, false, "messages", "--chat", "Maya", "--limit", "1")
	if err != nil {
		t.Fatalf("messages --limit 1 json: %v", err)
	}
	var msgEnv struct {
		OK      bool           `json:"ok"`
		Summary string         `json:"summary"`
		Meta    map[string]any `json:"meta"`
	}
	if err := json.Unmarshal([]byte(msgJSON), &msgEnv); err != nil || !msgEnv.OK || msgEnv.Meta["more"] != true || msgEnv.Meta["before"] != float64(1700000120000) {
		t.Fatalf("messages --limit 1 json = %s (%v)", msgJSON, err)
	}

	// Verify errUnlinked, errHalted, errNoSync carry runnable Try: hints in both JSON and text stderr.
	for _, sentinel := range []struct {
		err  error
		want string
	}{
		{errUnlinked, "Try: wacli auth"},
		{errHalted, "Try: wacli doctor"},
		{errNoSync, out.Native("Try: systemctl --user start wacli-sync")},
	} {
		var b bytes.Buffer
		out.WriteError(&b, false, sentinel.err)
		if !strings.Contains(b.String(), "hint: "+sentinel.want) {
			t.Errorf("text WriteError(%v) = %q, want hint %q", sentinel.err, b.String(), sentinel.want)
		}
		b.Reset()
		out.WriteError(&b, true, sentinel.err)
		if !strings.Contains(b.String(), `"hint":"`+sentinel.want+`"`) {
			t.Errorf("json WriteError(%v) = %q, want hint %q", sentinel.err, b.String(), sentinel.want)
		}
	}
}
