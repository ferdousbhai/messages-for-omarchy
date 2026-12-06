package lock

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestLockBlocksOtherProcess(t *testing.T) {
	if os.Getenv("WACLI_LOCK_HELPER") == "1" {
		dir := os.Getenv("WACLI_LOCK_DIR")
		lk, err := Acquire(dir)
		if err == nil {
			_ = lk.Release()
			_, _ = os.Stdout.WriteString("UNEXPECTED_OK\n")
			os.Exit(2)
		}
		if !IsLocked(err) {
			_, _ = fmt.Fprintf(os.Stdout, "UNEXPECTED_NOT_LOCKED:%v\n", err)
			os.Exit(4)
		}
		_, _ = os.Stdout.WriteString("EXPECTED_LOCKED\n")
		return
	}

	dir := t.TempDir()

	lk, err := Acquire(dir)
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	defer lk.Release()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=TestLockBlocksOtherProcess")
	cmd.Env = append(os.Environ(),
		"WACLI_LOCK_HELPER=1",
		"WACLI_LOCK_DIR="+dir,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("helper failed: %v output=%s", err, strings.TrimSpace(string(out)))
	}
	got := string(out)
	if strings.Contains(got, "UNEXPECTED_OK") || strings.Contains(got, "UNEXPECTED_ERR:") {
		t.Fatalf("unexpected helper output: %q", strings.TrimSpace(got))
	}
	if strings.Contains(got, "UNEXPECTED_NOT_LOCKED:") {
		t.Fatalf("helper error did not wrap ErrLocked: %q", strings.TrimSpace(got))
	}
	if !strings.Contains(got, "EXPECTED_LOCKED") {
		t.Fatalf("expected helper to report locked; output=%q", strings.TrimSpace(got))
	}
}

// Whether the lock is held is told without taking it, and not by what a
// holder that is gone left in the file.
func TestHeldIsTheLockNotWhatTheFileSays(t *testing.T) {
	dir := t.TempDir()
	if held(dir) {
		t.Fatal("no lock file, and held")
	}
	lk, err := Acquire(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !held(dir) {
		t.Fatal("a live holder is not seen")
	}
	if err := lk.Release(); err != nil {
		t.Fatal(err)
	}
	if held(dir) {
		t.Fatal("held after its release")
	}
	// A PID a holder that is gone left, in a file that cannot be written.
	path := filepath.Join(dir, "LOCK")
	if err := os.WriteFile(path, []byte("pid=1\n"), 0o400); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
	if held(dir) {
		t.Fatal("held by what a stale file says")
	}
}

func TestIsLockContention(t *testing.T) {
	if !isLockContention(syscall.EWOULDBLOCK) {
		t.Fatalf("EWOULDBLOCK should be lock contention")
	}
	if !isLockContention(syscall.EAGAIN) {
		t.Fatalf("EAGAIN should be lock contention")
	}
	if isLockContention(syscall.EINTR) {
		t.Fatalf("EINTR should not be lock contention")
	}
}
