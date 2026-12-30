package subcmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"unicode"
)

// UsageKind classifies a command-line parsing or argument validation error.
type UsageKind string

const (
	UsageUnknownCommand UsageKind = "unknown_command"
	UsageMissingSubcmd  UsageKind = "missing_subcommand"
	UsageUnknownFlag    UsageKind = "unknown_flag"
	UsageFlagValue      UsageKind = "flag_value"
	UsageMissingFlag    UsageKind = "missing_flag"
	UsageArgs           UsageKind = "args"
)

// UsageError describes a parse or validation failure on Command.
type UsageError struct {
	Kind    UsageKind
	Command *Command
	Token   string   // unknown command/flag name or unexpected positional argument
	Missing []string // missing required flag names (without leading --)
	Args    []string // remaining argv tokens passed to Command
	Pos     []string // positional arguments seen before a parse error
	Err     error
}

func (e *UsageError) Error() string { return e.Err.Error() }
func (e *UsageError) Unwrap() error { return e.Err }

// Group is a heading under which top-level subcommands are grouped in help.
type Group struct {
	ID    string
	Title string
}

// ArgsFunc validates positional arguments before a command runs.
type ArgsFunc func(cmd *Command, args []string) error

// NoArgs rejects any positional arguments.
func NoArgs(cmd *Command, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("unknown command %q for %q", args[0], cmd.CommandPath())
	}
	return nil
}

// ExactArgs requires exactly n positional arguments.
func ExactArgs(n int) ArgsFunc {
	return func(_ *Command, args []string) error {
		if len(args) != n {
			return fmt.Errorf("accepts %d arg(s), received %d", n, len(args))
		}
		return nil
	}
}

// MinimumNArgs requires at least n positional arguments.
func MinimumNArgs(n int) ArgsFunc {
	return func(_ *Command, args []string) error {
		if len(args) < n {
			return fmt.Errorf("requires at least %d arg(s), only received %d", n, len(args))
		}
		return nil
	}
}

// MaximumNArgs allows at most n positional arguments.
func MaximumNArgs(n int) ArgsFunc {
	return func(_ *Command, args []string) error {
		if len(args) > n {
			return fmt.Errorf("accepts at most %d arg(s), received %d", n, len(args))
		}
		return nil
	}
}

// Command is one CLI command or subcommand in a command tree.
type Command struct {
	Use         string
	Short       string
	Long        string
	Example     string
	Version     string
	Hidden      bool
	GroupID     string
	Annotations map[string]string

	Args              ArgsFunc
	PersistentPreRunE func(cmd *Command, args []string) error
	PreRun            func(cmd *Command, args []string)
	Run               func(cmd *Command, args []string)
	RunE              func(cmd *Command, args []string) error
	// FormatUsageError, when set on the root command, wraps parser and
	// argument-validation UsageErrors before Execute returns them.
	FormatUsageError func(*UsageError) error

	parent            *Command
	commands          []*Command
	groups            []*Group
	localFlags        *FlagSet
	persistentFlags   *FlagSet
	requiredFlags     []string
	out               io.Writer
	args              []string
	argsSet           bool
	helpGroupID       string
	completionGroupID string
	helpCmd           *Command
	completionCmd     *Command
	isHelpCmd         bool
}

// Name returns the command's name (the first token of Use).
func (c *Command) Name() string {
	name, _, _ := strings.Cut(c.Use, " ")
	return name
}

// Parent returns the parent command, or nil for the root command.
func (c *Command) Parent() *Command { return c.parent }

// CommandPath returns the full space-separated command path from the root.
func (c *Command) CommandPath() string {
	if c.parent != nil {
		return c.parent.CommandPath() + " " + c.Name()
	}
	return c.Name()
}

// Runnable reports whether c has a Run or RunE handler.
func (c *Command) Runnable() bool { return c.Run != nil || c.RunE != nil }

// HasExample reports whether c has example text.
func (c *Command) HasExample() bool { return c.Example != "" }

