package backup

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kerti/uruni/internal/store"
)

// addTransaction posts one more transaction, so the next change hash differs.
func addTransaction(t *testing.T, sqlDB *sql.DB, amount int64) {
	t.Helper()
	ctx := context.Background()
	q := store.New(sqlDB)
	funds, _ := q.ListFunds(ctx)
	accounts, _ := q.ListAccountsByFund(ctx, funds[0].ID)
	purposes, _ := q.ListPurposesByFund(ctx, funds[0].ID)
	if _, err := q.CreateTransaction(ctx, store.CreateTransactionParams{
		FundID: funds[0].ID, AccountID: accounts[0].ID, PurposeID: purposes[0].ID, Direction: "in", Amount: amount,
		OccurredOn: "2026-09-30", Kind: "normal", CreatedAt: 1700000900,
	}); err != nil {
		t.Fatalf("CreateTransaction: %v", err)
	}
}

func dumpsOfKind(t *testing.T, dir string, kind Kind) []DumpInfo {
	t.Helper()
	all, err := ListDumps(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []DumpInfo
	for _, d := range all {
		if d.Kind == kind {
			out = append(out, d)
		}
	}
	return out
}

// A press lifts "once a day" altogether and keeps "only if the fund changed" (ADR-056):
// the same fund writes nothing and answers with the newest dump; a changed fund
// writes a manual dump under a name of its own, the same day or not.
func TestManualPressWritesOnlyWhenTheFundChanged(t *testing.T) {
	t.Parallel()
	sqlDB := newTestDB(t)
	uploadsDir := t.TempDir()
	buildFixture(t, sqlDB, uploadsDir)
	backupDir := t.TempDir()
	ctx := context.Background()
	log := testDiscardLogger()

	morning := jakartaTime(2026, 9, 30, 3, 0, 0)
	first, written, err := writeDailyIfNeeded(ctx, sqlDB, uploadsDir, backupDir, morning, log)
	if err != nil || !written {
		t.Fatalf("morning dump = (%q, %v, %v), want written", first, written, err)
	}

	noon := morning.Add(9 * time.Hour)
	// Unchanged fund: nothing written, and the answer is the newest dump.
	got, written, err := writeManualIfChanged(ctx, sqlDB, uploadsDir, backupDir, noon, log)
	if err != nil || written || got.Name != first || got.Kind != KindScheduled {
		t.Fatalf("press on an unchanged fund = (%+v, %v, %v), want nothing written and the daily dump %s", got, written, err, first)
	}

	addTransaction(t, sqlDB, 777)

	// Changed fund, same day: the ordinary tick still writes nothing (once a day)...
	if name, written, err := writeDailyIfNeeded(ctx, sqlDB, uploadsDir, backupDir, noon, log); err != nil || written {
		t.Fatalf("ordinary tick on a changed fund, same day = (%q, %v, %v), want nothing (once a day)", name, written, err)
	}
	// ...and the press writes a manual dump the same day.
	second, written, err := writeManualIfChanged(ctx, sqlDB, uploadsDir, backupDir, noon, log)
	if err != nil || !written || second.Kind != KindManual {
		t.Fatalf("press on a changed fund = (%+v, %v, %v), want a manual dump", second, written, err)
	}
	if second.Name == first || !ValidDumpName(second.Name) || !strings.Contains(second.Name, "-manual-") {
		t.Errorf("second dump = %q beside %q, want a distinct valid manual name", second.Name, first)
	}

	// The fund is unchanged since the manual dump: another press answers with it, and
	// writes nothing (the change check compares against the newest daily OR manual).
	again, written, err := writeManualIfChanged(ctx, sqlDB, uploadsDir, backupDir, noon.Add(time.Hour), log)
	if err != nil || written || again.Name != second.Name {
		t.Fatalf("press after the manual dump = (%+v, %v, %v), want nothing written and %s", again, written, err, second.Name)
	}
	// The next scheduled tick, the next day, finds no change either: the manual dump holds
	// today's state, so the day's daily dump is not written a second time.
	if name, written, err := writeDailyIfNeeded(ctx, sqlDB, uploadsDir, backupDir, noon.Add(24*time.Hour), log); err != nil || written {
		t.Fatalf("scheduled tick after a press that dumped the current state = (%q, %v, %v), want nothing", name, written, err)
	}
	if n := len(dumpsOfKind(t, backupDir, KindScheduled)); n != 1 {
		t.Errorf("daily dumps = %d, want just the morning's", n)
	}
}

// The "today already has its dump" window counts daily dumps only: a press does not
// stand in for the day's scheduled dump.
func TestTheDailyWindowIgnoresManualDumps(t *testing.T) {
	t.Parallel()
	sqlDB := newTestDB(t)
	uploadsDir := t.TempDir()
	buildFixture(t, sqlDB, uploadsDir)
	backupDir := t.TempDir()
	ctx := context.Background()
	log := testDiscardLogger()

	nine := jakartaTime(2026, 9, 30, 9, 0, 0)
	press, written, err := writeManualIfChanged(ctx, sqlDB, uploadsDir, backupDir, nine, log)
	if err != nil || !written || press.Kind != KindManual {
		t.Fatalf("press with no dump at all = (%+v, %v, %v), want a manual dump (there is nothing to compare with)", press, written, err)
	}
	// Unchanged since the press: the daily tick has nothing to write even though today has no daily dump.
	if name, written, err := writeDailyIfNeeded(ctx, sqlDB, uploadsDir, backupDir, nine.Add(time.Hour), log); err != nil || written {
		t.Fatalf("daily tick on a fund the manual dump already holds = (%q, %v, %v), want nothing", name, written, err)
	}
	// Changed since: today's manual dump does not block the daily one.
	addTransaction(t, sqlDB, 555)
	name, written, err := writeDailyIfNeeded(ctx, sqlDB, uploadsDir, backupDir, nine.Add(2*time.Hour), log)
	if err != nil || !written {
		t.Fatalf("daily tick the same day as a manual dump = (%q, %v, %v), want written", name, written, err)
	}
	if d, m := len(dumpsOfKind(t, backupDir, KindScheduled)), len(dumpsOfKind(t, backupDir, KindManual)); d != 1 || m != 1 {
		t.Errorf("daily %d manual %d, want 1 and 1", d, m)
	}
}

// Manual dumps have a quota of their own (3): a busy afternoon of presses never pushes
// a scheduled dump out, and the oldest manual dump goes first.
func TestManualDumpsKeepTheirOwnQuotaAndNeverEvictDailyOnes(t *testing.T) {
	t.Parallel()
	sqlDB := newTestDB(t)
	uploadsDir := t.TempDir()
	buildFixture(t, sqlDB, uploadsDir)
	backupDir := t.TempDir()
	ctx := context.Background()
	log := testDiscardLogger()

	start := jakartaTime(2026, 9, 30, 3, 0, 0)
	for day := range ScheduledRetention { // a full week of daily history
		if _, written, err := writeDailyIfNeeded(ctx, sqlDB, uploadsDir, backupDir, start.AddDate(0, 0, day), log); err != nil || !written {
			t.Fatalf("daily %d: written=%v err=%v", day, written, err)
		}
		addTransaction(t, sqlDB, int64(100+day))
	}
	before := dumpsOfKind(t, backupDir, KindScheduled)

	var pressed []DumpInfo
	for i := range ManualRetention + 2 {
		addTransaction(t, sqlDB, int64(900+i))
		d, written, err := writeManualIfChanged(ctx, sqlDB, uploadsDir, backupDir, start.AddDate(0, 0, 8).Add(time.Duration(i)*time.Minute), log)
		if err != nil || !written {
			t.Fatalf("press %d: written=%v err=%v", i, written, err)
		}
		pressed = append(pressed, d)
	}

	if after := dumpsOfKind(t, backupDir, KindScheduled); len(after) != len(before) || after[0].Name != before[0].Name || after[len(after)-1].Name != before[len(before)-1].Name {
		t.Errorf("daily dumps changed under presses: before %v after %v", before, after)
	}
	manual := dumpsOfKind(t, backupDir, KindManual)
	if len(manual) != ManualRetention {
		t.Fatalf("manual dumps = %d, want the newest %d", len(manual), ManualRetention)
	}
	for i, d := range manual { // newest first
		if want := pressed[len(pressed)-1-i].Name; d.Name != want {
			t.Errorf("manual dump %d = %s, want %s", i, d.Name, want)
		}
	}
}

// loopRecorder drives runHookedLoop with a tick that records what it was asked.
type loopRecorder struct {
	mu     sync.Mutex
	ticks  []bool       // whether it was a press tick, per tick
	afters []TickResult // per AfterTick
	wrote  func(n int) bool
	fails  func(n int) error
	panics func(n int) bool
	signal chan struct{}
}

func newLoopRecorder() *loopRecorder { return &loopRecorder{signal: make(chan struct{}, 100)} }

func (r *loopRecorder) tick(press bool) TickResult {
	r.mu.Lock()
	r.ticks = append(r.ticks, press)
	n := len(r.ticks)
	r.mu.Unlock()
	if r.panics != nil && r.panics(n) {
		panic("boom")
	}
	res := TickResult{Press: press, WroteDump: r.wrote != nil && r.wrote(n)}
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

func startLoop(t *testing.T, sched passSchedule, r *loopRecorder, hooks SchedulerHooks) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		runHookedLoop(ctx, sched, r.tick, hooks, testDiscardLogger())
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

// AfterTick follows every pass's tick, with whether the tick wrote; a press runs a
// press tick and AfterTick follows it, flagged as one.
func TestRunHookedLoopCallsAfterTickAndHonoursPresses(t *testing.T) {
	t.Parallel()
	r := newLoopRecorder()
	r.wrote = func(n int) bool { return n == 1 || n == 3 }
	presses := NewPresses()
	clk, sched := quietSchedule()
	stop := startLoop(t, sched, r, SchedulerHooks{Presses: presses, AfterTick: r.after})
	defer stop()

	clk.pass(t)
	r.wait(t, 1) // the pass's tick
	if out, err := presses.Press(context.Background(), nil); err != nil || out.Wrote {
		t.Fatalf("first press = %+v, %v", out, err)
	}
	if out, err := presses.Press(context.Background(), nil); err != nil || !out.Wrote {
		t.Fatalf("second press = %+v, %v", out, err)
	}

	ticks, afters := r.snapshot()
	if want := []bool{false, true, true}; !equalBools(ticks, want) {
		t.Errorf("press ticks = %v, want %v (the pass's tick is ordinary)", ticks, want)
	}
	if len(afters) != 3 || !afters[0].WroteDump || afters[1].WroteDump || !afters[2].WroteDump || afters[0].Press || !afters[1].Press || !afters[2].Press {
		t.Errorf("AfterTick results = %+v, want wrote, nothing, wrote, the last two flagged as presses", afters)
	}
}

func TestRunHookedLoopPassTickIsNotAPress(t *testing.T) {
	t.Parallel()
	r := newLoopRecorder()
	stop := startLoop(t, everyInterval(5*time.Millisecond), r, SchedulerHooks{AfterTick: r.after})
	defer stop()
	r.wait(t, 3)
	ticks, _ := r.snapshot()
	for i, press := range ticks {
		if press {
			t.Errorf("tick %d was a press tick without a press", i+1)
		}
	}
}

// A tick that panics is recovered, and AfterTick still follows it (with false), so
// the uploader heals what exists even when the dump could not be written.
func TestRunHookedLoopCallsAfterTickAfterAPanickingTick(t *testing.T) {
	t.Parallel()
	r := newLoopRecorder()
	r.panics = func(n int) bool { return n == 1 }
	stop := startLoop(t, everyInterval(5*time.Millisecond), r, SchedulerHooks{AfterTick: r.after})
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
	stop := startLoop(t, everyInterval(5*time.Millisecond), r, SchedulerHooks{AfterTick: r.after})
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
	stop := startLoop(t, everyInterval(5*time.Millisecond), r, SchedulerHooks{AfterTick: func(TickResult) {
		if calls.Add(1) == 1 {
			panic("boom")
		}
		r.signal <- struct{}{}
	}})
	defer stop()
	r.wait(t, 1)
}

// With no hooks the loop is RunScheduler's old one: it needs no AfterTick, and a
// nil Presses never fires (the existing scheduler tests run through runLoop, which
// is this with zero hooks).
func TestRunHookedLoopWithZeroHooksJustTicks(t *testing.T) {
	t.Parallel()
	var n atomic.Int32
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		runHookedLoop(ctx, everyInterval(5*time.Millisecond), func(bool) TickResult { n.Add(1); return TickResult{} }, SchedulerHooks{}, testDiscardLogger())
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

// A press that arrives after shutdown began does not start a tick, and does not wait for one.
func TestRunHookedLoopDoesNotTickOnAPressAfterCancel(t *testing.T) {
	t.Parallel()
	r := newLoopRecorder()
	presses := NewPresses()
	clk, sched := quietSchedule()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		runHookedLoop(ctx, sched, r.tick, SchedulerHooks{Presses: presses, AfterTick: r.after}, testDiscardLogger())
		close(done)
	}()
	clk.pass(t)
	r.wait(t, 1)
	cancel()
	<-done
	if _, err := presses.Press(context.Background(), nil); !errors.Is(err, ErrSchedulerStopped) {
		t.Errorf("press after the scheduler stopped = %v, want ErrSchedulerStopped", err)
	}
	ticks, _ := r.snapshot()
	if len(ticks) != 1 {
		t.Errorf("ticks = %v, want only the pass's", ticks)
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
