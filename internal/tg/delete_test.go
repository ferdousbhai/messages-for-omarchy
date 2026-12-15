package tg

import (
	"context"
	"errors"
	"testing"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"github.com/gotd/td/tgmock"
)

// Deleting a chat is what an app's "Delete chat" sends: a person's history
// deleted for the account alone, part after part; a basic group left and
// its history deleted; a supergroup or channel left; Saved Messages never.
func TestDeleteChat(t *testing.T) {
	t.Parallel()
	mock := tgmock.NewRequire(t)
	c, _ := newTestClient(t, mock)
	c.peers.upsert([]Peer{
		{PeerID: user(1), Kind: KindUser, AccessHash: 11, FirstName: "Pat"},
		{PeerID: chat(10), Kind: KindGroup, Title: "Dock Crew"},
		{PeerID: channel(20), Kind: KindChannel, AccessHash: 200, Title: "Tide Gazette"},
	})
	ctx := context.Background()
	history := func(peer tg.InputPeerClass, offset int) {
		mock.ExpectFunc(func(b bin.Encoder) {
			req, ok := b.(*tg.MessagesDeleteHistoryRequest)
			if !ok {
				t.Fatalf("request %T", b)
			}
			diff(t, req.Peer, peer)
			if req.MaxID != 0 || req.Revoke || req.JustClear {
				t.Errorf("delete history: %+v", req)
			}
		}).ThenResult(&tg.MessagesAffectedHistory{Pts: 5, PtsCount: 1, Offset: offset})
	}

	// A person's chat: for the account alone, until nothing is left.
	history(&tg.InputPeerUser{UserID: 1, AccessHash: 11}, 300)
	history(&tg.InputPeerUser{UserID: 1, AccessHash: 11}, 0)
	if left, err := c.DeleteChat(ctx, user(1)); err != nil || left {
		t.Fatalf("a person's chat: left %v, %v", left, err)
	}

	// A basic group: left, then its history deleted.
	mock.ExpectFunc(func(b bin.Encoder) {
		req, ok := b.(*tg.MessagesDeleteChatUserRequest)
		if !ok {
			t.Fatalf("request %T", b)
		}
		if _, self := req.UserID.(*tg.InputUserSelf); req.ChatID != 10 || !self || req.RevokeHistory {
			t.Errorf("leave the group: %+v", req)
		}
	}).ThenResult(&tg.Updates{})
	history(&tg.InputPeerChat{ChatID: 10}, 0)
	if left, err := c.DeleteChat(ctx, chat(10)); err != nil || !left {
		t.Fatalf("a basic group: left %v, %v", left, err)
	}
	// One the account is no longer in has its history deleted all the same.
	mock.Expect().ThenRPCErr(tgerr.New(400, "USER_NOT_PARTICIPANT"))
	history(&tg.InputPeerChat{ChatID: 10}, 0)
	if left, err := c.DeleteChat(ctx, chat(10)); err != nil || left {
		t.Fatalf("a group left before: left %v, %v", left, err)
	}
	// One Telegram would not let it leave for another reason is not
	// deleted: the account would still be in it.
	mock.Expect().ThenRPCErr(tgerr.New(500, "INTERNAL_SERVER_ERROR"))
	if _, err := c.DeleteChat(ctx, chat(10)); err == nil {
		t.Fatal("a group not left was taken for deleted")
	}

	// A channel is left, which takes it off the list.
	mock.ExpectFunc(func(b bin.Encoder) {
		req, ok := b.(*tg.ChannelsLeaveChannelRequest)
		if !ok {
			t.Fatalf("request %T", b)
		}
		diff(t, req.Channel, tg.InputChannelClass(&tg.InputChannel{ChannelID: 20, AccessHash: 200}))
	}).ThenResult(&tg.Updates{})
	if left, err := c.DeleteChat(ctx, channel(20)); err != nil || !left {
		t.Fatalf("a channel: left %v, %v", left, err)
	}
	mock.Expect().ThenRPCErr(tgerr.New(400, "USER_NOT_PARTICIPANT"))
	if left, err := c.DeleteChat(ctx, channel(20)); err != nil || left {
		t.Fatalf("a channel left before: left %v, %v", left, err)
	}
	// A failure to ask is a failure.
	mock.Expect().ThenRPCErr(tgerr.New(500, "INTERNAL_SERVER_ERROR"))
	if _, err := c.DeleteChat(ctx, channel(20)); err == nil {
		t.Error("a failed leave was taken for done")
	}

	// Saved Messages, and a peer never seen, are refused without asking.
	if _, err := c.DeleteChat(ctx, user(testSelf)); !errors.Is(err, ErrOwnChat) {
		t.Errorf("Saved Messages: %v", err)
	}
	if _, err := c.DeleteChat(ctx, user(404)); !errors.Is(err, ErrPeerNotFound) {
		t.Errorf("an unknown peer: %v", err)
	}
}