// IsAvailableCommand reports whether c is a non-hidden user-facing command.
func (c *Command) IsAvailableCommand() bool {
	if c.Hidden || c.isHelpCmd {
		return false
	}
	return c.Runnable() || c.HasAvailableSubCommands()
}

// HasAvailableSubCommands reports whether c has any visible subcommand.
func (c *Command) HasAvailableSubCommands() bool {
	for _, sub := range c.commands {
		if sub.IsAvailableCommand() {
			return true
		}
	}
	return false
}

// AddCommand attaches one or more child commands to c.
func (c *Command) AddCommand(cmds ...*Command) {
	for _, sub := range cmds {
		sub.parent = c
		c.commands = append(c.commands, sub)
	}
}

// AddGroup adds a help group heading to c.
func (c *Command) AddGroup(groups ...*Group) {
	c.groups = append(c.groups, groups...)
}

// SetHelpCommandGroupID places the built-in help subcommand under groupID.
func (c *Command) SetHelpCommandGroupID(groupID string) {
	c.helpGroupID = groupID
	if c.helpCmd != nil {
		c.helpCmd.GroupID = groupID
	}
}

// SetCompletionCommandGroupID places the built-in completion subcommand under groupID.
func (c *Command) SetCompletionCommandGroupID(groupID string) {
	c.completionGroupID = groupID
	if c.completionCmd != nil {
		c.completionCmd.GroupID = groupID
	}
}

// initDefaults lazily attaches the root's built-in help and completion commands.
func (c *Command) initDefaults() {
	if c.parent != nil || !c.HasAvailableSubCommands() {
		return
	}
	if c.helpCmd == nil {
		c.helpCmd = c.newHelpCommand()
		c.AddCommand(c.helpCmd)
	}
	if c.completionCmd == nil {
		c.completionCmd = c.newCompletionCommand()
		c.AddCommand(c.completionCmd)
	}
}

// Commands returns c's child commands sorted alphabetically by name.
func (c *Command) Commands() []*Command {
	c.initDefaults()
	out := slices.Clone(c.commands)
	slices.SortFunc(out, func(a, b *Command) int { return strings.Compare(a.Name(), b.Name()) })
	return out
}

// Flags returns c's local flag set; Changed queries check persistent and inherited flags too.
func (c *Command) Flags() *FlagSet {
	if c.localFlags == nil {
		c.localFlags = newFlagSet()
		c.localFlags.lookup = c.lookupPersistentFlag
	}
	return c.localFlags
}

// PersistentFlags returns the flags defined on c that are inherited by all subcommands.
func (c *Command) PersistentFlags() *FlagSet {
	if c.persistentFlags == nil {
		c.persistentFlags = newFlagSet()
	}
	return c.persistentFlags
}

func (c *Command) lookupPersistentFlag(name string) *Flag {
	for cur := c; cur != nil; cur = cur.parent {
		if cur.persistentFlags != nil {
			if f, ok := cur.persistentFlags.byName[name]; ok {
				return f
			}
		}
	}
	return nil
}

// MarkFlagRequired requires flag name to be explicitly provided when c runs.
func (c *Command) MarkFlagRequired(name string) error {
	if c.Flags().findName(name) == nil {
		return fmt.Errorf("no such flag -%s", name)
	}
	if !slices.Contains(c.requiredFlags, name) {
		c.requiredFlags = append(c.requiredFlags, name)
	}
	return nil
}

// LocalFlags returns a combined view of c's own local and persistent flags
// (including built-in -h/--help and, on root with Version, -v/--version).
func (c *Command) LocalFlags() *FlagSet {
	fs := newFlagSet()
	if c.localFlags != nil {
		for _, f := range c.localFlags.flags {
			fs.add(f)
		}
	}
	if c.persistentFlags != nil {
		for _, f := range c.persistentFlags.flags {
			if _, exists := fs.byName[f.Name]; !exists {
				fs.add(f)
			}
		}
	}
	if _, exists := fs.byName["help"]; !exists {
		var h bool
		fs.boolVarP(&h, "help", "h", false, "help for "+c.Name())
	}
	if c.parent == nil && c.Version != "" {
		if _, exists := fs.byName["version"]; !exists {
			var v bool
			fs.boolVarP(&v, "version", "v", false, "version for "+c.Name())
		}
	}
	return fs
}

