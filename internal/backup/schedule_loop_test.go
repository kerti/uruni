package backup

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// atTime is a time on 2026-12-24 on a plain UTC clock.
func atTime(h, m, s int) time.Time { return time.Date(2026, 12, 24, h, m, s, 0, time.UTC) }

func TestNextPassAfterIsTheFirstSetMinuteStrictlyAfterNow(t *testing.T) {
	t.Parallel()
	ist := time.FixedZone("IST", 5*3600+1800)
	cases := []struct {
		name   string
		now    time.Time
		minute int
		want   time.Time
	}{
		{"mid hour, before the minute", atTime(10, 5, 30), 20, atTime(10, 20, 0)},
		{"one second before the minute", atTime(10, 19, 59), 20, atTime(10, 20, 0)},
		{"exactly on the minute waits for the next hour", atTime(10, 20, 0), 20, atTime(11, 20, 0)},
		{"one nanosecond after the minute", atTime(10, 20, 0).Add(1), 20, atTime(11, 20, 0)},
		{"one second after the minute", atTime(10, 20, 1), 20, atTime(11, 20, 0)},
		{"after the minute, late in the hour", atTime(10, 59, 59), 20, atTime(11, 20, 0)},
		{"the top of the hour, minute 0, exactly on it", atTime(10, 0, 0), 0, atTime(11, 0, 0)},
		{"the top of the hour, a second before", atTime(9, 59, 59), 0, atTime(10, 0, 0)},
		{"minute 0 from mid hour", atTime(10, 30, 0), 0, atTime(11, 0, 0)},
		{"minute 59, a second before", atTime(10, 58, 59), 59, atTime(10, 59, 0)},
		{"minute 59, exactly on it crosses the hour", atTime(10, 59, 0), 59, atTime(11, 59, 0)},
		{"minute 59 crossing the day", time.Date(2026, 12, 24, 23, 59, 30, 0, time.UTC), 59, time.Date(2026, 12, 25, 0, 59, 0, 0, time.UTC)},
		{"minute 0 crossing the day", time.Date(2026, 12, 24, 23, 30, 0, 0, time.UTC), 0, time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)},
		{"minute 0 crossing the year", time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC), 0, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)},
		{"a zone half an hour from UTC keeps its own minute", time.Date(2026, 12, 24, 10, 10, 0, 0, ist), 20, time.Date(2026, 12, 24, 10, 20, 0, 0, ist)},
		{"a zone half an hour from UTC, past the minute", time.Date(2026, 12, 24, 10, 25, 0, 0, ist), 20, time.Date(2026, 12, 24, 11, 20, 0, 0, ist)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := nextPassAfter(tc.now, tc.minute); !got.Equal(tc.want) {
				t.Errorf("nextPassAfter(%s, :%02d) = %s, want %s", tc.now.Format(time.RFC3339Nano), tc.minute, got.Format(time.RFC3339Nano), tc.want.Format(time.RFC3339Nano))
			}
		})
	}
}

// From any now, the next pass is at the set minute exactly, after now, and no more than
// an hour away: none is skipped and none is early.
func TestNextPassAfterFromManyNowValues(t *testing.T) {
	t.Parallel()
	zones := []*time.Location{time.UTC, time.FixedZone("WIB", 7*3600), time.FixedZone("ACST", 9*3600+1800)}
	for _, loc := range zones {
		for minute := 0; minute < 60; minute++ {
			// A step that is not a divisor of an hour or a minute walks every phase.
			for now := time.Date(2026, 12, 24, 0, 0, 0, 0, loc); now.Before(time.Date(2026, 12, 25, 3, 0, 0, 0, loc)); now = now.Add(7*time.Minute + 13*time.Second + 1) {
				next := nextPassAfter(now, minute)
				if !next.After(now) || next.Sub(now) > time.Hour {
					t.Fatalf("zone %s :%02d from %s = %s, want after now and within the hour", loc, minute, now, next)
				}
				if next.Minute() != minute || next.Second() != 0 || next.Nanosecond() != 0 {
					t.Fatalf("zone %s :%02d from %s = %s, not at the set minute", loc, minute, now, next)
				}
				if prev := next.Add(-time.Hour); prev.After(now) {
					t.Fatalf("zone %s :%02d from %s = %s: the pass at %s was skipped", loc, minute, now, next, prev)
				}
			}
		}
	}
}

