package wa

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"go.mau.fi/whatsmeow/types"
)

type fakePresence struct {
	sent []types.Presence
	fail map[types.Presence]error
}

func (f *fakePresence) SendPresence(_ context.Context, state types.Presence) error {
	f.sent = append(f.sent, state)
	return f.fail[state]
}

// The name is announced with "available", and the device never stays that:
// left available it shows the account online, holds back the phone's
// notifications and acknowledges messages as seen.
func TestAnnouncingTheNameNeverLeavesTheDeviceAvailable(t *testing.T) {
	ctx := context.Background()
	f := &fakePresence{}
	if !announceName(ctx, f, "Alex") {
		t.Fatal("not announced")
	}
	if want := []types.Presence{types.PresenceAvailable, types.PresenceUnavailable}; !reflect.DeepEqual(f.sent, want) {
		t.Fatalf("sent %v, want %v", f.sent, want)
	}

	// Without a name there is nothing to announce, and nothing is sent.
	f = &fakePresence{}
	if announceName(ctx, f, "  ") || len(f.sent) != 0 {
		t.Fatalf("announced without a name: %v", f.sent)
	}

	// If "unavailable" could not be sent, it is not counted as done, so the
	// next connection announces again and ends unavailable.
	f = &fakePresence{fail: map[types.Presence]error{types.PresenceUnavailable: errors.New("gone")}}
	if announceName(ctx, f, "Alex") {
		t.Fatal("counted as done while still available")
	}
	f = &fakePresence{fail: map[types.Presence]error{types.PresenceAvailable: errors.New("gone")}}
	if announceName(ctx, f, "Alex") || len(f.sent) != 1 {
		t.Fatalf("after a failed announcement: %v", f.sent)
	}
}
