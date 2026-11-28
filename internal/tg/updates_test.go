package tg

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram/updates"
	"github.com/gotd/td/tg"
)

// fakeServer answers the three requests gotd's updates manager makes, so the
// whole path from saved state to delivered events runs without a network.
type fakeServer struct {
	t  *testing.T
	mu sync.Mutex
	// state is what updates.getState answers.
	state tg.UpdatesState
	// difference answers updates.getDifference for the pts asked from.
	difference map[int]tg.UpdatesDifferenceClass
	// channelDifference answers updates.getChannelDifference per channel.
	channelDifference map[int64]tg.UpdatesChannelDifferenceClass
	asked             []string
}

func (f *fakeServer) Invoke(_ context.Context, input bin.Encoder, output bin.Decoder) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	var result bin.Encoder
	switch req := input.(type) {
	case *tg.UpdatesGetStateRequest:
		f.asked = append(f.asked, "state")
		result = &f.state
	case *tg.UpdatesGetDifferenceRequest:
		f.asked = append(f.asked, fmt.Sprint("difference from pts ", req.Pts))
		result = &tg.UpdatesDifferenceEmpty{Date: f.state.Date, Seq: f.state.Seq}
		if d, ok := f.difference[req.Pts]; ok {
			result = d
		}
	case *tg.UpdatesGetChannelDifferenceRequest:
		id := req.Channel.(*tg.InputChannel).ChannelID
		f.asked = append(f.asked, fmt.Sprint("channel ", id, " difference from pts ", req.Pts))
		result = &tg.UpdatesChannelDifferenceEmpty{Final: true, Pts: req.Pts}
		if d, ok := f.channelDifference[id]; ok {
			result = d
			delete(f.channelDifference, id)
		}
	default:
		f.t.Errorf("unexpected request %T", input)
		return errors.New("unexpected request")
	}
	buf := new(bin.Buffer)
	if err := result.Encode(buf); err != nil {
		return err
	}
	return output.Decode(buf)
}

func (f *fakeServer) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.asked...)
}

