package tg

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gotd/log"
	"github.com/gotd/td/telegram"
)

// Options configures a Client. APIID, APIHash, Dir and the three identity
// strings are required.
type Options struct {
	// APIID and APIHash are the user's own application credentials from
	// my.telegram.org. Telegram's terms require each user to register their
	// own; this package has no default and never embeds another app's.
	APIID   int
	APIHash string

	// Dir holds this account's session, update state and peers. One
	// directory per account, never shared by two running processes.
	Dir string

	// DeviceModel, SystemVersion and AppVersion are shown to the user in
	// Telegram's device list and must describe this tool honestly, for
	// example "tgcli", "Linux" and "tgcli 0.1.0". Strings that imitate an
	// official client are refused.
	DeviceModel   string
	SystemVersion string
	AppVersion    string
	// SystemLangCode and LangCode default to "en".
	SystemLangCode string
	LangCode       string

	// Logf receives warnings and errors (optional).
	Logf func(format string, args ...any)

	// MaxFloodWait is the longest FLOOD_WAIT waited out before a request
	// fails with *FloodWaitError. Defaults to two minutes.
	MaxFloodWait time.Duration
	// RequestInterval is the sustained spacing between requests; a short
	// burst is allowed. Defaults to 400ms, slow enough to page history for
	// hours without tripping a flood wait.
	RequestInterval time.Duration
	// DownloadParallelism bounds concurrent media downloads. Defaults to 2.
	DownloadParallelism int
}

const (
	defaultMaxFloodWait    = 2 * time.Minute
	defaultRequestInterval = 400 * time.Millisecond
	defaultDownloads       = 2
	requestBurst           = 5
)

// officialAPIIDs are api_ids of Telegram's own apps (Android, iOS, Desktop,
// macOS, the web apps, Telegram X and the public test pair). They are
// published in those apps' sources; using one would present this tool as
// that app, which Telegram's terms forbid. Only the numbers are listed, so
// that they can be refused: no hash of any app is in this package.
var officialAPIIDs = map[int]bool{
	4: true, 6: true, 8: true, 10840: true, 2040: true, 17349: true, 2834: true,
	2496: true, 1025907: true, 21724: true, 94575: true, 611335: true,
}

// imitations are substrings no identity string may contain: with them the
// session would read as an official client in the account's device list.
var imitations = []string{"telegram", "tdesktop", "unigram", "nekogram", "plus messenger"}

func (o *Options) validate() error {
	if o.APIID <= 0 || strings.TrimSpace(o.APIHash) == "" {
		return errors.New("api_id and api_hash are required: register your own at https://my.telegram.org (API development tools)")
	}
	if officialAPIIDs[o.APIID] {
		return fmt.Errorf("api_id %d belongs to an official Telegram app: register your own at https://my.telegram.org", o.APIID)
	}
	if strings.TrimSpace(o.Dir) == "" {
		return errors.New("Dir is required")
	}
	for name, v := range map[string]string{
		"DeviceModel": o.DeviceModel, "SystemVersion": o.SystemVersion, "AppVersion": o.AppVersion,
	} {
		// gotd fills an empty string with its own default (the Go version,
		// GOOS, its module version), which would not describe this tool.
		if strings.TrimSpace(v) == "" {
			return fmt.Errorf("%s is required: it must describe this tool", name)
		}
		low := strings.ToLower(v)
		for _, bad := range imitations {
			if strings.Contains(low, bad) {
				return fmt.Errorf("%s %q imitates another client: it must describe this tool", name, v)
			}
		}
	}
	return nil
}

func (o *Options) setDefaults() {
	if o.SystemLangCode == "" {
		o.SystemLangCode = "en"
	}
	if o.LangCode == "" {
		o.LangCode = "en"
	}
	if o.Logf == nil {
		o.Logf = func(string, ...any) {}
	}
	if o.MaxFloodWait <= 0 {
		o.MaxFloodWait = defaultMaxFloodWait
	}
	if o.RequestInterval <= 0 {
		o.RequestInterval = defaultRequestInterval
	}
	if o.DownloadParallelism <= 0 {
		o.DownloadParallelism = defaultDownloads
	}
}

// device is the identity sent in initConnection. LangPack stays empty: the
// official clients each name their own language pack there, and this tool
// has none.
func (o *Options) device() telegram.DeviceConfig {
	return telegram.DeviceConfig{
		DeviceModel:    o.DeviceModel,
		SystemVersion:  o.SystemVersion,
		AppVersion:     o.AppVersion,
		SystemLangCode: o.SystemLangCode,
		LangCode:       o.LangCode,
	}
}

// gotdLogger passes gotd's warnings and errors to Logf. Lower levels are off:
// they are per-request noise.
type gotdLogger struct {
	logf func(format string, args ...any)
}

func (l gotdLogger) Enabled(_ context.Context, level log.Level) bool {
	return level >= log.LevelWarn
}

func (l gotdLogger) Log(ctx context.Context, level log.Level, msg string, attrs ...log.Attr) {
	if !l.Enabled(ctx, level) {
		return
	}
	var b strings.Builder
	for _, a := range attrs {
		fmt.Fprintf(&b, " %s=%v", a.Key, a.Value.Any())
	}
	l.logf("telegram: %s%s", msg, b.String())
}
