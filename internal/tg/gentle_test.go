package tg

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

// floodInvoker refuses the first len(waits) calls with FLOOD_WAIT.
type floodInvoker struct {
	waits []int
	typ   string
	calls int
}

func (f *floodInvoker) Invoke(context.Context, bin.Encoder, bin.Decoder) error {
	f.calls++
	if f.calls <= len(f.waits) {
		typ := f.typ
		if typ == "" {
			typ = "FLOOD_WAIT"
		}
		return tgerr.New(420, typ+"_"+strconv.Itoa(f.waits[f.calls-1]))
	}
	return nil
}

func TestFloodWait(t *testing.T) {
	history := &tg.MessagesGetHistoryRequest{Peer: &tg.InputPeerSelf{}}
	tests := []struct {
		name      string
		inv       *floodInvoker
		input     bin.Encoder
		wantCalls int
		wantSleep []time.Duration
		wantWait  time.Duration // of the *FloodWaitError; zero for success
	}{
		{"no flood", &floodInvoker{}, history, 1, nil, 0},
		{"waits and retries", &floodInvoker{waits: []int{3}}, history, 2, []time.Duration{4 * time.Second}, 0},
		{"waits twice", &floodInvoker{waits: []int{3, 20}}, history, 3, []time.Duration{4 * time.Second, 21 * time.Second}, 0},
		{"premium flood wait too", &floodInvoker{waits: []int{5}, typ: "FLOOD_PREMIUM_WAIT"}, history, 2, []time.Duration{6 * time.Second}, 0},
		{"at the bound", &floodInvoker{waits: []int{60}}, history, 2, []time.Duration{61 * time.Second}, 0},
		{"beyond the bound", &floodInvoker{waits: []int{61}}, history, 1, nil, 61 * time.Second},
		{"a day", &floodInvoker{waits: []int{86400}}, history, 1, nil, 24 * time.Hour},
		{"gives up after three waits", &floodInvoker{waits: []int{1, 1, 1, 1, 1}}, history, 4,
			[]time.Duration{2 * time.Second, 2 * time.Second, 2 * time.Second}, time.Second},
		{"sign-in is never retried", &floodInvoker{waits: []int{2}}, &tg.AuthSendCodeRequest{}, 1, nil, 2 * time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &sleeps{}
			f := &floodWaiter{max: time.Minute, sleep: s.sleep, logf: nolog}
			err := f.Handle(tt.inv).Invoke(context.Background(), tt.input, nil)
			if tt.inv.calls != tt.wantCalls {
				t.Errorf("%d calls, want %d", tt.inv.calls, tt.wantCalls)
			}
			diff(t, s.all(), tt.wantSleep)
			if tt.wantWait == 0 {
				if err != nil {
					t.Fatalf("err = %v", err)
				}
				return
			}
			var flood *FloodWaitError
			if !errors.As(err, &flood) {
				t.Fatalf("err = %v, want *FloodWaitError", err)
			}
			if flood.Wait != tt.wantWait || flood.Method != methodName(tt.input) {
				t.Errorf("flood = %+v", flood)
			}
			// gotd's own helpers still recognise it.
			if d, ok := tgerr.AsFloodWait(err); !ok || d != tt.wantWait {
				t.Errorf("AsFloodWait = %v %v", d, ok)
			}
		})
	}
	t.Run("other errors pass through", func(t *testing.T) {
		want := tgerr.New(400, "PEER_ID_INVALID")
		inv := tg.Invoker(invokeFunc(func(context.Context, bin.Encoder, bin.Decoder) error { return want }))
		s := &sleeps{}
		f := &floodWaiter{max: time.Minute, sleep: s.sleep, logf: nolog}
		if err := f.Handle(inv).Invoke(context.Background(), &tg.MessagesGetHistoryRequest{}, nil); err != want {
			t.Errorf("err = %v", err)
		}
		if len(s.all()) != 0 {
			t.Error("waited on an error that is not a flood wait")
		}
	})
}

func TestFloodWaitCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	inv := &floodInvoker{waits: []int{30}}
	f := &floodWaiter{max: time.Minute, logf: nolog, sleep: func(ctx context.Context, d time.Duration) error {
		cancel()
		return sleepContext(ctx, d)
	}}
	start := time.Now()
	err := f.Handle(inv).Invoke(ctx, &tg.MessagesGetHistoryRequest{}, nil)
	if !errors.Is(err, context.Canceled) || inv.calls != 1 {
		t.Errorf("err = %v after %d calls", err, inv.calls)
	}
	if time.Since(start) > 5*time.Second {
		t.Error("the wait was not interrupted")
	}
}