// InheritedFlags returns persistent flags defined on c's ancestors that are not shadowed locally.
func (c *Command) InheritedFlags() *FlagSet {
	local := c.LocalFlags()
	fs := newFlagSet()
	for p := c.parent; p != nil; p = p.parent {
		if p.persistentFlags == nil {
			continue
		}
		for _, f := range p.persistentFlags.flags {
			if _, shadowed := local.byName[f.Name]; shadowed {
				continue
			}
			if _, exists := fs.byName[f.Name]; !exists {
				fs.add(f)
			}
		}
	}
	return fs
}

// mergedFlags builds the live flag set (sharing original *Flag pointers) used during parsing.
func (c *Command) mergedFlags() (fs *FlagSet, helpVal, versionVal *bool) {
	fs = newFlagSet()
	addPtr := func(f *Flag) {
		if _, exists := fs.byName[f.Name]; exists {
			return
		}
		fs.flags = append(fs.flags, f)
		fs.byName[f.Name] = f
		if len(f.Shorthand) == 1 {
			fs.byChar[f.Shorthand[0]] = f
		}
	}
	if c.localFlags != nil {
		for _, f := range c.localFlags.flags {
			addPtr(f)
		}
	}
	for cur := c; cur != nil; cur = cur.parent {
		if cur.persistentFlags != nil {
			for _, f := range cur.persistentFlags.flags {
				addPtr(f)
			}
		}
	}
	if _, exists := fs.byName["help"]; !exists {
		var h bool
		fs.boolVarP(&h, "help", "h", false, "help for "+c.Name())
		helpVal = &h
	}
	if c.parent == nil && c.Version != "" {
		if _, exists := fs.byName["version"]; !exists {
			var v bool
			fs.boolVarP(&v, "version", "v", false, "version for "+c.Name())
			versionVal = &v
		}
	}
	return fs, helpVal, versionVal
}

// UseLine returns the full one-line usage synopsis for c.
func (c *Command) UseLine() string {
	useline := c.Use
	if c.parent != nil {
		useline = c.parent.CommandPath() + " " + c.Use
	}
	if c.Runnable() && !strings.Contains(useline, "[flags]") && (c.LocalFlags().HasAvailableFlags() || c.InheritedFlags().HasAvailableFlags()) {
		useline += " [flags]"
	}
	return useline
}

// SetOut sets the output writer for help, version, completion, and OutOrStdout.
func (c *Command) SetOut(w io.Writer) { c.out = w }

// OutOrStdout returns the configured output writer, inheriting from ancestors or defaulting to os.Stdout.
func (c *Command) OutOrStdout() io.Writer {
	for cur := c; cur != nil; cur = cur.parent {
		if cur.out != nil {
			return cur.out
		}
	}
	return os.Stdout
}

// SetArgs sets the arguments Execute parses instead of os.Args[1:].
func (c *Command) SetArgs(args []string) {
	c.args = args
	c.argsSet = true
}

func (c *Command) formatUsage(ue *UsageError) error {
	root := c
	for root.parent != nil {
		root = root.parent
	}
	if root.FormatUsageError != nil {
		return root.FormatUsageError(ue)
	}
	return ue
}

