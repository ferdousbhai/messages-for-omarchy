// Package skill installs the agent skill a tool ships with: once, in the
// shared agent location Codex reads, and linked for Claude Code. Only skill
// directories carrying the tool's marker are touched, so a hand-written
// skill is never overwritten.
package skill

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
)

// Skill is a tool's embedded skill.
type Skill struct {
	Tool       string            // the command's name ("wacli"): the skill's folder, its marker and the messages use it
	Content    []byte            // SKILL.md
	References map[string][]byte // optional on-demand files written under references/<name>
	Revision   int               // an installed skill is refreshed only by a higher one
}

// Paths is a skill and where it is installed.
type Paths struct {
	Skill
	Dir    string // ~/.agents/skills/<tool>
	Claude string // ~/.claude/skills/<tool>
}

// Default is the skill in the user's home.
func (s Skill) Default() (Paths, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Paths{}, err
	}
	return Paths{
		Skill:  s,
		Dir:    filepath.Join(home, ".agents", "skills", s.Tool),
		Claude: filepath.Join(home, ".claude", "skills", s.Tool),
	}, nil
}

func (s Skill) marker() string      { return ".managed-by-" + s.Tool }
func (s Skill) optInMarker() string { return ".opted-in-by-" + s.Tool }

// State is how an installed skill stands.
type State int

const (
	Missing State = iota
	Current
	Outdated
	Newer
	Unmanaged
)

// Label says a state in words.
func (s Skill) Label(st State) string {
	switch st {
	case Current:
		return "installed"
	case Outdated:
		return "outdated"
	case Newer:
		return "installed by a newer " + s.Tool
	case Unmanaged:
		return "not managed by " + s.Tool
	}
	return "not installed"
}

func (p Paths) State() State {
	info, err := os.Lstat(p.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return Missing
	}
	if err != nil || !info.IsDir() {
		return Unmanaged
	}
	markerPath := filepath.Join(p.Dir, p.marker())
	minfo, err := os.Lstat(markerPath)
	if err != nil || !minfo.Mode().IsRegular() {
		if errors.Is(err, os.ErrNotExist) && p.onlyTempFiles() {
			return Missing // a first install that crashed before claiming
		}
		return Unmanaged
	}
	marker, err := os.ReadFile(markerPath)
	if err != nil {
		return Unmanaged
	}
	var rev int
	if _, err := fmt.Sscanf(string(marker), "revision %d", &rev); err != nil {
		return Outdated // a marker from before revisions
	}
	switch {
	case rev < p.Revision:
		return Outdated
	case rev > p.Revision:
		return Newer
	}
	return Current
}

// optedIn reports whether p.Dir is a real directory carrying a regular opt-in
// marker written by an explicit `<tool> skill install`. Pre-0.35.1 installers
// created `.managed-by-<tool>` automatically, so passive upgrade refreshes
// require this separate consent marker.
func (p Paths) optedIn() bool {
	dinfo, err := os.Lstat(p.Dir)
	if err != nil || !dinfo.IsDir() {
		return false
	}
	oinfo, err := os.Lstat(filepath.Join(p.Dir, p.optInMarker()))
	return err == nil && oinfo.Mode().IsRegular()
}

// Install writes the skill and links it for Claude Code. force adopts a
// skill the tool didn't install, keeping the old one aside.
func (p Paths) Install(force bool) ([]string, error) {
	var done []string
	if p.State() == Unmanaged {
		if !force {
			return nil, fmt.Errorf("%s exists and wasn't installed by %s; pass --force to replace it (the old one is kept as a backup)", p.Dir, p.Tool)
		}
		// Outside the skills folder, or agents would load it as a second skill.
		backup := filepath.Join(filepath.Dir(filepath.Dir(p.Dir)), fmt.Sprintf("%s-skill.bak-%d", p.Tool, time.Now().Unix()))
		if err := os.Rename(p.Dir, backup); err != nil {
			return nil, err
		}
		done = append(done, "kept the previous skill as "+backup)
	}
	if err := p.writeFiles(); err != nil {
		return nil, err
	}
	done = append(done, "installed "+p.Dir+" (Codex and other agents reading ~/.agents/skills)")
	if msg := p.linkClaude(); msg != "" {
		done = append(done, msg)
	}
	return done, nil
}