// session runs a dispatcher over the fake server until collect has seen
// want events (or a handler error ends it), and returns the events.
func runUpdates(t *testing.T, dir string, srv *fakeServer, want int, handler func(Event) error, during func(d *dispatcher), settle ...func() bool) ([]Event, error) {
	t.Helper()
	var settled func() bool
	if len(settle) > 0 {
		settled = settle[0]
	}
	c, err := New(testOptions(dir))
	if err != nil {
		t.Fatal(err)
	}
	c.self, c.authed = Self{ID: testSelf}, true
	var (
		mu     sync.Mutex
		events []Event
	)
	enough := make(chan struct{})
	d := newDispatcher(c, func(_ context.Context, ev Event) error {
		mu.Lock()
		defer mu.Unlock()
		if handler != nil {
			if err := handler(ev); err != nil {
				return err
			}
		}
		events = append(events, ev)
		if len(events) == want {
			close(enough)
		}
		return nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	err = d.run(ctx, tg.NewClient(srv), testSelf, func(ctx context.Context) error {
		if during != nil {
			during(d)
		}
		select {
		case <-enough:
		case <-ctx.Done():
			return ctx.Err()
		}
		// The manager saves its state after the handler has taken a whole
		// batch: a run that stopped the moment the last event arrived
		// could end before that, as a real one stopped then would (and
		// would be redelivered the batch). The tests that read the saved
		// state wait for it here instead.
		for settled != nil && !settled() {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(2 * time.Millisecond):
			}
		}
		return nil
	})
	if herr := d.failure(); herr != nil {
		err = herr
	}
	mu.Lock()
	defer mu.Unlock()
	return events, err
}

func savedState(t *testing.T, dir string) updates.State {
	t.Helper()
	state, found, err := openUpdateState(dir, nolog).GetState(context.Background(), testSelf)
	if err != nil || !found {
		t.Fatalf("saved state: found=%v err=%v", found, err)
	}
	return state
}

func TestUpdatesAcrossRestarts(t *testing.T) {
	dir := t.TempDir()
	ada := &tg.User{ID: 7, AccessHash: 77, FirstName: "Ada"}
	srv := &fakeServer{t: t, state: tg.UpdatesState{Pts: 10, Qts: 0, Date: 1700000000, Seq: 1}}

	// First run: no saved state. The manager takes the current one from
	// the server and says so; then a live message arrives.
	events, err := runUpdates(t, dir, srv, 2, nil, func(d *dispatcher) {
		err := d.mgr.Handle(context.Background(), &tg.Updates{
			Updates: []tg.UpdateClass{&tg.UpdateNewMessage{
				Message: textMessage(100, &tg.PeerUser{UserID: 7}, 1700000010, "live"), Pts: 11, PtsCount: 1,
			}},
			Users: []tg.UserClass{ada}, Date: 1700000010,
		})
		if err != nil {
			t.Error(err)
		}
	}, func() bool {
		state, found, err := openUpdateState(dir, nolog).GetState(context.Background(), testSelf)
		return err == nil && found && state.Pts == 11
	})
	if err != nil {
		t.Fatalf("first run: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("first run events: %+v", events)
	}
	if _, ok := events[0].(AccountGap); !ok {
		t.Errorf("first event %T, want AccountGap for a start without saved state", events[0])
	}
	live, ok := events[1].(NewMessage)
	if !ok || live.Message.Text != "live" || live.Message.From != user(7) || len(live.Peers) != 1 || live.Peers[0].FirstName != "Ada" {
		t.Errorf("live message: %+v", events[1])
	}
	diff(t, savedState(t, dir).Pts, 11)

	// While the tool is not running: two messages, a read receipt on
	// another device, and a deletion.
	srv.state = tg.UpdatesState{Pts: 15, Qts: 0, Date: 1700000900, Seq: 2}
	srv.difference = map[int]tg.UpdatesDifferenceClass{11: &tg.UpdatesDifference{
		NewMessages: []tg.MessageClass{
			textMessage(101, &tg.PeerUser{UserID: 7}, 1700000500, "missed one"),
			textMessage(102, &tg.PeerUser{UserID: 7}, 1700000600, "missed two"),
		},
		OtherUpdates: []tg.UpdateClass{
			&tg.UpdateReadHistoryInbox{Peer: &tg.PeerUser{UserID: 7}, MaxID: 101, StillUnreadCount: 1, Pts: 14, PtsCount: 1},
			&tg.UpdateDeleteMessages{Messages: []int{100}, Pts: 15, PtsCount: 1},
		},
		Users: []tg.UserClass{&tg.User{ID: 7, AccessHash: 77, FirstName: "Ada", LastName: "Quill"}},
		State: srv.state,
	}}

	// Second run, but the caller fails to save the second message: the run
	// stops with that error and the state must not move past it.
	boom := errors.New("disk full")
	events, err = runUpdates(t, dir, srv, 99, func(ev Event) error {
		if m, ok := ev.(NewMessage); ok && m.Message.ID == 102 {
			return boom
		}
		return nil
	}, nil)
	if !errors.Is(err, boom) {
		t.Fatalf("run with a failing handler returned %v", err)
	}
	if got := savedState(t, dir).Pts; got != 11 {
		t.Fatalf("state advanced to pts %d past an update the handler refused", got)
	}
	// What it did accept before failing: the sender's new name, which is
	// reported once, and the first message.
	if len(events) != 2 {
		t.Fatalf("events before the failure: %+v", events)
	}
	if ch, ok := events[0].(PeerChanged); !ok || ch.Old.Name() != "Ada" || ch.Peer.Name() != "Ada Quill" {
		t.Errorf("rename event: %+v", events[0])
	}

	// Third run: everything missed is delivered again from the start, in
	// order, including the message the failed run had already accepted.
	events, err = runUpdates(t, dir, srv, 4, nil, nil, func() bool {
		state, found, err := openUpdateState(dir, nolog).GetState(context.Background(), testSelf)
		return err == nil && found && state.Pts == 15
	})
	if err != nil {
		t.Fatalf("third run: %v", err)
	}
	var got []string
	for _, ev := range events {
		switch ev := ev.(type) {
		case NewMessage:
			got = append(got, "message "+ev.Message.Text)
		case ReadInbox:
			got = append(got, fmt.Sprint("read up to ", ev.MaxID, ", ", ev.StillUnread, " unread"))
		case DeletedMessages:
			got = append(got, fmt.Sprint("deleted ", ev.IDs, " in channel ", ev.ChannelID))
		default:
			got = append(got, fmt.Sprintf("%T", ev))
		}
	}
	diff(t, got, []string{
		"message missed one",
		"message missed two",
		"read up to 101, 1 unread",
		"deleted [100] in channel 0",
	})
	diff(t, savedState(t, dir), updates.State{Pts: 15, Qts: 0, Date: 1700000900, Seq: 2})
	asked := srv.requests()
	if asked[0] != "state" || asked[len(asked)-1] != "difference from pts 11" {
		t.Errorf("requests: %v", asked)
	}
}

func TestChannelGap(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	// A channel tracked in an earlier run: its pts is saved and its access
	// hash is in the peer store.
	state := openUpdateState(dir, nolog)
	if err := state.SetState(ctx, testSelf, updates.State{Pts: 10, Date: 1700000000, Seq: 1}); err != nil {
		t.Fatal(err)
	}
	if err := state.SetChannelPts(ctx, testSelf, 20, 500); err != nil {
		t.Fatal(err)
	}
	peers, err := openPeerStore(dir, nolog)
	if err != nil {
		t.Fatal(err)
	}
	peers.upsert([]Peer{{PeerID: channel(20), Kind: KindChannel, AccessHash: 200, Title: "News"}})

	dialog := &tg.Dialog{Peer: &tg.PeerChannel{ChannelID: 20}, TopMessage: 9000}
	dialog.SetPts(8000)
	srv := &fakeServer{
		t: t, state: tg.UpdatesState{Pts: 10, Date: 1700000000, Seq: 1},
		channelDifference: map[int64]tg.UpdatesChannelDifferenceClass{20: &tg.UpdatesChannelDifferenceTooLong{
			Final: true, Dialog: dialog,
			Messages: []tg.MessageClass{
				&tg.Message{ID: 9000, Post: true, PeerID: &tg.PeerChannel{ChannelID: 20}, Date: 1700009000, Message: "latest"},
				&tg.Message{ID: 8999, Post: true, PeerID: &tg.PeerChannel{ChannelID: 20}, Date: 1700008999, Message: "before it"},
			},
			Chats: []tg.ChatClass{&tg.Channel{ID: 20, AccessHash: 200, Title: "News", Broadcast: true, Photo: &tg.ChatPhotoEmpty{}}},
		}},
	}
	events, err := runUpdates(t, dir, srv, 1, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("events: %+v", events)
	}
	gap, ok := events[0].(ChannelGap)
	if !ok {
		t.Fatalf("event %T, want ChannelGap", events[0])
	}
	if gap.Channel != channel(20) || gap.FromPts != 500 || gap.ToPts != 8000 || gap.TopMessage != 9000 {
		t.Errorf("gap = %+v", gap)
	}
	if len(gap.Messages) != 2 || gap.Messages[0].Text != "latest" || gap.Messages[0].From != channel(20) {
		t.Errorf("gap messages: %+v", gap.Messages)
	}
	if len(gap.Peers) != 1 || gap.Peers[0].Title != "News" {
		t.Errorf("gap peers: %+v", gap.Peers)
	}
	// The channel was asked about from its saved pts, with the hash from
	// the peer store.
	found := false
	for _, r := range srv.requests() {
		found = found || r == "channel 20 difference from pts 500"
	}
	if !found {
		t.Errorf("requests: %v", srv.requests())
	}
}

func TestDispatcherEvents(t *testing.T) {
	c, _ := newTestClient(t, invokeFunc(func(context.Context, bin.Encoder, bin.Decoder) error { return nil }))
	var events []Event
	d := newDispatcher(c, func(_ context.Context, ev Event) error {
		events = append(events, ev)
		return nil
	})
	ctx := context.Background()
	c.peers.upsert([]Peer{{PeerID: user(7), Kind: KindUser, AccessHash: 77, FirstName: "Ada", Username: "ada", Phone: "15550100"}})

	// A rename carries only the name; the rest of the record is kept.
	rename := &tg.UpdateUserName{UserID: 7, FirstName: "Ada", LastName: "Quill", Usernames: []tg.Username{{Username: "adaq", Active: true}}}
	if err := d.handle(ctx, &tg.UpdateShort{Update: rename, Date: 1}); err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("events after rename: %+v", events)
	}
	changed := events[0].(PeerChanged)
	want := Peer{PeerID: user(7), Kind: KindUser, AccessHash: 77, FirstName: "Ada", LastName: "Quill", Username: "adaq", Phone: "15550100"}
	if changed.Old.Username != "ada" || changed.Peer != want {
		t.Errorf("rename event: %+v", changed)
	}
	if p, _ := c.Peer(user(7)); p != want {
		t.Errorf("stored after rename: %+v", p)
	}

	// A group title change shows up as the service message and as the
	// changed record, record first.
	c.peers.upsert([]Peer{{PeerID: chat(10), Kind: KindGroup, Title: "Trip"}})
	events = nil
	err := d.handle(ctx, &tg.UpdatesCombined{
		Updates: []tg.UpdateClass{&tg.UpdateNewMessage{Message: &tg.MessageService{
			ID: 5, PeerID: &tg.PeerChat{ChatID: 10}, FromID: &tg.PeerUser{UserID: 7}, Date: 1700000000,
			Action: &tg.MessageActionChatEditTitle{Title: "Trip 2026"},
		}}},
		Chats: []tg.ChatClass{&tg.Chat{ID: 10, Title: "Trip 2026"}},
	})
	if err != nil || len(events) != 2 {
		t.Fatalf("title change: %+v %v", events, err)
	}
	if ch, ok := events[0].(PeerChanged); !ok || ch.Old.Title != "Trip" || ch.Peer.Title != "Trip 2026" {
		t.Errorf("first event: %+v", events[0])
	}
	if m, ok := events[1].(NewMessage); !ok || m.Message.Action == nil || m.Message.Action.Title != "Trip 2026" {
		t.Errorf("second event: %+v", events[1])
	}

	// Connection changes are queued, never delivered from gotd's callback.
	events = nil
	d.connection(telegramReady())
	if len(events) != 0 || len(d.conn) != 1 {
		t.Errorf("connection event delivered inline: %v, queued %d", events, len(d.conn))
	}
	if ev := <-d.conn; ev.State != Connected {
		t.Errorf("queued %v", ev)
	}

	// A handler error stops the batch where it happened.
	stop := errors.New("stop")
	failing := newDispatcher(c, func(context.Context, Event) error { return stop })
	err = failing.handle(ctx, &tg.Updates{Updates: []tg.UpdateClass{
		&tg.UpdateDeleteMessages{Messages: []int{1}}, &tg.UpdateDeleteMessages{Messages: []int{2}},
	}})
	if err != stop {
		t.Errorf("handler error not returned: %v", err)
	}
}

// A request result that carries updates feeds the manager, and a manager
// that refuses it must not turn a sent message into a failed request.
func TestResultUpdates(t *testing.T) {
	var passed []tg.UpdatesClass
	refuse := false
	mw := resultUpdates{logf: nolog, handle: func(_ context.Context, u tg.UpdatesClass) error {
		passed = append(passed, u)
		if refuse {
			return updates.ErrStopped
		}
		return nil
	}}
	short := &tg.UpdateShortSentMessage{ID: 5}
	inv := mw.Handle(invokeFunc(func(_ context.Context, _ bin.Encoder, out bin.Decoder) error {
		if box, ok := out.(*tg.UpdatesBox); ok {
			box.Updates = short
		}
		return nil
	}))
	ctx := context.Background()
	if err := inv.Invoke(ctx, &tg.MessagesSendMessageRequest{}, &tg.UpdatesBox{}); err != nil || len(passed) != 1 || passed[0] != short {
		t.Fatalf("result not passed on: %v %v", passed, err)
	}
	refuse = true
	if err := inv.Invoke(ctx, &tg.MessagesSendMessageRequest{}, &tg.UpdatesBox{}); err != nil {
		t.Errorf("a successful send failed because of the updates manager: %v", err)
	}
	if err := inv.Invoke(ctx, &tg.MessagesGetHistoryRequest{}, &tg.MessagesMessagesBox{}); err != nil || len(passed) != 2 {
		t.Errorf("a result without updates was passed on: %d %v", len(passed), err)
	}
}