// Execute parses arguments and dispatches the matched command.
func (c *Command) Execute() error {
	if !c.argsSet {
		c.SetArgs(os.Args[1:])
	}
	c.initDefaults()
	target, rem := c.find(c.args)
	fs, helpVal, versionVal := target.mergedFlags()
	pos, err := fs.parse(rem)
	if err != nil {
		var ue *UsageError
		if errors.As(err, &ue) {
			ue.Command = target
			return c.formatUsage(ue)
		}
		return err
	}
	if helpVal != nil && *helpVal {
		_, err := io.WriteString(target.OutOrStdout(), target.helpText())
		return err
	}
	if versionVal != nil && *versionVal {
		_, err := fmt.Fprintf(target.OutOrStdout(), "%s version %s\n", target.Name(), target.Version)
		return err
	}
	if !target.Runnable() {
		if len(pos) > 0 {
			return c.formatUsage(&UsageError{
				Kind:    UsageUnknownCommand,
				Command: target,
				Token:   pos[0],
				Args:    pos,
				Err:     fmt.Errorf("unknown command %q for %q", pos[0], target.CommandPath()),
			})
		}
		if target.parent != nil && target.HasAvailableSubCommands() {
			return c.formatUsage(&UsageError{
				Kind:    UsageMissingSubcmd,
				Command: target,
				Err:     fmt.Errorf("missing subcommand for %q", target.CommandPath()),
			})
		}
		_, err := io.WriteString(target.OutOrStdout(), target.helpText())
		return err
	}
	if target.Args != nil {
		if err := target.Args(target, pos); err != nil {
			tok := ""
			if len(pos) > 0 {
				tok = pos[0]
			}
			return c.formatUsage(&UsageError{
				Kind:    UsageArgs,
				Command: target,
				Token:   tok,
				Args:    pos,
				Err:     err,
			})
		}
	}
	if len(target.requiredFlags) > 0 {
		var missingQuoted, missingNames []string
		for _, name := range target.requiredFlags {
			if !fs.Changed(name) {
				missingNames = append(missingNames, name)
				missingQuoted = append(missingQuoted, fmt.Sprintf("%q", name))
			}
		}
		if len(missingNames) > 0 {
			slices.Sort(missingNames)
			slices.Sort(missingQuoted)
			return c.formatUsage(&UsageError{
				Kind:    UsageMissingFlag,
				Command: target,
				Missing: missingNames,
				Args:    rem,
				Err:     fmt.Errorf("required flag(s) %s not set", strings.Join(missingQuoted, ", ")),
			})
		}
	}
	for cur := target; cur != nil; cur = cur.parent {
		if cur.PersistentPreRunE != nil {
			if err := cur.PersistentPreRunE(target, pos); err != nil {
				return err
			}
			break
		}
	}
	if target.PreRun != nil {
		target.PreRun(target, pos)
	}
	if target.RunE != nil {
		return target.RunE(target, pos)
	}
	target.Run(target, pos)
	return nil
}

// find traverses subcommands while skipping known flags and their values.
func (c *Command) find(args []string) (*Command, []string) {
	curr := c
	var rem []string
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if tok == "--" {
			rem = append(rem, args[i:]...)
			break
		}
		if len(tok) >= 2 && tok[0] == '-' {
			rem = append(rem, tok)
			if curr.flagTakesNextArg(tok) && i+1 < len(args) {
				i++
				rem = append(rem, args[i])
			}
			continue
		}
		sub := curr.findSubcommand(tok)
		if sub != nil {
			curr = sub
			continue
		}
		rem = append(rem, args[i:]...)
		break
	}
	return curr, rem
}

func (c *Command) findSubcommand(name string) *Command {
	for _, sub := range c.commands {
		if sub.Name() == name {
			return sub
		}
	}
	return nil
}

// flagTakesNextArg reports whether tok is a known flag on c that consumes the following argv element.
func (c *Command) flagTakesNextArg(tok string) bool {
	fs, _, _ := c.mergedFlags()
	if strings.HasPrefix(tok, "--") {
		if strings.Contains(tok[2:], "=") {
			return false
		}
		f, ok := fs.byName[tok[2:]]
		return ok && !f.isBool
	}
	shorts := tok[1:]
	for j := 0; j < len(shorts); j++ {
		f, ok := fs.byChar[shorts[j]]
		if !ok {
			return false
		}
		if !f.isBool {
			return j+1 == len(shorts) // value is the next argv only if nothing follows in tok
		}
		if j+1 < len(shorts) && shorts[j+1] == '=' {
			return false
		}
	}
	return false
}

