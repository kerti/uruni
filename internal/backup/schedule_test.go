package backup

import (
	"context"
	"sync"
	"testing"
	"time"
)

// fakeClock is the loop's whole sense of time, driven by the test: a wall clock
// that only moves when told to, and timers that fire only when it is moved past
// them. No test of the schedule sleeps.
type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer
	// armed receives the duration of every timer the loop arms, in order, so a test can
	// wait for "the loop is now waiting for its next pass" without polling.
	armed chan time.Duration
}

// fakeTimer counts down real elapsed time, as a Go timer does (the monotonic clock),
// and so does not notice the wall clock being stepped.
type fakeTimer struct {
	remaining time.Duration
	c         chan time.Time
	stopped   bool
	fired     bool
}

func newFakeClock(now time.Time) *fakeClock {
	return &fakeClock{now: now, armed: make(chan time.Duration, 1000)}
}

func (f *fakeClock) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *fakeClock) newTimer(d time.Duration) (<-chan time.Time, func()) {
	f.mu.Lock()
	t := &fakeTimer{remaining: d, c: make(chan time.Time, 1)}
	f.timers = append(f.timers, t)
	f.mu.Unlock()
	f.armed <- d
	return t.c, func() {
		f.mu.Lock()
		t.stopped = true
		f.mu.Unlock()
	}
}

// schedule is the production schedule at minute, over this clock.
func (f *fakeClock) schedule(minute int) passSchedule {
	return passSchedule{
		now:      f.Now,
		newTimer: f.newTimer,
		next:     func(now time.Time) time.Time { return nextPassAfter(now, minute) },
	}
}

// advance lets d pass: the wall clock and every timer both move by d, and every
// live timer that runs out fires.
func (f *fakeClock) advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
	for _, t := range f.timers {
		if t.stopped || t.fired {
			continue
		}
		t.remaining -= d
		if t.remaining <= 0 {
			t.fired = true
			t.c <- f.now
		}
	}
}

// step moves the wall clock by d (negative to go back) and nothing else: the
// clock being stepped by NTP while the timers, which count elapsed time and not
// what the wall clock says, are still running.
func (f *fakeClock) step(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
}

// waitArmed blocks until the loop has armed a timer it has not yet been told about
// and returns how long it asked to wait.
func (f *fakeClock) waitArmed(t *testing.T) time.Duration {
	t.Helper()
	select {
	case d := <-f.armed:
		return d
	case <-time.After(5 * time.Second):
		t.Fatal("the loop never armed a timer")
		return 0
	}
}

// pass waits for the loop to be waiting, then moves the clock exactly to its next
// pass, so the loop takes it. It returns that instant.
func (f *fakeClock) pass(t *testing.T) time.Time {
	t.Helper()
	d := f.waitArmed(t)
	f.advance(d)
	return f.Now()
}

// everyInterval is a real-time schedule with a pass every d, for tests of what a
// tick does and not of when it comes.
func everyInterval(d time.Duration) passSchedule {
	s := realPassSchedule(0)
	s.next = func(now time.Time) time.Time { return now.Add(d) }
	return s
}

// A schedule that never fires on its own: the loop only ever runs presses and
// whatever the test advances. The clock is the returned fake.
func quietSchedule() (*fakeClock, passSchedule) {
	clk := newFakeClock(time.Date(2026, 12, 24, 10, 30, 0, 0, time.UTC))
	return clk, clk.schedule(0)
}

// loopHandle runs a loop over sched and stops it with the test.
type loopHandle struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func startPassLoop(t *testing.T, sched passSchedule, tick func(bool) TickResult, hooks SchedulerHooks) *loopHandle {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	h := &loopHandle{cancel: cancel, done: make(chan struct{})}
	go func() {
		runHookedLoop(ctx, sched, tick, hooks, testDiscardLogger())
		close(h.done)
	}()
	t.Cleanup(func() { h.stop(t) })
	return h
}

func (h *loopHandle) stop(t *testing.T) {
	t.Helper()
	h.cancel()
	select {
	case <-h.done:
	case <-time.After(5 * time.Second):
		t.Error("the loop did not stop")
	}
}
