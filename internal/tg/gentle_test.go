package tg

import (
	"context"
	"errors"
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
		return tgerr.New(420, typ+"_"+itoa(f.waits[f.calls-1]))
	}
	return nil
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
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

func TestOtherErrorsPassThrough(t *testing.T) {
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
