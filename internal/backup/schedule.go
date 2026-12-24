package backup

import "time"

// The scheduler's clock (ADR-057 section 3): one pass at a set minute of every
// hour, aligned to the wall clock and not to boot.

// PassTolerance is taken off every window the scheduler keeps (ADR-057 section
// 3). A pass that reaches a tenant a little sooner than the day before would
// otherwise find the daily window not yet over and slip the daily time an hour
// later, so a window is its length minus this: a scheduled backup is due once
// the newest is 23h55m old (ScheduledWindow), and the mail windows of ADR-058
// take the same constant.
const PassTolerance = 5 * time.Minute

// passGrace is how late a pass may start and still run. A pass not begun within
// this of its minute (a pass before it was still running, the host was suspended,
// the wall clock was stepped forward past it) is dropped, never run late: it
// would sit off its minute and two instances spaced 5 minutes apart could land
// together. The next pass is the next hour's.
const passGrace = time.Minute

// nextPassAfter is the first instant strictly after now that falls at minute
// :minute:00 of an hour on the wall clock now is read in. Strictly after, so a
// boot (or a pass that has just run) exactly on the minute waits for the next
// hour: the first pass can come up to 60 minutes after boot, which the
// maintainer accepted (ADR-057, Afloat M24). It is plain duration arithmetic from
// the start of now's own wall hour, so a zone that is not a whole hour from UTC
// still gets its own :minute, and a DST shift cannot make it skip or repeat one.
func nextPassAfter(now time.Time, minute int) time.Time {
	sinceHour := time.Duration(now.Minute())*time.Minute + time.Duration(now.Second())*time.Second + time.Duration(now.Nanosecond())
	next := now.Add(-sinceHour + time.Duration(minute)*time.Minute)
	if !next.After(now) {
		next = next.Add(time.Hour)
	}
	return next
}

// passSchedule is everything the loop needs to know about time, so a test drives
// it with no sleeps: the clock it reads, the timer it waits on, and which instant
// the next pass is at.
type passSchedule struct {
	// now reads the wall clock. The real one drops the monotonic reading, so that
	// every difference the loop takes is a difference of wall time: a clock stepped
	// by NTP then shows as the step it was and is believed, instead of being hidden
	// by a monotonic clock that never moved.
	now func() time.Time
	// newTimer returns a channel that receives once after d, and a stop func. Each
	// wait gets a fresh timer, so a tick that fired while a pass was still running
	// can never be read late.
	newTimer func(d time.Duration) (fired <-chan time.Time, stop func())
	// next is the instant of the first pass strictly after now.
	next func(now time.Time) time.Time
}

// realPassSchedule is the production schedule: passes at minute of every hour.
func realPassSchedule(minute int) passSchedule {
	return passSchedule{
		now: func() time.Time { return time.Now().Round(0) },
		newTimer: func(d time.Duration) (<-chan time.Time, func()) {
			t := time.NewTimer(d)
			return t.C, func() { t.Stop() }
		},
		next: func(now time.Time) time.Time { return nextPassAfter(now, minute) },
	}
}
