package skill

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var testSkill = Skill{Tool: "wacli", Content: []byte("---\nname: wacli\n---\n"), Revision: 10}

func testSkillPaths(t *testing.T) (Paths, string) {
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, ".claude"), 0o755) // Claude Code is set up
	return Paths{
		Skill:  testSkill,
		Dir:    filepath.Join(home, ".agents", "skills", "wacli"),
		Claude: filepath.Join(home, ".claude", "skills", "wacli"),
	}, home
}

func TestSkillInstallLinksAndRemoves(t *testing.T) {
	p, _ := testSkillPaths(t)
	if _, err := p.Install(false); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(p.Claude, "SKILL.md")); string(got) != string(testSkill.Content) {
		t.Fatal("Claude Code link doesn't reach the skill")
	}
	if p.State() != Current {
		t.Errorf("state %v", p.State())
	}
	if _, err := p.Remove(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(p.Claude); !os.IsNotExist(err) {
		t.Error("link left behind")
	}
	if p.State() != Missing {
		t.Errorf("state %v", p.State())
	}
}

func TestSkillNeverOverwritesAHandWrittenOne(t *testing.T) {
	p, _ := testSkillPaths(t)
	os.MkdirAll(p.Dir, 0o755)
	os.WriteFile(filepath.Join(p.Dir, "SKILL.md"), []byte("mine"), 0o644)
	if _, err := p.Install(false); err == nil {
		t.Fatal("overwrote an unmanaged skill")
	}
	if _, err := p.Remove(); err == nil {
		t.Fatal("removed an unmanaged skill")
	}
	done, err := p.Install(true)
	if err != nil {
		t.Fatal(err)
	}
	backups, _ := filepath.Glob(filepath.Join(filepath.Dir(filepath.Dir(p.Dir)), "wacli-skill.bak-*"))
	if siblings, _ := filepath.Glob(p.Dir + "*"); len(siblings) != 1 {
		t.Errorf("something next to the skill: %v", siblings)
	}
	if len(backups) != 1 || !strings.Contains(strings.Join(done, "\n"), "kept the previous skill") {
		t.Errorf("backup %v, done %v", backups, done)
	}
	if mine, _ := os.ReadFile(filepath.Join(backups[0], "SKILL.md")); string(mine) != "mine" {
		t.Error("backup lost the user's skill")
	}
}

func TestOutdatedSkillIsRefreshed(t *testing.T) {
	p, _ := testSkillPaths(t)
	p.Install(false)
	os.WriteFile(filepath.Join(p.Dir, testSkill.marker()), []byte("revision 0\n"), 0o644)
	if p.State() != Outdated {
		t.Fatalf("state %v", p.State())
	}
	p.Install(false)
	if p.State() != Current {
		t.Errorf("state %v", p.State())
	}
}

func TestClaudeLinkLeftAloneWhenItPointsElsewhere(t *testing.T) {
	p, home := testSkillPaths(t)
	other := filepath.Join(home, "other")
	os.MkdirAll(other, 0o755)
	os.MkdirAll(filepath.Dir(p.Claude), 0o755)
	os.Symlink(other, p.Claude)
	p.Install(false)
	if target, _ := os.Readlink(p.Claude); target != other {
		t.Errorf("link now %s", target)
	}
}

func TestOlderWacliDoesNotDowngradeTheSkill(t *testing.T) {
	p, _ := testSkillPaths(t)
	p.Install(false)
	os.WriteFile(filepath.Join(p.Dir, testSkill.marker()), []byte(fmt.Sprintf("revision %d\n", testSkill.Revision+1)), 0o644)
	if p.State() != Newer {
		t.Fatalf("state %v", p.State())
	}
}

func TestSkillInstallClearsCrashLeftovers(t *testing.T) {
	p, _ := testSkillPaths(t)
	p.Install(false)
	os.WriteFile(filepath.Join(p.Dir, ".SKILL.md.123"), []byte("partial"), 0o644)
	p.Install(false)
	if m, _ := filepath.Glob(filepath.Join(p.Dir, ".SKILL.md.*")); len(m) != 0 {
		t.Errorf("leftovers %v", m)
	}
	if _, err := p.Remove(); err != nil {
		t.Errorf("remove: %v", err)
	}
}

func TestCrashDuringFirstInstallIsFinishedLater(t *testing.T) {
	p, _ := testSkillPaths(t)
	os.MkdirAll(p.Dir, 0o755)
	os.WriteFile(filepath.Join(p.Dir, testSkill.marker()), []byte("revision 0\n"), 0o644) // crashed right after claiming
	if p.State() != Outdated {
		t.Fatalf("state %v", p.State())
	}
	if _, err := p.Install(false); err != nil || p.State() != Current {
		t.Errorf("state %v err %v", p.State(), err)
	}
}

