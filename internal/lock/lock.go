package lock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
)

type Lock struct {
	f *os.File
}

var ErrLocked = errors.New("store locked")

func Acquire(storeDir string) (*Lock, error) {
	if err := fsutil.EnsurePrivateDir(storeDir); err != nil {
		return nil, fmt.Errorf("create store dir: %w", err)
	}
	path := filepath.Join(storeDir, "LOCK")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fmt.Errorf("open lock file: %w", err)
	}

	if err := lockFile(f); err != nil {
		_, _ = f.Seek(0, 0)
		b, _ := os.ReadFile(path)
		_ = f.Close()
		if !isLockContention(err) {
			return nil, fmt.Errorf("lock file: %w", err)
		}
		info := strings.TrimSpace(string(b))
		if info != "" {
			return nil, fmt.Errorf("store is locked (another wacli is running?): %w: %w (%s)", ErrLocked, err, info)
		}
		return nil, fmt.Errorf("store is locked (another wacli is running?): %w: %w", ErrLocked, err)
	}

	_ = f.Truncate(0)
	_, _ = f.Seek(0, 0)
	_, _ = fmt.Fprintf(f, "pid=%d\nacquired_at=%s\n", os.Getpid(), time.Now().Format(time.RFC3339Nano))
	_ = f.Sync()

	return &Lock{f: f}, nil
}

func IsLocked(err error) bool {
	return errors.Is(err, ErrLocked)
}

// Probe reports whether another process holds the lock, without taking it
// (taking it, even briefly, would make a wacli starting at that moment fail).
// It reads the PID the holder wrote and checks that process is alive.
func Probe(storeDir string) (bool, string, error) {
	b, err := os.ReadFile(filepath.Join(storeDir, "LOCK"))
	if os.IsNotExist(err) {
		return false, "", nil
	}
	if err != nil {
		return false, "", fmt.Errorf("read lock file: %w", err)
	}
	info := strings.TrimSpace(string(b))
	if held, ok := lockHeld(filepath.Join(storeDir, "LOCK")); ok {
		if !held {
			return false, "", nil // what LOCK says is stale
		}
		return true, info, nil
	}
	var pid int
	for _, line := range strings.Split(info, "\n") {
		if v, ok := strings.CutPrefix(line, "pid="); ok {
			pid, _ = strconv.Atoi(v)
		}
	}
	if pid <= 0 || !processAlive(pid) {
		return false, "", nil
	}
	return true, info, nil
}

func (l *Lock) Release() error {
	if l == nil || l.f == nil {
		return nil
	}
	_ = l.f.Truncate(0) // no stale PID for Probe
	_ = unlockFile(l.f)
	err := l.f.Close()
	l.f = nil
	return err
}

func lockFile(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}

func unlockFile(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}

func isLockContention(err error) bool {
	return errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN)
}

// lockHeld reports whether someone holds the flock on path, from Linux's
// /proc/locks: exact, whatever the holder's program is called, and without
// touching the lock. ok is false where that can't be told.
func lockHeld(path string) (held, ok bool) {
	var st syscall.Stat_t
	if err := syscall.Stat(path, &st); err != nil {
		return false, false
	}
	data, err := os.ReadFile("/proc/locks")
	if err != nil {
		return false, false
	}
	// "1: FLOCK  ADVISORY  WRITE 4073136 00:2b:123456 0 EOF"
	inode := ":" + strconv.FormatUint(st.Ino, 10)
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) >= 6 && f[1] == "FLOCK" && strings.HasSuffix(f[5], inode) {
			return true, true
		}
	}
	return false, true
}

// processAlive reports whether pid is running the same program as this
// process. Where /proc exists it compares executable names, so a PID reused
// by something else after a crash doesn't count.
func processAlive(pid int) bool {
	if cmdline, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid)); err == nil {
		exe, _, _ := strings.Cut(string(cmdline), "\x00")
		return filepath.Base(exe) == filepath.Base(os.Args[0])
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// PIDNamespace names this process's PID namespace ("" where there's none
// to tell). Another one (a sandbox, a container) can't see a sync's lock or
// process, so a doctor there goes by the sync's status instead.
func PIDNamespace() string {
	ns, _ := os.Readlink("/proc/self/ns/pid")
	return ns
}

// Report is what a sync last said of itself in a status file.
type Report struct {
	PIDNamespace string
	Stopped      bool
	UpdatedAt    time.Time
}

// SyncRunning reports whether a sync holds the store: by its lock, or,
// where the lock is out of sight (a sandbox or container), by a status
// written within the last 90 seconds (a sync reports every 30). Only from
// another PID namespace: in the sync's own, the lock tells exactly, and a
// fresh status may be a crash's.
func SyncRunning(storeDir string, seen []Report) bool {
	if running, _, _ := Probe(storeDir); running {
		return true
	}
	for _, r := range seen {
		elsewhere := r.PIDNamespace != "" && r.PIDNamespace != PIDNamespace()
		if elsewhere && !r.Stopped && time.Since(r.UpdatedAt) < 90*time.Second {
			return true
		}
	}
	return false
}
