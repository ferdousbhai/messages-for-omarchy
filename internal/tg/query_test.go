package tg

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"github.com/gotd/td/tgmock"
)

// These tests drive the request paths against gotd's mock invoker: each
// expected request is checked and answered with an encoded result, which
// the client decodes as it would from the wire.

func textMessage(id int, peer tg.PeerClass, date int, text string) *tg.Message {
	return &tg.Message{ID: id, PeerID: peer, Date: date, Message: text}
}

func plainDialog(peer tg.PeerClass, top int) *tg.Dialog {
	return &tg.Dialog{Peer: peer, TopMessage: top, NotifySettings: tg.PeerNotifySettings{}}
}

func TestDialogs(t *testing.T) {
	t.Parallel()
	mock := tgmock.NewRequire(t)
	c, _ := newTestClient(t, mock)

	muted := plainDialog(&tg.PeerChannel{ChannelID: 20}, 900)
	muted.UnreadCount, muted.UnreadMark, muted.ReadInboxMaxID = 3, true, 897
	muted.NotifySettings.SetMuteUntil(1800000000)
	archived := plainDialog(&tg.PeerUser{UserID: 3}, 12)
	archived.SetFolderID(1)

	users := []tg.UserClass{
		&tg.User{ID: 1, AccessHash: 11, FirstName: "Ada", LastName: "Quill"},
		&tg.User{ID: 2, AccessHash: 22, FirstName: "Helper", Bot: true, Username: "helperbot"},
	}
	chats := []tg.ChatClass{
		&tg.Chat{ID: 10, Title: "Family", Photo: &tg.ChatPhotoEmpty{}},
		&tg.Channel{ID: 20, AccessHash: 200, Title: "News", Broadcast: true, Username: "news", Photo: &tg.ChatPhotoEmpty{}},
	}

	// Main list, first page.
	mock.ExpectFunc(func(b bin.Encoder) {
		req, ok := b.(*tg.MessagesGetDialogsRequest)
		if !ok {
			t.Fatalf("request %T", b)
		}
		folder, set := req.GetFolderID()
		if !set || folder != 0 || req.OffsetID != 0 || req.OffsetDate != 0 || req.Limit != pageLimit {
			t.Errorf("first page request: %+v", req)
		}
	}).ThenResult(&tg.MessagesDialogsSlice{
		Count: 4,
		Dialogs: []tg.DialogClass{
			plainDialog(&tg.PeerUser{UserID: 1}, 50),
			&tg.DialogFolder{Folder: tg.Folder{ID: 1, Title: "Archive"}, Peer: &tg.PeerUser{UserID: 3}, TopMessage: 12},
			muted,
		},
		Messages: []tg.MessageClass{
			textMessage(50, &tg.PeerUser{UserID: 1}, 1700000300, "newest"),
			textMessage(900, &tg.PeerChannel{ChannelID: 20}, 1700000200, "post"),
		},
		Users: users, Chats: chats,
	})
	// Second page continues below the last dialog of the first, addressed
	// with the access hash just learned.
	mock.ExpectFunc(func(b bin.Encoder) {
		req := b.(*tg.MessagesGetDialogsRequest)
		peer, ok := req.OffsetPeer.(*tg.InputPeerChannel)
		if !ok || peer.ChannelID != 20 || peer.AccessHash != 200 || req.OffsetID != 900 || req.OffsetDate != 1700000200 {
			t.Errorf("second page request: %+v", req)
		}
	}).ThenResult(&tg.MessagesDialogsSlice{
		Count: 4,
		Dialogs: []tg.DialogClass{
			muted, // moved while paging: must not be listed twice
			plainDialog(&tg.PeerChat{ChatID: 10}, 40),
			plainDialog(&tg.PeerUser{UserID: 2}, 30),
		},
		Messages: []tg.MessageClass{
			textMessage(900, &tg.PeerChannel{ChannelID: 20}, 1700000200, "post"),
			textMessage(40, &tg.PeerChat{ChatID: 10}, 1700000100, "dinner?"),
			&tg.MessageService{ID: 30, PeerID: &tg.PeerUser{UserID: 2}, Date: 1700000000, Action: &tg.MessageActionContactSignUp{}},
		},
		Users: users, Chats: chats,
	})
	// The archive, in one answer.
	mock.ExpectFunc(func(b bin.Encoder) {
		req := b.(*tg.MessagesGetDialogsRequest)
		if folder, _ := req.GetFolderID(); folder != 1 || req.OffsetID != 0 {
			t.Errorf("archive request: %+v", req)
		}
	}).ThenResult(&tg.MessagesDialogs{
		Dialogs:  []tg.DialogClass{archived},
		Messages: []tg.MessageClass{textMessage(12, &tg.PeerUser{UserID: 3}, 1690000000, "old")},
		Users:    []tg.UserClass{&tg.User{ID: 3, AccessHash: 33, FirstName: "Bo"}},
		Chats:    []tg.ChatClass{},
	})

	var got []Dialog
	complete, err := c.Dialogs(context.Background(), func(d Dialog) error {
		got = append(got, d)
		return nil
	})
	if err != nil || !complete {
		t.Fatalf("complete %v, %v", complete, err)
	}
	if len(got) != 5 {
		t.Fatalf("%d dialogs, want 5: %+v", len(got), got)
	}
	type row struct {
		id       PeerID
		kind     PeerKind
		name     string
		public   bool
		top      int
		unread   int
		mark     bool
		muted    bool
		archived bool
		last     string
	}
	var rows []row
	for _, d := range got {
		r := row{
			id: d.Peer.PeerID, kind: d.Peer.Kind, name: d.Peer.Name(), public: d.Peer.Public, top: d.TopMessage,
			unread: d.UnreadCount, mark: d.UnreadMark, muted: !d.MuteUntil.IsZero(), archived: d.Archived,
		}
		if d.Last != nil {
			r.last = d.Last.Text
		}
		rows = append(rows, r)
	}
	diff(t, rows, []row{
		{id: user(1), kind: KindUser, name: "Ada Quill", top: 50, last: "newest"},
		{id: channel(20), kind: KindChannel, name: "News", public: true, top: 900, unread: 3, mark: true, muted: true, last: "post"},
		{id: chat(10), kind: KindGroup, name: "Family", top: 40, last: "dinner?"},
		{id: user(2), kind: KindBot, name: "Helper", top: 30},
		{id: user(3), kind: KindUser, name: "Bo", top: 12, archived: true, last: "old"},
	})
	if got[1].MuteUntil != time.Unix(1800000000, 0) || got[1].ReadInboxMaxID != 897 {
		t.Errorf("channel dialog: %+v", got[1])
	}
	if got[3].Last == nil || got[3].Last.Action == nil || got[3].Last.Action.Kind != "contact_sign_up" {
		t.Errorf("service message as last message: %+v", got[3].Last)
	}

	// Every peer listed can be addressed after a restart.
	re, err := New(testOptions(c.opts.Dir))
	if err != nil {
		t.Fatal(err)
	}
	for id, hash := range map[PeerID]int64{user(1): 11, user(2): 22, user(3): 33, channel(20): 200} {
		if p, ok := re.Peer(id); !ok || p.AccessHash != hash {
			t.Errorf("%v after reopen: %+v %v", id, p, ok)
		}
	}
	input, err := re.inputPeer(channel(20))
	diff(t, input, tg.InputPeerClass(&tg.InputPeerChannel{ChannelID: 20, AccessHash: 200}))
	if err != nil {
		t.Error(err)
	}
}