func TestCrashBeforeClaimingReadsAsMissing(t *testing.T) {
	p, _ := testSkillPaths(t)
	os.MkdirAll(p.Dir, 0o755)
	os.WriteFile(filepath.Join(p.Dir, "."+testSkill.marker()+".123"), nil, 0o644)
	if p.State() != Missing {
		t.Fatalf("state %v", p.State())
	}
	if _, err := p.Install(false); err != nil || p.State() != Current {
		t.Errorf("state %v err %v", p.State(), err)
	}
}

func TestRefreshRequiresExplicitOptIn(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	p, err := testSkill.Default()
	if err != nil {
		t.Fatal(err)
	}
	// Pre-0.35.1 copy: has `.managed-by-wacli` at an older revision, but no `.opted-in-by-wacli`.
	os.MkdirAll(p.Dir, 0o755)
	os.WriteFile(filepath.Join(p.Dir, "SKILL.md"), []byte("legacy pre-0.35.1"), 0o644)
	os.WriteFile(filepath.Join(p.Dir, testSkill.marker()), []byte("revision 1\n"), 0o644)

	testSkill.Refresh()
	if got, _ := os.ReadFile(filepath.Join(p.Dir, "SKILL.md")); string(got) != "legacy pre-0.35.1" {
		t.Fatalf("Refresh silently rewrote unconsented legacy skill: %q", string(got))
	}
	if p.State() != Outdated {
		t.Fatalf("state %v", p.State())
	}

	// Explicit Install records opt-in; future Refresh updates it.
	if _, err := p.Install(false); err != nil {
		t.Fatal(err)
	}
	if !p.optedIn() {
		t.Fatal("Install did not record opt-in")
	}
	os.WriteFile(filepath.Join(p.Dir, "SKILL.md"), []byte("stale opted-in"), 0o644)
	os.WriteFile(filepath.Join(p.Dir, testSkill.marker()), []byte("revision 1\n"), 0o644)

	testSkill.Refresh()
	if got, _ := os.ReadFile(filepath.Join(p.Dir, "SKILL.md")); string(got) != string(testSkill.Content) {
		t.Fatalf("Refresh did not update opted-in skill: %q", string(got))
	}
	if p.State() != Current {
		t.Fatalf("state %v", p.State())
	}
}

func TestSkillRejectsSymlinkDirectoryAndFiles(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	target := filepath.Join(home, "outside")
	os.MkdirAll(target, 0o755)
	os.WriteFile(filepath.Join(target, "SKILL.md"), []byte("outside"), 0o644)
	os.WriteFile(filepath.Join(target, testSkill.marker()), []byte("revision 1\n"), 0o644)
	os.WriteFile(filepath.Join(target, testSkill.optInMarker()), []byte("opt-in\n"), 0o644)

	p, err := testSkill.Default()
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Dir(p.Dir), 0o755)
	os.Symlink(target, p.Dir)

	if p.State() != Unmanaged {
		t.Fatalf("symlink dir state = %v, want Unmanaged", p.State())
	}
	if p.optedIn() {
		t.Fatal("symlink dir reported optedIn")
	}
	testSkill.Refresh()
	if got, _ := os.ReadFile(filepath.Join(target, "SKILL.md")); string(got) != "outside" {
		t.Fatalf("Refresh followed symlink dir: %q", string(got))
	}
	if _, err := p.Install(false); err == nil {
		t.Fatal("Install followed symlink dir")
	}
	if _, err := p.Remove(); err == nil {
		t.Fatal("Remove followed symlink dir")
	}
}

func TestSkillReferencesInstallRefreshAndRemove(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	os.MkdirAll(filepath.Join(home, ".claude"), 0o755)
	s1 := Skill{
		Tool:       "wacli",
		Content:    []byte("# v1\n"),
		References: map[string][]byte{"guide.md": []byte("# guide v1\n")},
		Revision:   1,
	}
	p1, err := s1.Default()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p1.Install(false); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(p1.Dir, "references", "guide.md")); string(got) != "# guide v1\n" {
		t.Fatalf("installed reference = %q", string(got))
	}

	// Higher revision refreshes both SKILL.md and references/*.md.
	s2 := Skill{
		Tool:       "wacli",
		Content:    []byte("# v2\n"),
		References: map[string][]byte{"guide.md": []byte("# guide v2\n")},
		Revision:   2,
	}
	s2.Refresh()
	if got, _ := os.ReadFile(filepath.Join(p1.Dir, "references", "guide.md")); string(got) != "# guide v2\n" {
		t.Fatalf("refreshed reference = %q", string(got))
	}

	// Remove cleans up references/ and skill dir completely.
	p2, err := s2.Default()
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(p2.Dir, "references", ".guide.md.999"), []byte("partial"), 0o644)
	if _, err := p2.Remove(); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := os.Lstat(p2.Dir); !os.IsNotExist(err) {
		t.Fatalf("skill dir left behind after remove: %v", err)
	}
}