func TestFloodWaitSharedCooldown(t *testing.T) {
	var mu sync.Mutex
	now := time.Unix(1700000000, 0)
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	// Goroutine 1 hits FLOOD_WAIT_10 at t=0, setting notBefore=t+11s.
	// Goroutine 2 enters at t=2s and must sleep the remaining 9s before invoking.
	g1Sleeping := make(chan struct{})
	g1Release := make(chan struct{})
	var g2Sleeps []time.Duration
	var invokeTimes []time.Time
	g1 := true
	f := &floodWaiter{
		max:  time.Minute,
		now:  clock,
		logf: nolog,
		sleep: func(ctx context.Context, d time.Duration) error {
			mu.Lock()
			isFirst := g1
			if isFirst {
				g1 = false
			} else {
				g2Sleeps = append(g2Sleeps, d)
			}
			mu.Unlock()
			if isFirst {
				close(g1Sleeping)
				<-g1Release
				return nil
			}
			advance(d)
			return nil
		},
	}
	var calls int
	inv := f.Handle(invokeFunc(func(context.Context, bin.Encoder, bin.Decoder) error {
		mu.Lock()
		calls++
		c := calls
		invokeTimes = append(invokeTimes, now)
		mu.Unlock()
		if c == 1 {
			return tgerr.New(420, "FLOOD_WAIT_10")
		}
		return nil
	}))

	done1 := make(chan error, 1)
	go func() {
		done1 <- inv.Invoke(context.Background(), &tg.MessagesGetHistoryRequest{}, nil)
	}()
	<-g1Sleeping

	// Two seconds into the flood wait, a second goroutine tries to send a request.
	advance(2 * time.Second)
	if err := inv.Invoke(context.Background(), &tg.UploadGetFileRequest{}, nil); err != nil {
		t.Fatalf("second goroutine err = %v", err)
	}
	close(g1Release)
	if err := <-done1; err != nil {
		t.Fatalf("first goroutine err = %v", err)
	}
	diff(t, g2Sleeps, []time.Duration{9 * time.Second})
	if len(invokeTimes) != 3 || invokeTimes[1].Before(time.Unix(1700000000, 0).Add(11*time.Second)) {
		t.Fatalf("second goroutine invoked before shared cooldown elapsed: %v", invokeTimes)
	}

	// A flood wait beyond max returns *FloodWaitError without freezing unrelated calls.
	f2 := &floodWaiter{max: time.Minute, now: clock, sleep: (&sleeps{}).sleep, logf: nolog}
	longErr := f2.Handle(invokeFunc(func(context.Context, bin.Encoder, bin.Decoder) error {
		return tgerr.New(420, "FLOOD_WAIT_300")
	})).Invoke(context.Background(), &tg.MessagesGetHistoryRequest{}, nil)
	var flood *FloodWaitError
	if !errors.As(longErr, &flood) {
		t.Fatalf("long flood err = %v, want *FloodWaitError", longErr)
	}
	if !f2.notBefore.IsZero() {
		t.Errorf("long flood set shared notBefore = %v, want zero", f2.notBefore)
	}
}

type invokeFunc func(context.Context, bin.Encoder, bin.Decoder) error

func (f invokeFunc) Invoke(ctx context.Context, in bin.Encoder, out bin.Decoder) error {
	return f(ctx, in, out)
}

func TestRateLimiter(t *testing.T) {
	now := time.Unix(1700000000, 0)
	s := &sleeps{}
	l := &rateLimiter{interval: 400 * time.Millisecond, burst: 5, now: func() time.Time { return now }, sleep: s.sleep}
	ctx := context.Background()
	calls := 0
	inv := l.Handle(invokeFunc(func(context.Context, bin.Encoder, bin.Decoder) error { calls++; return nil }))
	request := &tg.MessagesGetHistoryRequest{}

	// A burst goes straight through, then requests are spaced.
	for range 8 {
		if err := inv.Invoke(ctx, request, nil); err != nil {
			t.Fatal(err)
		}
	}
	diff(t, s.all(), []time.Duration{400 * time.Millisecond, 800 * time.Millisecond, 1200 * time.Millisecond})

	// After a long pause the burst is back, but no larger than before.
	now = now.Add(time.Hour)
	s.list = nil
	for range 6 {
		if err := inv.Invoke(ctx, request, nil); err != nil {
			t.Fatal(err)
		}
	}
	diff(t, s.all(), []time.Duration{400 * time.Millisecond})

	// File parts are not paced: the download semaphore bounds them.
	s.list = nil
	for range 20 {
		if err := inv.Invoke(ctx, &tg.UploadGetFileRequest{}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.all()) != 0 || calls != 34 {
		t.Errorf("file parts were paced (%v) or calls lost (%d)", s.all(), calls)
	}

	// A cancelled context stops a waiting request before it is sent.
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := inv.Invoke(cancelled, request, nil); !errors.Is(err, context.Canceled) || calls != 34 {
		t.Errorf("cancelled request: err=%v calls=%d", err, calls)
	}
}
