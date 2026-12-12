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

func TestReact(t *testing.T) {
	t.Parallel()
	mock := tgmock.NewRequire(t)
	c, _ := newTestClient(t, mock)
	c.peers.upsert([]Peer{{PeerID: user(1), Kind: KindUser, AccessHash: 11, FirstName: "Pat"}})
	ctx := context.Background()
	want := func(emoticon string) func(bin.Encoder) {
		return func(b bin.Encoder) {
			req, ok := b.(*tg.MessagesSendReactionRequest)
			if !ok {
				t.Fatalf("request %T", b)
			}
			diff(t, req.Peer, tg.InputPeerClass(&tg.InputPeerUser{UserID: 1, AccessHash: 11}))
			var got []tg.ReactionClass
			if emoticon != "" {
				got = []tg.ReactionClass{&tg.ReactionEmoji{Emoticon: emoticon}}
			}
			if req.MsgID != 42 || req.Big || req.AddToRecent {
				t.Errorf("reaction request: %+v", req)
			}
			diff(t, req.Reaction, got)
		}
	}
	answer := &tg.Updates{
		Updates: []tg.UpdateClass{&tg.UpdateMessageReactions{Peer: &tg.PeerUser{UserID: 1}, MsgID: 42, Reactions: tg.MessageReactions{
			Results:         []tg.ReactionCount{{Reaction: &tg.ReactionEmoji{Emoticon: "❤"}, Count: 1, ChosenOrder: 1}},
			RecentReactions: []tg.MessagePeerReaction{{PeerID: &tg.PeerUser{UserID: testSelf}, Date: 1700000000, Reaction: &tg.ReactionEmoji{Emoticon: "❤"}, My: true}},
		}}},
		Users: []tg.UserClass{&tg.User{ID: 1, AccessHash: 11, FirstName: "Pat"}},
	}

	// A phone's "❤️" is Telegram's "❤"; the answer says what the message now has.
	mock.ExpectFunc(want("❤")).ThenResult(answer)
	got, err := c.React(ctx, user(1), 42, "❤️")
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.Peer != user(1) || got.MessageID != 42 || len(got.Peers) != 1 {
		t.Fatalf("reacted: %+v", got)
	}
	diff(t, got.Reactions, []Reaction{{Emoji: "❤", Count: 1, Recent: []Reactor{{From: user(testSelf), Date: time.Unix(1700000000, 0)}}}})

	// Taking it away sends no reaction; an answer without the message's reactions says nothing of them.
	mock.ExpectFunc(want("")).ThenResult(&tg.Updates{})
	if got, err := c.React(ctx, user(1), 42, ""); err != nil || got != nil {
		t.Errorf("removed: %+v, %v", got, err)
	}

	// The same reaction again: Telegram says nothing changed, and is asked what the message has.
	mock.ExpectFunc(want("❤")).ThenRPCErr(tgerr.New(400, "MESSAGE_NOT_MODIFIED"))
	mock.ExpectFunc(func(b bin.Encoder) {
		if req, ok := b.(*tg.MessagesGetMessagesReactionsRequest); !ok || len(req.ID) != 1 || req.ID[0] != 42 {
			t.Errorf("asked %#v", b)
		}
	}).ThenResult(answer)
	if got, err := c.React(ctx, user(1), 42, "❤"); err != nil || got == nil || got.Reactions[0].Count != 1 {
		t.Errorf("unchanged: %+v, %v", got, err)
	}

	for _, tc := range []struct {
		code string
		want error
	}{
		{"MESSAGE_ID_INVALID", ErrEditNotFound},
		{"REACTION_INVALID", ErrReactionInvalid},
		{"REACTIONS_TOO_MANY", ErrReactNotAllowed},
		{"CHAT_WRITE_FORBIDDEN", ErrReactNotAllowed},
	} {
		mock.Expect().ThenRPCErr(tgerr.New(400, tc.code))
		if _, err := c.React(ctx, user(1), 42, "👍"); !errors.Is(err, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.code, err, tc.want)
		}
	}
}
