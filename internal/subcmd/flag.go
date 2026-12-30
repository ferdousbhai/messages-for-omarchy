// Package subcmd provides a minimal, self-contained POSIX/GNU flag parser and
// subcommand dispatcher built exclusively on the Go standard library.
package subcmd

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Flag is one command-line flag.
type Flag struct {
	Name      string
	Shorthand string
	Usage     string
	DefValue  string
	Hidden    bool
	Changed   bool

	isBool   bool
	typeName string
	set      func(string) error
}

func (f *Flag) isZeroDefault() bool {
	switch f.DefValue {
	case "", "false", "0", "0s":
		return true
	}
	return false
}

// FlagSet holds a set of flags defined on a command.
type FlagSet struct {
	flags  []*Flag
	byName map[string]*Flag
	byChar map[byte]*Flag
	lookup func(name string) *Flag // optional fallback to persistent/inherited flags
}

func newFlagSet() *FlagSet {
	return &FlagSet{
		byName: map[string]*Flag{},
		byChar: map[byte]*Flag{},
	}
}

func (fs *FlagSet) add(f *Flag) {
	if prev, ok := fs.byName[f.Name]; ok {
		*prev = *f
	} else {
		fs.flags = append(fs.flags, f)
		fs.byName[f.Name] = f
	}
	if len(f.Shorthand) == 1 {
		fs.byChar[f.Shorthand[0]] = fs.byName[f.Name]
	}
}

// StringVar defines a string flag bound to p.
func (fs *FlagSet) StringVar(p *string, name, value, usage string) {
	*p = value
	fs.add(&Flag{
		Name:     name,
		Usage:    usage,
		DefValue: value,
		typeName: "string",
		set: func(v string) error {
			*p = v
			return nil
		},
	})
}

// BoolVar defines a bool flag bound to p.
func (fs *FlagSet) BoolVar(p *bool, name string, value bool, usage string) {
	fs.boolVarP(p, name, "", value, usage)
}

func (fs *FlagSet) boolVarP(p *bool, name, shorthand string, value bool, usage string) {
	*p = value
	fs.add(&Flag{
		Name:      name,
		Shorthand: shorthand,
		Usage:     usage,
		DefValue:  strconv.FormatBool(value),
		isBool:    true,
		set: func(v string) error {
			b, err := strconv.ParseBool(v)
			if err != nil {
				return err
			}
			*p = b
			return nil
		},
	})
}

// IntVar defines an int flag bound to p.
func (fs *FlagSet) IntVar(p *int, name string, value int, usage string) {
	*p = value
	fs.add(&Flag{
		Name:     name,
		Usage:    usage,
		DefValue: strconv.Itoa(value),
		typeName: "int",
		set: func(v string) error {
			n, err := strconv.ParseInt(v, 0, strconv.IntSize)
			if err != nil {
				return err
			}
			*p = int(n)
			return nil
		},
	})
}

// Int64Var defines an int64 flag bound to p.
func (fs *FlagSet) Int64Var(p *int64, name string, value int64, usage string) {
	*p = value
	fs.add(&Flag{
		Name:     name,
		Usage:    usage,
		DefValue: strconv.FormatInt(value, 10),
		typeName: "int",
		set: func(v string) error {
			n, err := strconv.ParseInt(v, 0, 64)
			if err != nil {
				return err
			}
			*p = n
			return nil
		},
	})
}

// DurationVar defines a time.Duration flag bound to p.
func (fs *FlagSet) DurationVar(p *time.Duration, name string, value time.Duration, usage string) {
	*p = value
	fs.add(&Flag{
		Name:     name,
		Usage:    usage,
		DefValue: value.String(),
		typeName: "duration",
		set: func(v string) error {
			d, err := time.ParseDuration(v)
			if err != nil {
				return err
			}
			*p = d
			return nil
		},
	})
}

func (fs *FlagSet) findName(name string) *Flag {
	if f, ok := fs.byName[name]; ok {
		return f
	}
	if fs.lookup != nil {
		return fs.lookup(name)
	}
	return nil
}

// Changed reports whether flag name was explicitly passed on the command line.
func (fs *FlagSet) Changed(name string) bool {
	f := fs.findName(name)
	return f != nil && f.Changed
}

// MarkHidden hides flag name from help and catalogues while still accepting it.
func (fs *FlagSet) MarkHidden(name string) error {
	f, ok := fs.byName[name]
	if !ok {
		return fmt.Errorf("flag %q does not exist", name)
	}
	f.Hidden = true
	return nil
}

