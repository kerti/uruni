package backup

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// The decisions that used to trust a dump by its name (ADR-065, #1063). These
// use only what existed before the proof, so they fail on a build without it.

// truncateDump cuts a dump to half its size: the simplest damage there is, and
// one a full disk or a copy cut short really leaves.
func truncateDump(t *testing.T, dir, name string) {
	t.Helper()
	path := filepath.Join(dir, name)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, info.Size()/2); err != nil {
		t.Fatal(err)
	}
}

// wantMovedAside checks the dump left the list and sits beside it as .damaged,
// readable by the owner only.
func wantMovedAside(t *testing.T, dir, name string) {
	t.Helper()
	dumps, err := ListDumps(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range dumps {
		if d.Name == name {
			t.Errorf("%s is still listed, want it moved aside", name)
		}
	}
	info, err := os.Stat(filepath.Join(dir, name+".damaged"))
	if err != nil {
		t.Fatalf("no %s.damaged: %v", name, err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Errorf("%s.damaged mode = %o, want 600", name, mode)
	}
}

func TestAnUnchangedFundWritesAFreshScheduledDumpWhenTheNewestIsDamaged(t *testing.T) {
	t.Parallel()
	sqlDB := newTestDB(t)
	uploadsDir := t.TempDir()
	buildFixture(t, sqlDB, uploadsDir)
	backupDir := t.TempDir()
	ctx := context.Background()

	first, written, err := writeDailyIfNeeded(ctx, sqlDB, uploadsDir, backupDir, jakartaTime(2026, 9, 29, 3, 0, 0), testDiscardLogger())
	if err != nil || !written {
		t.Fatalf("first writeDailyIfNeeded = %q, %v, %v", first, written, err)
	}
	truncateDump(t, backupDir, first)

	second, written, err := writeDailyIfNeeded(ctx, sqlDB, uploadsDir, backupDir, jakartaTime(2026, 9, 30, 3, 0, 0), testDiscardLogger())
	if err != nil {
		t.Fatalf("second writeDailyIfNeeded = %v", err)
	}
	if !written {
		t.Fatalf("an unchanged fund whose newest dump is damaged wrote nothing; want a fresh dump")
	}
	if second == first {
		t.Errorf("wrote %q again", second)
	}
	wantMovedAside(t, backupDir, first)
}

func TestADamagedScheduledDumpDoesNotHoldTheScheduledWindow(t *testing.T) {
	t.Parallel()
	sqlDB := newTestDB(t)
	uploadsDir := t.TempDir()
	buildFixture(t, sqlDB, uploadsDir)
	backupDir := t.TempDir()
	ctx := context.Background()

	first, written, err := writeDailyIfNeeded(ctx, sqlDB, uploadsDir, backupDir, jakartaTime(2026, 9, 29, 3, 0, 0), testDiscardLogger())
	if err != nil || !written {
		t.Fatalf("first writeDailyIfNeeded = %q, %v, %v", first, written, err)
	}
	truncateDump(t, backupDir, first)

	// One hour later: the window is still open on the name alone.
	_, written, err = writeDailyIfNeeded(ctx, sqlDB, uploadsDir, backupDir, jakartaTime(2026, 9, 29, 4, 0, 0), testDiscardLogger())
	if err != nil {
		t.Fatalf("writeDailyIfNeeded inside the window = %v", err)
	}
	if !written {
		t.Errorf("a damaged scheduled dump held the window; want a fresh dump at once")
	}
	wantMovedAside(t, backupDir, first)
}

func TestAPressOnAnUnchangedFundWritesAFreshDumpWhenTheNewestIsDamaged(t *testing.T) {
	t.Parallel()
	sqlDB := newTestDB(t)
	uploadsDir := t.TempDir()
	buildFixture(t, sqlDB, uploadsDir)
	backupDir := t.TempDir()
	ctx := context.Background()

	first, written, err := writeManualIfChanged(ctx, sqlDB, uploadsDir, backupDir, jakartaTime(2026, 9, 29, 10, 0, 0), testDiscardLogger())
	if err != nil || !written {
		t.Fatalf("first press = %+v, %v, %v", first, written, err)
	}
	truncateDump(t, backupDir, first.Name)

	again, written, err := writeManualIfChanged(ctx, sqlDB, uploadsDir, backupDir, jakartaTime(2026, 9, 29, 10, 5, 0), testDiscardLogger())
	if err != nil {
		t.Fatalf("second press = %v", err)
	}
	if !written || again.Name == first.Name {
		t.Errorf("second press = %q, written %v; want a fresh dump, not the damaged one", again.Name, written)
	}
	wantMovedAside(t, backupDir, first.Name)
}

func TestADamagedPreRestoreDumpIsNotReused(t *testing.T) {
	t.Parallel()
	sqlDB := newTestDB(t)
	uploadsDir := t.TempDir()
	buildFixture(t, sqlDB, uploadsDir)
	backupDir := t.TempDir()
	ctx := context.Background()

	first, err := WritePreRestoreDump(ctx, sqlDB, uploadsDir, backupDir, jakartaTime(2026, 9, 20, 12, 0, 0), testDiscardLogger())
	if err != nil {
		t.Fatalf("WritePreRestoreDump() = %v", err)
	}
	truncateDump(t, backupDir, first)

	again, err := WritePreRestoreDump(ctx, sqlDB, uploadsDir, backupDir, jakartaTime(2026, 9, 21, 12, 0, 0), testDiscardLogger())
	if err != nil {
		t.Fatalf("WritePreRestoreDump(again) = %v", err)
	}
	if again == first {
		t.Errorf("the damaged safety copy %q was reused; want a fresh one", first)
	}
	wantMovedAside(t, backupDir, first)
}
