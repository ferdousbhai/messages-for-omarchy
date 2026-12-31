package cli

import (
	"bytes"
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
	watch := &subcmd.Command{Use: "watch", Short: "Stream live messages", RunE: run}
	var chat string
	watch.Flags().StringVar(&chat, "chat", "", "filter by chat")
	send := &subcmd.Command{Use: "send", Short: "Send a message"}
	send.AddCommand(&subcmd.Command{Use: "text", Short: "Send text", RunE: run})
	doctor := &subcmd.Command{Use: "doctor", Short: "Show health", RunE: run}
	root.AddCommand(watch, send, doctor,
		&subcmd.Command{Use: "sync", Short: "Save new messages", RunE: run},
		&subcmd.Command{Use: "chats", Hidden: true, Short: "List saved chats", RunE: run},
		&subcmd.Command{Use: "messages", Hidden: true, Short: "Print a chat", RunE: func(*subcmd.Command, []string) error {
			return out.NotFound(errors.New("no saved chat is \"x\""))
		}})
	root.SetOut(stdout)
	Help(root, map[string]string{"": "tool doctor", "watch": "tool watch\ntool watch --chat maya", "send text": "tool send text"})
	WrapErrors(root, m, stdout, stderr)
	return root, m
}

func TestHelpGroupsVisibleCommandsAndHidesInternalRPCs(t *testing.T) {
	var buf bytes.Buffer
	root, _ := tool(&buf, &buf)
	root.SetArgs([]string{"--help"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	got := buf.String()
	for _, want := range []string{
		"tool keeps chats as folders.\n\nUSAGE\n  tool <command> [flags]\n\nREAD\n  watch ",
		"\n\nWRITE\n  send ", "\n\nSYNC\n  sync ", "\n\nACCOUNT & SYSTEM\n  doctor ",
		"\n\nFLAGS\n", "--ids-only", "\n\nEXAMPLES\n  tool doctor\n\nLEARN MORE\n  tool <command> --help\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the help has no %q:\n%s", want, got)
		}
	}
	for _, hidden := range []string{"  chats", "  messages", "  commands", "  completion", "SCREEN"} {
		if strings.Contains(got, hidden) {
			t.Errorf("hidden/removed command or empty heading %q is listed:\n%s", hidden, got)
		}
	}
	buf.Reset()
	root, _ = tool(&buf, &buf)
	root.SetArgs([]string{"watch", "--help"})
	_ = root.Execute()
	if got := buf.String(); !strings.Contains(got, "USAGE\n  tool watch [flags]\n\nFLAGS\n") || !strings.Contains(got, "INHERITED FLAGS\n") ||
		!strings.HasSuffix(got, "EXAMPLES\n  tool watch\n  tool watch --chat maya\n") {
		t.Errorf("a command's help:\n%s", got)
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
	out.Terminal = func(io.Writer) bool { return false }
	var stdout, stderr bytes.Buffer
	root, _ := tool(&stdout, &stderr)
	root.SetArgs([]string{"watch", "--nope"})
	err := root.Execute()
	PrintUnprinted(err, &stdout, &stderr)
	if stderr.String() != `{"ok":false,"error":{"code":"usage","kind":"usage","message":"unknown flag: --nope","hint":"valid flags for tool watch: --chat; Try: tool watch --help"}}`+"\n" || out.ExitCode(err) != 1 {
		t.Errorf("an unknown flag: %q", stderr.String())
	}
}