// writeFiles writes the skill, its opt-in consent marker, and then its marker's
// revision, so a crash at any point reads as outdated and the next run finishes
// the job.
func (p Paths) writeFiles() error {
	if info, err := os.Lstat(p.Dir); err == nil {
		if !info.IsDir() {
			return fmt.Errorf("%s exists and is not a directory", p.Dir)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(p.Dir, 0o755); err != nil {
		return err
	}
	p.removeTempFiles()
	write := func(name string, data []byte) error {
		full := filepath.Join(p.Dir, name)
		if info, err := os.Lstat(full); err == nil && !info.Mode().IsRegular() {
			return fmt.Errorf("%s exists and is not a regular file", full)
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return fsutil.WriteFile(full, "", 0o644, data)
	}
	// On a first install, claim the folder before anything else: a crash
	// then leaves an "outdated" skill the next run finishes, not one that
	// looks hand-written and needs --force.
	if _, err := os.Lstat(filepath.Join(p.Dir, p.marker())); errors.Is(err, os.ErrNotExist) {
		if err := write(p.marker(), []byte("revision 0\n")); err != nil {
			return err
		}
	}
	if err := write("SKILL.md", p.Content); err != nil {
		return err
	}
	if len(p.References) > 0 {
		refsDir := filepath.Join(p.Dir, "references")
		if info, err := os.Lstat(refsDir); err == nil && !info.IsDir() {
			return fmt.Errorf("%s exists and is not a directory", refsDir)
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := os.MkdirAll(refsDir, 0o755); err != nil {
			return err
		}
		for name, data := range p.References {
			if err := write(filepath.Join("references", name), data); err != nil {
				return err
			}
		}
	}
	optIn := fmt.Sprintf("Explicit opt-in recorded by `%s skill install`. Upgrades may refresh SKILL.md.\n", p.Tool)
	if err := write(p.optInMarker(), []byte(optIn)); err != nil {
		return err
	}
	return write(p.marker(), []byte(fmt.Sprintf("revision %d\n", p.Revision)))
}

// onlyTempFiles reports whether the skill folder holds nothing but files a
// crashed write of the tool's left behind.
func (p Paths) onlyTempFiles() bool {
	entries, err := os.ReadDir(p.Dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		ok := false
		for _, pat := range p.tempPatterns() {
			if m, _ := filepath.Match(pat, e.Name()); m {
				ok = true
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

func (p Paths) tempPatterns() []string {
	return []string{".SKILL.md.*", "." + p.marker() + ".*", "." + p.optInMarker() + ".*"}
}

// removeTempFiles removes what a crash mid-write left in the skill folder
// (WriteAtomic's ".<name>.*" temp files there).
func (p Paths) removeTempFiles() {
	for _, pat := range p.tempPatterns() {
		matches, _ := filepath.Glob(filepath.Join(p.Dir, pat))
		for _, m := range matches {
			os.Remove(m)
		}
	}
	if len(p.References) > 0 {
		refsDir := filepath.Join(p.Dir, "references")
		for name := range p.References {
			matches, _ := filepath.Glob(filepath.Join(refsDir, "."+name+".*"))
			for _, m := range matches {
				os.Remove(m)
			}
		}
	}
}

// linkClaude links the skill into Claude Code's skills when Claude Code is
// set up and nothing else is there.
func (p Paths) linkClaude() string {
	if info, err := os.Lstat(filepath.Dir(filepath.Dir(p.Claude))); err != nil || !info.IsDir() {
		return "" // no ~/.claude: Claude Code isn't set up
	}
	if target, err := os.Readlink(p.Claude); err == nil {
		if resolve(p.Claude, target) == p.Dir {
			return "linked for Claude Code: " + p.Claude
		}
		return "left " + p.Claude + " alone (it points elsewhere)"
	}
	if _, err := os.Lstat(p.Claude); err == nil {
		return "left " + p.Claude + " alone (not a link " + p.Tool + " made)"
	}
	if err := os.MkdirAll(filepath.Dir(p.Claude), 0o755); err != nil {
		return "couldn't link for Claude Code: " + err.Error()
	}
	rel, err := filepath.Rel(filepath.Dir(p.Claude), p.Dir)
	if err != nil {
		rel = p.Dir
	}
	if err := os.Symlink(rel, p.Claude); err != nil {
		return "couldn't link for Claude Code: " + err.Error()
	}
	return "linked for Claude Code: " + p.Claude
}

func (p Paths) Remove() ([]string, error) {
	switch p.State() {
	case Missing:
		return []string{"no skill installed"}, nil
	case Unmanaged:
		return nil, fmt.Errorf("%s wasn't installed by %s; remove it yourself", p.Dir, p.Tool)
	}
	var done []string
	if target, err := os.Readlink(p.Claude); err == nil && resolve(p.Claude, target) == p.Dir {
		if err := os.Remove(p.Claude); err != nil {
			return nil, err
		}
		done = append(done, "removed "+p.Claude)
	}
	p.removeTempFiles()
	if len(p.References) > 0 {
		refsDir := filepath.Join(p.Dir, "references")
		for name := range p.References {
			if err := os.Remove(filepath.Join(refsDir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
		}
		_ = os.Remove(refsDir)
	}
	for _, f := range []string{"SKILL.md", p.marker(), p.optInMarker()} {
		if err := os.Remove(filepath.Join(p.Dir, f)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	if err := os.Remove(p.Dir); err != nil {
		return nil, fmt.Errorf("left %s: it has files %s didn't put there", p.Dir, p.Tool)
	}
	return append(done, "removed "+p.Dir), nil
}

// Refresh updates an explicitly opted-in, managed skill to the one in this
// build, the first time a new build runs. Failures are silent: it's a
// courtesy, and the tool's doctor reports the state.
func (s Skill) Refresh() {
	p, err := s.Default()
	if err != nil || p.State() != Outdated || !p.optedIn() {
		return
	}
	// Files only: a Claude Code link the user removed stays removed.
	_ = p.writeFiles()
}

func resolve(link, target string) string {
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(link), target)
	}
	return filepath.Clean(target)
}

// Command is the tool's `skill install|remove|show`.
func (s Skill) Command() *subcmd.Command {
	cmd := &subcmd.Command{
		Use:   "skill",
		Short: "Install the agent skill that teaches coding agents to use " + s.Tool,
		Long: `The skill tells coding agents (Claude Code, Codex, …) where the chat folders
are, how to read them, and how to send safely. It is installed in
~/.agents/skills/` + s.Tool + ` and linked into ~/.claude/skills when Claude Code is set
up; an explicitly installed skill updates itself when ` + s.Tool + ` is updated.`,
		Example:     "  " + s.Tool + " skill install\n  " + s.Tool + " skill show",
		Annotations: map[string]string{out.PlainOutput: "true"},
	}
	var force bool
	install := &subcmd.Command{
		Use:     "install",
		Short:   "Install or update the skill",
		Example: "  " + s.Tool + " skill install\n  " + s.Tool + " skill install --force",
		Args:    subcmd.NoArgs,
		RunE: func(cmd *subcmd.Command, _ []string) error {
			p, err := s.Default()
			if err != nil {
				return err
			}
			done, err := p.Install(force)
			for _, d := range done {
				fmt.Fprintln(cmd.OutOrStdout(), d)
			}
			return err
		},
	}
	install.Flags().BoolVar(&force, "force", false, "replace a skill "+s.Tool+" didn't install (kept as a backup)")
	remove := &subcmd.Command{
		Use:     "remove",
		Short:   "Remove the skill " + s.Tool + " installed",
		Example: "  " + s.Tool + " skill remove",
		Args:    subcmd.NoArgs,
		RunE: func(cmd *subcmd.Command, _ []string) error {
			p, err := s.Default()
			if err != nil {
				return err
			}
			done, err := p.Remove()
			for _, d := range done {
				fmt.Fprintln(cmd.OutOrStdout(), d)
			}
			return err
		},
	}
	show := &subcmd.Command{
		Use:     "show",
		Short:   "Print the skill",
		Example: "  " + s.Tool + " skill show\n  " + s.Tool + " skill show > SKILL.md",
		Args:    subcmd.NoArgs,
		Run: func(cmd *subcmd.Command, _ []string) {
			cmd.OutOrStdout().Write(s.Content)
		},
	}
	cmd.AddCommand(install, remove, show)
	return cmd
}