func TestDialogsStopsOnYieldError(t *testing.T) {
	mock := tgmock.NewRequire(t)
	c, _ := newTestClient(t, mock)
	mock.Expect().ThenResult(&tg.MessagesDialogs{
		Dialogs:  []tg.DialogClass{plainDialog(&tg.PeerChat{ChatID: 10}, 1), plainDialog(&tg.PeerChat{ChatID: 11}, 2)},
		Messages: []tg.MessageClass{},
		Chats:    []tg.ChatClass{&tg.Chat{ID: 10, Title: "A", Photo: &tg.ChatPhotoEmpty{}}, &tg.Chat{ID: 11, Title: "B", Photo: &tg.ChatPhotoEmpty{}}},
		Users:    []tg.UserClass{},
	})
	stop := errors.New("stop")
	n := 0
	_, err := c.Dialogs(context.Background(), func(Dialog) error { n++; return stop })
	if err != stop || n != 1 {
		t.Errorf("err=%v after %d dialogs", err, n)
	}
}

func TestResolveBareAtAndSentPeerCheck(t *testing.T) {
	mock := tgmock.NewRequire(t)
	c, _ := newTestClient(t, mock)
	c.peers.upsert([]Peer{
		{PeerID: chat(10), Kind: KindGroup, Title: "NoUsernameGroup"},
		{PeerID: user(1), Kind: KindUser, AccessHash: 11, FirstName: "Ada"},
	})
	if _, err := c.Resolve(context.Background(), "@"); !errors.Is(err, ErrPeerNotFound) {
		t.Fatalf("Resolve(\"@\") = %v, want ErrPeerNotFound", err)
	}
	// sent() must match msg.Peer == to so an unrelated channel message with
	// the same numeric ID is not mistaken for the message just sent.
	res := &tg.Updates{
		Updates: []tg.UpdateClass{
			&tg.UpdateMessageID{ID: 42, RandomID: 777},
			&tg.UpdateNewChannelMessage{Message: textMessage(42, &tg.PeerChannel{ChannelID: 99}, 1700000100, "wrong channel")},
			&tg.UpdateNewMessage{Message: textMessage(42, &tg.PeerUser{UserID: 1}, 1700000101, "right chat")},
		},
	}
	got, err := c.sent(res, 777, user(1), "right chat", 0)
	if err != nil || got.Peer != user(1) || got.Text != "right chat" {
		t.Fatalf("sent = %+v, err = %v", got, err)
	}
}

