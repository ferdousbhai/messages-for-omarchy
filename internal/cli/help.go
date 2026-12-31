package cli

import (
	"slices"
	"strings"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
)

// The headings a tool's visible commands are listed under, and which command
// goes where, by its name.
var groups = []struct {
	id, title string
	names     []string
}{
	{"read", "READ", []string{"open", "watch"}},
	{"write", "WRITE", []string{"send", "edit", "react", "mark-read", "archive", "delete-chat", "report-spam"}},
	{"screen", "SCREEN", []string{"screener"}},
	{"sync", "SYNC", []string{"sync", "backfill", "refetch", "import"}},
	{"system", "ACCOUNT & SYSTEM", []string{"auth", "doctor", "skill"}},
}

// Help gives a tool's root its help: the visible commands under headings and
// an EXAMPLES section on every command (examples has a command's lines by its
// path without the tool's name, "send text"; a command that set its own keeps
// it). It is called once every command is added, and before WrapErrors.
func Help(root *subcmd.Command, examples map[string]string) {
	for _, g := range groups {
		// A heading only where the tool has a visible command for it.
		if slices.ContainsFunc(root.Commands(), func(c *subcmd.Command) bool {
			return c.IsAvailableCommand() && slices.Contains(g.names, c.Name())
		}) {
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

// Listed reports whether a command is one of the tool's own visible commands:
// not hidden, and not the built-in help.
func Listed(c *subcmd.Command) bool {
	return c.IsAvailableCommand() && c.Name() != "help"
}
