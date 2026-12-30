package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
)

func fullTool(name string, withArchive bool, stdout, stderr io.Writer) *subcmd.Command {
	m := &out.Mode{}
	root := &subcmd.Command{Use: name, Long: name + " test tool"}
	var dir string
	root.PersistentFlags().StringVar(&dir, "dir", "", "archive folder")
	m.Flags(root.PersistentFlags())
	noop := func(*subcmd.Command, []string) error { return nil }

	chats := &subcmd.Command{Use: "chats", Short: "List chats", Args: subcmd.NoArgs, RunE: noop}
	var q string
	var limit int
	chats.Flags().StringVar(&q, "query", "", "filter")
	chats.Flags().IntVar(&limit, "limit", 50, "limit")

	messages := &subcmd.Command{Use: "messages", Short: "Read messages", Args: subcmd.NoArgs, RunE: noop}
	var chat string
	messages.Flags().StringVar(&chat, "chat", "", "chat")
	messages.Flags().IntVar(&limit, "limit", 50, "limit")
	_ = messages.MarkFlagRequired("chat")

	search := &subcmd.Command{Use: "search [words]", Short: "Search", RunE: noop}
	var s string
	var all bool
	search.Flags().StringVar(&s, "exact", "", "exact")
	search.Flags().StringVar(&s, "any", "", "any")
	search.Flags().StringVar(&s, "none", "", "none")
	search.Flags().StringVar(&s, "from", "", "from")
	search.Flags().StringVar(&s, "chat", "", "chat")
	search.Flags().StringVar(&s, "since", "", "since")
	search.Flags().StringVar(&s, "before", "", "before")
	search.Flags().IntVar(&limit, "limit", 25, "limit")
	search.Flags().BoolVar(&all, "all", false, "all")

	send := &subcmd.Command{Use: "send", Short: "Send"}
	sendText := &subcmd.Command{Use: "text", Short: "Send text", Args: subcmd.NoArgs, RunE: noop}
	var to, msg, file string
	sendText.Flags().StringVar(&to, "to", "", "to")
	sendText.Flags().StringVar(&msg, "message", "", "message")
	_ = sendText.MarkFlagRequired("to")
	_ = sendText.MarkFlagRequired("message")
	sendFile := &subcmd.Command{Use: "file", Short: "Send file", Args: subcmd.NoArgs, RunE: noop}
	sendFile.Flags().StringVar(&to, "to", "", "to")
	sendFile.Flags().StringVar(&file, "file", "", "file")
	_ = sendFile.MarkFlagRequired("to")
	_ = sendFile.MarkFlagRequired("file")
	sendDraft := &subcmd.Command{Use: "draft <path.md>", Short: "Send draft", Args: subcmd.ExactArgs(1), RunE: noop}
	var dry bool
	sendDraft.Flags().BoolVar(&dry, "dry-run", false, "dry run")
	send.AddCommand(sendText, sendFile, sendDraft)

	draft := &subcmd.Command{Use: "draft", Short: "Drafts"}
	draftCreate := &subcmd.Command{Use: "create", Short: "Create draft", Args: subcmd.NoArgs, RunE: noop}
	draftCreate.Flags().StringVar(&to, "to", "", "to")
	draftCreate.Flags().StringVar(&msg, "message", "", "message")
	_ = draftCreate.MarkFlagRequired("to")
	draft.AddCommand(
		draftCreate,
		&subcmd.Command{Use: "list", Short: "List drafts", Args: subcmd.NoArgs, RunE: noop},
		&subcmd.Command{Use: "show <id>", Short: "Show draft", Args: subcmd.ExactArgs(1), RunE: noop},
		&subcmd.Command{Use: "edit <id>", Short: "Edit draft", Args: subcmd.ExactArgs(1), RunE: noop},
		&subcmd.Command{Use: "send <id>", Short: "Send draft", Args: subcmd.ExactArgs(1), RunE: noop},
		&subcmd.Command{Use: "delete <id>...", Short: "Delete draft", Args: subcmd.MinimumNArgs(1), RunE: noop},
	)

	doctor := &subcmd.Command{Use: "doctor", Short: "Health", Args: subcmd.NoArgs, RunE: noop}

	auth := &subcmd.Command{Use: "auth", Short: "Link", Args: subcmd.NoArgs, RunE: noop}
	authLogout := &subcmd.Command{Use: "logout", Short: "Unlink", Args: subcmd.NoArgs, RunE: noop}
	var acct string
	authLogout.Flags().StringVar(&acct, "account", "", "account")
	auth.AddCommand(authLogout)

	screener := &subcmd.Command{Use: "screener", Short: "Screener", Args: subcmd.NoArgs, RunE: noop}
	var refused bool
	screener.Flags().BoolVar(&refused, "refused", false, "refused")
	screener.AddCommand(
		&subcmd.Command{Use: "approve <chat>...", Short: "Approve", Args: subcmd.MinimumNArgs(1), RunE: noop},
		&subcmd.Command{Use: "refuse <chat>...", Short: "Refuse", Args: subcmd.MinimumNArgs(1), RunE: noop},
		&subcmd.Command{Use: "block <chat>...", Short: "Block", Args: subcmd.MinimumNArgs(1), RunE: noop},
	)

	del := &subcmd.Command{Use: "delete-chat", Short: "Delete", Args: subcmd.NoArgs, RunE: noop}
	del.Flags().StringVar(&chat, "chat", "", "chat")
	spam := &subcmd.Command{Use: "report-spam", Short: "Report", Args: subcmd.NoArgs, RunE: noop}
	spam.Flags().StringVar(&chat, "chat", "", "chat")
	root.AddCommand(del, spam)
	root.AddCommand(auth, chats, messages, search, send, draft, screener, doctor)
	if withArchive {
		arch := &subcmd.Command{Use: "archive", Short: "Archive", Args: subcmd.NoArgs, RunE: noop}
		var undo bool
		arch.Flags().StringVar(&chat, "chat", "", "chat")
		arch.Flags().BoolVar(&undo, "undo", false, "undo")
		_ = arch.MarkFlagRequired("chat")
		root.AddCommand(arch)
	}
	root.SetOut(stdout)
	Help(root, m, stdout, map[string]string{})
	WrapErrors(root, m, stdout, stderr)
	return root
}