func TestHistoryPaging(t *testing.T) {
	t.Parallel()
	mock := tgmock.NewRequire(t)
	c, _ := newTestClient(t, mock)
	if _, err := c.History(context.Background(), channel(20), 0, 50); !errors.Is(err, ErrPeerNotFound) {
		t.Fatalf("history of an unknown channel: %v", err)
	}
	c.peers.upsert([]Peer{{PeerID: channel(20), Kind: KindSupergroup, AccessHash: 200, Title: "Club"}})

	peer := &tg.PeerChannel{ChannelID: 20}
	from := func(id int64) tg.PeerClass { return &tg.PeerUser{UserID: id} }
	withFrom := func(m *tg.Message, id int64) *tg.Message { m.FromID = from(id); return m }
	input := &tg.InputPeerChannel{ChannelID: 20, AccessHash: 200}

	mock.ExpectCall(&tg.MessagesGetHistoryRequest{Peer: input, OffsetID: 0, Limit: 2}).ThenResult(&tg.MessagesChannelMessages{
		Pts: 1, Count: 3,
		Messages: []tg.MessageClass{
			withFrom(textMessage(103, peer, 1700000300, "three"), 1),
			withFrom(textMessage(102, peer, 1700000200, "two"), 2),
		},
		Topics: []tg.ForumTopicClass{},
		Users:  []tg.UserClass{&tg.User{ID: 1, AccessHash: 11, FirstName: "Ada"}, &tg.User{ID: 2, AccessHash: 22, FirstName: "Bo"}},
		Chats:  []tg.ChatClass{&tg.Channel{ID: 20, AccessHash: 200, Title: "Club", Megagroup: true, Photo: &tg.ChatPhotoEmpty{}}},
	})
	mock.ExpectCall(&tg.MessagesGetHistoryRequest{Peer: input, OffsetID: 102, Limit: 2}).ThenResult(&tg.MessagesChannelMessages{
		Pts: 1, Count: 3,
		Messages: []tg.MessageClass{
			withFrom(textMessage(101, peer, 1700000100, "one"), 1),
			&tg.MessageEmpty{ID: 100},
		},
		Topics: []tg.ForumTopicClass{},
		Users:  []tg.UserClass{&tg.User{ID: 1, AccessHash: 11, FirstName: "Ada"}},
		Chats:  []tg.ChatClass{},
	})
	mock.ExpectCall(&tg.MessagesGetHistoryRequest{Peer: input, OffsetID: 101, Limit: 2}).ThenResult(&tg.MessagesChannelMessages{
		Pts: 1, Count: 3, Messages: []tg.MessageClass{}, Topics: []tg.ForumTopicClass{}, Users: []tg.UserClass{}, Chats: []tg.ChatClass{},
	})

	var texts []string
	before := 0
	for pages := 0; ; pages++ {
		page, err := c.History(context.Background(), channel(20), before, 2)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Messages) == 0 {
			if pages != 2 {
				t.Errorf("history ended after %d pages", pages)
			}
			break
		}
		for _, m := range page.Messages {
			texts = append(texts, m.Text)
			before = m.ID
			// The peers of the page name every sender in it.
			named := false
			for _, p := range page.Peers {
				named = named || p.PeerID == m.From
			}
			if !named || m.Peer != channel(20) {
				t.Errorf("message %d: sender %v not among the page's peers %v", m.ID, m.From, page.Peers)
			}
		}
	}
	diff(t, texts, []string{"three", "two", "one"})
	if p, ok := c.Peer(user(2)); !ok || p.FirstName != "Bo" || p.AccessHash != 22 {
		t.Errorf("sender not remembered: %+v %v", p, ok)
	}
}