func TestTheRealScheduleReadsTheWallClockWithoutAMonotonicReading(t *testing.T) {
	t.Parallel()
	s := realPassSchedule(7)
	now := s.now()
	// A monotonic reading would make Sub measure elapsed time, which a stepped wall
	// clock does not change: the step could not be seen. Round(0) strips it, and what
	// is left prints without the "m=" suffix.
	if strings.Contains(now.String(), "m=") {
		t.Errorf("the real clock reads %q, want a wall time with no monotonic reading", now)
	}
	if next := s.next(now); next.Minute() != 7 || !next.After(now) {
		t.Errorf("next(%s) = %s, want the next :07", now, next)
	}
}

// tickCounter is a tick that counts and records the wall time of each pass.
type tickCounter struct {
	clk  *fakeClock
	mu   sync.Mutex
	at   []time.Time
	hold chan struct{} // when set, each tick waits for a receive
	in   chan struct{} // when set, a tick says it has started
}

func (c *tickCounter) tick(press bool) TickResult {
	c.mu.Lock()
	c.at = append(c.at, c.clk.Now())
	c.mu.Unlock()
	if c.in != nil {
		c.in <- struct{}{}
	}
	if c.hold != nil {
		<-c.hold
	}
	return TickResult{Press: press}
}

func (c *tickCounter) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.at)
}

func (c *tickCounter) times() []time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]time.Time(nil), c.at...)
}

// waitCount blocks until n ticks have run, and fails if they do not come.
func (c *tickCounter) waitCount(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for c.count() < n {
		if time.Now().After(deadline) {
			t.Fatalf("ticks = %d, want %d", c.count(), n)
		}
		time.Sleep(time.Millisecond)
	}
}

// A boot waits for the set minute: nothing runs at the start, and the first wait is until the
// first :minute after now, which for a boot exactly on the minute is the next hour.
func TestTheLoopRunsNothingAtBootAndWaitsForTheNextSetMinute(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		boot   time.Time
		minute int
		want   time.Duration
	}{
		{"a quarter of an hour before", atTime(10, 30, 0), 45, 15 * time.Minute},
		{"one second before the minute", atTime(10, 19, 59), 20, time.Second},
		{"exactly on the minute, up to 60 minutes", atTime(10, 20, 0), 20, time.Hour},
		{"one second after the minute", atTime(10, 20, 1), 20, 59*time.Minute + 59*time.Second},
		{"minute 59 at half past", atTime(10, 59, 30), 59, time.Hour - 30*time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			clk := newFakeClock(tc.boot)
			c := &tickCounter{clk: clk}
			startPassLoop(t, clk.schedule(tc.minute), c.tick, SchedulerHooks{})
			if got := clk.waitArmed(t); got != tc.want {
				t.Errorf("the first wait = %v, want %v", got, tc.want)
			}
			if n := c.count(); n != 0 {
				t.Errorf("ticks at boot = %d, want none", n)
			}
		})
	}
}

// A pass at every hour, each at the set minute and none between.
func TestThePassComesAtTheSetMinuteOfEveryHour(t *testing.T) {
	t.Parallel()
	clk := newFakeClock(atTime(9, 50, 0))
	c := &tickCounter{clk: clk}
	startPassLoop(t, clk.schedule(5), c.tick, SchedulerHooks{})

	for range 4 {
		clk.pass(t)
	}
	c.waitCount(t, 4)
	got := c.times()
	for i, want := range []time.Time{atTime(10, 5, 0), atTime(11, 5, 0), atTime(12, 5, 0), atTime(13, 5, 0)} {
		if !got[i].Equal(want) {
			t.Errorf("pass %d at %s, want %s", i+1, got[i].Format(time.TimeOnly), want.Format(time.TimeOnly))
		}
	}
}

