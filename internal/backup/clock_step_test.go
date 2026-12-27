package backup

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// #1024: every prune orders by the instant in the file name, so on a server whose
// clock was stepped back the file just written can sort past its quota. It must
// survive the prune its own write ends with.

// steppedBack is "now" after the step: earlier than every file laterDumps plants.
var steppedBack = time.Date(2026, 11, 1, 3, 0, 0, 0, time.UTC)

// laterDumps fills kind's quota with dumps stamped after steppedBack.
func laterDumps(t *testing.T, dir string, kind Kind, quota int) {
	t.Helper()
	for i := range quota {
		writeDumpFile(t, dir, BuildDumpName(steppedBack.AddDate(0, 1, i), kind, FormatVersion, "aaaaaaaaaaaa"))
	}
}

func dumpExists(t *testing.T, dir, name string) bool {
	t.Helper()
	_, err := os.Stat(filepath.Join(dir, name))
	return err == nil
}

// countKind is how many dumps of kind are in dir.
func countKind(t *testing.T, dir string, kind Kind) int {
	t.Helper()
	dumps, err := ListDumps(dir)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, d := range dumps {
		if d.Kind == kind {
			n++
		}
	}
	return n
}

// The one that loses data: without its safety net, a restore cannot be undone.
func TestARestoreAfterAClockStepBackKeepsItsSafetyNetAndCanBeUndone(t *testing.T) {
	t.Parallel()
	w := newUndoWorld(t)
	w.addFund("before-the-restore-aaaaaaaa")
	laterDumps(t, w.backupDir, KindPreRestore, PreRestoreRetention)

	w.restoreAt(minimalDocWithOneFund(t), steppedBack)

	offer, ok := w.offer()
	if !ok {
		t.Fatal("no undo offer after the restore: its own pre_restore dump was pruned")
	}
	if d, valid := parseDumpName(offer.Name); !valid || !d.When.Equal(steppedBack) {
		t.Errorf("the offer names %s, want the dump this restore wrote", offer.Name)
	}
	if n := countKind(t, w.backupDir, KindPreRestore); n != PreRestoreRetention+1 {
		t.Errorf("pre_restore dumps = %d, want the quota and the one just written", n)
	}
}

func TestADumpWrittenAfterAClockStepBackIsNotPruned(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		kind  Kind
		quota int
		write func(w *undoWorld) (string, bool, error)
	}{
		{"manual", KindManual, ManualRetention, func(w *undoWorld) (string, bool, error) {
			d, written, err := writeManualIfChanged(context.Background(), w.sqlDB, w.uploadsDir, w.backupDir, steppedBack, testDiscardLogger())
			return d.Name, written, err
		}},
		{"scheduled", KindScheduled, ScheduledRetention, func(w *undoWorld) (string, bool, error) {
			return writeDailyIfNeeded(context.Background(), w.sqlDB, w.uploadsDir, w.backupDir, steppedBack, testDiscardLogger())
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newUndoWorld(t)
			w.addFund("the-fund-as-it-is-now-aaaa")
			laterDumps(t, w.backupDir, c.kind, c.quota)

			name, written, err := c.write(w)
			if err != nil || !written {
				t.Fatalf("write = written %v, %v; want a dump", written, err)
			}
			if !dumpExists(t, w.backupDir, name) {
				t.Errorf("%s was reported as written and then pruned", name)
			}
			if n := countKind(t, w.backupDir, c.kind); n != c.quota+1 {
				t.Errorf("%s dumps = %d, want the quota and the one just written", c.kind, n)
			}
		})
	}
}