func TestMessagesByID(t *testing.T) {
	t.Parallel()
	mock := tgmock.NewRequire(t)
	c, _ := newTestClient(t, mock)
	c.peers.upsert([]Peer{
		{PeerID: channel(20), Kind: KindChannel, AccessHash: 200, Title: "News"},
		{PeerID: user(1), Kind: KindUser, AccessHash: 11, FirstName: "Ada"},
	})
	ids := []tg.InputMessageClass{&tg.InputMessageID{ID: 7}, &tg.InputMessageID{ID: 8}}

	mock.ExpectCall(&tg.ChannelsGetMessagesRequest{Channel: &tg.InputChannel{ChannelID: 20, AccessHash: 200}, ID: ids}).
		ThenResult(&tg.MessagesChannelMessages{
			Messages: []tg.MessageClass{textMessage(7, &tg.PeerChannel{ChannelID: 20}, 1700000000, "seven"), &tg.MessageEmpty{ID: 8}},
			Topics:   []tg.ForumTopicClass{}, Users: []tg.UserClass{}, Chats: []tg.ChatClass{},
		})
	page, err := c.Messages(context.Background(), channel(20), []int{7, 8})
	if err != nil || len(page.Messages) != 1 || page.Messages[0].Text != "seven" {
		t.Fatalf("channel messages: %+v %v", page, err)
	}
	// Only the explicit "no such message" says a message is gone.
	if !slices.Equal(page.Gone, []int{8}) || len(page.Unknown) != 0 {
		t.Fatalf("gone %v, unknown %v", page.Gone, page.Unknown)
	}

	// Private chats share one id space: an id that belongs to another chat
	// is not returned as this chat's message.
	mock.ExpectCall(&tg.MessagesGetMessagesRequest{ID: ids}).ThenResult(&tg.MessagesMessages{
		Messages: []tg.MessageClass{
			textMessage(7, &tg.PeerUser{UserID: 1}, 1700000000, "mine"),
			textMessage(8, &tg.PeerUser{UserID: 99}, 1700000000, "someone else's"),
		},
		Topics: []tg.ForumTopicClass{}, Users: []tg.UserClass{}, Chats: []tg.ChatClass{},
	})
	page, err = c.Messages(context.Background(), user(1), []int{7, 8})
	if err != nil || len(page.Messages) != 1 || page.Messages[0].Text != "mine" {
		t.Fatalf("private messages: %+v %v", page, err)
	}
	if len(page.Gone) != 0 || !slices.Equal(page.Unknown, []int{8}) {
		t.Fatalf("another chat's message: gone %v, unknown %v", page.Gone, page.Unknown)
	}

	// An answer that leaves an id out, answers about one not asked, or is
	// of a kind not known, says nothing of the message: never "gone".
	mock.ExpectCall(&tg.MessagesGetMessagesRequest{ID: ids}).ThenResult(&tg.MessagesMessages{
		Messages: []tg.MessageClass{textMessage(7, &tg.PeerUser{UserID: 1}, 1700000000, "mine"), &tg.MessageEmpty{ID: 9}},
		Topics:   []tg.ForumTopicClass{}, Users: []tg.UserClass{}, Chats: []tg.ChatClass{},
	})
	page, err = c.Messages(context.Background(), user(1), []int{7, 8})
	if err != nil || len(page.Messages) != 1 || len(page.Gone) != 0 || !slices.Equal(page.Unknown, []int{8}) {
		t.Fatalf("a short answer: %+v %v", page, err)
	}
	mock.ExpectCall(&tg.MessagesGetMessagesRequest{ID: ids}).ThenResult(&tg.MessagesMessages{
		Messages: []tg.MessageClass{}, Topics: []tg.ForumTopicClass{}, Users: []tg.UserClass{}, Chats: []tg.ChatClass{},
	})
	page, err = c.Messages(context.Background(), user(1), []int{7, 8})
	if err != nil || len(page.Messages)+len(page.Gone) != 0 || !slices.Equal(page.Unknown, []int{7, 8}) {
		t.Fatalf("an empty answer: %+v %v", page, err)
	}
	mock.ExpectCall(&tg.ChannelsGetMessagesRequest{Channel: &tg.InputChannel{ChannelID: 20, AccessHash: 200}, ID: ids}).
		ThenResult(&tg.MessagesMessagesNotModified{Count: 2})
	page, err = c.Messages(context.Background(), channel(20), []int{7, 8})
	if err != nil || len(page.Messages)+len(page.Gone) != 0 || !slices.Equal(page.Unknown, []int{7, 8}) {
		t.Fatalf("an answer of another kind: %+v %v", page, err)
	}
	// Explicitly gone in the shared id space, too.
	mock.ExpectCall(&tg.MessagesGetMessagesRequest{ID: ids}).ThenResult(&tg.MessagesMessages{
		Messages: []tg.MessageClass{&tg.MessageEmpty{ID: 7}, &tg.MessageEmpty{ID: 8}},
		Topics:   []tg.ForumTopicClass{}, Users: []tg.UserClass{}, Chats: []tg.ChatClass{},
	})
	page, err = c.Messages(context.Background(), user(1), []int{7, 8})
	if err != nil || !slices.Equal(page.Gone, []int{7, 8}) || len(page.Unknown)+len(page.Messages) != 0 {
		t.Fatalf("both gone: %+v %v", page, err)
	}
}

func TestSendText(t *testing.T) {
	t.Parallel()
	mock := tgmock.NewRequire(t)
	c, _ := newTestClient(t, mock)
	c.peers.upsert([]Peer{
		{PeerID: user(1), Kind: KindUser, AccessHash: 11, FirstName: "Ada"},
		{PeerID: channel(20), Kind: KindSupergroup, AccessHash: 200, Title: "Club"},
	})

	// A private chat answers with the short form.
	mock.ExpectFunc(func(b bin.Encoder) {
		req, ok := b.(*tg.MessagesSendMessageRequest)
		if !ok {
			t.Fatalf("request %T", b)
		}
		diff(t, req.Peer, tg.InputPeerClass(&tg.InputPeerUser{UserID: 1, AccessHash: 11}))
		if req.Message != "hello *there*" || len(req.Entities) != 0 || req.RandomID == 0 || req.Silent || req.Background {
			t.Errorf("request: %+v", req)
		}
	}).ThenResult(&tg.UpdateShortSentMessage{Out: true, ID: 61, Pts: 5, PtsCount: 1, Date: 1700000000})
	msg, err := c.SendText(context.Background(), user(1), "hello *there*", 0)
	if err != nil {
		t.Fatal(err)
	}
	diff(t, msg, Message{ID: 61, Peer: user(1), From: user(testSelf), Out: true, Date: time.Unix(1700000000, 0), Text: "hello *there*"})

	// Quoting a message sets InputReplyToMessage and records ReplyTo even on UpdateShortSentMessage.
	mock.ExpectFunc(func(b bin.Encoder) {
		req, ok := b.(*tg.MessagesSendMessageRequest)
		if !ok {
			t.Fatalf("request %T", b)
		}
		reply, ok := req.ReplyTo.(*tg.InputReplyToMessage)
		if !ok || reply.ReplyToMsgID != 61 {
			t.Errorf("reply_to = %#v, want msg 61", req.ReplyTo)
		}
	}).ThenResult(&tg.UpdateShortSentMessage{Out: true, ID: 62, Pts: 6, PtsCount: 1, Date: 1700000005})
	msg, err = c.SendText(context.Background(), user(1), "replying", 61)
	if err != nil {
		t.Fatal(err)
	}
	diff(t, msg.ReplyTo, &Reply{MessageID: 61})

	// A supergroup answers with full updates, which can carry other
	// people's messages too. The one sent is the one whose id Telegram ties
	// to this request's random id.
	others := &tg.UpdateNewChannelMessage{Message: &tg.Message{ID: 70, PeerID: &tg.PeerChannel{ChannelID: 20}, FromID: &tg.PeerUser{UserID: 5}, Date: 1700000000, Message: "someone else"}, Pts: 8, PtsCount: 1}
	mine := &tg.UpdateNewChannelMessage{Message: &tg.Message{ID: 71, Out: true, PeerID: &tg.PeerChannel{ChannelID: 20}, FromID: &tg.PeerUser{UserID: testSelf}, Date: 1700000001, Message: "to the club"}, Pts: 9, PtsCount: 1}
	res := &tg.Updates{Updates: []tg.UpdateClass{others, &tg.UpdateMessageID{ID: 71, RandomID: 4242}, mine}}
	if got, err := c.sent(res, 4242, channel(20), "to the club", 0); err != nil || got.ID != 71 || got.Text != "to the club" {
		t.Errorf("sent message picked by random id: %+v %v", got, err)
	}
	// The mock cannot echo the random id of a request, so through the
	// whole path the answer has none: the outgoing message is taken.
	mock.Expect().ThenResult(&tg.Updates{
		Updates: []tg.UpdateClass{others, mine},
		Users:   []tg.UserClass{&tg.User{ID: 5, AccessHash: 55, FirstName: "Bo"}}, Chats: []tg.ChatClass{}, Date: 1700000001,
	})
	msg, err = c.SendText(context.Background(), channel(20), "to the club", 0)
	if err != nil || msg.ID != 71 || msg.From != user(testSelf) {
		t.Fatalf("sent to a supergroup: %+v %v", msg, err)
	}
	if _, ok := c.Peer(user(5)); !ok {
		t.Error("peers of the answer were not remembered")
	}

	// Nothing is sent for an empty text or to a peer never seen.
	if _, err := c.SendText(context.Background(), user(1), "  ", 0); err == nil {
		t.Error("empty text accepted")
	}
	if _, err := c.SendText(context.Background(), user(404), "hi", 0); !errors.Is(err, ErrPeerNotFound) {
		t.Errorf("unknown peer: %v", err)
	}
	// Sent all the same: said so, for a caller that would send it again.
	if _, err := c.sent(&tg.Updates{}, 1, user(1), "x", 0); !errors.Is(err, ErrSent) {
		t.Errorf("an answer without the message: %v", err)
	}
}

