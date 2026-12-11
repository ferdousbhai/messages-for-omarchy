package tg

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"github.com/gotd/td/tgmock"
)

func TestEditText(t *testing.T) {
	t.Parallel()
	mock := tgmock.NewRequire(t)
	c, _ := newTestClient(t, mock)
	c.peers.upsert([]Peer{
		{PeerID: user(1), Kind: KindUser, AccessHash: 11, FirstName: "Pat"},
		{PeerID: channel(20), Kind: KindSupergroup, AccessHash: 200, Title: "Dock Crew"},
	})
	ctx := context.Background()

	// Private chat: UpdateEditMessage returned.
	mock.ExpectFunc(func(b bin.Encoder) {
		req, ok := b.(*tg.MessagesEditMessageRequest)
		if !ok {
			t.Fatalf("request %T", b)
		}
		diff(t, req.Peer, tg.InputPeerClass(&tg.InputPeerUser{UserID: 1, AccessHash: 11}))
		if req.ID != 42 || req.Message != "fixed" {
			t.Errorf("edit request: %+v", req)
		}
	}).ThenResult(&tg.Updates{
		Updates: []tg.UpdateClass{&tg.UpdateEditMessage{Message: &tg.Message{
			ID: 42, Out: true, PeerID: &tg.PeerUser{UserID: 1}, FromID: &tg.PeerUser{UserID: testSelf},
			Date: 1700000000, EditDate: 1700000060, Message: "fixed",
		}}},
	})
	got, err := c.EditText(ctx, user(1), 42, "fixed")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != 42 || got.Text != "fixed" || !got.Out || !got.EditDate.Equal(time.Unix(1700000060, 0)) {
		t.Errorf("edited private message: %+v", got)
	}

	// Supergroup: UpdateEditChannelMessage returned.
	mock.ExpectFunc(func(b bin.Encoder) {
		req, ok := b.(*tg.MessagesEditMessageRequest)
		if !ok {
			t.Fatalf("request %T", b)
		}
		diff(t, req.Peer, tg.InputPeerClass(&tg.InputPeerChannel{ChannelID: 20, AccessHash: 200}))
		if req.ID != 9 || req.Message != "group fix" {
			t.Errorf("group edit request: %+v", req)
		}
	}).ThenResult(&tg.Updates{
		Updates: []tg.UpdateClass{&tg.UpdateEditChannelMessage{Message: &tg.Message{
			ID: 9, Out: true, PeerID: &tg.PeerChannel{ChannelID: 20}, FromID: &tg.PeerUser{UserID: testSelf},
			Date: 1700000100, EditDate: 1700000160, Message: "group fix",
		}}},
	})
	got, err = c.EditText(ctx, channel(20), 9, "group fix")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != 9 || got.Peer != channel(20) || got.Text != "group fix" {
		t.Errorf("edited group message: %+v", got)
	}

	// Blank text is refused without asking Telegram.
	if _, err := c.EditText(ctx, user(1), 42, "   "); err == nil {
		t.Error("blank edit succeeded")
	}

	// Mapped Telegram RPC errors.
	for _, tc := range []struct {
		code string
		want error
	}{
		{"MESSAGE_EDIT_TIME_EXPIRED", ErrEditExpired},
		{"MESSAGE_ID_INVALID", ErrEditNotFound},
		{"MESSAGE_NOT_MODIFIED", ErrNotModified},
		{"MESSAGE_AUTHOR_REQUIRED", ErrEditNotAllowed},
	} {
		mock.Expect().ThenRPCErr(tgerr.New(400, tc.code))
		if _, err := c.EditText(ctx, user(1), 42, "x"); !errors.Is(err, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.code, err, tc.want)
		}
	}
}