// A large chat that needs more than 1,000 delete rounds finishes cleanly as
// long as Telegram keeps making progress; a stalled server or a canceled
// context stops the loop.
func TestDeleteHistoryLargeAndStalled(t *testing.T) {
	t.Parallel()
	mock := tgmock.NewRequire(t)
	c, _ := newTestClient(t, mock)
	c.peers.upsert([]Peer{{PeerID: user(1), Kind: KindUser, AccessHash: 11, FirstName: "Pat"}})
	ctx := context.Background()

	// 1,005 rounds with progress (past the old 1,000-round cap).
	const rounds = 1005
	for i := range rounds {
		offset := rounds - 1 - i
		mock.Expect().ThenResult(&tg.MessagesAffectedHistory{Pts: i + 1, PtsCount: 1, Offset: offset})
	}
	if left, err := c.DeleteChat(ctx, user(1)); err != nil || left {
		t.Fatalf("large chat delete: left=%v err=%v", left, err)
	}

	// Decreasing offset with PtsCount == 0 still counts as progress.
	mock.Expect().ThenResult(&tg.MessagesAffectedHistory{Pts: 1, PtsCount: 0, Offset: 200})
	mock.Expect().ThenResult(&tg.MessagesAffectedHistory{Pts: 1, PtsCount: 0, Offset: 100})
	mock.Expect().ThenResult(&tg.MessagesAffectedHistory{Pts: 1, PtsCount: 0, Offset: 0})
	if left, err := c.DeleteChat(ctx, user(1)); err != nil || left {
		t.Fatalf("decreasing offset with zero pts_count: left=%v err=%v", left, err)
	}

	// No progress (PtsCount == 0 and offset does not decrease) fails.
	mock.Expect().ThenResult(&tg.MessagesAffectedHistory{Pts: 1, PtsCount: 0, Offset: 200})
	mock.Expect().ThenResult(&tg.MessagesAffectedHistory{Pts: 1, PtsCount: 0, Offset: 200})
	if _, err := c.DeleteChat(ctx, user(1)); err == nil {
		t.Fatal("stalled deleteHistory succeeded, want error")
	}

	// Context cancellation stops immediately without issuing an RPC.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := c.DeleteChat(canceled, user(1)); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled deleteHistory: %v, want context.Canceled", err)
	}
}

