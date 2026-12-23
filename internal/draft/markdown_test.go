package draft

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/sources"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
)

func TestParseFileMarkdownFrontmatter(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dlDir := filepath.Join(home, "Downloads")
	if err := os.MkdirAll(dlDir, 0o700); err != nil {
		t.Fatal(err)
	}
	invoice := filepath.Join(dlDir, "invoice.pdf")
	if err := os.WriteFile(invoice, []byte("%PDF-1.4"), 0o600); err != nil {
		t.Fatal(err)
	}

	draftDir := filepath.Join(t.TempDir(), "Drafts")
	if err := os.MkdirAll(draftDir, 0o700); err != nil {
		t.Fatal(err)
	}
	relAttach := filepath.Join(draftDir, "notes.txt")
	if err := os.WriteFile(relAttach, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Full example with ~ expansion, inline comments, account, and multiline body.
	md1 := filepath.Join(draftDir, "maya.md")
	content1 := "\ufeff---\r\nto: Maya   # friend\r\naccount: \"+14375550100\"   # optional\r\nfile: ~/Downloads/invoice.pdf   # body becomes caption\r\n---\r\n\r\nAre you free at 3pm?\r\n  See attached.\r\n"
	if err := os.WriteFile(md1, []byte(content1), 0o600); err != nil {
		t.Fatal(err)
	}
	fd, err := ParseFile(md1)
	if err != nil {
		t.Fatal(err)
	}
	if fd.Path != md1 || fd.To != "Maya" || fd.Account != "+14375550100" || fd.File != invoice || fd.Text != "Are you free at 3pm?\n  See attached." {
		t.Fatalf("parsed %+v", fd)
	}

	// File-only draft with relative path and single-quoted recipient holding '#'.
	md2 := filepath.Join(draftDir, "channel.md")
	content2 := "---\nto: '#general' # channel\nfile: ./notes.txt\n---\n"
	if err := os.WriteFile(md2, []byte(content2), 0o600); err != nil {
		t.Fatal(err)
	}
	fd2, err := ParseFile(md2)
	if err != nil {
		t.Fatal(err)
	}
	if fd2.To != "#general" || fd2.File != relAttach || fd2.Text != "" {
		t.Fatalf("parsed %+v", fd2)
	}

	// Unquoted value containing '#' without leading space is preserved.
	md3 := filepath.Join(draftDir, "hash.md")
	if err := os.WriteFile(md3, []byte("---\nto: #ops\n---\nping\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fd3, err := ParseFile(md3)
	if err != nil || fd3.To != "#ops" || fd3.Text != "ping" {
		t.Fatalf("hash value: %+v (%v)", fd3, err)
	}
}

func TestParseFileValidationErrors(t *testing.T) {
	dir := t.TempDir()
	// Missing file -> not_found.
	if _, err := ParseFile(filepath.Join(dir, "missing.md")); out.ExitCode(err) != out.ExitNotFound {
		t.Fatalf("missing file: %v (exit %d)", err, out.ExitCode(err))
	}
	// Directory -> usage.
	if _, err := ParseFile(dir); out.Describe(err).Code != "usage" {
		t.Fatalf("directory: %v", err)
	}

	cases := []struct {
		name    string
		content string
		code    string
	}{
		{"no frontmatter", "just text", "usage"},
		{"unclosed frontmatter", "---\nto: Maya\nhello", "usage"},
		{"missing to", "---\naccount: Work\n---\nhello", "usage"},
		{"empty body and no file", "---\nto: Maya\n---\n   \n", "usage"},
		{"unknown key", "---\nto: Maya\ntoo: extra\n---\nhello", "usage"},
		{"bad syntax", "---\nnot-a-kv-line\n---\nhello", "usage"},
		{"unterminated quote", "---\nto: \"Maya\n---\nhello", "usage"},
		{"missing attachment", "---\nto: Maya\nfile: ./nope.pdf\n---\nhi", "not_found"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "_")+".md")
			if err := os.WriteFile(p, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := ParseFile(p)
			if err == nil || out.Describe(err).Code != tc.code {
				t.Fatalf("got err=%v (code=%s), want code=%s", err, out.Describe(err).Code, tc.code)
			}
		})
	}
}

func TestSendFileCommandLifecycle(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "sources.jsonl")
	t.Setenv(sources.Env, src)

	newCmd := func(resolve func(string, string) (Resolved, error), send func(string, FileDraft) (any, error)) (*subcmd.Command, *bytes.Buffer, *bytes.Buffer) {
		var acct string
		var mode out.Mode
		var asJSON bool
		var stdout, stderr bytes.Buffer
		root := &subcmd.Command{
			Use: "tool",
			PersistentPreRunE: func(cmd *subcmd.Command, _ []string) (err error) {
				asJSON, err = mode.Resolve(cmd, &stdout)
				return err
			},
		}
		mode.Flags(root.PersistentFlags())
		sendParent := &subcmd.Command{Use: "send"}
		sendParent.PersistentFlags().StringVar(&acct, "account", "EnvDefault", "account")
		sendParent.AddCommand(SendFileCommand{
			Tool: "tool", Account: &acct, JSON: &asJSON, Mode: &mode, Out: &stdout, Warn: &stderr,
			Resolve: resolve, Send: send,
		}.Cmd())
		root.AddCommand(sendParent)
		return root, &stdout, &stderr
	}

	writeDraft := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	// 1. --dry-run validates recipient, honors frontmatter account vs --account, never sends or deletes.
	p1 := writeDraft("dry.md", "---\nto: Maya\naccount: FrontAcct\n---\nHello\n")
	sentCalled := false
	var gotAcct string
	root, stdout, _ := newCmd(
		func(acct, to string) (Resolved, error) {
			gotAcct = acct
			return Resolved{Account: acct, Chat: "maya@chat", Name: to}, nil
		},
		func(string, FileDraft) (any, error) { sentCalled = true; return nil, nil },
	)
	root.SetArgs([]string{"send", "draft", p1, "--dry-run", "--json"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if sentCalled || gotAcct != "FrontAcct" {
		t.Fatalf("dry-run sent=%v acct=%q", sentCalled, gotAcct)
	}
	var env struct {
		OK   bool         `json:"ok"`
		Data DryRunResult `json:"data"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil || !env.OK || !env.Data.DryRun || env.Data.Chat != "maya@chat" || env.Data.Text != "Hello" {
		t.Fatalf("dry-run json: %s (%v)", stdout.String(), err)
	}
	if _, err := os.Stat(p1); err != nil {
		t.Fatalf("dry-run deleted draft: %v", err)
	}

	// Explicit --account flag overrides frontmatter account.
	root, _, _ = newCmd(
		func(acct, to string) (Resolved, error) {
			gotAcct = acct
			return Resolved{Account: acct, Chat: "maya@chat", Name: to}, nil
		},
		func(string, FileDraft) (any, error) { return nil, nil },
	)
	root.SetArgs([]string{"send", "draft", p1, "--dry-run", "--account", "FlagAcct"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if gotAcct != "FlagAcct" {
		t.Fatalf("CLI --account did not override frontmatter: got %q", gotAcct)
	}

	// 2. Normal send failure preserves the draft file untouched.
	pFail := writeDraft("fail.md", "---\nto: Maya\n---\nStill waiting\n")
	root, _, _ = newCmd(nil, func(string, FileDraft) (any, error) {
		return nil, errors.New("network offline")
	})
	root.SetArgs([]string{"send", "draft", pFail})
	if err := root.Execute(); err == nil || !strings.Contains(err.Error(), "network offline") {
		t.Fatalf("expected failure, got %v", err)
	}
	if _, err := os.Stat(pFail); err != nil {
		t.Fatalf("normal failure deleted draft: %v", err)
	}

	// 3. Confirmed send deletes the draft file.
	pOK := writeDraft("ok.md", "---\nto: Maya\n---\nShip it\n")
	root, stdout, _ = newCmd(nil, func(acct string, fd FileDraft) (any, error) {
		if acct != "EnvDefault" || fd.Text != "Ship it" {
			t.Errorf("unexpected send args: acct=%q fd=%+v", acct, fd)
		}
		return map[string]any{"id": "M1", "chat": "Maya"}, nil
	})
	root.SetArgs([]string{"send", "draft", pOK, "--json"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(pOK); !os.IsNotExist(err) {
		t.Fatalf("confirmed send did not delete draft: %v", err)
	}
	if !strings.Contains(stdout.String(), `"draft_removed":true`) {
		t.Fatalf("unexpected json: %s", stdout.String())
	}

	// 4. --keep keeps the draft file after confirmed send.
	pKeep := writeDraft("keep.md", "---\nto: Maya\n---\nReusable\n")
	root, stdout, _ = newCmd(nil, func(string, FileDraft) (any, error) {
		return map[string]any{"id": "M2", "chat": "Maya"}, nil
	})
	root.SetArgs([]string{"send", "draft", pKeep, "--keep", "--json"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(pKeep); err != nil {
		t.Fatalf("--keep deleted draft: %v", err)
	}
	if !strings.Contains(stdout.String(), `"draft_removed":false`) {
		t.Fatalf("unexpected json: %s", stdout.String())
	}

	// 5. draft.Sent point-of-no-return error deletes the draft file and returns code "sent".
	pSent := writeDraft("sent.md", "---\nto: Maya\n---\nWent out\n")
	root, _, _ = newCmd(nil, func(string, FileDraft) (any, error) {
		return nil, Sent(errors.New("disk full after send"))
	})
	root.SetArgs([]string{"send", "draft", pSent})
	err := root.Execute()
	if err == nil || out.Describe(err).Code != "sent" || out.ExitCode(err) != out.ExitError {
		t.Fatalf("point-of-no-return error = %v (code %s)", err, out.Describe(err).Code)
	}
	if _, serr := os.Stat(pSent); !os.IsNotExist(serr) {
		t.Fatalf("draft.Sent did not remove draft file: %v", serr)
	}

	// Action command never writes to GHOST_SOURCES.
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatalf("send draft wrote to GHOST_SOURCES: %v", err)
	}
}

func TestSendFileCommandReplyTo(t *testing.T) {
	dir := t.TempDir()
	md := filepath.Join(dir, "reply.md")
	if err := os.WriteFile(md, []byte("---\nto: Maya\nreply_to: M42\n---\nFollowing up\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fd, err := ParseFile(md)
	if err != nil || fd.ReplyTo != "M42" {
		t.Fatalf("ParseFile reply_to: %+v (%v)", fd, err)
	}

	run := func(check func(string, string, string) error, args ...string) (string, error) {
		var acct string
		var mode out.Mode
		var asJSON bool
		var stdout, stderr bytes.Buffer
		root := &subcmd.Command{
			Use: "tool",
			PersistentPreRunE: func(cmd *subcmd.Command, _ []string) (err error) {
				asJSON, err = mode.Resolve(cmd, &stdout)
				return err
			},
		}
		mode.Flags(root.PersistentFlags())
		sendParent := &subcmd.Command{Use: "send"}
		sendParent.PersistentFlags().StringVar(&acct, "account", "Home", "account")
		sendParent.AddCommand(SendFileCommand{
			Tool: "tool", Account: &acct, JSON: &asJSON, Mode: &mode, Out: &stdout, Warn: &stderr,
			Resolve: func(acct, to string) (Resolved, error) {
				return Resolved{Account: acct, Chat: "maya@chat", Name: to}, nil
			},
			CheckReplyTo: check,
			Send: func(acct string, fd FileDraft) (any, error) {
				return map[string]any{"id": "M99", "chat": fd.To, "reply_to": fd.ReplyTo}, nil
			},
		}.Cmd())
		root.AddCommand(sendParent)
		root.SetArgs(args)
		err := root.Execute()
		return stdout.String(), err
	}

	// Without CheckReplyTo, reply_to frontmatter is refused as a usage error.
	if _, err := run(nil, "send", "draft", md, "--dry-run"); err == nil || out.Describe(err).Code != "usage" {
		t.Fatalf("expected usage error without CheckReplyTo, got %v", err)
	}
	// With CheckReplyTo rejecting the target, --dry-run fails without sending.
	if _, err := run(func(_, _, _ string) error { return out.NotFound(errors.New("no msg")) }, "send", "draft", md, "--dry-run"); out.ExitCode(err) != out.ExitNotFound {
		t.Fatalf("expected not_found on bad target, got %v", err)
	}
	// With CheckReplyTo accepting the target, --dry-run includes reply_to in JSON.
	printed, err := run(func(acct, chat, id string) error {
		if acct != "Home" || chat != "maya@chat" || id != "M42" {
			t.Errorf("check args = %q %q %q", acct, chat, id)
		}
		return nil
	}, "send", "draft", md, "--dry-run", "--json")
	if err != nil || !strings.Contains(printed, `"reply_to":"M42"`) {
		t.Fatalf("dry-run reply_to: %q (%v)", printed, err)
	}
}
