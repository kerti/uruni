package backup

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// "Cadangkan sekarang"'s reply slot (ADR-056): a press asks the scheduler's goroutine
// for a tick and is answered with how that tick ended; overlapping presses share one
// tick, and a press after it ended arms a new one. These run the real loop over a tick
// the test controls.

// gatedLoop is runHookedLoop with a tick that waits on a gate for press ticks and
// counts them. Ordinary ticks (a pass's) pass straight through.
type gatedLoop struct {
	presses    *Presses
	gate       chan struct{} // a press tick waits for a receive
	inTick     chan struct{} // a press tick says it has started
	pressTicks atomic.Int32
	outcome    func(n int) TickResult
	afterSaw   chan bool // for each press AfterTick: was the press still unreleased?
	// hold, when set, keeps the loop busy in an ordinary pass's tick (the one the
	// fake clock's pass starts) until it is closed, so presses made meanwhile all
	// arrive before any press tick has started.
	hold    chan struct{}
	holding chan struct{} // closed when the ordinary tick has started and is held
	clk     *fakeClock
	cancel  context.CancelFunc
	done    chan struct{}
}

func startGatedLoop(t *testing.T) *gatedLoop { return startGatedLoopWith(t, false) }

func startGatedLoopWith(t *testing.T, held bool) *gatedLoop {
	t.Helper()
	g := &gatedLoop{
		presses: NewPresses(),
		gate:    make(chan struct{}),
		inTick:  make(chan struct{}, 10),
		// A buffer: a test that does not look must not block the loop.
		afterSaw: make(chan bool, 10),
	}
	g.outcome = func(int) TickResult { return TickResult{} }
	if held {
		g.hold = make(chan struct{})
		g.holding = make(chan struct{})
	}
	ctx, cancel := context.WithCancel(context.Background())
	g.cancel = cancel
	g.done = make(chan struct{})
	tick := func(press bool) TickResult {
		if !press {
			if g.hold != nil {
				close(g.holding)
				<-g.hold
			}
			return TickResult{}
		}
		n := int(g.pressTicks.Add(1))
		g.inTick <- struct{}{}
		<-g.gate
		res := g.outcome(n)
		res.Press = true
		return res
	}
	after := func(r TickResult) {
		if !r.Press {
			return
		}
		g.presses.mu.Lock()
		stillArmed := g.presses.running != nil
		g.presses.mu.Unlock()
		g.afterSaw <- stillArmed
	}
	clk, sched := quietSchedule()
	g.clk = clk
	go func() {
		runHookedLoop(ctx, sched, tick, SchedulerHooks{Presses: g.presses, AfterTick: after}, testDiscardLogger())
		close(g.done)
	}()
	if held {
		clk.pass(t)
		select {
		case <-g.holding:
		case <-time.After(5 * time.Second):
			t.Fatal("the pass's tick never started")
		}
	}
	t.Cleanup(func() {
		cancel()
		select {
		case <-g.done:
		case <-time.After(5 * time.Second):
			t.Error("the loop did not stop")
		}
	})
	return g
}

type pressAnswer struct {
	out PressOutcome
	err error
}

func (g *gatedLoop) press(ctx context.Context, onArm func(int)) <-chan pressAnswer {
	ch := make(chan pressAnswer, 1)
	go func() {
		out, err := g.presses.Press(ctx, onArm)
		ch <- pressAnswer{out, err}
	}()
	return ch
}

func receive[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		panic("unreachable")
	}
}

// The answer is how the press's own tick ended: the dump it wrote.
func TestAPressIsAnsweredWithHowItsTickEnded(t *testing.T) {
	t.Parallel()
	g := startGatedLoop(t)
	want := DumpInfo{Name: "uruni-20261001-120000-manual-fv2-aaaaaaaaaaaa.zip", Kind: KindManual}
	g.outcome = func(int) TickResult { return TickResult{WroteDump: true, Dump: want} }

	ans := g.press(context.Background(), nil)
	receive(t, g.inTick, "the press tick")
	g.gate <- struct{}{}

	got := receive(t, ans, "the answer")
	if got.err != nil || !got.out.Wrote || got.out.Dump.Name != want.Name {
		t.Fatalf("answer = %+v, want the dump the tick wrote", got)
	}
}

