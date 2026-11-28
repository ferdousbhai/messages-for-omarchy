package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultStoreDir(t *testing.T) {
	t.Run("env var overrides default", func(t *testing.T) {
		t.Setenv(EnvStoreDir, "/custom/store/path")
		got := DefaultStoreDir()
		if got != "/custom/store/path" {
			t.Errorf("DefaultStoreDir() = %q, want %q", got, "/custom/store/path")
		}
	})

	t.Run("falls back to the default when env unset", func(t *testing.T) {
		t.Setenv(EnvStoreDir, "")
		t.Setenv("XDG_STATE_HOME", "")
		got := DefaultStoreDir()
		home, _ := os.UserHomeDir()
		want := defaultStoreDirFor(home, "", pathExists)
		if got != want {
			t.Errorf("DefaultStoreDir() = %q, want %q", got, want)
		}
	})
}

func TestDefaultStoreDirFor(t *testing.T) {
	t.Run("uses XDG_STATE_HOME", func(t *testing.T) {
		got := defaultStoreDirFor("/home/alice", "/state", func(string) bool { return false })
		want := filepath.Join("/state", "wacli")
		if got != want {
			t.Fatalf("defaultStoreDirFor = %q, want %q", got, want)
		}
	})

	t.Run("uses XDG default", func(t *testing.T) {
		got := defaultStoreDirFor("/home/alice", "", func(string) bool { return false })
		want := filepath.Join("/home/alice", ".local", "state", "wacli")
		if got != want {
			t.Fatalf("defaultStoreDirFor = %q, want %q", got, want)
		}
	})

	t.Run("ignores relative XDG_STATE_HOME", func(t *testing.T) {
		got := defaultStoreDirFor("/home/alice", "state", func(string) bool { return false })
		want := filepath.Join("/home/alice", ".local", "state", "wacli")
		if got != want {
			t.Fatalf("defaultStoreDirFor = %q, want %q", got, want)
		}
	})

	t.Run("keeps existing legacy store", func(t *testing.T) {
		got := defaultStoreDirFor("/home/alice", "", func(path string) bool {
			return path == filepath.Join("/home/alice", ".wacli")
		})
		want := filepath.Join("/home/alice", ".wacli")
		if got != want {
			t.Fatalf("defaultStoreDirFor = %q, want %q", got, want)
		}
	})

	t.Run("uses XDG when both stores exist", func(t *testing.T) {
		got := defaultStoreDirFor("/home/alice", "", func(string) bool { return true })
		want := filepath.Join("/home/alice", ".local", "state", "wacli")
		if got != want {
			t.Fatalf("defaultStoreDirFor = %q, want %q", got, want)
		}
	})
}

func TestStateDirAndSettingsDir(t *testing.T) {
	t.Setenv("HOME", "/home/alex")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("TOOL_STORE_DIR", "")
	if got := StateDir("TOOL_STORE_DIR", "tgcli"); got != "/home/alex/.local/state/tgcli" {
		t.Errorf("default state dir %q", got)
	}
	if got := Dir(); got != "/home/alex/.config/messages-for-omarchy" {
		t.Errorf("default settings dir %q", got)
	}
	t.Setenv("XDG_STATE_HOME", "/state")
	t.Setenv("XDG_CONFIG_HOME", "/config")
	if got := StateDir("TOOL_STORE_DIR", "tgcli"); got != "/state/tgcli" {
		t.Errorf("XDG state dir %q", got)
	}
	if got := Dir(); got != "/config/messages-for-omarchy" {
		t.Errorf("XDG settings dir %q", got)
	}
	t.Setenv("TOOL_STORE_DIR", "/elsewhere")
	if got := StateDir("TOOL_STORE_DIR", "tgcli"); got != "/elsewhere" {
		t.Errorf("state dir from the environment %q", got)
	}
}
