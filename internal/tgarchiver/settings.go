package tgarchiver

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
)

// Settings are an account's choices, recorded in its folder
// (.tgcli/settings.json) so that the service keeps them.
type Settings struct {
	// IncludeChannels also saves public supergroups and broadcast channels.
	IncludeChannels bool `json:"include_channels"`
}

// LoadSettings reads the settings of the account folder root; one without
// any has the defaults.
func LoadSettings(root string) Settings {
	var s Settings
	if data, err := os.ReadFile(filepath.Join(root, metaDir, "settings.json")); err == nil {
		_ = json.Unmarshal(data, &s)
	}
	return s
}

// SaveSettings records the settings of the account folder root.
func SaveSettings(root string, s Settings) error {
	dir := filepath.Join(root, metaDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteAtomic(filepath.Join(dir, "settings.json"), "", 0o600, func(w *bufio.Writer) error {
		_, err := w.Write(append(data, '\n'))
		return err
	})
}
