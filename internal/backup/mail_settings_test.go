package backup

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/kerti/uruni/internal/store"
)

// ADR-058 section 2 (#1012): a user's mail settings and last-mailed marks live in a
// table of their own that is not in the backup file and not under the change hash.
// Otherwise every mailed backup would change the data, so the next one would always
// be due, and switching alerts would count as a change to the fund.

// writeMailRow gives the fixture's one login a mail row with every mark set.
func writeMailRow(t *testing.T, sqlDB *sql.DB, mode string, alerts int64) {
	t.Helper()
	ctx := context.Background()
	users, err := store.New(sqlDB).ListUsers(ctx)
	if err != nil || len(users) != 1 {
		t.Fatalf("ListUsers() = (%v, %v), want the fixture's one login", users, err)
	}
	if _, err := store.New(sqlDB).UpsertUserMailSettings(ctx, store.UpsertUserMailSettingsParams{UserID: users[0].ID, BackupAlerts: alerts, BackupsByMail: mode}); err != nil {
		t.Fatalf("UpsertUserMailSettings() = %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `UPDATE user_mail_settings SET last_mailed_hash12 = 'abcdef012345', last_mailed_at = 1790000000, last_failure_code = 'dial', last_failure_at = 1790000100`); err != nil {
		t.Fatalf("writing the marks: %v", err)
	}
}

// realReceipt swaps the fixture's stub receipt for a real image, which a restore parses.
func realReceipt(t *testing.T, uploads string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(uploads, receiptFilename), realJPEGBytes(t), 0o600); err != nil {
		t.Fatalf("replacing the fixture receipt with a real image: %v", err)
	}
}

type mailRow struct {
	UserID      int64
	Alerts      int64
	Mode        string
	Hash        *string
	MailedAt    *int64
	FailureCode *string
	FailureAt   *int64
}

func readMailRows(t *testing.T, sqlDB *sql.DB) []mailRow {
	t.Helper()
	rows, err := sqlDB.QueryContext(context.Background(), `SELECT user_id, backup_alerts, backups_by_mail, last_mailed_hash12, last_mailed_at, last_failure_code, last_failure_at FROM user_mail_settings ORDER BY user_id`)
	if err != nil {
		t.Fatalf("reading user_mail_settings: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []mailRow
	for rows.Next() {
		var r mailRow
		if err := rows.Scan(&r.UserID, &r.Alerts, &r.Mode, &r.Hash, &r.MailedAt, &r.FailureCode, &r.FailureAt); err != nil {
			t.Fatalf("scanning user_mail_settings: %v", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// Writing the settings or any mark changes neither the document, the change hash nor
// the user's row, and nothing of it reaches the exported zip.
func TestMailSettingsAreOutsideTheBackupAndTheChangeHash(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	sqlDB := newTestDB(t)
	uploads := t.TempDir()
	buildFixture(t, sqlDB, uploads)

	before, err := planDump(ctx, readDocumentFrom(sqlDB), uploads)
	if err != nil {
		t.Fatalf("planDump() = %v", err)
	}
	usersBefore, err := store.New(sqlDB).ListUsers(ctx)
	if err != nil {
		t.Fatal(err)
	}

	writeMailRow(t, sqlDB, "daily", 0)
	q := store.New(sqlDB)
	if err := q.ClearAllMailedMarks(ctx); err != nil {
		t.Fatalf("ClearAllMailedMarks() = %v", err)
	}
	if err := q.ClearUserMailMarks(ctx, usersBefore[0].ID); err != nil {
		t.Fatalf("ClearUserMailMarks() = %v", err)
	}
	writeMailRow(t, sqlDB, "weekly", 1)

	after, err := planDump(ctx, readDocumentFrom(sqlDB), uploads)
	if err != nil {
		t.Fatalf("planDump() after = %v", err)
	}
	if before.hash != after.hash {
		t.Errorf("the change hash moved when only mail settings were written: %s -> %s", before.hash, after.hash)
	}
	if !bytes.Equal(before.docBytes, after.docBytes) {
		t.Error("the document moved when only mail settings were written")
	}
	usersAfter, err := q.ListUsers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(usersBefore, usersAfter) {
		t.Errorf("the user row moved: %+v -> %+v", usersBefore, usersAfter)
	}

	zipBytes, _ := exportFixture(t, sqlDB, uploads)
	for _, word := range []string{"user_mail_settings", "backups_by_mail", "backup_alerts", "last_mailed", "abcdef012345"} {
		if bytes.Contains(before.docBytes, []byte(word)) {
			t.Errorf("the document mentions %q", word)
		}
	}
	// The zip's entries are deflated, so the document is checked as bytes above and
	// the entry names here.
	if bytes.Contains(zipBytes, []byte("mail")) {
		t.Error("the zip names something about mail")
	}
}

// An in-app restore keeps every user's rows exactly as they were: nothing from the
// file, which has none, and nothing rolled back to the file's moment.
func TestRestoreKeepsMailSettingsAndNeverRollsThemBack(t *testing.T) {
	t.Parallel()
	srcDB := newTestDB(t)
	srcUploads := t.TempDir()
	buildFixture(t, srcDB, srcUploads)
	realReceipt(t, srcUploads)
	// The source carries its own (different) mail row: it must never travel.
	writeMailRow(t, srcDB, "weekly", 1)
	zipBytes, _ := exportFixture(t, srcDB, srcUploads)
	parsed, err := parseUploadBytes(t, zipBytes)
	if err != nil {
		t.Fatalf("ParseUpload() = %v", err)
	}

	destDB := newTestDB(t)
	buildFixture(t, destDB, t.TempDir())
	writeMailRow(t, destDB, "daily", 0)
	want := readMailRows(t, destDB)
	if len(want) != 1 || want[0].Mode != "daily" || want[0].Alerts != 0 || want[0].Hash == nil || want[0].FailureCode == nil {
		t.Fatalf("setup: the destination's row = %+v", want)
	}

	restoreOrFatal(t, destDB, t.TempDir(), t.TempDir(), parsed)

	if got := readMailRows(t, destDB); !reflect.DeepEqual(got, want) {
		t.Errorf("the destination's mail rows after a restore = %+v, want them untouched: %+v", got, want)
	}
}

// A restore onto a database that never held the login has no rows to keep, so a
// user starts at the defaults, which is the same as no row at all.
func TestRestoreOntoAnEmptyDatabaseLeavesMailAtTheDefaults(t *testing.T) {
	t.Parallel()
	srcDB := newTestDB(t)
	srcUploads := t.TempDir()
	buildFixture(t, srcDB, srcUploads)
	realReceipt(t, srcUploads)
	writeMailRow(t, srcDB, "daily", 0)
	zipBytes, _ := exportFixture(t, srcDB, srcUploads)
	parsed, err := parseUploadBytes(t, zipBytes)
	if err != nil {
		t.Fatalf("ParseUpload() = %v", err)
	}

	destDB := newTestDB(t)
	restoreOrFatal(t, destDB, t.TempDir(), t.TempDir(), parsed)
	if got := readMailRows(t, destDB); len(got) != 0 {
		t.Errorf("mail rows after a restore onto an empty database = %+v, want none (the defaults)", got)
	}
}