// A wall clock stepped back by more than a minute is believed: the pass is aimed again from
// the clock as it reads, and never held back by the size of the step.
func TestAClockSteppedBackByADayDoesNotHoldBackTheNextPass(t *testing.T) {
	t.Parallel()
	clk := newFakeClock(atTime(10, 30, 0))
	c := &tickCounter{clk: clk}
	startPassLoop(t, clk.schedule(45), c.tick, SchedulerHooks{})

	if d := clk.waitArmed(t); d != 15*time.Minute {
		t.Fatalf("first wait = %v, want 15m", d)
	}
	clk.step(-24 * time.Hour) // NTP puts the clock a day back
	clk.advance(15 * time.Minute)

	// The timer has run out, but the wall clock says yesterday 10:45: not the pass.
	// The loop aims again from there, an hour on, not a day.
	if d := clk.waitArmed(t); d != time.Hour {
		t.Fatalf("wait after the step back = %v, want 1h to the next :45 on the new clock", d)
	}
	if n := c.count(); n != 0 {
		t.Fatalf("a pass ran at the stepped-back clock's wrong minute: %d", n)
	}
	clk.advance(time.Hour)
	c.waitCount(t, 1)
	if got := c.times()[0]; !got.Equal(atTime(11, 45, 0).Add(-24 * time.Hour)) {
		t.Errorf("the pass ran at %s, want the next :45 of the new clock", got)
	}
}

// A step back of under a minute only re-aims by that much, and the pass is still the same one.
func TestAClockSteppedBackBySecondsRunsTheSamePassShortly(t *testing.T) {
	t.Parallel()
	clk := newFakeClock(atTime(10, 30, 0))
	c := &tickCounter{clk: clk}
	startPassLoop(t, clk.schedule(45), c.tick, SchedulerHooks{})

	clk.waitArmed(t)
	clk.step(-30 * time.Second)
	clk.advance(15 * time.Minute)
	if d := clk.waitArmed(t); d != 30*time.Second {
		t.Fatalf("wait after a step of 30s back = %v, want 30s", d)
	}
	clk.advance(30 * time.Second)
	c.waitCount(t, 1)
	if got := c.times()[0]; !got.Equal(atTime(10, 45, 0)) {
		t.Errorf("the pass ran at %s", got)
	}
}

// A pass not taken within a minute of its instant is dropped: the next one is the next hour's.
func TestAPassTakenMoreThanAMinuteLateIsDropped(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		late    time.Duration
		wantRun bool
	}{
		{"on time", 0, true},
		{"59 seconds late", 59 * time.Second, true},
		{"exactly a minute late", time.Minute, true},
		{"a minute and a nanosecond late", time.Minute + 1, false},
		{"ten minutes late", 10 * time.Minute, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			clk := newFakeClock(atTime(10, 30, 0))
			c := &tickCounter{clk: clk}
			startPassLoop(t, clk.schedule(45), c.tick, SchedulerHooks{})

			clk.waitArmed(t)
			// The host was suspended, or the wall clock stepped forward: the timer ran out
			// when the wall clock already read tc.late past the pass.
			clk.step(tc.late)
			clk.advance(15 * time.Minute)
			if tc.wantRun {
				c.waitCount(t, 1)
				return
			}
			// Dropped: the next wait is aimed at the next hour's :45, from the clock as it reads.
			want := time.Hour - tc.late
			if d := clk.waitArmed(t); d != want {
				t.Fatalf("wait after the dropped pass = %v, want %v", d, want)
			}
			if n := c.count(); n != 0 {
				t.Errorf("the late pass ran (%d ticks)", n)
			}
		})
	}
}