// A draft is saved as text (and optional reply_to) for one chat, and taken
// away as an empty one; nothing else is asked of Telegram for it.
func TestSaveDraft(t *testing.T) {
	mock := tgmock.NewRequire(t)
	c, _ := newTestClient(t, mock)
	c.peers.upsert([]Peer{{PeerID: user(1), Kind: KindUser, AccessHash: 11, FirstName: "Ada"}})
	for _, tc := range []struct {
		text    string
		replyTo int
	}{{"lunch at one?", 0}, {"re: lunch", 42}, {"", 0}} {
		mock.ExpectFunc(func(b bin.Encoder) {
			req, ok := b.(*tg.MessagesSaveDraftRequest)
			if !ok {
				t.Fatalf("request %T", b)
			}
			diff(t, req.Peer, tg.InputPeerClass(&tg.InputPeerUser{UserID: 1, AccessHash: 11}))
			if req.Message != tc.text || len(req.Entities) != 0 || req.Media != nil {
				t.Errorf("request: %+v", req)
			}
			if tc.replyTo > 0 {
				if r, ok := req.ReplyTo.(*tg.InputReplyToMessage); !ok || r.ReplyToMsgID != tc.replyTo {
					t.Errorf("reply_to = %#v, want %d", req.ReplyTo, tc.replyTo)
				}
			} else if req.ReplyTo != nil {
				t.Errorf("unexpected reply_to = %#v", req.ReplyTo)
			}
		}).ThenTrue()
		if err := c.SaveDraft(context.Background(), user(1), tc.text, tc.replyTo); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.SaveDraft(context.Background(), user(404), "hi", 0); !errors.Is(err, ErrPeerNotFound) {
		t.Errorf("unknown peer: %v", err)
	}
}

// A chat's draft as Telegram has it now is asked for that chat alone: its
// text, optional reply_to, none, and no answer for the chat, which is not "none".
func TestDraft(t *testing.T) {
	mock := tgmock.NewRequire(t)
	c, _ := newTestClient(t, mock)
	c.peers.upsert([]Peer{{PeerID: user(1), Kind: KindUser, AccessHash: 11, FirstName: "Ada"}})
	asked := func(b bin.Encoder) {
		req, ok := b.(*tg.MessagesGetPeerDialogsRequest)
		if !ok {
			t.Fatalf("request %T", b)
		}
		diff(t, req.Peers, []tg.InputDialogPeerClass{&tg.InputDialogPeer{Peer: &tg.InputPeerUser{UserID: 1, AccessHash: 11}}})
	}
	for _, c2 := range []struct {
		draft   tg.DraftMessageClass
		text    string
		replyTo int
		at      int64
	}{
		{&tg.DraftMessage{Message: "lunch at one?", Date: 1700000000}, "lunch at one?", 0, 1700000000},
		{&tg.DraftMessage{Message: "replying", ReplyTo: &tg.InputReplyToMessage{ReplyToMsgID: 55}, Date: 1700000000}, "replying", 55, 1700000000},
		{&tg.DraftMessageEmpty{Date: 1700000001}, "", 0, 1700000001},
		{nil, "", 0, 0},
	} {
		d := &tg.Dialog{Peer: &tg.PeerUser{UserID: 1}}
		if c2.draft != nil {
			d.SetDraft(c2.draft)
		}
		mock.ExpectFunc(asked).ThenResult(&tg.MessagesPeerDialogs{Dialogs: []tg.DialogClass{d}})
		text, replyTo, at, err := c.Draft(context.Background(), user(1))
		if err != nil || text != c2.text || replyTo != c2.replyTo || (c2.at == 0) != at.IsZero() || (c2.at != 0 && at.Unix() != c2.at) {
			t.Errorf("draft %v: %q reply=%d at %v (%v)", c2.draft, text, replyTo, at, err)
		}
	}
	mock.ExpectFunc(asked).ThenResult(&tg.MessagesPeerDialogs{})
	if _, _, _, err := c.Draft(context.Background(), user(1)); err == nil {
		t.Error("an answer without the chat was taken for a chat without a draft")
	}
	if _, _, _, err := c.Draft(context.Background(), user(404)); !errors.Is(err, ErrPeerNotFound) {
		t.Errorf("unknown peer: %v", err)
	}
}

// A send refused with a flood wait is waited out and sent once more with
// the same random id, so Telegram cannot deliver it twice.
func TestSendWaitsOutFlood(t *testing.T) {
	mock := tgmock.NewRequire(t)
	c, s := newTestClient(t, mock)
	var ids []int64
	record := func(b bin.Encoder) { ids = append(ids, b.(*tg.MessagesSendMessageRequest).RandomID) }
	mock.ExpectFunc(record).ThenFlood(7)
	mock.ExpectFunc(record).ThenResult(&tg.UpdateShortSentMessage{Out: true, ID: 5, Date: 1700000000})
	if _, err := c.SendText(context.Background(), chat(10), "hi", 0); err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 || ids[0] != ids[1] {
		t.Errorf("random ids across the retry: %v", ids)
	}
	diff(t, s.all(), []time.Duration{8 * time.Second})

	mock.Expect().ThenFlood(3600)
	_, err := c.SendText(context.Background(), chat(10), "hi", 0)
	var flood *FloodWaitError
	if !errors.As(err, &flood) || flood.Wait != time.Hour || flood.Method != "messages.sendMessage" {
		t.Errorf("long flood wait: %v", err)
	}
}

// png and jpeg are the smallest files the content sniffing tells apart.
var (
	pngBytes  = append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0}, 64)...)
	jpegBytes = append([]byte("\xff\xd8\xff\xe0"), bytes.Repeat([]byte{0}, 64)...)
)

func TestSendFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	sentPhoto := &tg.UpdateShortSentMessage{Out: true, ID: 80, Date: 1700000000, Media: &tg.MessageMediaPhoto{Photo: photo(false)}}
	sentDoc := &tg.UpdateShortSentMessage{Out: true, ID: 81, Date: 1700000000, Media: &tg.MessageMediaDocument{
		Document: document(&tg.DocumentAttributeFilename{FileName: "notes.pdf"}),
	}}
	upload := func(mock *tgmock.Mock, name string) {
		mock.ExpectFunc(func(b bin.Encoder) {
			part, ok := b.(*tg.UploadSaveFilePartRequest)
			if !ok || part.FilePart != 0 || len(part.Bytes) == 0 {
				t.Errorf("upload request for %s: %T", name, b)
			}
		}).ThenTrue()
	}

	t.Run("an image goes as a photo", func(t *testing.T) {
		mock := tgmock.NewRequire(t)
		c, _ := newTestClient(t, mock)
		upload(mock, "pic.png")
		mock.ExpectFunc(func(b bin.Encoder) {
			req := b.(*tg.MessagesSendMediaRequest)
			media, ok := req.Media.(*tg.InputMediaUploadedPhoto)
			if !ok || req.Message != "look" {
				t.Fatalf("media %T, caption %q", req.Media, req.Message)
			}
			if _, ttl := media.GetTTLSeconds(); ttl {
				t.Error("a sent photo was given a timer")
			}
			if f, ok := media.File.(*tg.InputFile); !ok || f.Name != "pic.png" || f.Parts != 1 {
				t.Errorf("uploaded file: %+v", media.File)
			}
		}).ThenResult(sentPhoto)
		msg, err := c.SendFile(context.Background(), chat(10), write("pic.png", pngBytes), "look", 0)
		if err != nil {
			t.Fatal(err)
		}
		if msg.ID != 80 || msg.Text != "look" || msg.Media == nil || msg.Media.Kind != MediaPhoto || !msg.Out {
			t.Errorf("sent message: %+v", msg)
		}
	})

	t.Run("anything else goes as a document with its name and optional reply_to", func(t *testing.T) {
		mock := tgmock.NewRequire(t)
		c, _ := newTestClient(t, mock)
		upload(mock, "notes.pdf")
		mock.ExpectFunc(func(b bin.Encoder) {
			req := b.(*tg.MessagesSendMediaRequest)
			media, ok := req.Media.(*tg.InputMediaUploadedDocument)
			if !ok {
				t.Fatalf("media %T", req.Media)
			}
			if media.MimeType != "application/pdf" || req.Message != "" {
				t.Errorf("mime %q caption %q", media.MimeType, req.Message)
			}
			if r, ok := req.ReplyTo.(*tg.InputReplyToMessage); !ok || r.ReplyToMsgID != 9 {
				t.Errorf("reply_to = %#v, want 9", req.ReplyTo)
			}
			diff(t, media.Attributes, []tg.DocumentAttributeClass{&tg.DocumentAttributeFilename{FileName: "notes.pdf"}})
		}).ThenResult(sentDoc)
		msg, err := c.SendFile(context.Background(), chat(10), write("notes.pdf", []byte("%PDF-1.7\n...")), "", 9)
		if err != nil {
			t.Fatal(err)
		}
		if msg.Media == nil || msg.Media.Kind != MediaDocument || msg.Media.Document.FileName != "notes.pdf" || msg.ReplyTo == nil || msg.ReplyTo.MessageID != 9 {
			t.Errorf("sent message: %+v", msg)
		}
	})

	t.Run("a photo Telegram refuses is sent as a document without a second upload", func(t *testing.T) {
		mock := tgmock.NewRequire(t)
		c, _ := newTestClient(t, mock)
		upload(mock, "wide.jpg")
		mock.ExpectFunc(func(b bin.Encoder) {
			if _, ok := b.(*tg.MessagesSendMediaRequest).Media.(*tg.InputMediaUploadedPhoto); !ok {
				t.Error("first attempt was not a photo")
			}
		}).ThenRPCErr(tgerr.New(400, "PHOTO_INVALID_DIMENSIONS"))
		mock.ExpectFunc(func(b bin.Encoder) {
			media, ok := b.(*tg.MessagesSendMediaRequest).Media.(*tg.InputMediaUploadedDocument)
			if !ok || media.MimeType != "image/jpeg" {
				t.Errorf("second attempt: %+v", b)
			}
		}).ThenResult(sentDoc)
		if _, err := c.SendFile(context.Background(), chat(10), write("wide.jpg", jpegBytes), "", 0); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("a missing file sends nothing", func(t *testing.T) {
		mock := tgmock.NewRequire(t)
		c, _ := newTestClient(t, mock)
		if _, err := c.SendFile(context.Background(), chat(10), filepath.Join(dir, "absent.bin"), "", 0); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("err = %v", err)
		}
		if _, err := c.SendFile(context.Background(), chat(10), dir, "", 0); err == nil {
			t.Error("a directory was accepted")
		}
	})
}