// The first pass's format-version dump prunes on its own path.
func TestTheFormatVersionDumpAfterAClockStepBackIsNotPruned(t *testing.T) {
	t.Parallel()
	w := newUndoWorld(t)
	for i := range ScheduledRetention {
		writeDumpFile(t, w.backupDir, BuildDumpName(steppedBack.AddDate(0, 1, i), KindScheduled, FormatVersion-1, "aaaaaaaaaaaa"))
	}
	d, written, err := EnsureFormatVersionDump(context.Background(), w.sqlDB, w.uploadsDir, w.backupDir, steppedBack, testDiscardLogger())
	if err != nil || !written {
		t.Fatalf("EnsureFormatVersionDump() = written %v, %v; want a dump", written, err)
	}
	if !dumpExists(t, w.backupDir, d.Name) {
		t.Errorf("%s was reported as written and then pruned", d.Name)
	}
}

func TestAPreUpgradeSnapshotAfterAClockStepBackIsNotPruned(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for i := range PreUpgradeRetention {
		writeDumpFile(t, dir, buildPreUpgradeName(steppedBack.AddDate(0, 1, i), "v0", "v1"))
	}
	if err := EnsurePreUpgradeSnapshot(context.Background(), migratedDB(t), dir, "v2", steppedBack, testDiscardLogger()); err != nil {
		t.Fatal(err)
	}
	snaps, err := ListPreUpgradeSnapshots(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(snaps) != PreUpgradeRetention+1 || snaps[len(snaps)-1].To != "v2" {
		t.Errorf("snapshots = %+v, want the quota and the one just written", snaps)
	}
}

// ADR-062: a dump dated later than now is never the latest one. Each of these would
// otherwise write an unchanged fund over and over until the clock caught up.
func TestAFutureDatedDumpIsNeverTheLatestOne(t *testing.T) {
	t.Parallel()
	ctx, log := context.Background(), testDiscardLogger()
	plant := func(t *testing.T, w *undoWorld, kind Kind, formatVersion int64) string {
		t.Helper()
		name := BuildDumpName(steppedBack.AddDate(0, 1, 0), kind, formatVersion, "aaaaaaaaaaaa")
		writeDumpFile(t, w.backupDir, name)
		return name
	}
	hourly := func(i int) time.Time { return steppedBack.Add(time.Duration(i) * time.Hour) }

	t.Run("a press", func(t *testing.T) {
		t.Parallel()
		w := newUndoWorld(t)
		future := plant(t, w, KindScheduled, FormatVersion)
		first, written, err := writeManualIfChanged(ctx, w.sqlDB, w.uploadsDir, w.backupDir, hourly(0), log)
		if err != nil || !written {
			t.Fatalf("first press = (%+v, %v, %v), want a dump: no present one holds this state", first, written, err)
		}
		for i := 1; i < 4; i++ {
			got, written, err := writeManualIfChanged(ctx, w.sqlDB, w.uploadsDir, w.backupDir, hourly(i), log)
			if err != nil || written || got.Name != first.Name {
				t.Errorf("press %d on an unchanged fund = (%s, %v, %v), want %s and nothing written", i, got.Name, written, err, first.Name)
			}
		}
		if !dumpExists(t, w.backupDir, future) {
			t.Error("the future-dated dump was removed, want it kept in its quota")
		}
	})
	t.Run("the pass after an upgrade", func(t *testing.T) {
		t.Parallel()
		w := newUndoWorld(t)
		plant(t, w, KindScheduled, FormatVersion-1)
		wrote := 0
		for i := range 4 {
			_, written, err := writePass(ctx, w.sqlDB, w.uploadsDir, w.backupDir, hourly(i), log)
			if err != nil {
				t.Fatal(err)
			}
			if written {
				wrote++
			}
		}
		if wrote != 1 {
			t.Errorf("4 hourly passes over an unchanged fund wrote %d dumps, want 1 in this build's format", wrote)
		}
	})
	t.Run("a safety net", func(t *testing.T) {
		t.Parallel()
		w := newUndoWorld(t)
		plant(t, w, KindPreRestore, FormatVersion)
		first, err := WritePreRestoreDump(ctx, w.sqlDB, w.uploadsDir, w.backupDir, hourly(0), log)
		if err != nil {
			t.Fatal(err)
		}
		if again, err := WritePreRestoreDump(ctx, w.sqlDB, w.uploadsDir, w.backupDir, hourly(1), log); err != nil || again != first {
			t.Errorf("a second safety net of the same state = (%s, %v), want %s reused", again, err, first)
		}
	})
	t.Run("what is shown", func(t *testing.T) {
		t.Parallel()
		w := newUndoWorld(t)
		plant(t, w, KindManual, FormatVersion)
		if at, ok := NewestUploadableDump(w.backupDir, steppedBack); ok {
			t.Errorf("NewestUploadableDump() = %v with only a future-dated dump, want none", at)
		}
		writeDumpFile(t, w.backupDir, BuildDumpName(steppedBack, KindManual, FormatVersion, "bbbbbbbbbbbb"))
		if at, ok := NewestUploadableDump(w.backupDir, steppedBack); !ok || !at.Equal(steppedBack) {
			t.Errorf("NewestUploadableDump() = (%v, %v), want the present one", at, ok)
		}
	})
}

// ADR-064: dumps dated later than now have a quota of their own, so they push no real one
// out, and real ones push none of them out.
func TestFutureDatedDumpsPushOutNoRealOne(t *testing.T) {
	t.Parallel()
	quota := map[Kind]int{KindScheduled: ScheduledRetention, KindManual: ManualRetention, KindPreRestore: PreRestoreRetention}
	dir := t.TempDir()
	for kind, n := range quota {
		laterDumps(t, dir, kind, n+1)
		for i := range n + 1 {
			writeDumpFile(t, dir, BuildDumpName(steppedBack.AddDate(0, 0, -i), kind, FormatVersion, "bbbbbbbbbbbb"))
		}
	}
	if err := applyRetention(dir, "", steppedBack, ScheduledRetention, ManualRetention, PreRestoreRetention); err != nil {
		t.Fatal(err)
	}
	for kind, n := range quota {
		oldest := BuildDumpName(steppedBack.AddDate(0, 0, -n), kind, FormatVersion, "bbbbbbbbbbbb")
		if got := countKind(t, dir, kind); got != 2*n || dumpExists(t, dir, oldest) {
			t.Errorf("%s dumps = %d (oldest real one kept: %v), want the newest %d dated by now and %d dated later", kind, got, dumpExists(t, dir, oldest), n, n)
		}
	}
	// Once the clock has caught up they are ordinary dumps again.
	if err := applyRetention(dir, "", steppedBack.AddDate(1, 0, 0), ScheduledRetention, ManualRetention, PreRestoreRetention); err != nil {
		t.Fatal(err)
	}
	for kind, n := range quota {
		if got := countKind(t, dir, kind); got != n {
			t.Errorf("%s dumps after the clock caught up = %d, want %d", kind, got, n)
		}
	}
}

func TestFutureDatedPreUpgradeSnapshotsPushOutNoRealOne(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for i := range PreUpgradeRetention + 1 {
		writeDumpFile(t, dir, buildPreUpgradeName(steppedBack.AddDate(0, 1, i), "v0", "v1"))
		writeDumpFile(t, dir, buildPreUpgradeName(steppedBack.AddDate(0, 0, -i), "v1", "v2"))
	}
	if err := applyPreUpgradeRetention(dir, "", steppedBack, PreUpgradeRetention); err != nil {
		t.Fatal(err)
	}
	snaps, err := ListPreUpgradeSnapshots(dir)
	if err != nil {
		t.Fatal(err)
	}
	present := 0
	for _, s := range snaps {
		if !s.When.After(steppedBack) {
			present++
		}
	}
	if len(snaps) != 2*PreUpgradeRetention || present != PreUpgradeRetention {
		t.Errorf("snapshots = %d, %d of them dated by now; want %d of each", len(snaps), present, PreUpgradeRetention)
	}
}
