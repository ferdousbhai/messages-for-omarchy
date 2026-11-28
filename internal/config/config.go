// Package config resolves where wacli keeps the WhatsApp session.
package config

import (
	"os"
	"path/filepath"
)

// EnvStoreDir overrides the default store directory.
const EnvStoreDir = "WACLI_STORE_DIR"

// DefaultStoreDir returns the store directory to use when --store is not
// supplied: WACLI_STORE_DIR, else the XDG state directory (or a legacy
// ~/.wacli that already exists).
func DefaultStoreDir() string {
	if dir := os.Getenv(EnvStoreDir); dir != "" {
		return dir
	}
	xdgStateHome := os.Getenv("XDG_STATE_HOME")
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		if xdgStateHome != "" && filepath.IsAbs(xdgStateHome) {
			return filepath.Join(xdgStateHome, "wacli")
		}
		return ".wacli"
	}
	return defaultStoreDirFor(home, xdgStateHome, pathExists)
}

func defaultStoreDirFor(home, xdgStateHome string, exists func(string) bool) string {
	legacy := filepath.Join(home, ".wacli")
	if xdgStateHome != "" && filepath.IsAbs(xdgStateHome) {
		return filepath.Join(xdgStateHome, "wacli")
	}
	xdgDefault := filepath.Join(home, ".local", "state", "wacli")
	if exists(legacy) && !exists(xdgDefault) {
		return legacy
	}
	return xdgDefault
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// StateDir is where the tool named tool keeps its sessions when no flag
// says: the environment variable envKey, else <XDG state directory>/<tool>.
func StateDir(envKey, tool string) string {
	if dir := os.Getenv(envKey); dir != "" {
		return dir
	}
	if xdg := os.Getenv("XDG_STATE_HOME"); xdg != "" && filepath.IsAbs(xdg) {
		return filepath.Join(xdg, tool)
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "." + tool
	}
	return filepath.Join(home, ".local", "state", tool)
}

// Dir is the settings folder the tools share:
// <XDG config directory>/messages-for-omarchy ("" without a home).
func Dir() string {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" && filepath.IsAbs(xdg) {
		return filepath.Join(xdg, "messages-for-omarchy")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".config", "messages-for-omarchy")
}
