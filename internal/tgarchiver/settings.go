package tgarchiver

import (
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
func LoadSettings(root string) (Settings, error) {
	var s Settings
	err := fsutil.ReadJSON(filepath.Join(root, metaDir, "settings.json"), &s)
	return s, err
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
	return fsutil.WriteFile(filepath.Join(dir, "settings.json"), "", 0o600, append(data, '\n'))
}