// A report is messages.reportSpam, and account.reportPeer where Telegram
// does not take that one; reported is false only when it took neither,
// and a failure to ask is an error.
func TestReportSpam(t *testing.T) {
	t.Parallel()
	mock := tgmock.NewRequire(t)
	c, _ := newTestClient(t, mock)
	c.peers.upsert([]Peer{{PeerID: user(1), Kind: KindUser, AccessHash: 11, FirstName: "Pat"}})
	ctx := context.Background()
	pat := &tg.InputPeerUser{UserID: 1, AccessHash: 11}
	spam := func() *tgmock.RequestBuilder {
		return mock.ExpectFunc(func(b bin.Encoder) {
			req, ok := b.(*tg.MessagesReportSpamRequest)
			if !ok {
				t.Fatalf("request %T", b)
			}
			diff(t, req.Peer, tg.InputPeerClass(pat))
		})
	}
	peer := func() *tgmock.RequestBuilder {
		return mock.ExpectFunc(func(b bin.Encoder) {
			req, ok := b.(*tg.AccountReportPeerRequest)
			if !ok {
				t.Fatalf("request %T", b)
			}
			diff(t, req.Peer, tg.InputPeerClass(pat))
			if _, ok := req.Reason.(*tg.InputReportReasonSpam); !ok || req.Message != "" {
				t.Errorf("report: %+v", req)
			}
		})
	}

	spam().ThenTrue()
	if ok, err := c.ReportSpam(ctx, user(1)); err != nil || !ok {
		t.Errorf("reportSpam taken: %v, %v", ok, err)
	}
	spam().ThenFalse()
	peer().ThenTrue()
	if ok, err := c.ReportSpam(ctx, user(1)); err != nil || !ok {
		t.Errorf("reportSpam not taken, reportPeer taken: %v, %v", ok, err)
	}
	spam().ThenRPCErr(tgerr.New(400, "PEER_ID_INVALID"))
	peer().ThenTrue()
	if ok, err := c.ReportSpam(ctx, user(1)); err != nil || !ok {
		t.Errorf("reportSpam refused, reportPeer taken: %v, %v", ok, err)
	}
	spam().ThenFalse()
	peer().ThenRPCErr(tgerr.New(400, "PEER_ID_INVALID"))
	if ok, err := c.ReportSpam(ctx, user(1)); err != nil || ok {
		t.Errorf("both refused: %v, %v", ok, err)
	}
	spam().ThenErr(errors.New("connection reset"))
	if _, err := c.ReportSpam(ctx, user(1)); err == nil {
		t.Error("a report that could not be made was taken for refused")
	}
}

// Whether a chat is on the list is Telegram's answer for it alone: a
// dialog, or an answer without one; an error is no answer.
func TestHasDialog(t *testing.T) {
	t.Parallel()
	mock := tgmock.NewRequire(t)
	c, _ := newTestClient(t, mock)
	c.peers.upsert([]Peer{{PeerID: user(1), Kind: KindUser, AccessHash: 11, FirstName: "Pat"}})
	ctx := context.Background()
	asked := func(b bin.Encoder) {
		req, ok := b.(*tg.MessagesGetPeerDialogsRequest)
		if !ok || len(req.Peers) != 1 {
			t.Fatalf("request %T %+v", b, b)
		}
		diff(t, req.Peers[0], tg.InputDialogPeerClass(&tg.InputDialogPeer{Peer: &tg.InputPeerUser{UserID: 1, AccessHash: 11}}))
	}
	answer := func(dialogs ...tg.DialogClass) *tg.MessagesPeerDialogs {
		return &tg.MessagesPeerDialogs{Dialogs: dialogs, State: tg.UpdatesState{}}
	}
	mock.ExpectFunc(asked).ThenResult(answer(plainDialog(&tg.PeerUser{UserID: 1}, 9)))
	if ok, err := c.HasDialog(ctx, user(1)); err != nil || !ok {
		t.Errorf("a chat on the list: %v, %v", ok, err)
	}
	mock.ExpectFunc(asked).ThenResult(answer())
	if ok, err := c.HasDialog(ctx, user(1)); err != nil || ok {
		t.Errorf("a chat not on the list: %v, %v", ok, err)
	}
	mock.ExpectFunc(asked).ThenResult(answer(plainDialog(&tg.PeerUser{UserID: 2}, 9)))
	if ok, err := c.HasDialog(ctx, user(1)); err != nil || ok {
		t.Errorf("an answer about another chat: %v, %v", ok, err)
	}
	mock.ExpectFunc(asked).ThenRPCErr(tgerr.New(400, "CHANNEL_PRIVATE"))
	if _, err := c.HasDialog(ctx, user(1)); err == nil {
		t.Error("a refusal was taken for an answer")
	}
}

