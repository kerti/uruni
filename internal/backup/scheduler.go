package backup

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"runtime/debug"
	"time"

	"github.com/kerti/uruni/internal/stack"
)

// schedulerInterval is how often RunScheduler asks "is a scheduled dump due".
// An hour, not 24h: a fixed 24h ticker anchored at process start would miss a
// due dump by up to a day after downtime (ADR-013 accepts that scheduled work
// pauses when the app is down, but resuming promptly matters). Hourly polling
// against writeDailyIfNeeded's idempotent 24h-window check (ADR-057) makes a
// restart notice the gap within the hour, and keeps the window from drifting by
// more than an hour a day.
const schedulerInterval = time.Hour

// RunScheduler is ADR-013's in-process scheduler: no cron library or separate
// worker, a stdlib time.Ticker in a goroutine started from `serve`
// (cmd/uruni/main.go) and stopped by the ctx cancellation that also stops the
// HTTP server.
//
// It never overlaps itself, by construction not a mutex: one goroutine runs
// one sequential loop, and each tick's work (writeDailyIfNeeded, which
// prunes after a write it makes) completes before the loop waits again. A slow tick delays
// the next; time.Ticker drops undeliverable ticks rather than queue them.
//
// Ordering with the boot-time dump keeps the two writers from racing on one
// file: main.go calls EnsureBootDump synchronously and starts this goroutine
// afterward, so RunScheduler's immediate tick sees a backupDir that boot's
// dump has finished writing.
//
// RunScheduler returns only after ctx is cancelled and the tick in flight (if
// any) has finished, so a caller that waits for it knows nothing is still
// writing a dump. serve waits, bounded, before it closes the database. A
// cancelled ctx stops a tick at its next database read; a dump already being
// written is not interrupted, and it goes through temp file + rename
// (WriteFileAtomic), so an abandoned write never leaves a half-written dump.
//
// A tick that panics is recovered and logged (safeTick) and the loop goes on:
// this goroutine sits outside chi's Recoverer, so an unrecovered panic here
// would take the whole process down, request handlers and all.
func RunScheduler(ctx context.Context, sqlDB *sql.DB, uploadsDir, backupDir string, logger *slog.Logger) {
	RunSchedulerWithHooks(ctx, sqlDB, uploadsDir, backupDir, logger, SchedulerHooks{})
}

// SchedulerHooks are the two optional seams the off-site uploader and the backup
// button hang on the scheduler (ADR-053, ADR-056). The zero value is RunScheduler's
// behaviour exactly.
type SchedulerHooks struct {
	// Presses carries "Cadangkan sekarang" (ADR-056): a request for an immediate tick
	// that writes a manual dump when the fund changed, and an answer for whoever asked,
	// given when that tick has ended. nil means no press can be made.
	Presses *Presses
	// AfterTick is called after every tick, the immediate one at start included,
	// with how that tick ended. It runs on the scheduler's goroutine, so it must
	// not block: it only signals the uploader. A tick that failed or panicked still
	// calls it (the uploader heals what exists), with the failure in Err. It is
	// not called once ctx is cancelled. nil is skipped.
	AfterTick func(TickResult)
}

// TickResult is how one scheduler tick ended.
type TickResult struct {
	// Press is true for the tick a "Cadangkan sekarang" press asked for, and PressID is
	// the id Presses gave that arming (the one onArm received); 0 for an ordinary tick.
	// A press that arrives while a press tick runs arms a later tick with a later id, so
	// a consumer matches the id against the latest arming rather than trusting Press alone.
	Press   bool
	PressID int
	// WroteDump is true when the tick wrote a dump (a scheduled one, or for a press a manual one).
	WroteDump bool
	// Dump is the dump the tick wrote; for a press that wrote nothing, the newest scheduled
	// or manual dump. The zero value when there is none, and for an ordinary tick that wrote nothing.
	Dump DumpInfo
	// Err is why the tick could not do its work: the dump write or its integrity
	// check failed, or the tick panicked (errTickPanicked; the panic value is
	// never carried, it could hold ledger data). Nil for a tick that wrote or
	// found nothing to write. It is a local failure, not an off-site one.
	Err error
}

// errTickPanicked is TickResult.Err for a tick that panicked and was recovered.
var errTickPanicked = errors.New("backup: the scheduled tick panicked")