func TestSelfHealingUsageHints(t *testing.T) {
	terminal := out.Terminal
	defer func() { out.Terminal = terminal }()

	cases := []struct {
		name        string
		tool        string
		withArchive bool
		args        []string
		wantErr     string
		wantHint    string
	}{
		{"unknown list", "wacli", true, []string{"list"}, `unknown command "list"`, "Try: wacli chats"},
		{"unknown read", "wacli", true, []string{"read"}, `unknown command "read"`, `Try: wacli messages --chat "<name>"`},
		{"unknown show", "tgcli", true, []string{"show"}, `unknown command "show"`, `Try: tgcli messages --chat "<name>"`},
		{"unknown history", "sigcli", false, []string{"history"}, `unknown command "history"`, `Try: sigcli messages --chat "<name>"`},
		{"unknown status", "wacli", true, []string{"status"}, `unknown command "status"`, "Try: wacli doctor"},
		{"draft add", "wacli", true, []string{"draft", "add"}, `unknown command "add"`, `Try: wacli draft create --to "<name>" --message "..."`},
		{"send without subcommand", "wacli", true, []string{"send"}, `missing subcommand for "wacli send"`, `Try: wacli send text --to "<name>" --message "..."`},
		{"send with text flags", "wacli", true, []string{"send", "--to", "Maya", "--message", "hi"}, `unknown flag: --to`, `Try: wacli send text --to "<name>" --message "..."`},
		{"send with file flag", "wacli", true, []string{"send", "--to", "Maya", "--file", "a.pdf"}, `unknown flag: --to`, `Try: wacli send file --to "<name>" --file <path>`},
		{"draft without subcommand", "tgcli", true, []string{"draft"}, `missing subcommand for "tgcli draft"`, `Try: tgcli draft list`},
		{"draft with --to", "tgcli", true, []string{"draft", "--to", "Sam"}, `unknown flag: --to`, `Try: tgcli draft create --to "<name>" --message "..."`},
		{"typo command", "wacli", true, []string{"cahts"}, `unknown command "cahts"`, "Try: wacli chats"},
		{"flag synonym --search", "wacli", true, []string{"chats", "--search", "maya"}, `unknown flag: --search`, "did you mean --query? Try: wacli chats --help"},
		{"flag typo --qury", "wacli", true, []string{"chats", "--qury", "maya"}, `unknown flag: --qury`, "did you mean --query? Try: wacli chats --help"},
		{"unsupported flag --roaming lists valid flags", "wacli", true, []string{"search", "--roaming"}, `unknown flag: --roaming`, "valid flags for wacli search: --all, --any, --before, --chat, --exact, --from, --limit, --none, --since; Try: wacli search --help"},
		{"messages missing --chat", "wacli", true, []string{"messages"}, `required flag(s) "chat" not set`, `Try: wacli messages --chat "<name>"`},
		{"messages positional chat", "wacli", true, []string{"messages", "Maya"}, `unknown command "Maya"`, "Try: wacli messages --chat Maya"},
		{"chats positional query", "wacli", true, []string{"chats", "Maya"}, `unknown command "Maya"`, "Try: wacli chats --query Maya"},
		{"send text missing flags", "tgcli", true, []string{"send", "text"}, `required flag(s) "message", "to" not set`, `Try: tgcli send text --to "<name>" --message "..."`},
		{"unsupported verb on sigcli", "sigcli", false, []string{"archive"}, `unknown command "archive"`, `sigcli does not support "archive"; Try: sigcli commands`},
		{"removed unarchive on wacli", "wacli", true, []string{"unarchive"}, `unknown command "unarchive"`, `Try: wacli archive --chat "<name>" --undo`},
		{"removed unarchive with flags on wacli", "wacli", true, []string{"unarchive", "--chat", "Maya"}, `unknown flag: --chat`, `Try: wacli archive --chat "<name>" --undo`},
		{"removed unarchive on sigcli", "sigcli", false, []string{"unarchive"}, `unknown command "unarchive"`, `sigcli does not support "unarchive"; Try: sigcli commands`},
		// A hint is run as it stands: one nobody asked to delete by never deletes, or archives.
		{"edit where there is none", "gmsgcli", false, []string{"edit", "--chat", "Maya"}, `unknown flag: --chat`, `gmsgcli does not support "edit"; Try: gmsgcli commands`},
		{"unknown command with --chat", "gmsgcli", false, []string{"bogus", "--chat", "Maya"}, `unknown flag: --chat`, "Try: gmsgcli --help (or gmsgcli commands --json)"},
		{"rm", "wacli", true, []string{"rm"}, `unknown command "rm"`, "Try: wacli --help (or wacli commands --json)"},
		{"delete with --chat", "wacli", true, []string{"delete", "--chat", "Maya"}, `unknown flag: --chat`, "Try: wacli --help (or wacli commands --json)"},
		{"leave", "gmsgcli", false, []string{"leave"}, `unknown command "leave"`, "Try: gmsgcli --help (or gmsgcli commands --json)"},
		{"report", "tgcli", true, []string{"report"}, `unknown command "report"`, "Try: tgcli --help (or tgcli commands --json)"},
		{"typo with --chat", "wacli", true, []string{"mesages", "--chat", "Maya"}, `unknown flag: --chat`, `Try: wacli messages --chat "<name>"`},
		{"--chat alone", "wacli", true, []string{"--chat", "Maya"}, `unknown flag: --chat`, `Try: wacli messages --chat "<name>"`},
		{"block", "wacli", true, []string{"block"}, `unknown command "block"`, `Try: wacli screener block "<name>"`},
		{"removed logout", "wacli", true, []string{"logout"}, `unknown command "logout"`, "Try: wacli auth logout"},
		{"removed logout with --account", "wacli", true, []string{"logout", "--account", "Home"}, `unknown flag: --account`, "Try: wacli auth logout"},
		{"removed chats list", "wacli", true, []string{"chats", "list"}, `unknown command "list"`, "Try: wacli chats"},
		{"removed screener list", "wacli", true, []string{"screener", "list"}, `unknown command "list"`, "Try: wacli screener"},
		{"removed screener list --refused", "wacli", true, []string{"screener", "list", "--refused"}, `unknown command "list"`, "Try: wacli screener"},
		{"removed --archive flag", "wacli", true, []string{"--archive", "/tmp"}, `unknown flag: --archive`, "did you mean --dir? Try: wacli --help"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// JSON (piped) stderr
			out.Terminal = func(io.Writer) bool { return false }
			var stdout, stderr bytes.Buffer
			root := fullTool(tc.tool, tc.withArchive, &stdout, &stderr)
			root.SetArgs(tc.args)
			err := root.Execute()
			PrintUnprinted(err, &stdout, &stderr)
			if err == nil {
				t.Fatalf("expected error for %v", tc.args)
			}
			var env struct {
				OK    bool `json:"ok"`
				Error struct {
					Code    string `json:"code"`
					Kind    string `json:"kind"`
					Message string `json:"message"`
					Hint    string `json:"hint"`
				} `json:"error"`
			}
			if jerr := json.Unmarshal(stderr.Bytes(), &env); jerr != nil {
				t.Fatalf("JSON stderr parse failed: %v\nraw: %q", jerr, stderr.String())
			}
			if env.OK || env.Error.Code != "usage" || !strings.Contains(env.Error.Message, tc.wantErr) || !strings.Contains(env.Error.Hint, tc.wantHint) {
				t.Fatalf("JSON error = %+v, want msg~%q hint~%q", env.Error, tc.wantErr, tc.wantHint)
			}

			// Human text (TTY) stderr must print both error and hint line, ANSI-free.
			out.Terminal = func(io.Writer) bool { return true }
			stdout.Reset()
			stderr.Reset()
			root = fullTool(tc.tool, tc.withArchive, &stdout, &stderr)
			root.SetArgs(tc.args)
			err = root.Execute()
			PrintUnprinted(err, &stdout, &stderr)
			got := stderr.String()
			if !strings.Contains(got, tc.wantErr) || !strings.Contains(got, "hint: ") || !strings.Contains(got, tc.wantHint) {
				t.Fatalf("text stderr = %q, want err~%q and hint~%q", got, tc.wantErr, tc.wantHint)
			}
			if strings.Contains(got, "\x1b") {
				t.Fatalf("ANSI escape leaked into text stderr: %q", got)
			}
		})
	}
}
