package tg

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgtest"
)

func TestSteadyClockIgnoresTheSystemClockBeingSet(t *testing.T) {
	start := time.Date(2026, 12, 7, 15, 37, 35, 0, time.UTC)
	wall := start
	var boot time.Duration = 25 * time.Second
	c := steadyClockFrom(func() time.Time { return wall }, func() time.Duration { return boot })
	if got := c.Now(); !got.Equal(start) {
		t.Fatalf("Now = %v, want %v", got, start)
	}
	// NTP sets the system clock 39 hours ahead; a minute passes, then a
	// night of suspend, which the boot clock counts.
	wall = start.Add(39 * time.Hour)
	boot += time.Minute
	if got := c.Now(); !got.Equal(start.Add(time.Minute)) {
		t.Errorf("after the step: Now = %v, want %v", got, start.Add(time.Minute))
	}
	boot += 8 * time.Hour
	if got := c.Now(); !got.Equal(start.Add(8*time.Hour + time.Minute)) {
		t.Errorf("after suspend: Now = %v", got)
	}
}

func TestClientsAreGivenTheSteadyClock(t *testing.T) {
	c, err := New(testOptions(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := c.clientOptions(nil).Clock.(steadyClock); !ok {
		t.Errorf("gotd's clock is %T, want steadyClock", c.clientOptions(nil).Clock)
	}
	if _, err := bootTime(); err != nil {
		t.Errorf("no boot clock: %v", err)
	}
}

// The computer starts with its clock 39 hours behind, as one without a clock
// that keeps time while off does, and NTP sets it right while tgcli is
// connected. Before this was fixed, every message Telegram sent after the
// step was dropped as too old and the second request never got its answer.
func TestRunSurvivesTheSystemClockBeingSet(t *testing.T) {
	t.Parallel()
	owner := &tg.User{ID: testSelf, AccessHash: 1, Self: true, FirstName: "Owner"}
	c, ctx := localServer(t, func(d *tgtest.Dispatcher) {
		d.Vector(tg.UsersGetUsersRequestTypeID, owner)
		d.HandleFunc(tg.MessagesSendMessageRequestTypeID, func(server *tgtest.Server, req *tgtest.Request) error {
			return server.SendResult(req, &tg.UpdateShortSentMessage{Out: true, ID: 9, Pts: 2, PtsCount: 1, Date: int(time.Now().Unix())})
		})
	})
	var behind atomic.Int64
	behind.Store(int64(39 * time.Hour))
	wall := func() time.Time { return time.Now().Add(-time.Duration(behind.Load())) }
	tune := c.tune
	c.tune = func(o *telegram.Options) {
		tune(o)
		o.Clock = steadyClockFrom(wall, func() time.Duration {
			d, _ := bootTime()
			return d
		})
	}
	err := c.Run(ctx, nil, func(ctx context.Context) error {
		if _, err := c.SendText(ctx, chat(10), "before", 0); err != nil {
			return err
		}
		behind.Store(0) // NTP
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		_, err := c.SendText(ctx, chat(10), "after", 0)
		return err
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
}