// A tick that wrote nothing answers with the newest dump and no write.
func TestAPressOnAnUnchangedFundAnswersWithTheNewestDump(t *testing.T) {
	t.Parallel()
	g := startGatedLoop(t)
	newest := DumpInfo{Name: "uruni-20261001-030000-daily-fv2-bbbbbbbbbbbb.zip", Kind: KindScheduled}
	g.outcome = func(int) TickResult { return TickResult{Dump: newest} }

	ans := g.press(context.Background(), nil)
	receive(t, g.inTick, "the press tick")
	g.gate <- struct{}{}

	got := receive(t, ans, "the answer")
	if got.err != nil || got.out.Wrote || got.out.Dump.Name != newest.Name {
		t.Fatalf("answer = %+v, want nothing written and the newest dump", got)
	}
}

// A dump that could not be written is the press's error, and only that press's.
func TestAPressWhoseTickFailedGetsTheError(t *testing.T) {
	t.Parallel()
	g := startGatedLoop(t)
	boom := errors.New("integrity check failed")
	g.outcome = func(n int) TickResult {
		if n == 1 {
			return TickResult{Err: boom}
		}
		return TickResult{}
	}

	ans := g.press(context.Background(), nil)
	receive(t, g.inTick, "the first tick")
	g.gate <- struct{}{}
	if got := receive(t, ans, "the first answer"); !errors.Is(got.err, boom) {
		t.Fatalf("first answer = %+v, want the tick's error", got)
	}

	ans = g.press(context.Background(), nil)
	receive(t, g.inTick, "the second tick")
	g.gate <- struct{}{}
	if got := receive(t, ans, "the second answer"); got.err != nil {
		t.Errorf("the old error leaked into the next press: %+v", got)
	}
}

// waitWaiting waits until n presses are inside Press (armed or joined).
func (g *gatedLoop) waitWaiting(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for g.presses.Waiting() != n {
		if time.Now().After(deadline) {
			t.Fatalf("waiting presses = %d, want %d", g.presses.Waiting(), n)
		}
		time.Sleep(time.Millisecond)
	}
}

