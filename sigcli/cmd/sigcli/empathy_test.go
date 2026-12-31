package main

import (
	"bytes"
	"encoding/json"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
)

func (e *env) runMode(terminal bool, args ...string) (string, string, error) {
	e.t.Helper()
	prevTerm := out.Terminal
	out.Terminal = func(io.Writer) bool { return terminal }
	defer func() { out.Terminal = prevTerm }()

	var outBuf, errBuf bytes.Buffer
	oldOut, oldErr := stdout, stderr
	stdout, stderr = &outBuf, &errBuf
	defer func() { stdout, stderr = oldOut, oldErr }()

	root := newRoot()
	root.SetArgs(append([]string{"--store", filepath.Join(e.base, "store"), "--dir", e.dir()}, args...))
	err := root.Execute()
	if err != nil {
		cli.PrintUnprinted(err, stdout, stderr)
	}
	return outBuf.String(), errBuf.String(), err
}

func TestSigcliEmpathySelfHealingErrors(t *testing.T) {
	e := newEnv(t)
	w := newWorld(adaACI, "+15550100")
	e.link(w)
	w.events <- from(samACI, t0+1000, "first")
	w.events <- from(samACI, t0+2000, "second")
	w.events <- from(kaiACI, t0+3000, "newer chat")
	e.ok("sync", "--idle-exit", "30ms")

	cases := []struct {
		name     string
		args     []string
		wantCode string
		wantMsg  string
		wantHint string
	}{
		{"unknown list", []string{"list"}, "usage", `unknown command "list"`, "Try: rg --files ~/Signal -g '_chat.txt'"},
		{"unknown read", []string{"read"}, "usage", `unknown command "read"`, `~/Signal/<account>/chats/<chat>/_chat.txt`},
		{"unknown show", []string{"show"}, "usage", `unknown command "show"`, `~/Signal/<account>/chats/<chat>/_chat.txt`},
		{"unknown status", []string{"status"}, "usage", `unknown command "status"`, "Try: sigcli doctor"},
		{"unsupported archive", []string{"archive"}, "usage", `unknown command "archive"`, `sigcli does not support "archive"; Try: sigcli --help`},
		{"draft add", []string{"draft", "add"}, "usage", `unknown command "add"`, "Try: sigcli send draft ~/Signal/Drafts/<name>.md --dry-run"},
		{"send without subcommand", []string{"send"}, "usage", `missing subcommand for "sigcli send"`, `Try: sigcli send text --to "<name>" --message "..."`},
		{"send --to without subcommand", []string{"send", "--to", "Sam Okafor", "--message", "hi"}, "usage", "unknown flag: --to", `Try: sigcli send text --to "<name>" --message "..."`},
		{"removed search", []string{"search", "ferry"}, "usage", `unknown command "search"`, `Try: rg -i "<pattern>" ~/Signal -g '_chat.txt'`},
		{"removed commands", []string{"commands"}, "usage", `unknown command "commands"`, "Try: sigcli --help"},
		{"removed completion", []string{"completion", "bash"}, "usage", `unknown command "completion"`, "Try: sigcli --help"},
		{"messages missing --chat", []string{"messages"}, "usage", `required flag(s) "chat" not set`, `~/Signal/<account>/chats/<chat>/_chat.txt`},
		{"messages positional arg", []string{"messages", "Sam Okafor"}, "usage", `unknown command "Sam Okafor"`, `~/Signal/<account>/chats/<chat>/_chat.txt`},
		{"chat not found", []string{"messages", "--chat", "Nobody"}, "not_found", "no saved chat", "Try: sigcli chats"},
		{"chats negative limit", []string{"chats", "--limit", "-1"}, "usage", "--limit must be 0", "Try: sigcli chats --limit 20"},
		{"removed chats list", []string{"chats", "list"}, "usage", `unknown command "list"`, "Try: rg --files ~/Signal -g '_chat.txt'"},
		{"removed screener list", []string{"screener", "list"}, "usage", `unknown command "list"`, "Try: sigcli screener"},
		{"unsupported unarchive", []string{"unarchive"}, "usage", `unknown command "unarchive"`, `sigcli does not support "unarchive"; Try: sigcli --help`},
		{"removed logout", []string{"logout"}, "usage", `unknown command "logout"`, "Try: sigcli auth logout"},
		{"removed logout with account", []string{"logout", "--account", "+15550100"}, "usage", "unknown flag: --account", "Try: sigcli auth logout"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			outStr, errStr, err := e.runMode(false, tc.args...)
			if err == nil || outStr != "" {
				t.Fatalf("json mode err=%v out=%q", err, outStr)
			}
			var env struct {
				OK    bool `json:"ok"`
				Error struct {
					Code    string `json:"code"`
					Message string `json:"message"`
					Hint    string `json:"hint"`
				} `json:"error"`
			}
			if jerr := json.Unmarshal([]byte(errStr), &env); jerr != nil {
				t.Fatalf("bad JSON stderr: %v\nraw: %q", jerr, errStr)
			}
			if env.OK || env.Error.Code != tc.wantCode || !strings.Contains(env.Error.Message, tc.wantMsg) || !strings.Contains(env.Error.Hint, tc.wantHint) {
				t.Fatalf("JSON error = %+v, want code=%q msg~%q hint~%q", env.Error, tc.wantCode, tc.wantMsg, tc.wantHint)
			}

			outStr, errStr, err = e.runMode(true, tc.args...)
			if err == nil || outStr != "" {
				t.Fatalf("text mode err=%v out=%q", err, outStr)
			}
			if !strings.Contains(errStr, tc.wantMsg) || !strings.Contains(errStr, "hint: ") || !strings.Contains(errStr, tc.wantHint) {
				t.Fatalf("text stderr = %q, want msg~%q hint~%q", errStr, tc.wantMsg, tc.wantHint)
			}
			if strings.Contains(errStr, "\x1b") {
				t.Fatalf("ANSI escape leaked into stderr: %q", errStr)
			}
		})
	}
}

