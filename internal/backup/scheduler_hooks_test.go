package backup

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kerti/uruni/internal/store"
)

// RunNow lifts "once a day" and keeps "only if the fund changed" (ADR-053,
// "Cadangkan sekarang"): the same day, the same fund writes nothing; the same day
// and a changed fund writes a second daily dump under a name of its own.
func TestWriteDailyLiftKeepsTheOnlyIfChangedClause(t *testing.T) {
	t.Parallel()
	sqlDB := newTestDB(t)
	uploadsDir := t.TempDir()
	buildFixture(t, sqlDB, uploadsDir)
	backupDir := t.TempDir()
	ctx := context.Background()
	log := testDiscardLogger()

	morning := jakartaTime(2026, 9, 30, 3, 0, 0)
	first, written, err := writeDaily(ctx, sqlDB, uploadsDir, backupDir, morning, false, log)
	if err != nil || !written {
		t.Fatalf("morning dump = (%q, %v, %v), want written", first, written, err)
	}

	noon := morning.Add(9 * time.Hour)
	// Unchanged fund: lifting "once a day" is not enough to write.
	if name, written, err := writeDaily(ctx, sqlDB, uploadsDir, backupDir, noon, true, log); err != nil || written {
		t.Fatalf("lifted tick on an unchanged fund = (%q, %v, %v), want nothing written", name, written, err)
	}

	q := store.New(sqlDB)
	funds, _ := q.ListFunds(ctx)
	accounts, _ := q.ListAccountsByFund(ctx, funds[0].ID)
	purposes, _ := q.ListPurposesByFund(ctx, funds[0].ID)
	if _, err := q.CreateTransaction(ctx, store.CreateTransactionParams{
		FundID: funds[0].ID, AccountID: accounts[0].ID, PurposeID: purposes[0].ID, Direction: "in", Amount: 777,
		OccurredOn: "2026-09-30", Kind: "normal", CreatedAt: 1700000900,
	}); err != nil {
		t.Fatalf("CreateTransaction: %v", err)
	}

	// Changed fund, same day: the ordinary tick still writes nothing...
	if name, written, err := writeDaily(ctx, sqlDB, uploadsDir, backupDir, noon, false, log); err != nil || written {
		t.Fatalf("ordinary tick on a changed fund, same day = (%q, %v, %v), want nothing (once a day)", name, written, err)
	}
	// ...and the lifted one writes the second dump of the day.
	second, written, err := writeDaily(ctx, sqlDB, uploadsDir, backupDir, noon, true, log)
	if err != nil || !written {
		t.Fatalf("lifted tick on a changed fund = (%q, %v, %v), want written", second, written, err)
	}
	if second == first || !ValidDumpName(second) {
		t.Errorf("second dump = %q beside %q, want a distinct valid name", second, first)
	}
	daily, err := localDailyDumps(backupDir)
	if err != nil || len(daily) != 2 {
		t.Fatalf("daily dumps = %v, %v, want both of them", daily, err)
	}
	// And now the fund is unchanged again: lifting still writes nothing.
	if name, written, err := writeDaily(ctx, sqlDB, uploadsDir, backupDir, noon.Add(time.Hour), true, log); err != nil || written {
		t.Fatalf("lifted tick after the second dump = (%q, %v, %v), want nothing", name, written, err)
	}
}

// loopRecorder drives runHookedLoop with a tick that records what it was asked.
type loopRecorder struct {
	mu     sync.Mutex
	ticks  []bool       // lift, per tick
	afters []TickResult // per AfterTick
	wrote  func(n int) bool
	fails  func(n int) error
	panics func(n int) bool
	signal chan struct{}
}

func newLoopRecorder() *loopRecorder { return &loopRecorder{signal: make(chan struct{}, 100)} }

func (r *loopRecorder) tick(lift bool) TickResult {
	r.mu.Lock()
	r.ticks = append(r.ticks, lift)
	n := len(r.ticks)
	r.mu.Unlock()
	if r.panics != nil && r.panics(n) {
		panic("boom")
	}
	res := TickResult{WroteDump: r.wrote != nil && r.wrote(n)}
	if r.fails != nil {
		res.Err = r.fails(n)
	}
	return res
}

func (r *loopRecorder) after(res TickResult) {
	r.mu.Lock()
	r.afters = append(r.afters, res)
	r.mu.Unlock()
	r.signal <- struct{}{}
}

func (r *loopRecorder) wait(t *testing.T, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		select {
		case <-r.signal:
		case <-time.After(5 * time.Second):
			t.Fatalf("AfterTick call %d of %d never came", i+1, n)
		}
	}
}

func (r *loopRecorder) snapshot() (ticks []bool, afters []TickResult) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]bool(nil), r.ticks...), append([]TickResult(nil), r.afters...)
}

func startLoop(t *testing.T, interval time.Duration, r *loopRecorder, hooks SchedulerHooks) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		runHookedLoop(ctx, interval, r.tick, hooks, testDiscardLogger())
		close(done)
	}()
	return func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("the loop did not stop")
		}
	}
}

