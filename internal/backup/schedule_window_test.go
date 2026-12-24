package backup

import (
	"context"
	"testing"
	"time"
)

// ADR-057 section 3: every window is its length less 5 minutes, so a pass that comes a little
// sooner than the day before still finds the daily window over and the daily time does
// not creep an hour later.
func TestTheWindowIsTwentyFourHoursLessTheTolerance(t *testing.T) {
	t.Parallel()
	if PassTolerance != 5*time.Minute {
		t.Errorf("PassTolerance = %v, want 5m", PassTolerance)
	}
	if ScheduledWindow != 23*time.Hour+55*time.Minute {
		t.Errorf("ScheduledWindow = %v, want 23h55m", ScheduledWindow)
	}
}

func TestWithinScheduledWindowAtItsEdges(t *testing.T) {
	t.Parallel()
	taken := time.Date(2026, 12, 23, 10, 0, 3, 0, time.UTC)
	cases := []struct {
		name string
		now  time.Time
		want bool
	}{
		{"the same instant", taken, true},
		{"an hour later", taken.Add(time.Hour), true},
		{"23h54m59s", taken.Add(23*time.Hour + 54*time.Minute + 59*time.Second), true},
		{"23h54m59.999999999s", taken.Add(23*time.Hour + 55*time.Minute - 1), true},
		{"23h55m", taken.Add(23*time.Hour + 55*time.Minute), false},
		{"24h", taken.Add(24 * time.Hour), false},
		{"a dump dated after now never holds it", taken.Add(-time.Second), false},
		{"a dump a day after now never holds it", taken.Add(-24 * time.Hour), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := withinScheduledWindow(taken, tc.now); got != tc.want {
				t.Errorf("withinScheduledWindow(taken, %s later) = %v, want %v", tc.now.Sub(taken), got, tc.want)
			}
		})
	}
}

// The daily time does not creep: a pass at :00 each hour that wrote a dump at 10:00:03 yesterday
// writes today's at the 10:00 pass, though that is 23h59m57s later, and a pass at 09:00 the
// same day (not 24h later) does not.
func TestTheDailyTimeDoesNotCreepLater(t *testing.T) {
	t.Parallel()
	taken := time.Date(2026, 12, 23, 10, 0, 3, 0, time.UTC)
	if !withinScheduledWindow(taken, time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)) {
		t.Error("the 09:00 pass is inside the window, want it kept")
	}
	if withinScheduledWindow(taken, time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)) {
		t.Error("the 10:00 pass the next day is inside the window, want it due: the time would creep an hour")
	}
}

// writePass is an ordinary pass's dump work: the format-version dump first, when the newest
// dump is of another format, and otherwise the daily check.
func TestWritePassWritesTheFormatVersionDumpAtOnceAndThenTheDailyCheck(t *testing.T) {
	t.Parallel()
	sqlDB := newTestDB(t)
	uploadsDir := t.TempDir()
	buildFixture(t, sqlDB, uploadsDir)
	backupDir := t.TempDir()
	ctx := context.Background()
	logger := testDiscardLogger()

	// A scheduled dump of an older format taken an hour ago: the daily window holds, but a dump the
	// running binary can restore comes first all the same (ADR-012).
	now := jakartaTime(2026, 9, 30, 12, 0, 0)
	writeDumpFile(t, backupDir, BuildDumpName(now.Add(-time.Hour), KindScheduled, FormatVersion-1, "aaaaaaaaaaaaaaaa"))

	dump, written, err := writePass(ctx, sqlDB, uploadsDir, backupDir, now, logger)
	if err != nil || !written || dump.FormatVersion != FormatVersion || dump.Kind != KindScheduled {
		t.Fatalf("first pass = (%+v, %v, %v), want a scheduled dump in the current format", dump, written, err)
	}

	// The next pass: the newest dump is current, the window holds and nothing changed.
	if _, written, err := writePass(ctx, sqlDB, uploadsDir, backupDir, now.Add(time.Hour), logger); err != nil || written {
		t.Errorf("second pass = written %v, %v, want nothing", written, err)
	}

	// And a day later with the fund changed, the daily check writes one.
	addTransaction(t, sqlDB, 321)
	if _, written, err := writePass(ctx, sqlDB, uploadsDir, backupDir, now.Add(23*time.Hour+55*time.Minute), logger); err != nil || !written {
		t.Errorf("pass at 23h55m on a changed fund = written %v, %v, want a dump", written, err)
	}
	if n := len(dumpsOfKind(t, backupDir, KindScheduled)); n != 3 {
		t.Errorf("scheduled dumps = %d, want the old one and the two written", n)
	}
}

// With no dump at all the first pass writes one, as the boot dump always did, even though
// no change check could say the fund differs from anything.
func TestWritePassOnAnEmptyDirectoryWritesTheFirstDump(t *testing.T) {
	t.Parallel()
	sqlDB := newTestDB(t)
	uploadsDir := t.TempDir()
	buildFixture(t, sqlDB, uploadsDir)
	backupDir := t.TempDir()

	_, written, err := writePass(context.Background(), sqlDB, uploadsDir, backupDir, jakartaTime(2026, 9, 30, 12, 0, 0), testDiscardLogger())
	if err != nil || !written {
		t.Fatalf("writePass() = written %v, %v, want a dump", written, err)
	}
}