// RunSchedulerWithHooks is RunScheduler with the hooks.
func RunSchedulerWithHooks(ctx context.Context, sqlDB *sql.DB, uploadsDir, backupDir string, logger *slog.Logger, hooks SchedulerHooks) {
	tick := func(press bool) TickResult {
		var (
			dump    DumpInfo
			written bool
			err     error
		)
		if press {
			dump, written, err = writeManualIfChanged(ctx, sqlDB, uploadsDir, backupDir, time.Now(), logger)
		} else {
			dump, written, err = writeKind(ctx, sqlDB, uploadsDir, backupDir, time.Now(), KindScheduled, logger)
		}
		if err != nil {
			if errors.Is(err, context.Canceled) {
				// Shutdown cut the tick short; the next boot's dump picks the day up.
				// Any other error, even one that lands as shutdown starts, is a real
				// failure and logged as one.
				logger.Info("scheduled backup dump interrupted by shutdown")
				return TickResult{Press: press}
			}
			logger.Error("scheduled backup dump failed", "error", err, "press", press)
			return TickResult{Press: press, Err: err}
		}
		if !written {
			return TickResult{Press: press, Dump: dump}
		}
		logger.Info("wrote backup dump", "name", dump.Name, "kind", string(dump.Kind))
		return TickResult{Press: press, WroteDump: true, Dump: dump}
	}

	runHookedLoop(ctx, schedulerInterval, tick, hooks, logger)
}

// runLoop is RunScheduler's loop over an injectable tick and interval, the seam
// the tests use to make a tick panic or an interval short.
func runLoop(ctx context.Context, interval time.Duration, tick func(), logger *slog.Logger) {
	runHookedLoop(ctx, interval, func(bool) TickResult { tick(); return TickResult{} }, SchedulerHooks{}, logger)
}

// runHookedLoop is the loop itself: the hourly ticker, plus a press when hooks has
// Presses. tick is told whether it is a press's tick and says how it ended.
func runHookedLoop(ctx context.Context, interval time.Duration, tick func(press bool) TickResult, hooks SchedulerHooks, logger *slog.Logger) {
	// Whatever way the loop ends, whoever waits on a press hears of it: a press that
	// outlives the scheduler would otherwise wait for a tick that never comes.
	defer hooks.Presses.stop()

	// Fires once immediately, not only on the first hourly tick: a treasurer who
	// restarts after days down should not wait up to an hour for the day's dump.
	// writeDailyIfNeeded is cheap when there is nothing to do (one directory
	// listing, no write) and idempotent either way.
	runTick(ctx, tick, nil, hooks, logger)

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			// select picks at random when both are ready; a cancelled ctx wins.
			if ctx.Err() != nil {
				return
			}
			runTick(ctx, tick, nil, hooks, logger)
		case <-hooks.Presses.wakeC(): // a nil channel is never ready
			if ctx.Err() != nil {
				return
			}
			if t := hooks.Presses.begin(); t != nil {
				runTick(ctx, tick, t, hooks, logger)
			}
		}
	}
}

// runTick is one tick and the AfterTick that follows it, each behind its own
// recover so neither can end the loop. press is the press this tick answers, nil
// for an ordinary tick.
//
// For a press the order is: the tick ends, AfterTick tells the uploader (which marks
// the press's tick as done, if it is still the latest arming), and then the people
// waiting on the press are released. A press that arrives while the tick runs is not
// part of it (Presses.begin): it arms a later tick, and the id in the TickResult is how
// the uploader tells this tick's end from that one's.
func runTick(ctx context.Context, tick func(press bool) TickResult, press *pressTick, hooks SchedulerHooks, logger *slog.Logger) {
	var res TickResult
	if safeTick(func() { res = tick(press != nil) }, logger) {
		res = TickResult{Err: errTickPanicked}
	}
	if press != nil {
		res.Press, res.PressID = true, press.id
	}
	if hooks.AfterTick != nil && ctx.Err() == nil {
		safeTick(func() { hooks.AfterTick(res) }, logger)
	}
	if press != nil {
		hooks.Presses.end(press, pressOutcomeOf(ctx, res))
	}
}

// safeTick runs one tick and turns a panic into an error log with the stack, so
// the next tick still runs. The panic value is logged only when the runtime
// raised it (an index out of range, a nil dereference: text that cannot carry
// ledger data); any other value is reduced to its type, because a value built
// by the program could hold a name or an amount and ADR-022 keeps those out of
// the log. The stack says where it happened either way.
//
// It reports whether the tick panicked.
func safeTick(tick func(), logger *slog.Logger) (panicked bool) {
	defer func() {
		v := recover()
		if v == nil {
			return
		}
		panicked = true
		logger.Error("scheduled backup tick panicked", "panic", stack.Describe(v), "stack", stack.WithoutArgs(debug.Stack()))
	}()
	tick()
	return false
}