// A tick that was not taken because a pass was still running is dropped: when the pass
// ends, the next wait is aimed at the next set minute after now, never at the one missed.
func TestATickMissedWhileAPassRunsIsDropped(t *testing.T) {
	t.Parallel()
	clk := newFakeClock(atTime(10, 30, 0))
	c := &tickCounter{clk: clk, hold: make(chan struct{}), in: make(chan struct{}, 10)}
	startPassLoop(t, clk.schedule(45), c.tick, SchedulerHooks{})

	clk.pass(t) // 10:45, and the pass is slow
	<-c.in
	clk.advance(75 * time.Minute) // 12:00: the 11:45 tick came and went with the loop busy
	c.hold <- struct{}{}

	if d := clk.waitArmed(t); d != 45*time.Minute {
		t.Fatalf("wait after the slow pass = %v, want 45m to 12:45, not a late run for 11:45", d)
	}
	if n := c.count(); n != 1 {
		t.Errorf("ticks = %d, want only the first: the missed one is dropped, not run late", n)
	}
	clk.advance(45 * time.Minute)
	<-c.in
	c.hold <- struct{}{}
	if got := c.times()[1]; !got.Equal(atTime(12, 45, 0)) {
		t.Errorf("the next pass ran at %s, want 12:45", got.Format(time.TimeOnly))
	}
}

// A press runs at once and does not consume the pass: the wait is aimed at the same minute.
func TestAPressDuringTheWaitRunsAtOnceAndLeavesThePassAlone(t *testing.T) {
	t.Parallel()
	clk := newFakeClock(atTime(10, 30, 0))
	c := &tickCounter{clk: clk}
	presses := NewPresses()
	startPassLoop(t, clk.schedule(45), c.tick, SchedulerHooks{Presses: presses})

	if d := clk.waitArmed(t); d != 15*time.Minute {
		t.Fatalf("first wait = %v", d)
	}
	out, err := presses.Press(context.Background(), nil)
	if err != nil || out.Err != nil {
		t.Fatalf("press = %+v, %v", out, err)
	}
	if n := c.count(); n != 1 {
		t.Fatalf("ticks after the press = %d, want its own", n)
	}
	if d := clk.waitArmed(t); d != 15*time.Minute {
		t.Errorf("wait after the press = %v, want the same 15m to :45", d)
	}
	clk.advance(15 * time.Minute)
	c.waitCount(t, 2)
}

// A cancelled ctx wins over a pass that is due at the same moment.
func TestACancelledLoopDoesNotTakeADuePass(t *testing.T) {
	t.Parallel()
	clk := newFakeClock(atTime(10, 30, 0))
	c := &tickCounter{clk: clk}
	h := startPassLoop(t, clk.schedule(45), c.tick, SchedulerHooks{})

	clk.waitArmed(t)
	h.cancel()
	<-h.done
	clk.advance(15 * time.Minute)
	if n := c.count(); n != 0 {
		t.Errorf("ticks = %d after cancel, want none", n)
	}
}

// No pass is ever started twice for one set minute: a pass that finishes exactly on
// its own instant waits for the next hour.
func TestAPassThatEndsExactlyOnItsInstantDoesNotRunAgain(t *testing.T) {
	t.Parallel()
	clk := newFakeClock(atTime(10, 44, 59))
	var n atomic.Int32
	startPassLoop(t, clk.schedule(45), func(bool) TickResult { n.Add(1); return TickResult{} }, SchedulerHooks{})

	clk.pass(t)
	if d := clk.waitArmed(t); d != time.Hour {
		t.Errorf("wait after a pass taken at its instant = %v, want the next hour", d)
	}
	if got := n.Load(); got != 1 {
		t.Errorf("ticks = %d, want 1", got)
	}
}
