package app

import (
	"strings"
	"testing"

	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/skill"
	"github.com/ferdousbhai/messages-for-omarchy/texts/internal/tool"
)

// Every command is under a heading and has examples, each a command of
// this tool; and every entry of the examples table is a command's.
func TestHelp(t *testing.T) {
	for _, which := range []tool.Tool{tool.GoogleMessages, tool.IMessage} {
		t.Run(which.Name, func(t *testing.T) { testHelp(t, which) })
	}
}

func testHelp(t *testing.T, which tool.Tool) {
	use(which, "0", skill.Skill{})
	root := newRoot()
	for _, c := range root.Commands() {
		if c.IsAvailableCommand() && c.GroupID == "" {
			t.Errorf("%s is under no heading (internal/cli/help.go)", c.Name())
		}
	}
	if !root.HasExample() {
		t.Error("the root has no examples")
	}
	paths := map[string]bool{"": true}
	var walk func(cs []cli.CommandInfo)
	walk = func(cs []cli.CommandInfo) {
		for _, c := range cs {
			paths[c.Path] = true
			if len(c.Examples) == 0 {
				t.Errorf("%s has no examples", c.Path)
			}
			for _, l := range c.Examples {
				if strings.Contains(l, "{") {
					t.Errorf("%s: a name is missing in %q", c.Path, l)
				}
				if !strings.HasPrefix(l, root.Name()+" ") && !strings.HasPrefix(l, "systemctl ") && !strings.HasPrefix(l, "launchctl ") {
					t.Errorf("%s: the example %q is no command of %s", c.Path, l, root.Name())
				}
			}
			walk(c.Subcommands)
		}
	}
	walk(cli.Describe(root).Commands)
	for path := range examples() {
		if !paths[path] {
			t.Errorf("examples for %q, which is no command", path)
		}
	}
}
