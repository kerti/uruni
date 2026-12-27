package backup

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kerti/uruni/internal/store"
)

// undoWorld is a live database with one login and no fund, plus the directories a
// restore writes to: the smallest world in which a restore has something to
// replace and something to load.
type undoWorld struct {
	t          *testing.T
	sqlDB      *sql.DB
	uploadsDir string
	backupDir  string
}

func newUndoWorld(t *testing.T) *undoWorld {
	t.Helper()
	sqlDB := newTestDB(t)
	seedOneUser(t, sqlDB)
	return &undoWorld{t: t, sqlDB: sqlDB, uploadsDir: t.TempDir(), backupDir: t.TempDir()}
}

// restoreAt restores doc at now, as every in-app restore path does.
func (w *undoWorld) restoreAt(doc Document, now time.Time) {
	w.t.Helper()
	err := Restore(context.Background(), RestoreParams{
		DB: w.sqlDB, UploadsDir: w.uploadsDir, BackupDir: w.backupDir, Parsed: ParsedUpload{Document: doc}, Now: now, Logger: testDiscardLogger(),
	})
	if err != nil {
		w.t.Fatalf("Restore() = %v, want no error", err)
	}
}

func (w *undoWorld) offer() (UndoOffer, bool) {
	w.t.Helper()
	offer, ok, err := CurrentUndo(context.Background(), w.sqlDB, w.uploadsDir, w.backupDir)
	if err != nil {
		w.t.Fatalf("CurrentUndo() = %v, want no error", err)
	}
	return offer, ok
}

func (w *undoWorld) recordExists() bool {
	w.t.Helper()
	_, err := os.Stat(filepath.Join(w.backupDir, UndoFileName))
	return err == nil
}

// addFund is "the fund changed after the restore": any write moves the change hash.
func (w *undoWorld) addFund(slug string) {
	w.t.Helper()
	if _, err := store.New(w.sqlDB).CreateFund(context.Background(), store.CreateFundParams{
		Name: "Later", Currency: "IDR", TimeZone: "Asia/Jakarta", ReportSlug: slug, CreatedAt: 2,
	}); err != nil {
		w.t.Fatalf("CreateFund() = %v, want no error", err)
	}
}

var undoRestoreTime = time.Date(2026, 12, 24, 3, 4, 5, 987654321, time.FixedZone("WIB", 7*3600))

// A restore leaves an offer naming the pre_restore dump it wrote, dated by the
// restore, in UTC whole seconds; the record is outside every dump and the fund.
func TestRestoreRecordsAnUndoOffer(t *testing.T) {
	t.Parallel()
	w := newUndoWorld(t)
	w.restoreAt(minimalDocWithOneFund(t), undoRestoreTime)

	offer, ok := w.offer()
	if !ok {
		t.Fatal("CurrentUndo() = no offer right after a restore, want one")
	}
	dumps, err := ListDumps(w.backupDir)
	if err != nil {
		t.Fatalf("ListDumps() = %v", err)
	}
	if len(dumps) != 1 || dumps[0].Kind != KindPreRestore || dumps[0].Name != offer.Name {
		t.Errorf("dumps = %+v, offer = %q, want exactly the one pre_restore dump the restore wrote", dumps, offer.Name)
	}
	if want := undoRestoreTime.UTC().Truncate(time.Second); !offer.RestoredAt.Equal(want) {
		t.Errorf("RestoredAt = %v, want %v (UTC, whole seconds)", offer.RestoredAt, want)
	}

	// The file is the record, and nothing else lingers in the directory.
	raw, err := os.ReadFile(filepath.Join(w.backupDir, UndoFileName))
	if err != nil {
		t.Fatalf("reading the record: %v", err)
	}
	var rec map[string]string
	if err := json.Unmarshal(raw, &rec); err != nil {
		t.Fatalf("the record is not JSON: %v", err)
	}
	if rec["pre_restore"] != offer.Name || rec["restored_at"] != "2026-12-23T20:04:05Z" || len(rec["loaded_hash"]) != 64 {
		t.Errorf("record = %v, want pre_restore, a UTC restored_at and a full loaded_hash", rec)
	}
	entries, _ := os.ReadDir(w.backupDir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), tempPrefix) {
			t.Errorf("left a temp file behind: %s", e.Name())
		}
	}
}

