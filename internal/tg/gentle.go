package tg

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

// FloodWaitError is a request Telegram refused with a FLOOD_WAIT longer than
// this client is willing to wait out (maxFloodWait), or that kept
// being refused after waiting. The caller should stop what it was doing and
// try again no sooner than Wait from now.
type FloodWaitError struct {
	// Method is the refused method, for example "messages.getHistory".
	Method string
	// Wait is how long Telegram asked to wait.
	Wait time.Duration
	err  error
}

func (e *FloodWaitError) Error() string {
	return fmt.Sprintf("telegram asked to wait %s before calling %s again", e.Wait, e.Method)
}

func (e *FloodWaitError) Unwrap() error { return e.err }

// sleepFunc waits for d or until ctx is done. It is a seam for tests.
type sleepFunc func(ctx context.Context, d time.Duration) error

func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// methodName is the TL name of a request, such as "messages.getHistory".
func methodName(input bin.Encoder) string {
	if n, ok := input.(interface{ TypeName() string }); ok {
		return n.TypeName()
	}
	return fmt.Sprintf("%T", input)
}

// floodWaitRetries bounds how often one request is retried after waiting, so
// that a method Telegram keeps refusing cannot hold its caller forever.
const floodWaitRetries = 3

// floodWaiter waits out FLOOD_WAIT_x and retries, as Telegram's API terms
// ask: a client must back off for the time it is told, not hammer. Waits
// longer than max, and requests still refused after floodWaitRetries waits,
// fail with *FloodWaitError. Cooldowns are shared across every goroutine so
// parallel workers do not keep calling Telegram during an active flood wait.
type floodWaiter struct {
	max   time.Duration
	now   func() time.Time
	sleep sleepFunc
	logf  func(format string, args ...any)

	mu        sync.Mutex
	notBefore time.Time
}

func (f *floodWaiter) clock() time.Time {
	if f.now != nil {
		return f.now()
	}
	return time.Now()
}

func (f *floodWaiter) waitCooldown(ctx context.Context, sleptUntil *time.Time) error {
	for {
		f.mu.Lock()
		until := f.notBefore
		f.mu.Unlock()
		base := f.clock()
		if sleptUntil.After(base) {
			base = *sleptUntil
		}
		rem := until.Sub(base)
		if rem <= 0 {
			return ctx.Err()
		}
		if err := f.sleep(ctx, rem); err != nil {
			return err
		}
		*sleptUntil = until
	}
}

func (f *floodWaiter) extend(d time.Duration) (until time.Time, wait time.Duration) {
	now := f.clock()
	want := now.Add(d)
	f.mu.Lock()
	if want.After(f.notBefore) {
		f.notBefore = want
	}
	until = f.notBefore
	f.mu.Unlock()
	return until, until.Sub(now)
}

func (f *floodWaiter) Handle(next tg.Invoker) telegram.InvokeFunc {
	return func(ctx context.Context, input bin.Encoder, output bin.Decoder) error {
		var sleptUntil time.Time
		for attempt := 0; ; attempt++ {
			if err := f.waitCooldown(ctx, &sleptUntil); err != nil {
				return err
			}
			err := next.Invoke(ctx, input, output)
			wait, ok := tgerr.AsFloodWait(err)
			if !ok {
				return err
			}
			method := methodName(input)
			// Sign-in is not retried: after a code was sent, asking again
			// would send another one, and each one counts against the
			// account's daily limit.
			if wait <= f.max && !strings.HasPrefix(method, "auth.") {
				// One second more than asked: a retry at the exact moment is
				// often refused again.
				until, d := f.extend(wait + time.Second)
				if attempt < floodWaitRetries {
					f.logf("telegram: flood wait on %s, waiting %s", method, wait)
					if err := f.sleep(ctx, d); err != nil {
						return err
					}
					sleptUntil = until
					continue
				}
			}
			return &FloodWaitError{Method: method, Wait: wait, err: err}
		}
	}
}

// rateLimiter spaces requests: a burst of requestBurst, then one per interval.
// History paging and dialog listing are the calls Telegram throttles first,
// and staying well under its limits keeps the account out of flood waits.
type rateLimiter struct {
	interval time.Duration
	burst    int
	now      func() time.Time
	sleep    sleepFunc

	mu sync.Mutex
	// next is when the next request may start if the burst is used up.
	next time.Time
}

func (l *rateLimiter) wait(ctx context.Context) error {
	l.mu.Lock()
	now := l.now()
	// An idle limiter refills up to the burst, never beyond it.
	if floor := now.Add(-time.Duration(l.burst-1) * l.interval); l.next.Before(floor) {
		l.next = floor
	}
	delay := l.next.Sub(now)
	l.next = l.next.Add(l.interval)
	l.mu.Unlock()
	if delay <= 0 {
		return ctx.Err()
	}
	return l.sleep(ctx, delay)
}

func (l *rateLimiter) Handle(next tg.Invoker) telegram.InvokeFunc {
	return func(ctx context.Context, input bin.Encoder, output bin.Decoder) error {
		// File parts are not paced here: a download is hundreds of them,
		// and they are bounded by the download semaphore instead.
		switch input.(type) {
		case *tg.UploadGetFileRequest, *tg.UploadSaveFilePartRequest, *tg.UploadSaveBigFilePartRequest:
		default:
			if err := l.wait(ctx); err != nil {
				return err
			}
		}
		return next.Invoke(ctx, input, output)
	}
}
