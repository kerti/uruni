package backup

import (
	"context"
	"errors"
	"sync"
)

// "Cadangkan sekarang" (ADR-056): a press asks the scheduler's own goroutine for a
// tick and waits for how that tick ended. The request handler never writes a dump,
// which is ADR-053's one-writer rule: a press racing the hourly tick cannot write
// two dumps, because only one goroutine ever writes.

// ErrSchedulerStopped is what a press is answered with when the scheduler has
// ended (shutdown) before the tick it asked for could finish.
var ErrSchedulerStopped = errors.New("backup: the scheduler has stopped")

// PressOutcome is how the tick a press asked for ended.
type PressOutcome struct {
	// Dump is the manual dump the tick wrote, or when the fund was unchanged the
	// newest scheduled or manual dump. The zero value only alongside an Err.
	Dump DumpInfo
	// Wrote is true when the tick wrote Dump.
	Wrote bool
	// Err is why no dump could be written, or ErrSchedulerStopped.
	Err error
}

// pressTick is one asked-for tick, shared by every press that joined it before it started.
type pressTick struct {
	// id identifies the arming: Presses numbers them 1, 2, 3 in the order they armed. It
	// is handed to onArm and comes back in TickResult.PressID, so a consumer of AfterTick
	// can tell this tick's end from an earlier one's.
	id   int
	done chan struct{}
	out  PressOutcome
}

// Presses is the seam between the backup button and the scheduler's loop.
//
// A press while no press tick is waiting to start arms one: the loop is woken, runs a
// tick that writes a manual dump when the fund changed, and hands every waiter the same
// answer. A press that arrives before that tick has started joins it, since the tick
// will read the fund after the press. A press that arrives once the loop has begun the
// tick does not join it: the tick may already have checked for changes before the
// newest entry, so the answer could be a false "nothing new". It arms a tick of its own
// that runs after the first. The zero value is not usable; NewPresses makes one.
type Presses struct {
	mu      sync.Mutex
	cur     *pressTick // asked for and not yet begun by the loop; nil when none is
	running *pressTick // begun by the loop and not yet ended; nil when none is
	nextID  int
	waiting int // presses inside Press, armed or joined, not yet answered
	wake    chan struct{}
	stopped bool
}

// NewPresses returns an idle Presses.
func NewPresses() *Presses {
	return &Presses{wake: make(chan struct{}, 1)}
}

// Press asks for a tick and waits for how it ended.
//
// onArm, when not nil, runs once, under the lock that decides arm-or-join, only for a
// press that arms a new tick (a press that joins one asks nothing new), with that
// tick's id. The uploader uses it to mark the press pending and clear the last button
// result before any answer exists. It must not block and must not call back into Presses.
//
// If ctx ends first, Press returns its error: the tick still runs to its end, and so
// does the upload after it. A Presses whose scheduler has stopped answers
// ErrSchedulerStopped at once.
func (p *Presses) Press(ctx context.Context, onArm func(id int)) (PressOutcome, error) {
	p.mu.Lock()
	if p.stopped {
		p.mu.Unlock()
		return PressOutcome{}, ErrSchedulerStopped
	}
	t := p.cur
	if t == nil {
		p.nextID++
		t = &pressTick{id: p.nextID, done: make(chan struct{})}
		p.cur = t
		if onArm != nil {
			onArm(t.id)
		}
		select {
		case p.wake <- struct{}{}:
		default: // cannot be full here: the loop took the last one before it began its tick
		}
	}
	p.waiting++
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		p.waiting--
		p.mu.Unlock()
	}()

	select {
	case <-t.done:
		return t.out, t.out.Err
	case <-ctx.Done():
		return PressOutcome{}, ctx.Err()
	}
}

// wakeC is the channel the loop selects on. A nil Presses has none, and a nil
// channel is never ready.
func (p *Presses) wakeC() <-chan struct{} {
	if p == nil {
		return nil
	}
	return p.wake
}

// Waiting is how many presses are inside Press right now, waiting for an answer. For
// tests, which need to know that every press has armed or joined before they let the
// loop start its tick.
func (p *Presses) Waiting() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.waiting
}

// begin is the loop taking the pending press for its tick. From here a new press no
// longer joins it: it arms a tick of its own (the wake slot is free, the loop has just
// consumed it). The tick is kept as running so that stop can still release it. nil
// means a stale wake.
func (p *Presses) begin() *pressTick {
	p.mu.Lock()
	defer p.mu.Unlock()
	t := p.cur
	p.cur = nil
	p.running = t
	return t
}

// end releases everyone waiting on t with out.
func (p *Presses) end(t *pressTick, out PressOutcome) {
	p.mu.Lock()
	defer p.mu.Unlock()
	select {
	case <-t.done: // stop released it already
		return
	default:
	}
	if p.running == t {
		p.running = nil
	}
	t.out = out
	close(t.done)
}

// stop is the scheduler's loop ending: the press in flight is released with
// ErrSchedulerStopped, and every later press is refused.
func (p *Presses) stop() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stopped = true
	for _, t := range []*pressTick{p.running, p.cur} {
		if t == nil {
			continue
		}
		select {
		case <-t.done:
		default:
			t.out = PressOutcome{Err: ErrSchedulerStopped}
			close(t.done)
		}
	}
	p.running, p.cur = nil, nil
}

// pressOutcomeOf turns how a press's tick ended into what its waiters are told. A tick
// cut short by shutdown is the scheduler stopping, not a dump that failed.
func pressOutcomeOf(ctx context.Context, res TickResult) PressOutcome {
	switch {
	case ctx.Err() != nil:
		return PressOutcome{Err: ErrSchedulerStopped}
	case res.Err != nil:
		return PressOutcome{Err: res.Err}
	default:
		return PressOutcome{Dump: res.Dump, Wrote: res.WroteDump}
	}
}