func (c *Command) helpText() string {
	var b strings.Builder
	desc := strings.TrimRight(c.Long, "\n")
	if desc == "" {
		desc = strings.TrimRight(c.Short, "\n")
	}
	if desc != "" {
		b.WriteString(desc)
		b.WriteString("\n\n")
	}
	b.WriteString("USAGE")
	if c.Runnable() {
		b.WriteString("\n  ")
		b.WriteString(c.UseLine())
	}
	hasSubs := c.HasAvailableSubCommands()
	if hasSubs {
		b.WriteString("\n  ")
		b.WriteString(c.CommandPath())
		b.WriteString(" <command> [flags]")
	}
	if hasSubs {
		cmds := c.Commands()
		pad := 11
		for _, sub := range cmds {
			if (sub.IsAvailableCommand() || sub.isHelpCmd) && len(sub.Name()) > pad {
				pad = len(sub.Name())
			}
		}
		writeEntry := func(sub *Command) {
			b.WriteString("\n  ")
			b.WriteString(sub.Name())
			b.WriteString(strings.Repeat(" ", pad-len(sub.Name())+1))
			b.WriteString(sub.Short)
		}
		if len(c.groups) == 0 {
			b.WriteString("\n\nCOMMANDS")
			for _, sub := range cmds {
				if sub.IsAvailableCommand() {
					writeEntry(sub)
				}
			}
		} else {
			for _, g := range c.groups {
				b.WriteString("\n\n")
				b.WriteString(g.Title)
				for _, sub := range cmds {
					if sub.GroupID == g.ID && (sub.IsAvailableCommand() || sub.isHelpCmd) {
						writeEntry(sub)
					}
				}
			}
		}
	}
	if local := c.LocalFlags(); local.HasAvailableFlags() {
		b.WriteString("\n\nFLAGS\n")
		b.WriteString(strings.TrimRightFunc(local.FlagUsages(), unicode.IsSpace))
	}
	if inh := c.InheritedFlags(); inh.HasAvailableFlags() {
		b.WriteString("\n\nINHERITED FLAGS\n")
		b.WriteString(strings.TrimRightFunc(inh.FlagUsages(), unicode.IsSpace))
	}
	if c.HasExample() {
		b.WriteString("\n\nEXAMPLES\n")
		b.WriteString(c.Example)
	}
	if hasSubs {
		b.WriteString("\n\nLEARN MORE\n  ")
		b.WriteString(c.CommandPath())
		b.WriteString(" <command> --help")
	}
	b.WriteByte('\n')
	return b.String()
}

func (c *Command) newHelpCommand() *Command {
	root := c
	return &Command{
		Use:       "help [command]",
		Short:     "Help about any command",
		Long:      "Help provides help for any command in the application.",
		GroupID:   c.helpGroupID,
		isHelpCmd: true,
		RunE: func(cmd *Command, args []string) error {
			target := root
			for _, name := range args {
				sub := target.findSubcommand(name)
				if sub == nil {
					return root.formatUsage(&UsageError{
						Kind:    UsageUnknownCommand,
						Command: target,
						Token:   name,
						Args:    args,
						Err:     fmt.Errorf("unknown command %q for %q", name, target.CommandPath()),
					})
				}
				target = sub
			}
			_, err := io.WriteString(cmd.OutOrStdout(), target.helpText())
			return err
		},
	}
}