func TestSigcliEmpathyBoundedOutputAndEmptyStates(t *testing.T) {
	empty := newEnv(t)
	if outStr, _, err := empty.runMode(true, "chats"); err != nil || outStr != "No chats (0).\n" {
		t.Fatalf("empty chats = %q (%v)", outStr, err)
	}
	if outStr, _, err := empty.runMode(true, "chats", "--query", "ghost"); err != nil || outStr != "No matching chats (0).\n" {
		t.Fatalf("empty chats query = %q (%v)", outStr, err)
	}
	if outStr, _, err := empty.runMode(true, "draft", "list"); err != nil || outStr != "No drafts (0).\n" {
		t.Fatalf("empty draft list = %q (%v)", outStr, err)
	}

	e := newEnv(t)
	w := newWorld(adaACI, "+15550100")
	e.link(w)
	w.events <- from(samACI, t0+1000, "first")
	w.events <- from(samACI, t0+2000, "second")
	w.events <- from(kaiACI, t0+3000, "newer chat")
	e.ok("sync", "--idle-exit", "30ms")

	// chats --limit 1 returns newest chat with explicit truncation notice in text and meta in JSON.
	txt, _, err := e.runMode(true, "chats", "--limit", "1")
	if err != nil || !strings.Contains(txt, "Kai Lindqvist") || strings.Contains(txt, "Sam Okafor") || !strings.Contains(txt, "Showing 1 of 2 chats") {
		t.Fatalf("chats --limit 1 text:\n%s (%v)", txt, err)
	}
	raw, _, err := e.runMode(false, "chats", "--limit", "1")
	if err != nil {
		t.Fatalf("chats --limit 1 json: %v", err)
	}
	var chatsEnv struct {
		OK      bool           `json:"ok"`
		Data    []chatRow      `json:"data"`
		Summary string         `json:"summary"`
		Meta    map[string]any `json:"meta"`
	}
	if err := json.Unmarshal([]byte(raw), &chatsEnv); err != nil || !chatsEnv.OK || len(chatsEnv.Data) != 1 || chatsEnv.Data[0].Name != "Kai Lindqvist" ||
		chatsEnv.Summary != "showing 1 of 2 chats" || chatsEnv.Meta["more"] != true || chatsEnv.Meta["total"] != float64(2) {
		t.Fatalf("chats --limit 1 json = %s (%v)", raw, err)
	}

	// messages --limit 1 shows pagination notice in text and meta.more in JSON.
	msgTxt, _, err := e.runMode(true, "messages", "--chat", "Sam Okafor", "--limit", "1")
	if err != nil || !strings.Contains(msgTxt, "Sam Okafor: second") || !strings.Contains(msgTxt, "Showing 1 newest messages (older available).") {
		t.Fatalf("messages --limit 1 text:\n%s (%v)", msgTxt, err)
	}
	msgJSON, _, err := e.runMode(false, "messages", "--chat", "Sam Okafor", "--limit", "1")
	if err != nil {
		t.Fatalf("messages --limit 1 json: %v", err)
	}
	var msgEnv struct {
		OK   bool           `json:"ok"`
		Meta map[string]any `json:"meta"`
	}
	if err := json.Unmarshal([]byte(msgJSON), &msgEnv); err != nil || !msgEnv.OK || msgEnv.Meta["more"] != true {
		t.Fatalf("messages --limit 1 json = %s (%v)", msgJSON, err)
	}

	// Verify sentinel hints.
	for _, sentinel := range []struct {
		err  error
		want string
	}{
		{errUnlinked, "Try: sigcli auth"},
		{errHalted, "Try: sigcli doctor"},
		{errNoSync, out.Native("Try: systemctl --user start sigcli-sync")},
	} {
		var b bytes.Buffer
		out.WriteError(&b, false, sentinel.err)
		if !strings.Contains(b.String(), "hint: "+sentinel.want) {
			t.Errorf("WriteError(%v) = %q", sentinel.err, b.String())
		}
	}
}
