package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
)

func tool(stdout, stderr io.Writer) (*subcmd.Command, *out.Mode) {
	m := &out.Mode{}
	root := &subcmd.Command{Use: "tool", Long: "tool keeps chats as folders."}
	m.Flags(root.PersistentFlags())
	run := func(*subcmd.Command, []string) error { return nil }
	chats := &subcmd.Command{Use: "chats", Short: "List saved chats", RunE: run}
	var query string
	chats.Flags().StringVar(&query, "query", "", "filter by name")
	send := &subcmd.Command{Use: "send", Short: "Send a message"}
	send.AddCommand(&subcmd.Command{Use: "text", Short: "Send text", RunE: run})
	root.AddCommand(chats, send,
		&subcmd.Command{Use: "sync", Short: "Save new messages", RunE: run},
		&subcmd.Command{Use: "old", Hidden: true, RunE: run},
		&subcmd.Command{Use: "messages", Short: "Print a chat", RunE: func(*subcmd.Command, []string) error {
			return out.NotFound(errors.New("no saved chat is \"x\""))
		}})
	root.SetOut(stdout)
	Help(root, m, stdout, map[string]string{"": "tool chats", "chats": "tool chats\ntool chats --query maya", "send text": "tool send text"})
	WrapErrors(root, m, stdout, stderr)
	return root, m
}

func TestHelpGroupsCommandsAndShowsExamples(t *testing.T) {
	var buf bytes.Buffer
	root, _ := tool(&buf, &buf)
	root.SetArgs([]string{"--help"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	got := buf.String()
	for _, want := range []string{
		"tool keeps chats as folders.\n\nUSAGE\n  tool <command> [flags]\n\nREAD\n  chats ", "\n\nWRITE\n  send ", "\n\nSYNC\n  sync ",
		"\n\nACCOUNT & SYSTEM\n  commands ", "\n\nFLAGS\n", "--ids-only", "\n\nEXAMPLES\n  tool chats\n\nLEARN MORE\n  tool <command> --help\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the help has no %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "  old") || strings.Contains(got, "SCREEN") {
		t.Errorf("a hidden command or a heading without commands is listed:\n%s", got)
	}
	buf.Reset()
	root, _ = tool(&buf, &buf)
	root.SetArgs([]string{"chats", "--help"})
	_ = root.Execute()
	if got := buf.String(); !strings.Contains(got, "USAGE\n  tool chats [flags]\n\nFLAGS\n") || !strings.Contains(got, "INHERITED FLAGS\n") ||
		!strings.HasSuffix(got, "EXAMPLES\n  tool chats\n  tool chats --query maya\n") {
		t.Errorf("a command's help:\n%s", got)
	}

}

func TestCommandsIsTheCatalogue(t *testing.T) {
	terminal := out.Terminal
	defer func() { out.Terminal = terminal }()
	out.Terminal = func(io.Writer) bool { return true }
	var buf bytes.Buffer
	root, _ := tool(&buf, &buf)
	root.SetArgs([]string{"commands"})
	if err := root.Execute(); err != nil || !strings.Contains(buf.String(), "tool send text  Send text\n") || !strings.HasPrefix(buf.String(), "COMMAND ") {
		t.Fatalf("for people (%v):\n%s", err, buf.String())
	}
	buf.Reset()
	out.Terminal = func(io.Writer) bool { return false } // piped
	root, _ = tool(&buf, &buf)
	root.SetArgs([]string{"commands"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	var env struct {
		OK      bool
		Data    Catalogue
		Summary string
	}
	if err := json.Unmarshal(buf.Bytes(), &env); err != nil || !env.OK || env.Summary != "6 commands of tool" {
		t.Fatalf("%s (%v)", buf.String(), err)
	}
	c := env.Data.Commands[0]
	if c.Path != "chats" || c.Usage != "tool chats [flags]" || len(c.Flags) != 1 || c.Flags[0].Name != "query" || len(c.Examples) != 2 ||
		c.Examples[1] != "tool chats --query maya" || len(env.Data.GlobalFlags) != 5 {
		t.Fatalf("chats in the catalogue: %+v", c)
	}
	for _, c := range env.Data.Commands {
		if c.Name == "old" || c.Name == "help" {
			t.Errorf("%s is in the catalogue", c.Name)
		}
		if c.Name == "send" && (len(c.Subcommands) != 1 || c.Subcommands[0].Path != "send text") {
			t.Errorf("send's subcommands: %+v", c.Subcommands)
		}
	}
}

func TestAFailureIsPrintedOnceInTheFormAsked(t *testing.T) {
	terminal := out.Terminal
	defer func() { out.Terminal = terminal }()
	for _, c := range []struct {
		piped bool
		args  []string
		want  string
	}{
		{false, []string{"messages"}, "no saved chat is \"x\"\n"},
		{true, []string{"messages"}, `{"ok":false,"error":{"code":"not_found","kind":"not_found","message":"no saved chat is \"x\""}}` + "\n"},
		{true, []string{"messages", "--styled"}, "no saved chat is \"x\"\n"},
		{false, []string{"messages", "--json"}, `{"ok":false,"error":{"code":"not_found","kind":"not_found","message":"no saved chat is \"x\""}}` + "\n"},
	} {
		out.Terminal = func(io.Writer) bool { return !c.piped }
		var stdout, stderr bytes.Buffer
		root, _ := tool(&stdout, &stderr)
		root.SetArgs(c.args)
		err := root.Execute()
		PrintUnprinted(err, &stdout, &stderr)
		if stderr.String() != c.want || stdout.Len() != 0 || out.ExitCode(err) != 2 {
			t.Errorf("piped %v, %v: %q (exit %d)", c.piped, c.args, stderr.String(), out.ExitCode(err))
		}
	}
	// What cobra refuses is a usage error. (The test's own arguments say no form, and its output is no terminal.)
	out.Terminal = func(io.Writer) bool { return false }
	var stdout, stderr bytes.Buffer
	root, _ := tool(&stdout, &stderr)
	root.SetArgs([]string{"chats", "--nope"})
	err := root.Execute()
	PrintUnprinted(err, &stdout, &stderr)
	if stderr.String() != `{"ok":false,"error":{"code":"usage","kind":"usage","message":"unknown flag: --nope","hint":"valid flags for tool chats: --query; Try: tool chats --help"}}`+"\n" || out.ExitCode(err) != 1 {
		t.Errorf("an unknown flag: %q", stderr.String())
	}
}