func (fs *FlagSet) sorted() []*Flag {
	out := slices.Clone(fs.flags)
	slices.SortFunc(out, func(a, b *Flag) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// VisitAll visits every flag in fs in alphabetical order by name.
func (fs *FlagSet) VisitAll(fn func(*Flag)) {
	for _, f := range fs.sorted() {
		fn(f)
	}
}

// HasAvailableFlags reports whether fs has at least one non-hidden flag.
func (fs *FlagSet) HasAvailableFlags() bool {
	for _, f := range fs.flags {
		if !f.Hidden {
			return true
		}
	}
	return false
}

// FlagUsages formats all non-hidden flags for help output.
func (fs *FlagSet) FlagUsages() string {
	type line struct {
		left, right string
	}
	var lines []line
	maxLeft := 0
	for _, f := range fs.sorted() {
		if f.Hidden {
			continue
		}
		var left string
		if f.Shorthand != "" {
			left = "  -" + f.Shorthand + ", --" + f.Name
		} else {
			left = "      --" + f.Name
		}
		if f.typeName != "" {
			left += " " + f.typeName
		}
		right := f.Usage
		if !f.isZeroDefault() {
			if f.typeName == "string" {
				right += fmt.Sprintf(" (default %q)", f.DefValue)
			} else {
				right += fmt.Sprintf(" (default %s)", f.DefValue)
			}
		}
		if len(left) > maxLeft {
			maxLeft = len(left)
		}
		lines = append(lines, line{left, right})
	}
	var b strings.Builder
	for _, l := range lines {
		b.WriteString(l.left)
		b.WriteString(strings.Repeat(" ", maxLeft-len(l.left)+3))
		b.WriteString(l.right)
		b.WriteByte('\n')
	}
	return b.String()
}

// parse parses POSIX/GNU flags (including interspersed positional arguments and
// `--` termination) against fs, returning the positional arguments.
func (fs *FlagSet) parse(args []string) ([]string, error) {
	var pos []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if len(arg) < 2 || arg[0] != '-' {
			pos = append(pos, arg)
			continue
		}
		if arg[1] == '-' {
			name, val, hasVal := strings.Cut(arg[2:], "=")
			f, ok := fs.byName[name]
			if !ok {
				return nil, &UsageError{
					Kind:  UsageUnknownFlag,
					Token: "--" + name,
					Args:  args,
					Pos:   pos,
					Err:   fmt.Errorf("unknown flag: --%s", name),
				}
			}
			if !hasVal {
				if f.isBool {
					val = "true"
				} else {
					if i+1 >= len(args) {
						return nil, &UsageError{
							Kind:  UsageFlagValue,
							Token: "--" + name,
							Args:  args,
							Err:   fmt.Errorf("flag needs an argument: --%s", name),
						}
					}
					i++
					val = args[i]
				}
			}
			if err := f.set(val); err != nil {
				return nil, &UsageError{
					Kind:  UsageFlagValue,
					Token: "--" + name,
					Args:  args,
					Err:   fmt.Errorf("invalid argument %q for \"--%s\" flag: %w", val, name, err),
				}
			}
			f.Changed = true
			continue
		}
		// Short flags: -h, -v, -f val, -f=val, -fval, or clustered bools.
		shorts := arg[1:]
		for j := 0; j < len(shorts); j++ {
			ch := shorts[j]
			f, ok := fs.byChar[ch]
			if !ok {
				return nil, &UsageError{
					Kind:  UsageUnknownFlag,
					Token: "-" + string(ch),
					Args:  args,
					Pos:   pos,
					Err:   fmt.Errorf("unknown flag: -%c", ch),
				}
			}
			var val string
			rest := shorts[j+1:]
			if f.isBool {
				if strings.HasPrefix(rest, "=") {
					val = rest[1:]
					j = len(shorts) // consumed rest
				} else {
					val = "true"
				}
			} else {
				switch {
				case strings.HasPrefix(rest, "="):
					val = rest[1:]
				case len(rest) > 0:
					val = rest
				case i+1 < len(args):
					i++
					val = args[i]
				default:
					return nil, &UsageError{
						Kind:  UsageFlagValue,
						Token: "-" + string(ch),
						Args:  args,
						Err:   fmt.Errorf("flag needs an argument: -%c", ch),
					}
				}
				j = len(shorts) // consumed rest
			}
			if err := f.set(val); err != nil {
				return nil, &UsageError{
					Kind:  UsageFlagValue,
					Token: "-" + string(ch),
					Args:  args,
					Err:   fmt.Errorf("invalid argument %q for \"-%c\" flag: %w", val, ch, err),
				}
			}
			f.Changed = true
		}
	}
	return pos, nil
}
