package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
)

// Every visible command is under a heading and has examples, each a command of
// this tool; every entry of the examples table is a visible command's; and
// internal/removed verbs are absent from --help.
func TestHelp(t *testing.T) {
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
	var walk func(cs []*subcmd.Command)
	walk = func(cs []*subcmd.Command) {
		for _, c := range cs {
			if !cli.Listed(c) {
				continue
			}
			path := strings.TrimPrefix(c.CommandPath(), root.Name()+" ")
			paths[path] = true
			if !c.HasExample() {
				t.Errorf("%s has no examples", path)
			}
			for l := range strings.SplitSeq(c.Example, "\n") {
				if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, root.Name()+" ") && !strings.HasPrefix(l, "systemctl ") && !strings.HasPrefix(l, "launchctl ") {
					t.Errorf("%s: the example %q is no command of %s", path, l, root.Name())
				}
			}
			walk(c.Commands())
		}
	}
	walk(root.Commands())
	for path := range examples {
		if !paths[path] {
			t.Errorf("examples for %q, which is no visible command", path)
		}
	}

	var buf bytes.Buffer
	oldOut := stdout
	stdout = &buf
	defer func() { stdout = oldOut }()
	hroot := newRoot()
	hroot.SetArgs([]string{"--help"})
	if err := hroot.Execute(); err != nil {
		t.Fatal(err)
	}
	helpOut := buf.String()
	for _, hidden := range []string{"\n  chats ", "\n  messages ", "\n  draft ", "\n  search ", "\n  commands ", "\n  completion "} {
		if strings.Contains(helpOut, hidden) {
			t.Errorf("--help still lists %q:\n%s", strings.TrimSpace(hidden), helpOut)
		}
	}
}
