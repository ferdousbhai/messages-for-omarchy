package cli

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
)

// The headings a tool's commands are listed under, and which command goes
// where, by its name: the three tools have the same commands.
var groups = []struct {
	id, title string
	names     []string
}{
	{"read", "READ", []string{"chats", "messages", "search", "open", "watch"}},
	{"write", "WRITE", []string{"send", "edit", "react", "draft", "mark-read", "archive", "delete-chat", "report-spam"}},
	{"screen", "SCREEN", []string{"screener"}},
	{"sync", "SYNC", []string{"sync", "backfill", "refetch", "import"}},
	{"system", "ACCOUNT & SYSTEM", []string{"auth", "doctor", "skill", "commands"}},
}

// Help gives a tool's root its help: the commands under headings, an
// EXAMPLES section on every command (examples has a command's lines by its
// path without the tool's name, "send text"; a command that set its own
// keeps it), and the `commands` command. It is called once every command is
// added, and before WrapErrors.
func Help(root *subcmd.Command, m *out.Mode, stdout io.Writer, examples map[string]string) {
	root.AddCommand(commandsCommand(root, m, stdout))
	for _, g := range groups {
		// A heading only where the tool has a command for it.
		if slices.ContainsFunc(root.Commands(), func(c *subcmd.Command) bool { return slices.Contains(g.names, c.Name()) }) {
			root.AddGroup(&subcmd.Group{ID: g.id, Title: g.title})
		}
	}
	for _, c := range root.Commands() {
		for _, g := range groups {
			for _, name := range g.names {
				if c.Name() == name {
					c.GroupID = g.id
				}
			}
		}
		// What these print is a log or a stream, piped or not.
		if slices.Contains([]string{"auth", "sync", "watch"}, c.Name()) {
			if c.Annotations == nil {
				c.Annotations = map[string]string{}
			}
			c.Annotations[out.PlainOutput] = "true"
		}
	}
	root.SetHelpCommandGroupID("system")
	root.SetCompletionCommandGroupID("system")
	var set func(c *subcmd.Command)
	set = func(c *subcmd.Command) {
		path := strings.TrimPrefix(strings.TrimPrefix(c.CommandPath(), root.Name()), " ")
		if lines, ok := examples[path]; ok && c.Example == "" {
			c.Example = Examples(lines)
		}
		c.Long, c.Example = out.Native(c.Long), out.Native(c.Example)
		for _, sub := range c.Commands() {
			set(sub)
		}
	}
	set(root)
	root.FormatUsageError = func(ue *subcmd.UsageError) error {
		return formatUsageError(root, ue)
	}
}

// Examples is lines as a command's Example: each line indented, as the
// rest of the help is.
func Examples(lines string) string {
	var b strings.Builder
	for l := range strings.SplitSeq(strings.Trim(lines, "\n"), "\n") {
		b.WriteString("  " + strings.TrimSpace(l) + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// Flag is one flag in the catalogue `commands` prints.
type Flag struct {
	Name      string `json:"name"`
	Shorthand string `json:"shorthand"`
	Default   string `json:"default"`
	Usage     string `json:"usage"`
}

// CommandInfo is one command in the catalogue.
type CommandInfo struct {
	Name        string        `json:"name"`
	Path        string        `json:"path"`
	Usage       string        `json:"usage"`
	Short       string        `json:"short"`
	Long        string        `json:"long,omitempty"`
	Flags       []Flag        `json:"flags"`
	Examples    []string      `json:"examples"`
	Subcommands []CommandInfo `json:"subcommands,omitempty"`
}

// Catalogue is every command of a tool.
type Catalogue struct {
	GlobalFlags []Flag        `json:"global_flags"`
	Commands    []CommandInfo `json:"commands"`
}

func flagsOf(fs *subcmd.FlagSet) []Flag {
	flags := []Flag{}
	fs.VisitAll(func(f *subcmd.Flag) {
		if !f.Hidden && f.Name != "help" && f.Name != "version" {
			flags = append(flags, Flag{f.Name, f.Shorthand, f.DefValue, f.Usage})
		}
	})
	return flags
}

// Listed reports whether a command is one of the tool's own that people
// run: not hidden, and not the built-in help or completion.
func Listed(c *subcmd.Command) bool {
	return c.IsAvailableCommand() && c.Name() != "help" && c.Name() != "completion"
}

func describe(root, c *subcmd.Command) CommandInfo {
	info := CommandInfo{
		Name: c.Name(), Path: strings.TrimPrefix(c.CommandPath(), root.Name()+" "), Usage: c.UseLine(),
		Short: c.Short, Long: c.Long, Flags: flagsOf(c.LocalFlags()), Examples: []string{},
	}
	for l := range strings.SplitSeq(c.Example, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			info.Examples = append(info.Examples, l)
		}
	}
	for _, sub := range c.Commands() {
		if Listed(sub) {
			info.Subcommands = append(info.Subcommands, describe(root, sub))
		}
	}
	return info
}

// Describe is root's catalogue.
func Describe(root *subcmd.Command) Catalogue {
	cat := Catalogue{GlobalFlags: flagsOf(root.PersistentFlags()), Commands: []CommandInfo{}}
	for _, c := range root.Commands() {
		if Listed(c) {
			cat.Commands = append(cat.Commands, describe(root, c))
		}
	}
	return cat
}

func commandsCommand(root *subcmd.Command, m *out.Mode, stdout io.Writer) *subcmd.Command {
	tool := root.Name()
	return &subcmd.Command{
		Use:   "commands",
		Short: "List every command with its flags and examples",
		Long: `Lists every command of ` + tool + `. For a program (--json, or when piped) it is
the whole catalogue: each command's path, usage, flags with their defaults,
examples and subcommands, and the flags every command takes.`,
		Example: Examples(tool + " commands\n" + tool + " commands --json"),
		Args:    subcmd.NoArgs,
		RunE: func(cmd *subcmd.Command, _ []string) error {
			cat := Describe(root)
			var paths [][2]string
			var walk func(cs []CommandInfo)
			walk = func(cs []CommandInfo) {
				for _, c := range cs {
					paths = append(paths, [2]string{c.Path, c.Short})
					walk(c.Subcommands)
				}
			}
			walk(cat.Commands)
			if m.Machine(cmd, stdout) {
				if m.IDsOnly || m.Count {
					return out.Usage(fmt.Errorf("the catalogue is no list: --count and --ids-only do not apply"))
				}
				return m.Write(stdout, out.Result{Data: cat, Summary: fmt.Sprintf("%d commands of %s", len(paths), tool)})
			}
			t := out.NewTable(stdout, "COMMAND\tWHAT IT DOES")
			for _, p := range paths {
				t.Row("%s %s\t%s", tool, p[0], p[1])
			}
			return t.Flush()
		},
	}
}
