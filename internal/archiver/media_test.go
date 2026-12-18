package archiver

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/types"
)

func TestRetryFromPhoneLimitsConcurrency(t *testing.T) {
	a, _ := newTestArchiver(t)
	defer a.Close()

	var cur, peak, total atomic.Int32
	entered := make(chan struct{}, mediaWorkers)
	release := make(chan struct{})
	a.media.sendMediaRetry = func(ctx context.Context, info *types.MessageInfo, _ []byte) error {
		n := cur.Add(1)
		for {
			old := peak.Load()
			if n <= old || peak.CompareAndSwap(old, n) {
				break
			}
		}
		total.Add(1)
		entered <- struct{}{}
		defer cur.Add(-1)
		select {
		case <-release:
			return errors.New("stop")
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	var wg sync.WaitGroup
	for i := range mediaWorkers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p := &pendingMedia{Chat: dana, WAChat: dana, ID: fmt.Sprintf("M%d", i), TS: 1700000000 + int64(i)}
			_ = a.media.retryFromPhone(context.Background(), 5*time.Second, p, "")
		}()
	}

	// Wait until the semaphore is full, then confirm no 3rd worker enters.
	for range phoneRetryLimit {
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for phone retry slots to fill")
		}
	}
	select {
	case <-entered:
		t.Fatalf("more than %d concurrent phone retries entered", phoneRetryLimit)
	case <-time.After(30 * time.Millisecond):
	}

	// A caller whose context is cancelled while queued must return immediately.
	waitCtx, cancel := context.WithCancel(context.Background())
	cancel()
	err := a.media.retryFromPhone(waitCtx, 5*time.Second, &pendingMedia{Chat: dana, WAChat: dana, ID: "CANCEL"}, "")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled waiter err = %v, want context.Canceled", err)
	}

	close(release)
	wg.Wait()

	if got := peak.Load(); got != phoneRetryLimit {
		t.Errorf("peak concurrent phone retries = %d, want %d", got, phoneRetryLimit)
	}
	if got := total.Load(); got != mediaWorkers {
		t.Errorf("total phone retries = %d, want %d", got, mediaWorkers)
	}
}
