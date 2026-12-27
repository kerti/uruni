package backup

import (
	"context"
	"errors"
	"testing"
	"time"
)

// #1030: a restore's transaction has a limit, and past it nothing has changed.

// limitedWorld is a live database in a file, as in production (a cancelled transaction
// may cost the pool its connection, and an in-memory database would go with it), holding
// one restored fund and that restore's undo offer.
func limitedWorld(t *testing.T) *undoWorld {
	t.Helper()
	w := &undoWorld{t: t, sqlDB: migratedDB(t), uploadsDir: t.TempDir(), backupDir: t.TempDir()}
	seedOneUser(t, w.sqlDB)
	w.restoreAt(minimalDocWithOneFund(t), undoRestoreTime)
	return w
}

// assertUntouched checks that the fund and the undo offer are as limitedWorld left them,
// and that the database answers and takes writes.
func (w *undoWorld) assertUntouched(want string) {
	w.t.Helper()
	if got := w.fundSlugs(); len(got) != 1 || got[0] != want {
		w.t.Errorf("funds after the refusal = %v, want only %s", got, want)
	}
	if _, ok := w.offer(); !ok {
		w.t.Error("a restore that ran out of time took the earlier undo offer with it")
	}
	w.addFund("saved-after-the-refusal-aa")
	if got := w.fundSlugs(); len(got) != 2 {
		w.t.Errorf("funds after a later write = %v, want two", got)
	}
}

func TestARestorePastItsLimitRollsBack(t *testing.T) {
	t.Parallel()
	w := limitedWorld(t)
	before := w.fundSlugs()[0]
	doc := minimalDocWithOneFund(t)
	doc.Funds[0].ReportSlug = "the-backup-being-restored"

	hang := restoreHooks{limit: 300 * time.Millisecond, afterRows: func(ctx context.Context) { <-ctx.Done() }}
	err := restoreWith(context.Background(), w.params(doc, undoRestoreTime.Add(time.Hour), nil), hang)
	if !errors.Is(err, ErrRestoreTooSlow) {
		t.Fatalf("restore = %v, want ErrRestoreTooSlow", err)
	}
	w.assertUntouched(before)
}

// The wait for the one connection counts too: a request that never lets go of it must
// not leave the restore waiting for good.
func TestTheWaitForTheConnectionCountsTowardTheLimit(t *testing.T) {
	t.Parallel()
	w := limitedWorld(t)
	before := w.fundSlugs()[0]
	release := func() {}
	held := restoreHooks{limit: 100 * time.Millisecond, afterSafetyNet: func() {
		tx, err := w.sqlDB.BeginTx(context.Background(), nil)
		if err != nil {
			t.Error(err)
			return
		}
		release = func() { _ = tx.Rollback() }
	}}
	err := restoreWith(context.Background(), w.params(minimalDocWithOneFund(t), undoRestoreTime.Add(time.Hour), nil), held)
	release()
	if !errors.Is(err, ErrRestoreTooSlow) {
		t.Fatalf("restore = %v, want ErrRestoreTooSlow", err)
	}
	w.assertUntouched(before)
}

// A caller who goes away is not a restore that was too slow.
func TestACancelledRestoreIsNotTooSlow(t *testing.T) {
	t.Parallel()
	w := limitedWorld(t)
	before := w.fundSlugs()[0]
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	gone := restoreHooks{afterRows: func(context.Context) { cancel() }}
	err := restoreWith(ctx, w.params(minimalDocWithOneFund(t), undoRestoreTime.Add(time.Hour), nil), gone)
	if err == nil || errors.Is(err, ErrRestoreTooSlow) {
		t.Fatalf("restore = %v, want a cancellation, not ErrRestoreTooSlow", err)
	}
	w.assertUntouched(before)
}