func (c *Command) newCompletionCommand() *Command {
	root := c
	comp := &Command{
		Use:     "completion",
		Short:   "Generate the autocompletion script for the specified shell",
		Long:    "Generate the autocompletion script for " + root.Name() + " for bash, zsh or fish.",
		GroupID: c.completionGroupID,
	}
	addShell := func(shell string, gen func(*Command) string) {
		comp.AddCommand(&Command{
			Use:   shell,
			Short: "Generate the autocompletion script for " + shell,
			Args:  NoArgs,
			RunE: func(cmd *Command, _ []string) error {
				_, err := io.WriteString(cmd.OutOrStdout(), gen(root))
				return err
			},
		})
	}
	addShell("bash", bashCompletion)
	addShell("zsh", zshCompletion)
	addShell("fish", fishCompletion)
	return comp
}

func availableFlagNames(c *Command) []string {
	var names []string
	seen := map[string]bool{}
	collect := func(fs *FlagSet) {
		fs.VisitAll(func(f *Flag) {
			if !f.Hidden && !seen[f.Name] {
				seen[f.Name] = true
				names = append(names, "--"+f.Name)
			}
		})
	}
	collect(c.LocalFlags())
	collect(c.InheritedFlags())
	return names
}

func bashCompletion(root *Command) string {
	tool := root.Name()
	var b strings.Builder
	fmt.Fprintf(&b, "# bash completion for %s\n", tool)
	fmt.Fprintf(&b, "_%s_completions() {\n", tool)
	b.WriteString("  local cur path=\"\" i w\n")
	b.WriteString("  cur=\"${COMP_WORDS[COMP_CWORD]}\"\n")
	b.WriteString("  for ((i=1; i<COMP_CWORD; i++)); do\n")
	b.WriteString("    w=\"${COMP_WORDS[i]}\"\n")
	b.WriteString("    [[ $w == -* ]] && continue\n")
	b.WriteString("    path=\"${path:+$path }$w\"\n")
	b.WriteString("  done\n")
	b.WriteString("  case \"$path\" in\n")
	var walk func(c *Command, path string)
	walk = func(c *Command, path string) {
		var words []string
		for _, sub := range c.Commands() {
			if sub.IsAvailableCommand() {
				words = append(words, sub.Name())
			}
		}
		words = append(words, availableFlagNames(c)...)
		fmt.Fprintf(&b, "    %q) COMPREPLY=( $(compgen -W %q -- \"$cur\") ) ;;\n", path, strings.Join(words, " "))
		for _, sub := range c.Commands() {
			if sub.IsAvailableCommand() {
				next := sub.Name()
				if path != "" {
					next = path + " " + next
				}
				walk(sub, next)
			}
		}
	}
	walk(root, "")
	b.WriteString("  esac\n}\n")
	fmt.Fprintf(&b, "complete -F _%s_completions %s\n", tool, tool)
	return b.String()
}

func zshCompletion(root *Command) string {
	tool := root.Name()
	var b strings.Builder
	fmt.Fprintf(&b, "#compdef %s\n", tool)
	fmt.Fprintf(&b, "_%s() {\n", tool)
	b.WriteString("  local -a commands\n  commands=(\n")
	for _, sub := range root.Commands() {
		if sub.IsAvailableCommand() {
			desc := strings.ReplaceAll(sub.Short, "'", "'\\''")
			fmt.Fprintf(&b, "    '%s:%s'\n", sub.Name(), desc)
		}
	}
	b.WriteString("  )\n  _describe 'command' commands\n}\n")
	fmt.Fprintf(&b, "compdef _%s %s\n", tool, tool)
	return b.String()
}

func fishCompletion(root *Command) string {
	tool := root.Name()
	var b strings.Builder
	fmt.Fprintf(&b, "# fish completion for %s\n", tool)
	for _, sub := range root.Commands() {
		if sub.IsAvailableCommand() {
			desc := strings.ReplaceAll(sub.Short, "'", "\\'")
			fmt.Fprintf(&b, "complete -c %s -n '__fish_use_subcommand' -a '%s' -d '%s'\n", tool, sub.Name(), desc)
		}
	}
	return b.String()
}