// Presses that all arrive before the tick has started share it and get the same answer;
// the arm hook runs once, for the one arming.
func TestPressesBeforeTheTickStartsJoinOneTick(t *testing.T) {
	t.Parallel()
	g := startGatedLoopWith(t, true) // the loop is busy, so no press tick can have started
	want := DumpInfo{Name: "uruni-20261001-120000-manual-fv2-aaaaaaaaaaaa.zip", Kind: KindManual}
	g.outcome = func(int) TickResult { return TickResult{WroteDump: true, Dump: want} }
	var armed []int
	var mu sync.Mutex
	onArm := func(id int) {
		mu.Lock()
		armed = append(armed, id)
		mu.Unlock()
	}

	first := g.press(context.Background(), onArm)
	second := g.press(context.Background(), onArm)
	third := g.press(context.Background(), onArm)
	g.waitWaiting(t, 3)
	close(g.hold)
	receive(t, g.inTick, "the press tick")
	g.gate <- struct{}{}

	for i, ch := range []<-chan pressAnswer{first, second, third} {
		got := receive(t, ch, "an answer")
		if got.err != nil || !got.out.Wrote || got.out.Dump.Name != want.Name {
			t.Errorf("press %d answer = %+v, want the shared one", i, got)
		}
	}
	if n := g.pressTicks.Load(); n != 1 {
		t.Errorf("press ticks = %d, want one tick for three presses", n)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(armed) != 1 || armed[0] != 1 {
		t.Errorf("arm hook ran with %v, want once with id 1 (a joiner arms nothing)", armed)
	}
}

// A press that arrives once the loop has begun a press tick is not part of it: that tick
// may have checked for changes before the newest entry. It gets a tick of its own, after
// the first, so a change made between the two is written and answered 201.
func TestAPressDuringARunningPressTickIsNotJoined(t *testing.T) {
	t.Parallel()
	g := startGatedLoop(t)
	unchanged := DumpInfo{Name: "uruni-20261001-030000-daily-fv2-bbbbbbbbbbbb.zip", Kind: KindScheduled}
	written := DumpInfo{Name: "uruni-20261001-120000-manual-fv2-aaaaaaaaaaaa.zip", Kind: KindManual}
	g.outcome = func(n int) TickResult {
		if n == 1 {
			return TickResult{Dump: unchanged} // checked before the treasurer's newest entry
		}
		return TickResult{WroteDump: true, Dump: written}
	}
	var mu sync.Mutex
	var armed []int
	onArm := func(id int) {
		mu.Lock()
		armed = append(armed, id)
		mu.Unlock()
	}

	first := g.press(context.Background(), onArm)
	receive(t, g.inTick, "the first press tick") // running: it has begun
	second := g.press(context.Background(), onArm)
	g.waitWaiting(t, 2)

	g.gate <- struct{}{} // the first tick ends
	if got := receive(t, first, "the first answer"); got.err != nil || got.out.Wrote || got.out.Dump.Name != unchanged.Name {
		t.Fatalf("first answer = %+v, want its own tick's: nothing written", got)
	}
	select {
	case got := <-second:
		t.Fatalf("the second press was answered by the first tick: %+v", got)
	default:
	}
	receive(t, g.inTick, "the second press tick")
	g.gate <- struct{}{}
	if got := receive(t, second, "the second answer"); got.err != nil || !got.out.Wrote || got.out.Dump.Name != written.Name {
		t.Fatalf("second answer = %+v, want its own tick's: the dump written", got)
	}
	if n := g.pressTicks.Load(); n != 2 {
		t.Errorf("press ticks = %d, want 2", n)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(armed) != 2 || armed[0] != 1 || armed[1] != 2 {
		t.Errorf("arm hook ran with %v, want ids 1 then 2", armed)
	}
}

// Both ticks tell AfterTick which arming they answer, so a consumer can tell them apart.
func TestEachPressTickCarriesItsArmingsID(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var ids []int
	presses := NewPresses()
	tick := func(press bool) TickResult { return TickResult{Press: press} }
	after := func(r TickResult) {
		if r.Press {
			mu.Lock()
			ids = append(ids, r.PressID)
			mu.Unlock()
		}
	}
	_, sched := quietSchedule()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		runHookedLoop(ctx, sched, tick, SchedulerHooks{Presses: presses, AfterTick: after}, testDiscardLogger())
		close(done)
	}()
	defer func() { cancel(); <-done }()
	for range 2 {
		if _, err := presses.Press(context.Background(), nil); err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(ids) != 2 || ids[0] != 1 || ids[1] != 2 {
		t.Errorf("AfterTick press ids = %v, want 1, 2", ids)
	}
}

// A press after the tick has ended is a new press: a new tick, its own arm hook.
func TestAPressAfterTheTickEndedReArms(t *testing.T) {
	t.Parallel()
	g := startGatedLoop(t)
	var armed atomic.Int32
	onArm := func(int) { armed.Add(1) }

	for i := 1; i <= 2; i++ {
		ans := g.press(context.Background(), onArm)
		receive(t, g.inTick, "a press tick")
		g.gate <- struct{}{}
		if got := receive(t, ans, "an answer"); got.err != nil {
			t.Fatalf("press %d: %v", i, got.err)
		}
		if n := armed.Load(); int(n) != i {
			t.Errorf("after press %d the arm hook ran %d times, want %d", i, n, i)
		}
	}
	if n := g.pressTicks.Load(); n != 2 {
		t.Errorf("press ticks = %d, want 2", n)
	}
}

// AfterTick (which tells the uploader the press's tick is done) comes before the press is
// released: a press arriving after the release re-arms, so the uploader can never
// confuse two ticks.
func TestAfterTickComesBeforeThePressIsReleased(t *testing.T) {
	t.Parallel()
	g := startGatedLoop(t)
	ans := g.press(context.Background(), nil)
	receive(t, g.inTick, "the press tick")
	g.gate <- struct{}{}
	receive(t, ans, "the answer")
	if stillArmed := receive(t, g.afterSaw, "AfterTick"); !stillArmed {
		t.Error("the press was released before AfterTick ran")
	}
}

// A press made while a pass's tick runs waits for its own tick.
func TestAPressDuringAnOrdinaryTickGetsItsOwnTick(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var order []string
	hourlyRunning := make(chan struct{})
	releaseHourly := make(chan struct{})
	presses := NewPresses()
	tick := func(press bool) TickResult {
		mu.Lock()
		order = append(order, map[bool]string{false: "ordinary", true: "press"}[press])
		n := len(order)
		mu.Unlock()
		if n == 1 { // the pass's tick is the slow one
			close(hourlyRunning)
			<-releaseHourly
		}
		return TickResult{Press: press, WroteDump: press}
	}
	clk, sched := quietSchedule()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		runHookedLoop(ctx, sched, tick, SchedulerHooks{Presses: presses}, testDiscardLogger())
		close(done)
	}()
	defer func() { cancel(); <-done }()

	clk.pass(t)
	<-hourlyRunning
	ans := make(chan pressAnswer, 1)
	go func() { out, err := presses.Press(context.Background(), nil); ans <- pressAnswer{out, err} }()
	time.Sleep(50 * time.Millisecond)
	select {
	case got := <-ans:
		t.Fatalf("the press was answered by the ordinary tick: %+v", got)
	default:
	}
	close(releaseHourly)
	got := receive(t, ans, "the answer")
	if got.err != nil || !got.out.Wrote {
		t.Errorf("answer = %+v, want the press tick's", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(order) != 2 || order[0] != "ordinary" || order[1] != "press" {
		t.Errorf("ticks = %v, want the ordinary one, then the press's own", order)
	}
}

// If the client goes away its press returns, and the tick still runs to its end.
func TestAPressWhoseCallerLeavesStillFinishesItsTick(t *testing.T) {
	t.Parallel()
	g := startGatedLoop(t)
	ctx, cancel := context.WithCancel(context.Background())
	ans := g.press(ctx, nil)
	receive(t, g.inTick, "the press tick")
	cancel()
	if got := receive(t, ans, "the caller's return"); !errors.Is(got.err, context.Canceled) {
		t.Fatalf("answer = %+v, want the caller's cancellation", got)
	}
	g.gate <- struct{}{}
	if stillArmed := receive(t, g.afterSaw, "AfterTick"); !stillArmed {
		t.Error("the tick did not finish as a press tick")
	}
	// The slot is free again afterwards.
	again := g.press(context.Background(), nil)
	receive(t, g.inTick, "the next press tick")
	g.gate <- struct{}{}
	if got := receive(t, again, "the next answer"); got.err != nil {
		t.Errorf("the next press: %v", got.err)
	}
}

// Shutdown with a press waiting releases it with ErrSchedulerStopped, and a press made
// afterwards does not wait for a tick that will never come.
func TestShutdownReleasesAWaitingPress(t *testing.T) {
	t.Parallel()
	g := startGatedLoop(t)
	ans := g.press(context.Background(), nil)
	receive(t, g.inTick, "the press tick")
	g.cancel()
	g.gate <- struct{}{} // the tick in flight ends; shutdown stops what follows

	got := receive(t, ans, "the answer")
	if !errors.Is(got.err, ErrSchedulerStopped) {
		t.Fatalf("answer = %+v, want ErrSchedulerStopped", got)
	}
	<-g.done
	if _, err := g.presses.Press(context.Background(), nil); !errors.Is(err, ErrSchedulerStopped) {
		t.Errorf("press after shutdown = %v, want ErrSchedulerStopped at once", err)
	}
}

// A press whose scheduler never started waits only as long as its own context.
func TestAPressWithNoSchedulerWaitsOnlyForItsContext(t *testing.T) {
	t.Parallel()
	presses := NewPresses()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := presses.Press(ctx, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("press = %v, want the context's deadline", err)
	}
}

// A tick that panics still answers its press (with the error), so nobody waits for ever.
func TestAPressWhoseTickPanickedIsAnsweredWithAnError(t *testing.T) {
	t.Parallel()
	presses := NewPresses()
	tick := func(press bool) TickResult {
		if press {
			panic("boom")
		}
		return TickResult{}
	}
	_, sched := quietSchedule()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		runHookedLoop(ctx, sched, tick, SchedulerHooks{Presses: presses}, testDiscardLogger())
		close(done)
	}()
	defer func() { cancel(); <-done }()

	pctx, pcancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer pcancel()
	if _, err := presses.Press(pctx, nil); !errors.Is(err, errTickPanicked) {
		t.Errorf("press whose tick panicked = %v, want errTickPanicked", err)
	}
}

// stop releases the tick the loop has begun as well as the one still waiting to start.
func TestStopReleasesTheRunningAndThePendingTick(t *testing.T) {
	t.Parallel()
	p := NewPresses()
	var wg sync.WaitGroup
	answers := make(chan error, 2)
	press := func() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := p.Press(context.Background(), nil)
			answers <- err
		}()
	}
	press()
	deadline := time.Now().Add(5 * time.Second)
	for p.Waiting() != 1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	<-p.wake
	if p.begin() == nil { // the loop begins it; a press now arms a second one
		t.Fatal("nothing to begin")
	}
	press()
	for p.Waiting() != 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if p.Waiting() != 2 {
		t.Fatalf("waiting = %d, want 2: the second press must arm its own tick, not join the running one", p.Waiting())
	}

	p.stop()
	wg.Wait()
	for range 2 {
		if err := <-answers; !errors.Is(err, ErrSchedulerStopped) {
			t.Errorf("answer = %v, want ErrSchedulerStopped", err)
		}
	}
}
