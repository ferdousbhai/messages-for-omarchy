package wa

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"go.mau.fi/whatsmeow"
	waStore "go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

func TestNewEnablesRetryMessageStore(t *testing.T) {
	c, err := New(Options{StorePath: filepath.Join(t.TempDir(), "session.db")})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer c.Close()

	if c.client == nil {
		t.Fatal("expected whatsmeow client")
	}
	if !c.client.UseRetryMessageStore {
		t.Fatal("expected retry message store to be enabled")
	}
	if _, ok := c.client.Log.(*whatsmeowLogger); !ok {
		t.Fatalf("client logger = %T, want *whatsmeowLogger", c.client.Log)
	}
	if got := c.LinkedJID(); got != "" {
		t.Fatalf("LinkedJID before auth = %q", got)
	}
}

func TestResolvePNToLIDUsesOwnLIDWithoutCache(t *testing.T) {
	pn := types.NewJID("15551234567", types.DefaultUserServer)
	lid := types.NewJID("999123456789", types.HiddenUserServer)
	cli := &whatsmeow.Client{Store: &waStore.Device{ID: &pn, LID: lid, LIDMigrationTimestamp: 1}}

	got := resolvePNToLID(context.Background(), cli, pn, true)
	if got != lid {
		t.Fatalf("resolved = %s, want %s", got, lid)
	}
}

func TestResolvePNToLIDPublicUsesOwnLIDWithoutCache(t *testing.T) {
	pn := types.NewJID("15551234567", types.DefaultUserServer)
	lid := types.NewJID("999123456789", types.HiddenUserServer)
	c := &Client{client: &whatsmeow.Client{Store: &waStore.Device{ID: &pn, LID: lid, LIDMigrationTimestamp: 1}}}

	got := c.ResolvePNToLID(context.Background(), pn)
	if got != lid {
		t.Fatalf("resolved = %s, want %s", got, lid)
	}
}

func TestQRChannelEventError(t *testing.T) {
	cases := []struct {
		name string
		evt  whatsmeow.QRChannelItem
		want string
	}{
		{name: "timeout", evt: whatsmeow.QRChannelTimeout, want: "QR code timed out"},
		{name: "client outdated", evt: whatsmeow.QRChannelClientOutdated, want: "WhatsApp client outdated"},
		{name: "multidevice disabled", evt: whatsmeow.QRChannelScannedWithoutMultidevice, want: "multi-device is not enabled"},
		{name: "unexpected state", evt: whatsmeow.QRChannelErrUnexpectedEvent, want: "unexpected QR pairing state"},
		{name: "pair error", evt: whatsmeow.QRChannelItem{Event: whatsmeow.QRChannelEventError, Error: errors.New("bad code")}, want: "bad code"},
		{name: "passkey request", evt: whatsmeow.QRChannelItem{Event: whatsmeow.QRChannelEventPasskeyRequest}, want: "requires passkey verification"},
		{name: "passkey confirmation", evt: whatsmeow.QRChannelItem{Event: whatsmeow.QRChannelEventPasskeyResponse}, want: "requires passkey confirmation"},
		{name: "unknown event", evt: whatsmeow.QRChannelItem{Event: "future-pairing-step"}, want: "unsupported QR pairing state"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			err := qrChannelEventError(tt.evt)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want substring %q", err, tt.want)
			}
		})
	}
}

// The skew is read back from whatsmeow's session ID: (now + skew + 3 days)
// in milliseconds, modulo a week.
func TestSkewFromSessionID(t *testing.T) {
	const week = 7 * 24 * time.Hour
	now := time.Unix(1761280773, 250e6)
	id := func(skew time.Duration) string {
		return strconv.FormatInt(now.Add(skew).Add(3*24*time.Hour).UnixMilli()%week.Milliseconds(), 10)
	}
	for _, skew := range []time.Duration{0, 2 * time.Second, -90 * time.Minute, 2 * 24 * time.Hour, -3 * 24 * time.Hour, week / 2} {
		if got, ok := skewFromSessionID(id(skew), now); !ok || got != skew {
			t.Errorf("skew %v read back as %v (%v)", skew, got, ok)
		}
	}
	// Whole weeks can't be told: the reading nearest zero is returned.
	if got, _ := skewFromSessionID(id(-week), now); got != 0 {
		t.Errorf("a week behind read as %v", got)
	}
	for _, bad := range []string{"", "x", "-5", strconv.FormatInt(week.Milliseconds(), 10)} {
		if _, ok := skewFromSessionID(bad, now); ok {
			t.Errorf("%q accepted", bad)
		}
	}
	if _, ok := (&Client{}).ServerClockSkew(); ok {
		t.Error("a skew without a connection")
	}
}

// Pins whatsmeow's own formula: with a known server-time offset set on a
// real client (the field the login answer sets), the ID its
// getUnifiedSessionID returns must decode back to that offset. A whatsmeow
// update that changes the formula, the field or the method fails here
// instead of quietly moving wacli's idea of the server's time.
func TestSkewDecodesWhatsmeowsOwnSessionID(t *testing.T) {
	c, err := New(Options{StorePath: filepath.Join(t.TempDir(), "session.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	field := reflect.ValueOf(c.client).Elem().FieldByName("serverTimeOffset")
	if !field.IsValid() || field.Type() != reflect.TypeOf(atomic.Int64{}) {
		t.Fatalf("whatsmeow no longer keeps the server's time offset as wacli reads it (serverTimeOffset atomic.Int64): %v", field)
	}
	offset := (*atomic.Int64)(unsafe.Pointer(field.UnsafeAddr()))
	for _, want := range []time.Duration{0, 37 * time.Second, -2 * time.Hour, 3 * 24 * time.Hour, -3 * 24 * time.Hour} {
		offset.Store(int64(want))
		before := time.Now()
		id := c.client.DangerousInternals().GetUnifiedSessionID()
		got, ok := skewFromSessionID(id, before)
		// The two clock readings are a moment apart.
		if d := got - want; !ok || d < 0 || d > 2*time.Second {
			t.Errorf("offset %v decoded from %q as %v (%v)", want, id, got, ok)
		}
	}
}
