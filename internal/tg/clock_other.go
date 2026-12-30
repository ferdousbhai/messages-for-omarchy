//go:build !linux

package tg

import sys "golang.org/x/sys/unix"

// On a Mac this one counts suspend too.
const bootClock = sys.CLOCK_MONOTONIC