// AfterTick follows the immediate tick and every hourly one, with whether the
// tick wrote; RunNow runs a tick with the clause lifted and AfterTick follows it.
func TestRunHookedLoopCallsAfterTickAndHonoursRunNow(t *testing.T) {
	t.Parallel()
	r := newLoopRecorder()
	r.wrote = func(n int) bool { return n == 1 || n == 3 }
	runNow := make(chan struct{}, 1)
	stop := startLoop(t, time.Hour, r, SchedulerHooks{RunNow: runNow, AfterTick: r.after})
	defer stop()

	r.wait(t, 1) // the immediate tick
	runNow <- struct{}{}
	r.wait(t, 1)
	runNow <- struct{}{}
	r.wait(t, 1)

	ticks, afters := r.snapshot()
	if want := []bool{false, true, true}; !equalBools(ticks, want) {
		t.Errorf("ticks lift = %v, want %v (the immediate tick is ordinary, RunNow lifts)", ticks, want)
	}
	if len(afters) != 3 || !afters[0].WroteDump || afters[1].WroteDump || !afters[2].WroteDump {
		t.Errorf("AfterTick results = %+v, want wrote, nothing, wrote", afters)
	}
}

func TestRunHookedLoopHourlyTickIsNotLifted(t *testing.T) {
	t.Parallel()
	r := newLoopRecorder()
	stop := startLoop(t, 5*time.Millisecond, r, SchedulerHooks{AfterTick: r.after})
	defer stop()
	r.wait(t, 3)
	ticks, _ := r.snapshot()
	for i, lift := range ticks {
		if lift {
			t.Errorf("tick %d was lifted without a RunNow", i+1)
		}
	}
}

// A tick that panics is recovered, and AfterTick still follows it (with false), so
// the uploader heals what exists even when the dump could not be written.
func TestRunHookedLoopCallsAfterTickAfterAPanickingTick(t *testing.T) {
	t.Parallel()
	r := newLoopRecorder()
	r.panics = func(n int) bool { return n == 1 }
	stop := startLoop(t, 5*time.Millisecond, r, SchedulerHooks{AfterTick: r.after})
	defer stop()
	r.wait(t, 2)
	_, afters := r.snapshot()
	if afters[0].WroteDump || !errors.Is(afters[0].Err, errTickPanicked) {
		t.Errorf("AfterTick after a panicking tick = %+v, want no dump and errTickPanicked", afters[0])
	}
	if afters[1].Err != nil {
		t.Errorf("the next, clean tick carries %v", afters[1].Err)
	}
}

// A tick that fails carries its error to AfterTick (and only that tick's).
func TestRunHookedLoopCarriesATickErrorToAfterTick(t *testing.T) {
	t.Parallel()
	boom := errors.New("integrity check failed")
	r := newLoopRecorder()
	r.fails = func(n int) error {
		if n == 1 {
			return boom
		}
		return nil
	}
	stop := startLoop(t, 5*time.Millisecond, r, SchedulerHooks{AfterTick: r.after})
	defer stop()
	r.wait(t, 2)
	_, afters := r.snapshot()
	if !errors.Is(afters[0].Err, boom) || afters[0].WroteDump || afters[1].Err != nil {
		t.Errorf("AfterTick results = %+v", afters[:2])
	}
}

// A panicking AfterTick cannot end the loop either.
func TestRunHookedLoopSurvivesAPanickingAfterTick(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	r := newLoopRecorder()
	stop := startLoop(t, 5*time.Millisecond, r, SchedulerHooks{AfterTick: func(TickResult) {
		if calls.Add(1) == 1 {
			panic("boom")
		}
		r.signal <- struct{}{}
	}})
	defer stop()
	r.wait(t, 1)
}

// With no hooks the loop is RunScheduler's old one: it needs no AfterTick, and a
// nil RunNow never fires (the existing scheduler tests run through runLoop, which
// is this with zero hooks).
func TestRunHookedLoopWithZeroHooksJustTicks(t *testing.T) {
	t.Parallel()
	var n atomic.Int32
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		runHookedLoop(ctx, 5*time.Millisecond, func(bool) TickResult { n.Add(1); return TickResult{} }, SchedulerHooks{}, testDiscardLogger())
		close(done)
	}()
	deadline := time.After(5 * time.Second)
	for n.Load() < 3 {
		select {
		case <-deadline:
			t.Fatal("the loop did not tick")
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	<-done
}

// A RunNow that arrives after shutdown began does not start a tick.
func TestRunHookedLoopDoesNotTickOnRunNowAfterCancel(t *testing.T) {
	t.Parallel()
	r := newLoopRecorder()
	runNow := make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		runHookedLoop(ctx, time.Hour, r.tick, SchedulerHooks{RunNow: runNow, AfterTick: r.after}, testDiscardLogger())
		close(done)
	}()
	r.wait(t, 1)
	cancel()
	<-done
	ticks, _ := r.snapshot()
	if len(ticks) != 1 {
		t.Errorf("ticks = %v, want only the immediate one", ticks)
	}
}

func equalBools(a, b []bool) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
