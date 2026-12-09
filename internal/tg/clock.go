package tg

import (
	"time"

	"github.com/gotd/td/clock"
	sys "golang.org/x/sys/unix"
)

// steadyClock is the time gotd is given: the system's time when the clock
// was made, carried forward by the time that has passed since, suspend
// included. Setting the system clock does not move it.
//
// gotd keeps Telegram's time as an offset from its clock, learned from the
// ids of the messages Telegram sends and only ever raised, and it drops a
// message whose id is more than five minutes older than Telegram's time by
// that reckoning. A computer whose clock does not keep time while it is off
// starts at the time systemd last saved, behind, and NTP sets it right a
// little later. Over the system clock, the offset learned before that step
// stays: gotd's Telegram time runs ahead by the step, and every message
// Telegram sends, the notice that would correct it included, is dropped as
// too old. The connection is up and nothing arrives, until tgcli is
// restarted. Over a clock that never steps, the offset stays right.
type steadyClock struct {
	clock.Clock // timers and tickers: durations, which a step does not change
	start       time.Time
	boot        func() time.Duration
	startBoot   time.Duration
}

// newClock is the clock of one gotd client: a steady one where the system
// has a clock that counts suspend and is never set, the system's otherwise.
func newClock() clock.Clock {
	if _, err := bootTime(); err != nil {
		return clock.System
	}
	return steadyClockFrom(time.Now, func() time.Duration {
		d, _ := bootTime()
		return d
	})
}

// steadyClockFrom reads wall once, now, and boot whenever the time is asked.
func steadyClockFrom(wall func() time.Time, boot func() time.Duration) steadyClock {
	return steadyClock{Clock: clock.System, start: wall().Round(0), boot: boot, startBoot: boot()}
}

func (c steadyClock) Now() time.Time { return c.start.Add(c.boot() - c.startBoot) }

// bootTime is the time since the system started, suspend included
// (CLOCK_BOOTTIME), which nothing sets.
func bootTime() (time.Duration, error) {
	var ts sys.Timespec
	if err := sys.ClockGettime(sys.CLOCK_BOOTTIME, &ts); err != nil {
		return 0, err
	}
	return time.Duration(ts.Nano()), nil
}
