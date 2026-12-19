package subcmd

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestFlagParsingAndInheritance(t *testing.T) {
	var (
		dir     string
		verbose bool
		limit   int
		before  int64
		idle    time.Duration
		account string
		gotArgs []string
		changed map[string]bool
	)
	root := &Command{
		Use:     "app",
		Short:   "Demo app",
		Version: "1.2.3",
		PersistentPreRunE: func(cmd *Command, _ []string) error {
			changed = map[string]bool{
				"dir":     cmd.Flags().Changed("dir"),
				"limit":   cmd.Flags().Changed("limit"),
				"verbose": cmd.Flags().Changed("verbose"),
			}
			return nil
		},
	}
	root.PersistentFlags().StringVar(&dir, "dir", "/default", "data dir")
	root.PersistentFlags().StringVar(&dir, "old-dir", "/default", "legacy alias")
	if err := root.PersistentFlags().MarkHidden("old-dir"); err != nil {
		t.Fatal(err)
	}
	root.PersistentFlags().BoolVar(&verbose, "verbose", false, "loud")

	parent := &Command{Use: "draft", Short: "Drafts"}
	parent.PersistentFlags().StringVar(&account, "account", "", "account name")

	leaf := &Command{
		Use:   "edit <id>",
		Short: "Edit draft",
		Args:  ExactArgs(1),
		RunE: func(_ *Command, args []string) error {
			gotArgs = args
			return nil
		},
	}
	leaf.Flags().IntVar(&limit, "limit", 10, "max items")
	leaf.Flags().Int64Var(&before, "before", 0, "timestamp ms")
	leaf.Flags().DurationVar(&idle, "idle", 30*time.Second, "idle timeout")
	if err := leaf.MarkFlagRequired("before"); err != nil {
		t.Fatal(err)
	}
	parent.AddCommand(leaf)
	root.AddCommand(parent)

	root.SetArgs([]string{
		"--old-dir", "/custom",
		"draft", "--account=Personal",
		"edit", "item-1",
		"--verbose", "--limit=25", "--before", "1700000000000", "--idle", "5s",
	})
	if err := root.Execute(); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if dir != "/custom" || !verbose || account != "Personal" || limit != 25 || before != 1700000000000 || idle != 5*time.Second {
		t.Fatalf("parsed values: dir=%q verbose=%v account=%q limit=%d before=%d idle=%v", dir, verbose, account, limit, before, idle)
	}
	if len(gotArgs) != 1 || gotArgs[0] != "item-1" {
		t.Fatalf("pos args = %v", gotArgs)
	}
	if changed["dir"] || !changed["limit"] || !changed["verbose"] {
		t.Fatalf("changed flags = %+v", changed)
	}
}

func TestFlagErrorsAndDoubleDash(t *testing.T) {
	newCmd := func(got *[]string, flag *string, count *int, b *bool) *Command {
		c := &Command{
			Use: "run",
			RunE: func(_ *Command, args []string) error {
				*got = args
				return nil
			},
		}
		c.Flags().StringVar(flag, "name", "", "a name")
		c.Flags().IntVar(count, "count", 0, "a number")
		c.Flags().BoolVar(b, "flag", false, "a bool")
		return c
	}

	// Double-dash terminates flag parsing cleanly.
	var got []string
	var name string
	var count int
	var b bool
	c := newCmd(&got, &name, &count, &b)
	c.SetArgs([]string{"--flag=false", "--name", "ok", "--", "--not-a-flag", "-x"})
	if err := c.Execute(); err != nil {
		t.Fatalf("-- error: %v", err)
	}
	if b || name != "ok" || len(got) != 2 || got[0] != "--not-a-flag" || got[1] != "-x" {
		t.Fatalf("unexpected parse: b=%v name=%q got=%v", b, name, got)
	}

	// Unknown long flag, unknown short flag, missing value, bad int.
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--nope"}, "unknown flag: --nope"},
		{[]string{"-z"}, "unknown flag: -z"},
		{[]string{"--name"}, "flag needs an argument: --name"},
		{[]string{"--count", "abc"}, `invalid argument "abc" for "--count" flag`},
	} {
		c := newCmd(&got, &name, &count, &b)
		c.SetArgs(tc.args)
		err := c.Execute()
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("args %v: got %v, want substring %q", tc.args, err, tc.want)
		}
	}
}

func TestVersionHelpCompletionAndArgValidators(t *testing.T) {
	var out bytes.Buffer
	makeRoot := func() *Command {
		out.Reset()
		root := &Command{Use: "tool", Short: "A tool", Version: "0.9.0"}
		root.SetOut(&out)
		sub := &Command{Use: "one <x>", Short: "One arg", Args: ExactArgs(1), Run: func(*Command, []string) {}}
		req := &Command{Use: "req", Short: "Required flag", Args: NoArgs, Run: func(*Command, []string) {}}
		var chat string
		req.Flags().StringVar(&chat, "chat", "", "chat id")
		_ = req.MarkFlagRequired("chat")
		many := &Command{Use: "many <x>...", Short: "At least one", Args: MinimumNArgs(1), Run: func(*Command, []string) {}}
		opt := &Command{Use: "opt [x]", Short: "At most one", Args: MaximumNArgs(1), Run: func(*Command, []string) {}}
		root.AddCommand(sub, req, many, opt)
		return root
	}

	// --version and -v
	for _, flag := range []string{"--version", "-v"} {
		r := makeRoot()
		r.SetArgs([]string{flag})
		if err := r.Execute(); err != nil || out.String() != "tool version 0.9.0\n" {
			t.Fatalf("%s: err=%v out=%q", flag, err, out.String())
		}
	}

	// help subcommand
	r := makeRoot()
	r.SetArgs([]string{"help", "one"})
	if err := r.Execute(); err != nil || !strings.Contains(out.String(), "USAGE\n  tool one <x> [flags]") {
		t.Fatalf("help one: err=%v out=%q", err, out.String())
	}

	// completion bash/zsh/fish
	for _, sh := range []string{"bash", "zsh", "fish"} {
		r := makeRoot()
		r.SetArgs([]string{"completion", sh})
		if err := r.Execute(); err != nil || !strings.Contains(out.String(), "tool") {
			t.Fatalf("completion %s: err=%v out=%q", sh, err, out.String())
		}
	}

	// unknown command, required flag, and arg validators
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"bogus"}, `unknown command "bogus" for "tool"`},
		{[]string{"req"}, `required flag(s) "chat" not set`},
		{[]string{"req", "extra"}, `unknown command "extra" for "tool req"`},
		{[]string{"one"}, "accepts 1 arg(s), received 0"},
		{[]string{"many"}, "requires at least 1 arg(s), only received 0"},
		{[]string{"opt", "a", "b"}, "accepts at most 1 arg(s), received 2"},
	} {
		r := makeRoot()
		r.SetArgs(tc.args)
		err := r.Execute()
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("args %v: got %v, want %q", tc.args, err, tc.want)
		}
	}
}
