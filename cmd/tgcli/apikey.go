package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/ferdousbhai/messages-for-omarchy/internal/config"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
)

// Telegram only talks to an app that shows its key (api_id and api_hash,
// from my.telegram.org). Release builds carry the key of this app, set at
// build time:
//
//	go build -ldflags "-X main.builtinAPIID=… -X main.builtinAPIHash=…" ./cmd/tgcli
//
// The source has none. The hash is a secret: it is never printed or logged.
var (
	builtinAPIID   string
	builtinAPIHash string
)

const (
	envAPIID    = "TGCLI_API_ID"
	envAPIHash  = "TGCLI_API_HASH"
	fileAPIID   = "telegram-api-id"
	fileAPIHash = "telegram-api-hash"
)

// apiKey is the app key in use and where it came from.
type apiKey struct {
	ID     int
	Hash   string
	Source string // "environment", "files" or "built in"
}

// String never shows the hash, whatever prints the key.
func (k apiKey) String() string { return fmt.Sprintf("app key %d (%s)", k.ID, k.Source) }

// GoString keeps the hash out of %#v as well.
func (k apiKey) GoString() string { return k.String() }

var errNoAPIKey = errors.New("no Telegram app key")

// lookupAPIKey finds the app key: the environment first, then the two files
// in the settings folder, then the one built into this binary.
func lookupAPIKey() (apiKey, error) {
	dir := config.Dir()
	read := func(name string) string {
		if dir == "" {
			return ""
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(data))
	}
	for _, src := range []struct{ id, hash, name, idName, hashName string }{
		{os.Getenv(envAPIID), os.Getenv(envAPIHash), "environment", envAPIID, envAPIHash},
		{read(fileAPIID), read(fileAPIHash), "files", filepath.Join(dir, fileAPIID), filepath.Join(dir, fileAPIHash)},
		{builtinAPIID, builtinAPIHash, "built in", "the built-in api_id", "the built-in api_hash"},
	} {
		id, hash := strings.TrimSpace(src.id), strings.TrimSpace(src.hash)
		if id == "" && hash == "" {
			continue
		}
		keepSecret(hash)
		if id == "" || hash == "" {
			return apiKey{}, fmt.Errorf("half a Telegram app key: %s and %s go together", src.idName, src.hashName)
		}
		n, err := strconv.Atoi(id)
		if err != nil || n <= 0 {
			return apiKey{}, fmt.Errorf("%s is not an api_id (a number)", src.idName)
		}
		return apiKey{ID: n, Hash: hash, Source: src.name}, nil
	}
	where := "$XDG_CONFIG_HOME/messages-for-omarchy"
	if dir != "" {
		where = dir
	}
	return apiKey{}, fmt.Errorf("%w: set %s and %s, or put the two values in %s/%s and %s (from https://my.telegram.org → API development tools)",
		errNoAPIKey, envAPIID, envAPIHash, where, fileAPIID, fileAPIHash)
}

// machine is the computer's architecture as `uname -m` names it.
func machine() string {
	switch runtime.GOARCH {
	case "arm64":
		return "aarch64"
	case "amd64":
		return "x86_64"
	}
	return runtime.GOARCH
}

// clientOptions is how tgcli presents itself to Telegram: as what it is.
// The strings show in the account's list of devices.
func clientOptions(key apiKey, dir string, logf func(string, ...any)) tg.Options {
	return tg.Options{
		APIID: key.ID, APIHash: key.Hash, Dir: dir,
		AppVersion:    "tgcli " + version,
		DeviceModel:   "Omarchy " + machine(),
		SystemVersion: "Linux",
		Logf:          logf,
	}
}
