package backup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kerti/uruni/internal/store"
)

// #1028: a restore replaces only what its safety net holds, and a crash or a disk
// fault around the undo record never points undo at the wrong dump.

func (w *undoWorld) params(doc Document, now time.Time, undo *UndoOffer) RestoreParams {
	return RestoreParams{
		DB: w.sqlDB, UploadsDir: w.uploadsDir, BackupDir: w.backupDir, Parsed: ParsedUpload{Document: doc}, Now: now, Logger: testDiscardLogger(), Undo: undo,
	}
}

// fundSlugs is the live funds by report slug: the smallest reading of "what is there".
func (w *undoWorld) fundSlugs() []string {
	w.t.Helper()
	funds, err := store.New(w.sqlDB).ListFunds(context.Background())
	if err != nil {
		w.t.Fatal(err)
	}
	var out []string
	for _, f := range funds {
		out = append(out, f.ReportSlug)
	}
	return out
}

const lateSlug = "saved-during-the-restore-aa"

func TestARecordSavedAfterTheSafetyNetStopsTheRestore(t *testing.T) {
	t.Parallel()
	w := newUndoWorld(t)
	doc := minimalDocWithOneFund(t)
	late := restoreHooks{afterSafetyNet: func() { w.addFund(lateSlug) }}

	if err := restoreWith(context.Background(), w.params(doc, undoRestoreTime, nil), late); !errors.Is(err, ErrDataChanged) {
		t.Fatalf("restore = %v, want ErrDataChanged", err)
	}
	if got := w.fundSlugs(); len(got) != 1 || got[0] != lateSlug {
		t.Fatalf("funds after the refusal = %v, want only the one saved meanwhile", got)
	}
	if _, ok := w.offer(); ok {
		t.Error("a refused restore left an undo offer")
	}

	// Started again, it goes through, and its own safety net holds the late record.
	w.restoreAt(doc, undoRestoreTime.Add(time.Minute))
	if got := w.fundSlugs(); len(got) != 1 || got[0] == lateSlug {
		t.Errorf("funds after the second try = %v, want the backup's", got)
	}
}

func TestARecordSavedDuringAnUndoStopsTheUndo(t *testing.T) {
	t.Parallel()
	for name, late := range map[string]bool{"after the safety net": true, "before the safety net": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newUndoWorld(t)
			w.restoreAt(minimalDocWithOneFund(t), undoRestoreTime)
			offer, ok := w.offer()
			if !ok {
				t.Fatal("no undo offer after the restore")
			}
			hooks := restoreHooks{}
			if late {
				hooks.afterSafetyNet = func() { w.addFund(lateSlug) }
			} else {
				w.addFund(lateSlug)
			}
			dumps := countKind(t, w.backupDir, KindPreRestore)

			empty := minimalDocWithOneFund(t)
			empty.Funds[0].ReportSlug = "the-data-before-the-restore"
			err := restoreWith(context.Background(), w.params(empty, undoRestoreTime.Add(time.Hour), &offer), hooks)
			if !errors.Is(err, ErrUndoGone) {
				t.Fatalf("undo = %v, want ErrUndoGone", err)
			}
			if got := w.fundSlugs(); len(got) != 2 {
				t.Errorf("funds after the refused undo = %v, want the restored one and the late one", got)
			}
			if !late && countKind(t, w.backupDir, KindPreRestore) != dumps {
				t.Error("an undo refused before its safety net still wrote one")
			}
			if _, ok := w.offer(); ok {
				t.Error("the offer still stands although the data changed")
			}
		})
	}
}

// A restore puts receipt files back on disk before its transaction opens. One that was
// missing when the safety net was written is not a change to the data.
func TestAReceiptFileThatReturnsDoesNotStopTheRestore(t *testing.T) {
	t.Parallel()
	w := &undoWorld{t: t, sqlDB: newTestDB(t), uploadsDir: t.TempDir(), backupDir: t.TempDir()}
	buildFixture(t, w.sqlDB, w.uploadsDir)
	file := filepath.Join(w.uploadsDir, receiptFilename)
	body, err := os.ReadFile(file) //nolint:gosec // the test's own temp file
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	back := restoreHooks{afterSafetyNet: func() {
		if err := os.WriteFile(file, body, 0o600); err != nil { //nolint:gosec // the test's own temp file
			t.Error(err)
		}
	}}
	if err := restoreWith(context.Background(), w.params(minimalDocWithOneFund(t), undoRestoreTime, nil), back); err != nil {
		t.Errorf("restore = %v, want it to go through", err)
	}
}

// The same backup restored twice with an edit between: if the second restore dies right
// after its commit, the first one's offer must not come back to life.
func TestACrashRightAfterTheCommitLeavesNoUndoOffer(t *testing.T) {
	t.Parallel()
	w := newUndoWorld(t)
	doc := minimalDocWithOneFund(t)
	w.restoreAt(doc, undoRestoreTime)
	if _, ok := w.offer(); !ok {
		t.Fatal("no undo offer after the first restore")
	}
	w.addFund("an-edit-between-restores-aa")

	func() {
		defer func() { _ = recover() }()
		_ = restoreWith(context.Background(), w.params(doc, undoRestoreTime.Add(time.Hour), nil), restoreHooks{afterCommit: func() { panic("the process died here") }})
	}()
	if got := w.fundSlugs(); len(got) != 1 {
		t.Fatalf("funds = %v, want the second restore committed", got)
	}
	if offer, ok := w.offer(); ok {
		t.Errorf("an old offer holds again (%s): undoing it would skip the edit", offer.Name)
	}
}

// While the record cannot be read, which dump it names is unknown: none is pruned.
func TestAnUnreadableUndoRecordKeepsEveryPreRestoreDump(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	laterDumps(t, dir, KindPreRestore, PreRestoreRetention+2)
	laterDumps(t, dir, KindManual, ManualRetention+2)
	// A directory by that name cannot be read as a file, whoever runs the test.
	if err := os.Mkdir(filepath.Join(dir, UndoFileName), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := applyRetention(dir, "", time.Now(), ScheduledRetention, ManualRetention, PreRestoreRetention); err != nil {
		t.Fatal(err)
	}
	if n := countKind(t, dir, KindPreRestore); n != PreRestoreRetention+2 {
		t.Errorf("pre_restore dumps = %d, want all %d kept", n, PreRestoreRetention+2)
	}
	if n := countKind(t, dir, KindManual); n != ManualRetention {
		t.Errorf("manual dumps = %d, want the quota: the record never names one", n)
	}
}