// The record is a file, so a process restart changes nothing about it: a fresh read
// from the same directory and database still holds.
func TestUndoOfferSurvivesARestart(t *testing.T) {
	t.Parallel()
	w := newUndoWorld(t)
	w.restoreAt(minimalDocWithOneFund(t), undoRestoreTime)
	first, ok := w.offer()
	if !ok {
		t.Fatal("no offer after the restore")
	}
	// A restart: nothing in memory carries over, and the boot sweep runs.
	if _, err := removeStaleTemps(w.backupDir); err != nil {
		t.Fatalf("removeStaleTemps() = %v", err)
	}
	again, ok := w.offer()
	if !ok || again != first {
		t.Errorf("after a restart offer = (%+v, %v), want (%+v, true)", again, ok, first)
	}
}

// The offer holds only while the fund equals what the restore loaded: any later
// change ends it and removes the file, so Undo can never throw away new work.
func TestUndoOfferEndsWhenTheFundChanges(t *testing.T) {
	t.Parallel()
	w := newUndoWorld(t)
	w.restoreAt(minimalDocWithOneFund(t), undoRestoreTime)
	if _, ok := w.offer(); !ok {
		t.Fatal("no offer after the restore")
	}

	w.addFund("0000000000000000000slug02")

	if offer, ok := w.offer(); ok {
		t.Fatalf("CurrentUndo() = %+v after the fund changed, want no offer", offer)
	}
	if w.recordExists() {
		t.Error("the record survived a read that found it no longer holds")
	}
}

// ADR-060: a password or email change is not a change to the records, so the offer
// stands, and the undo leaves the changed login alone.
func TestUndoOfferOutlivesALoginChangeAndTheUndoKeepsTheNewLogin(t *testing.T) {
	t.Parallel()
	w := newUndoWorld(t)
	w.addFund("before-the-restore-aaaaaaaa")
	w.restoreAt(minimalDocWithOneFund(t), undoRestoreTime)
	first, ok := w.offer()
	if !ok {
		t.Fatal("no offer after the restore")
	}

	for _, change := range []string{`UPDATE "user" SET password_hash = 'a-new-hash'`, `UPDATE "user" SET email = 'new@uruni.test'`} {
		if _, err := w.sqlDB.Exec(change); err != nil {
			t.Fatal(err)
		}
		if offer, ok := w.offer(); !ok || offer != first {
			t.Fatalf("after %s: offer = (%+v, %v), want it unchanged (%+v)", change, offer, ok, first)
		}
	}

	parsed, err := ParseUpload(filepath.Join(w.backupDir, first.Name))
	if err != nil {
		t.Fatal(err)
	}
	if err := Restore(context.Background(), w.params(parsed.Document, undoRestoreTime.Add(time.Hour), &first)); err != nil {
		t.Fatalf("undo after a login change = %v, want no error", err)
	}
	if got := w.fundSlugs(); len(got) != 1 || got[0] != "before-the-restore-aaaaaaaa" {
		t.Errorf("funds after the undo = %v, want the ones from before the restore", got)
	}
	var email, hash string
	if err := w.sqlDB.QueryRow(`SELECT email, password_hash FROM "user"`).Scan(&email, &hash); err != nil {
		t.Fatal(err)
	}
	if email != "new@uruni.test" || hash != "a-new-hash" {
		t.Errorf("login after the undo = %q, %q, want the changed one kept", email, hash)
	}
}