// A listing that stops before Telegram's count of the chats is reached is
// not complete; one that reaches it is, the archive's own entry counted or
// not.
func TestDialogsComplete(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	chats := []tg.ChatClass{
		&tg.Chat{ID: 10, Title: "A", Photo: &tg.ChatPhotoEmpty{}},
		&tg.Chat{ID: 11, Title: "B", Photo: &tg.ChatPhotoEmpty{}},
	}
	slice := func(count int, dialogs ...tg.DialogClass) *tg.MessagesDialogsSlice {
		return &tg.MessagesDialogsSlice{
			Count: count, Dialogs: dialogs, Chats: chats, Users: []tg.UserClass{},
			Messages: []tg.MessageClass{
				textMessage(1, &tg.PeerChat{ChatID: 10}, 1700000100, "a"),
				textMessage(2, &tg.PeerChat{ChatID: 11}, 1700000000, "b"),
			},
		}
	}
	empty := &tg.MessagesDialogs{Dialogs: []tg.DialogClass{}, Messages: []tg.MessageClass{}, Chats: []tg.ChatClass{}, Users: []tg.UserClass{}}
	folder := &tg.DialogFolder{Folder: tg.Folder{ID: 1, Title: "Archive"}, Peer: &tg.PeerChat{ChatID: 11}, TopMessage: 2}
	a, b := plainDialog(&tg.PeerChat{ChatID: 10}, 1), plainDialog(&tg.PeerChat{ChatID: 11}, 2)
	for _, tc := range []struct {
		name  string
		pages []*tg.MessagesDialogsSlice
		want  bool
	}{
		{"all of the count", []*tg.MessagesDialogsSlice{slice(2, a, b)}, true},
		{"the archive's entry counted", []*tg.MessagesDialogsSlice{slice(3, a, folder), slice(3, b), slice(3)}, true},
		{"one never listed", []*tg.MessagesDialogsSlice{slice(3, a), slice(3, b), slice(3)}, false},
		{"a page with nothing new", []*tg.MessagesDialogsSlice{slice(3, a, b), slice(3, b)}, false},
	} {
		mock := tgmock.NewRequire(t)
		c, _ := newTestClient(t, mock)
		for _, p := range tc.pages {
			mock.Expect().ThenResult(p)
		}
		mock.Expect().ThenResult(empty) // the archive
		complete, err := c.Dialogs(ctx, func(Dialog) error { return nil })
		if err != nil || complete != tc.want {
			t.Errorf("%s: complete %v, %v", tc.name, complete, err)
		}
	}
}

// Telegram saying the account left a group it knew is told, once; a
// record that does not say so (a min one, one of a group the account was
// removed from) is not.
func TestLeftIsTold(t *testing.T) {
	t.Parallel()
	s, err := openPeerStore(t.TempDir(), nolog)
	if err != nil {
		t.Fatal(err)
	}
	club := Peer{PeerID: channel(20), Kind: KindSupergroup, AccessHash: 200, Title: "Club"}
	crew := Peer{PeerID: chat(10), Kind: KindGroup, Title: "Crew"}
	if _, err := s.upsert([]Peer{club, crew}); err != nil {
		t.Fatal(err)
	}
	min := club
	min.Min, min.Left = true, true
	if changes, _ := s.upsert([]Peer{min}); len(changes) != 0 {
		t.Errorf("a min record told %v", changes)
	}
	left := club
	left.Left = true
	changes, err := s.upsert([]Peer{left})
	if err != nil {
		t.Fatal(err)
	}
	diff(t, changes, []PeerChanged{{Peer: left}})
	if changes, _ := s.upsert([]Peer{left}); len(changes) != 0 {
		t.Errorf("told twice: %v", changes)
	}
	forbidden, ok := convertChat(&tg.ChatForbidden{ID: 10, Title: "Crew"})
	if !ok || forbidden.Left {
		t.Errorf("a group the account was removed from: %+v", forbidden)
	}
	if changes, _ := s.upsert([]Peer{forbidden}); len(changes) != 0 {
		t.Errorf("a removal told as leaving: %v", changes)
	}
	gone, ok := convertChat(&tg.Chat{ID: 10, Title: "Crew", Left: true, Photo: &tg.ChatPhotoEmpty{}})
	if !ok || !gone.Left {
		t.Errorf("a group left: %+v", gone)
	}
	if changes, _ := s.upsert([]Peer{gone}); len(changes) != 1 || !changes[0].Peer.Left {
		t.Errorf("a group left: %v", changes)
	}
}
