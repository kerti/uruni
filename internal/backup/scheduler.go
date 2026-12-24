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

// RunScheduler is ADR-013's in-process scheduler: no cron library or separate
// worker, one goroutine started from `serve` (cmd/uruni/main.go) and stopped by
// the ctx cancellation that also stops the HTTP server.
//
// A pass runs at a set minute of every hour (SchedulerHooks.Minute, ADR-057
// section 3), aligned to the wall clock and not to boot, and nothing runs at
// boot: a boot waits for the minute, up to an hour (the pre-upgrade database
// copy, taken at boot, covers the wait). Each wait re-reads the wall clock, so
// no state is carried between passes: a clock stepped back is believed (the next
// pass is the next set minute on the new clock, never held back by the size of
// the step), and a pass that could not start within a minute of its instant
// because a tick before it was still running is dropped, so no pass runs late
// and off its minute (passGrace).
//
// It never overlaps itself, by construction not a mutex: one goroutine runs
// one sequential loop, and each tick's work (the dump check, which prunes after a
// write it makes) completes before the loop waits again.
//
// The format-version dump ADR-012 promises (a restorable backup in the running
// binary's format) is the first thing a pass does when the newest dump is of
// another format, and so comes at the first set minute and not at boot.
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

// SchedulerHooks are the optional seams the off-site uploader and the backup
// button hang on the scheduler (ADR-053, ADR-056), and the minute the passes run
// at. The zero value is RunScheduler's behaviour exactly.
type SchedulerHooks struct {
	// Minute is URUNI_SCHEDULE_MINUTE: the minute of every hour the passes run at,
	// 0 to 59 (config.Load has refused anything else). The zero value is :00.
	Minute int
	// Presses carries "Cadangkan sekarang" (ADR-056): a request for an immediate tick
	// that writes a manual dump when the fund changed, and an answer for whoever asked,
	// given when that tick has ended. nil means no press can be made.
	Presses *Presses
	// AfterTick is called after every tick, a pass's or a press's, with how that tick
	// ended. It runs on the scheduler's goroutine, so it must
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
	runSchedulerOn(ctx, realPassSchedule(hooks.Minute), sqlDB, uploadsDir, backupDir, logger, hooks)
}

// runSchedulerOn is RunSchedulerWithHooks over an injectable schedule, the seam the
// tests use to put the real tick (the dump work) behind a clock they drive.
func runSchedulerOn(ctx context.Context, sched passSchedule, sqlDB *sql.DB, uploadsDir, backupDir string, logger *slog.Logger, hooks SchedulerHooks) {
	tick := func(press bool) TickResult {
		var (
			dump    DumpInfo
			written bool
			err     error
		)
		if press {
			dump, written, err = writeManualIfChanged(ctx, sqlDB, uploadsDir, backupDir, time.Now(), logger)
		} else {
			dump, written, err = writePass(ctx, sqlDB, uploadsDir, backupDir, time.Now(), logger)
		}
		if err != nil {
			if errors.Is(err, context.Canceled) {
				// Shutdown cut the tick short; the next pass after the next boot picks the day up.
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

	runHookedLoop(ctx, sched, tick, hooks, logger)
}

// writePass is an ordinary pass's dump work. When the newest dump on disk is not
// in the running binary's format (or there is none) it writes a fresh scheduled
// one at once (ADR-012: a restorable backup in the current format always exists;
// it counts as the window's scheduled copy and skips the change check, as the
// boot dump always has), and that is the pass's dump. Otherwise it is the daily
// check: a scheduled dump when the window is open and the fund changed.
func writePass(ctx context.Context, sqlDB *sql.DB, uploadsDir, backupDir string, now time.Time, logger *slog.Logger) (DumpInfo, bool, error) {
	if dump, written, err := EnsureFormatVersionDump(ctx, sqlDB, uploadsDir, backupDir, now, logger); err != nil || written {
		return dump, written, err
	}
	return writeKind(ctx, sqlDB, uploadsDir, backupDir, now, KindScheduled, logger)
}

// runLoop is the loop over an injectable tick and schedule, with no hooks: the
// seam the tests use to make a tick panic or a pass come at once.
func runLoop(ctx context.Context, sched passSchedule, tick func(), logger *slog.Logger) {
	runHookedLoop(ctx, sched, func(bool) TickResult { tick(); return TickResult{} }, SchedulerHooks{}, logger)
}

// runHookedLoop is the loop itself: a pass at each instant sched names, plus a
// press when hooks has Presses. tick is told whether it is a press's tick and says
// how it ended.
//
// Every wait starts from the wall clock as it reads then: the next pass is the
// first set minute strictly after now, a fresh timer waits for it, and nothing
// from before carries over. So a tick that overran an instant is simply gone (the
// next wait is aimed past it), and a wall clock stepped back is believed, since
// there is no "last pass" instant to hold the next one behind. A timer that
// fires with the clock not yet at the pass (stepped back, or early) re-aims, and
// one that fires more than passGrace after the pass (a suspended host, a clock
// stepped forward) drops it.
//
// Nothing runs at the start. A boot waits for the first set minute; the one thing
// done at boot is the uploader's listing (cmd/uruni/main.go), which is not a tick.
func runHookedLoop(ctx context.Context, sched passSchedule, tick func(press bool) TickResult, hooks SchedulerHooks, logger *slog.Logger) {
	// Whatever way the loop ends, whoever waits on a press hears of it: a press that
	// outlives the scheduler would otherwise wait for a tick that never comes.
	defer hooks.Presses.stop()

	for {
		if ctx.Err() != nil {
			return
		}
		now := sched.now()
		next := sched.next(now)
		fired, stop := sched.newTimer(next.Sub(now))

		select {
		case <-ctx.Done():
			stop()
			return
		case <-fired:
			stop()
			// select picks at random when both are ready; a cancelled ctx wins.
			if ctx.Err() != nil {
				return
			}
			switch late := sched.now().Sub(next); {
			case late < 0:
				// The wall clock was stepped back (or the timer ran early): the pass is
				// not due yet by the clock as it reads now. Aim again from here.
				continue
			case late > passGrace:
				logger.Info("a scheduled pass was not taken within a minute of its time and was dropped", "late", late.Round(time.Second).String())
				continue
			}
			runTick(ctx, tick, nil, hooks, logger)
		case <-hooks.Presses.wakeC(): // a nil channel is never ready
			stop()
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