func TestDownload(t *testing.T) {
	t.Parallel()
	content := bytes.Repeat([]byte("telegram file "), 5000) // 70 kB
	fileResult := func(chunk []byte) *tg.UploadFile {
		return &tg.UploadFile{Type: &tg.StorageFileJpeg{}, Mtime: 1700000000, Bytes: chunk}
	}
	// serve answers a stream of upload.getFile requests for content.
	serve := func(t *testing.T, mock *tgmock.Mock, check func(loc tg.InputFileLocationClass)) {
		t.Helper()
		// The file is smaller than one part, so one request fetches it.
		mock.ExpectFunc(func(b bin.Encoder) {
			req, ok := b.(*tg.UploadGetFileRequest)
			if !ok {
				t.Fatalf("request %T", b)
			}
			check(req.Location)
		}).ThenResult(fileResult(content))
	}

	t.Run("photo, largest size, to a path", func(t *testing.T) {
		mock := tgmock.NewRequire(t)
		c, s := newTestClient(t, mock)
		media := convertMedia(&tg.MessageMediaPhoto{Photo: photo(false)})
		serve(t, mock, func(loc tg.InputFileLocationClass) {
			diff(t, loc, tg.InputFileLocationClass(&tg.InputPhotoFileLocation{ID: 7, AccessHash: 70, FileReference: []byte("ref"), ThumbSize: "y"}))
		})
		dir := t.TempDir()
		path := filepath.Join(dir, "photo.jpg")
		if err := c.DownloadFile(context.Background(), media.Photo.File, path); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(got, content) {
			t.Fatalf("downloaded %d bytes, want %d (%v)", len(got), len(content), err)
		}
		entries, _ := os.ReadDir(dir)
		if len(entries) != 1 {
			t.Errorf("temporary file left beside the download: %v", entries)
		}
		if len(s.all()) != 0 {
			t.Errorf("file parts were rate limited: %v", s.all())
		}
	})

	t.Run("document", func(t *testing.T) {
		mock := tgmock.NewRequire(t)
		c, _ := newTestClient(t, mock)
		media := convertMedia(&tg.MessageMediaDocument{Document: document(&tg.DocumentAttributeVideo{})})
		dir := t.TempDir()
		serve(t, mock, func(loc tg.InputFileLocationClass) {
			diff(t, loc, tg.InputFileLocationClass(&tg.InputDocumentFileLocation{ID: 9, AccessHash: 90, FileReference: []byte("dref")}))
		})
		if err := c.DownloadFile(context.Background(), media.Document.File, filepath.Join(dir, "clip.mp4")); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("self-destructing media is never requested", func(t *testing.T) {
		mock := tgmock.NewRequire(t) // any request fails the test
		c, _ := newTestClient(t, mock)
		ttl := &tg.MessageMediaPhoto{Photo: photo(true)}
		ttl.SetTTLSeconds(30)
		media := convertMedia(ttl)
		path := filepath.Join(t.TempDir(), "secret.jpg")
		// Its file reference is gone, so there is nothing to ask for.
		if err := c.DownloadFile(context.Background(), media.Photo.File, path); !errors.Is(err, ErrNoFile) {
			t.Errorf("DownloadFile = %v", err)
		}
		once := &tg.MessageMediaDocument{Document: document(&tg.DocumentAttributeVideo{})}
		once.SetTTLSeconds(0x7fffffff)
		if err := c.DownloadFile(context.Background(), convertMedia(once).Document.File, path); !errors.Is(err, ErrNoFile) {
			t.Errorf("DownloadFile of a view-once video = %v", err)
		}
		if _, err := os.Stat(path); err == nil {
			t.Error("a file was written")
		}
	})

	t.Run("nothing to download", func(t *testing.T) {
		c, _ := newTestClient(t, tgmock.NewRequire(t))
		if err := c.DownloadFile(context.Background(), FileRef{}, "x"); !errors.Is(err, ErrNoFile) {
			t.Errorf("no file reference: %v", err)
		}
	})

	t.Run("expired file reference leaves no file", func(t *testing.T) {
		mock := tgmock.NewRequire(t)
		c, _ := newTestClient(t, mock)
		mock.Expect().ThenRPCErr(tgerr.New(400, "FILE_REFERENCE_EXPIRED"))
		dir := t.TempDir()
		err := c.DownloadFile(context.Background(), convertMedia(&tg.MessageMediaPhoto{Photo: photo(false)}).Photo.File, filepath.Join(dir, "p.jpg"))
		if !errors.Is(err, ErrFileReferenceExpired) {
			t.Errorf("err = %v", err)
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 0 {
			t.Errorf("files left after a failed download: %v", entries)
		}
	})
}

func TestResolve(t *testing.T) {
	mock := tgmock.NewRequire(t)
	c, _ := newTestClient(t, mock)
	ada := Peer{PeerID: user(1), Kind: KindUser, AccessHash: 11, FirstName: "Ada", LastName: "Quill", Username: "AdaQ", Phone: "15550100"}
	news := Peer{PeerID: channel(20), Kind: KindChannel, AccessHash: 200, Title: "News", Username: "news", Public: true}
	family := Peer{PeerID: chat(10), Kind: KindGroup, Title: "Family"}
	family2 := Peer{PeerID: channel(21), Kind: KindSupergroup, AccessHash: 210, Title: "Family"}
	lower := Peer{PeerID: chat(11), Kind: KindGroup, Title: "book club"}
	c.peers.upsert([]Peer{ada, news, family, family2, lower})
	ctx := context.Background()

	for target, want := range map[string]Peer{
		"user:1":            ada,
		"channel:20":        news,
		"@adaq":             ada,
		"@news":             news,
		"https://t.me/news": news,
		"t.me/AdaQ/":        ada,
		"+1 555 0100":       ada,
		"1555-0100":         ada,
		"Ada Quill":         ada,
		"News":              news,
		"Book Club":         lower, // no exact match, so case is ignored
		"  book club ":      lower,
		"news":              news, // a title match first, then a username
	} {
		got, err := c.Resolve(ctx, target)
		if err != nil || got != want {
			t.Errorf("Resolve(%q) = %+v, %v; want %v", target, got, err, want.PeerID)
		}
	}

	var ambiguous *AmbiguousPeerError
	if _, err := c.Resolve(ctx, "Family"); !errors.As(err, &ambiguous) || len(ambiguous.Matches) != 2 {
		t.Errorf("two chats named Family: %v", err)
	}
	for _, target := range []string{"", "user:404", "No Such Chat"} {
		if _, err := c.Resolve(ctx, target); !errors.Is(err, ErrPeerNotFound) {
			t.Errorf("Resolve(%q) = %v", target, err)
		}
	}
	if me, err := c.Resolve(ctx, "me"); err != nil || me.PeerID != user(testSelf) {
		t.Errorf("me = %+v %v", me, err)
	}

	// A username never seen is asked from Telegram, once: the answer is
	// remembered.
	mock.ExpectCall(&tg.ContactsResolveUsernameRequest{Username: "librarian"}).ThenResult(&tg.ContactsResolvedPeer{
		Peer:  &tg.PeerUser{UserID: 5},
		Users: []tg.UserClass{&tg.User{ID: 5, AccessHash: 55, FirstName: "Lib", Username: "librarian"}},
		Chats: []tg.ChatClass{},
	})
	for range 2 {
		got, err := c.Resolve(ctx, "@librarian")
		if err != nil || got.PeerID != user(5) || got.AccessHash != 55 {
			t.Fatalf("resolved = %+v %v", got, err)
		}
	}
	mock.ExpectCall(&tg.ContactsResolvePhoneRequest{Phone: "15550199"}).ThenRPCErr(tgerr.New(400, "PHONE_NOT_OCCUPIED"))
	if _, err := c.Resolve(ctx, "+15550199"); !errors.Is(err, ErrPeerNotFound) {
		t.Errorf("unknown phone: %v", err)
	}
	mock.ExpectCall(&tg.ContactsResolveUsernameRequest{Username: "nobody_here"}).ThenRPCErr(tgerr.New(400, "USERNAME_NOT_OCCUPIED"))
	if _, err := c.Resolve(ctx, "nobody_here"); !errors.Is(err, ErrPeerNotFound) {
		t.Errorf("unknown username: %v", err)
	}

	// Offline, only what is known resolves; nothing is asked.
	c.setLive(nil)
	if got, err := c.Resolve(ctx, "@news"); err != nil || got != news {
		t.Errorf("offline @news: %+v %v", got, err)
	}
	if _, err := c.Resolve(ctx, "@stranger"); !errors.Is(err, ErrPeerNotFound) {
		t.Errorf("offline unknown: %v", err)
	}
}