// The dump going missing (pruned by hand, or lost) ends the offer too.
func TestUndoOfferEndsWhenItsDumpIsGone(t *testing.T) {
	t.Parallel()
	w := newUndoWorld(t)
	w.restoreAt(minimalDocWithOneFund(t), undoRestoreTime)
	offer, _ := w.offer()
	if err := os.Remove(filepath.Join(w.backupDir, offer.Name)); err != nil {
		t.Fatalf("removing the dump: %v", err)
	}
	if _, ok := w.offer(); ok {
		t.Fatal("CurrentUndo() offered a dump that is gone")
	}
	if w.recordExists() {
		t.Error("the record survived its dump")
	}
}

// A record that is not one (torn, hand-edited, another shape) is no offer and is deleted;
// so is one naming something that is not a pre_restore dump, or no dump at all.
func TestUndoOfferTreatsABadRecordAsAbsentAndDeletesIt(t *testing.T) {
	t.Parallel()
	w := newUndoWorld(t)
	w.restoreAt(minimalDocWithOneFund(t), undoRestoreTime)
	scheduled := BuildDumpName(undoRestoreTime, KindScheduled, FormatVersion, "aaaaaaaaaaaaaaaa")
	if err := os.WriteFile(filepath.Join(w.backupDir, scheduled), []byte("zip"), 0o600); err != nil {
		t.Fatal(err)
	}
	preRestore := BuildDumpName(undoRestoreTime, KindPreRestore, FormatVersion, "bbbbbbbbbbbbbbbb")
	if err := os.WriteFile(filepath.Join(w.backupDir, preRestore), []byte("zip"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"not json":          `{"pre_restore": `,
		"empty":             ``,
		"missing fields":    `{"pre_restore":"x"}`,
		"a traversal":       `{"pre_restore":"../x.zip","loaded_hash":"h","restored_at":"2026-12-24T01:02:03Z"}`,
		"not a dump name":   `{"pre_restore":"x.zip","loaded_hash":"h","restored_at":"2026-12-24T01:02:03Z"}`,
		"another kind":      `{"pre_restore":"` + scheduled + `","loaded_hash":"h","restored_at":"2026-12-24T01:02:03Z"}`,
		"a bad time":        `{"pre_restore":"` + scheduled + `","loaded_hash":"h","restored_at":"yesterday"}`,
		"a hash that fails": `{"pre_restore":"` + preRestore + `","loaded_hash":"h","restored_at":"2026-12-24T01:02:03Z"}`,
	} {
		if err := os.WriteFile(filepath.Join(w.backupDir, UndoFileName), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if offer, ok := w.offer(); ok {
			t.Errorf("%s: CurrentUndo() = %+v, want no offer", name, offer)
		}
		if w.recordExists() {
			t.Errorf("%s: the record was not deleted", name)
		}
	}
}

// With no record there is nothing to read and nothing to delete.
func TestUndoOfferIsAbsentWithoutARestore(t *testing.T) {
	t.Parallel()
	w := newUndoWorld(t)
	if offer, ok := w.offer(); ok {
		t.Fatalf("CurrentUndo() = %+v on a directory with no record", offer)
	}
}

// Retention never deletes the dump the record points to while the record is there,
// even when its kind's quota would; once the record goes, the quota applies again.
func TestRetentionKeepsTheDumpAnUndoRecordPointsTo(t *testing.T) {
	t.Parallel()
	w := newUndoWorld(t)
	oldest := BuildDumpName(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), KindPreRestore, FormatVersion, "111111111111")
	newer := BuildDumpName(time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC), KindPreRestore, FormatVersion, "222222222222")
	newest := BuildDumpName(time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC), KindPreRestore, FormatVersion, "333333333333")
	for _, n := range []string{oldest, newer, newest} {
		if err := os.WriteFile(filepath.Join(w.backupDir, n), []byte("zip"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	rec, _ := json.Marshal(undoRecord{PreRestore: oldest, LoadedHash: "h", RestoredAt: "2026-12-24T01:02:03Z"})
	if err := os.WriteFile(filepath.Join(w.backupDir, UndoFileName), rec, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := applyRetention(w.backupDir, "", time.Now(), ScheduledRetention, ManualRetention, 1); err != nil {
		t.Fatalf("applyRetention() = %v", err)
	}
	exists := func(n string) bool { _, err := os.Stat(filepath.Join(w.backupDir, n)); return err == nil }
	if !exists(oldest) || !exists(newest) || exists(newer) {
		t.Errorf("after retention (keep 1) oldest=%v newer=%v newest=%v, want the newest and the recorded dump kept and the other pruned",
			exists(oldest), exists(newer), exists(newest))
	}

	if err := os.Remove(filepath.Join(w.backupDir, UndoFileName)); err != nil {
		t.Fatal(err)
	}
	if err := applyRetention(w.backupDir, "", time.Now(), ScheduledRetention, ManualRetention, 1); err != nil {
		t.Fatalf("applyRetention() = %v", err)
	}
	if exists(oldest) {
		t.Error("with no record, the dump past its quota was not pruned")
	}
}

// Undoing an undo is just another restore: restoring the recorded dump writes a fresh
// pre_restore dump and a fresh offer, and the first offer is gone.
func TestRestoringTheUndoDumpOffersTheWayBackAgain(t *testing.T) {
	t.Parallel()
	w := newUndoWorld(t)
	w.restoreAt(minimalDocWithOneFund(t), undoRestoreTime)
	first, ok := w.offer()
	if !ok {
		t.Fatal("no offer after the restore")
	}

	parsed, err := ParseUpload(filepath.Join(w.backupDir, first.Name))
	if err != nil {
		t.Fatalf("ParseUpload(%s) = %v", first.Name, err)
	}
	later := undoRestoreTime.Add(time.Hour)
	err = Restore(context.Background(), RestoreParams{
		DB: w.sqlDB, UploadsDir: w.uploadsDir, BackupDir: w.backupDir, Parsed: parsed, Now: later, Logger: testDiscardLogger(),
	})
	if err != nil {
		t.Fatalf("Restore(the undo dump) = %v", err)
	}

	second, ok := w.offer()
	if !ok {
		t.Fatal("no offer after undoing: undoing an undo must be possible")
	}
	if second.Name == first.Name || !second.RestoredAt.Equal(later.UTC().Truncate(time.Second)) {
		t.Errorf("second offer = %+v, first = %+v, want a fresh dump and the later time", second, first)
	}
	funds, err := store.New(w.sqlDB).ListFunds(context.Background())
	if err != nil || len(funds) != 0 {
		t.Errorf("funds after undoing = %v (err %v), want none: the state before the first restore", funds, err)
	}
}

// A failed restore changes nothing, so a standing offer still holds.
func TestAFailedRestoreLeavesTheStandingOfferAlone(t *testing.T) {
	t.Parallel()
	w := newUndoWorld(t)
	w.restoreAt(minimalDocWithOneFund(t), undoRestoreTime)
	before, _ := w.offer()

	doc := minimalDocWithOneFund(t)
	doc.Totals.Funds[0].Balance = 12345 // the file disagrees with its own rows: rolled back
	err := Restore(context.Background(), RestoreParams{
		DB: w.sqlDB, UploadsDir: w.uploadsDir, BackupDir: w.backupDir, Parsed: ParsedUpload{Document: doc}, Now: undoRestoreTime.Add(time.Hour), Logger: testDiscardLogger(),
	})
	if err == nil {
		t.Fatal("Restore() = nil, want the totals mismatch")
	}
	after, ok := w.offer()
	if !ok || after != before {
		t.Errorf("offer after a failed restore = (%+v, %v), want (%+v, true)", after, ok, before)
	}
}
