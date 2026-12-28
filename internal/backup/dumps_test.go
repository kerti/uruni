package backup

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kerti/uruni/internal/store"
)

// jakartaTime constructs a time.Time directly in Asia/Jakarta, so a test about
// the treasurer's calendar day needs no UTC offset by hand.
func jakartaTime(year int, month time.Month, day, hour, minute, second int) time.Time {
	return time.Date(year, month, day, hour, minute, second, 0, jakarta)
}

// testDiscardLogger is a real *slog.Logger writing nowhere (the recipe of
// internal/http's errors_test.go), so EnsureFormatVersionDump's logging has
// somewhere to go.
func testDiscardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestBuildDumpNameAndParseDumpNameRoundTrip(t *testing.T) {
	t.Parallel()
	when := jakartaTime(2026, 9, 30, 14, 5, 1)
	hash := "3f9a2c8e10b4deadbeef"
	name := BuildDumpName(when, KindScheduled, 1, hash)

	want := "uruni-20260930-070501-utc-scheduled-fv1-3f9a2c8e10b4.zip" // 14:05:01 WIB is 07:05:01 UTC
	if name != want {
		t.Fatalf("BuildDumpName() = %q, want %q", name, want)
	}

	info, ok := parseDumpName(name)
	if !ok {
		t.Fatalf("parseDumpName(%q) ok = false, want true", name)
	}
	if info.Kind != KindScheduled {
		t.Errorf("Kind = %q, want %q", info.Kind, KindScheduled)
	}
	if info.FormatVersion != 1 {
		t.Errorf("FormatVersion = %d, want 1", info.FormatVersion)
	}
	if info.Hash != hash[:12] {
		t.Errorf("Hash = %q, want %q", info.Hash, hash[:12])
	}
	if !info.When.Equal(when) {
		t.Errorf("When = %v, want %v", info.When, when)
	}
}

func TestParseDumpNameRejectsForeignAndTraversalNames(t *testing.T) {
	t.Parallel()
	cases := []string{
		"",
		"uruni.json",
		"uruni-2026-09-30.zip", // the ad hoc /api/backup name (ZipFilename) - a different shape entirely
		".uruni-backup-tmp-123456.zip",
		"../etc/passwd",
		"uruni-20260930-140501-daily-fv1-3f9a2c8e10b4.zip/../../etc/passwd", // gitleaks:allow - a traversal fixture, not a key
		"uruni-20260930-140501-weird-fv1-3f9a2c8e10b4.zip",                  // not a known kind
		"uruni-20260930-140501-daily-fvX-3f9a2c8e10b4.zip",                  // non-numeric format version
		"uruni-20260930-140501-daily-fv1-SHORT.zip",                         // hash too short / not hex
		"uruni-2026093-140501-daily-fv1-3f9a2c8e10b4.zip",                   // date wrong length
		"uruni-20260930-140501-daily-fv1-3f9a2c8e10b4.zip.bak",
	}
	for _, name := range cases {
		if _, ok := parseDumpName(name); ok {
			t.Errorf("parseDumpName(%q) ok = true, want false", name)
		}
		if ValidDumpName(name) {
			t.Errorf("ValidDumpName(%q) = true, want false", name)
		}
	}
}

func TestChangeHashSameInputsSameHash(t *testing.T) {
	t.Parallel()
	docBytes := []byte(`{"format_version":1}`)
	h1 := changeHash(docBytes, []string{"b.jpg", "a.jpg"})
	h2 := changeHash(docBytes, []string{"a.jpg", "b.jpg"}) // order must not matter
	if h1 != h2 {
		t.Errorf("changeHash differs by missing-list order: %q vs %q", h1, h2)
	}
}

func TestChangeHashDiffersOnMissingReceiptChange(t *testing.T) {
	t.Parallel()
	docBytes := []byte(`{"format_version":1}`)
	unchanged := changeHash(docBytes, nil)
	oneMissing := changeHash(docBytes, []string{"a.jpg"})
	if unchanged == oneMissing {
		t.Error("changeHash did not change when a receipt file went missing - a lost photo must count as a real change")
	}
}

func TestChangeHashDiffersOnDocBytesChange(t *testing.T) {
	t.Parallel()
	h1 := changeHash([]byte(`{"a":1}`), nil)
	h2 := changeHash([]byte(`{"a":2}`), nil)
	if h1 == h2 {
		t.Error("changeHash did not change when docBytes changed")
	}
}

func writeDumpFile(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("stub"), 0o600); err != nil {
		t.Fatalf("writing %s: %v", name, err)
	}
}

func TestListDumpsSortsNewestFirstAndIgnoresForeignFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeDumpFile(t, dir, "uruni-20260928-000000-daily-fv1-aaaaaaaaaaaa.zip")
	writeDumpFile(t, dir, "uruni-20260930-000000-daily-fv1-bbbbbbbbbbbb.zip")
	writeDumpFile(t, dir, "uruni-20260929-000000-pre-restore-fv1-cccccccccccc.zip")
	writeDumpFile(t, dir, "not-a-dump.txt")
	writeDumpFile(t, dir, ".uruni-backup-tmp-xyz.zip")

	dumps, err := ListDumps(dir)
	if err != nil {
		t.Fatalf("ListDumps() = %v, want no error", err)
	}
	if len(dumps) != 3 {
		t.Fatalf("len(dumps) = %d, want 3 (foreign files must be ignored): %+v", len(dumps), dumps)
	}
	if dumps[0].Name != "uruni-20260930-000000-daily-fv1-bbbbbbbbbbbb.zip" {
		t.Errorf("dumps[0] = %s, want the newest dump first", dumps[0].Name)
	}
	if dumps[2].Name != "uruni-20260928-000000-daily-fv1-aaaaaaaaaaaa.zip" {
		t.Errorf("dumps[2] = %s, want the oldest dump last", dumps[2].Name)
	}
}

// TestRestoreStagingFileIsInvisibleToListDumpsAndRetention (#344): a
// restore-staging file (CreateRestoreStagingTemp) sits in the backupDir every
// dump lives in, and dumpNamePattern is the one gate keeping ListDumps,
// ValidDumpName and so applyRetention from mistaking it for one.
func TestRestoreStagingFileIsInvisibleToListDumpsAndRetention(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeDumpFile(t, dir, "uruni-20260930-000000-daily-fv1-bbbbbbbbbbbb.zip")

	staged, err := CreateRestoreStagingTemp(dir)
	if err != nil {
		t.Fatalf("CreateRestoreStagingTemp() = %v, want no error", err)
	}
	stagingPath := staged.Name()
	if err := staged.Close(); err != nil {
		t.Fatalf("closing the staged file: %v", err)
	}
	stagingName := filepath.Base(stagingPath)

	if ValidDumpName(stagingName) {
		t.Errorf("ValidDumpName(%q) = true, want false", stagingName)
	}

	dumps, err := ListDumps(dir)
	if err != nil {
		t.Fatalf("ListDumps() = %v, want no error", err)
	}
	if len(dumps) != 1 {
		t.Fatalf("len(dumps) = %d, want 1 (the staging file must not be listed): %+v", len(dumps), dumps)
	}

	// A retention pass small enough to prune everything else still leaves the
	// staging file: it was never in ListDumps' result.
	if err := applyRetention(dir, "", time.Now(), 0, 0, 0); err != nil {
		t.Fatalf("applyRetention() = %v, want no error", err)
	}
	if _, err := os.Stat(stagingPath); err != nil {
		t.Errorf("stat(staging file) after applyRetention = %v, want it to survive", err)
	}
}

func TestApplyRetentionKeepsOnlyEachKindsOwnQuotaAndTouchesNothingElse(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	// 4 daily dumps, keep 2; 3 manual, keep 2; 3 pre-restore dumps, keep 1: smaller
	// than the real retention constants, so the parameters are proven honoured, not
	// the defaults, and a kind's dumps never count against another's quota.
	dailyNames := []string{
		"uruni-20260901-000000-daily-fv1-111111111111.zip",
		"uruni-20260902-000000-daily-fv1-222222222222.zip",
		"uruni-20260903-000000-daily-fv1-333333333333.zip",
		"uruni-20260904-000000-daily-fv1-444444444444.zip",
	}
	manualNames := []string{
		"uruni-20260901-020000-manual-fv1-aaaaaaaaaaaa.zip",
		"uruni-20260902-020000-manual-fv1-bbbbbbbbbbbb.zip",
		"uruni-20260903-020000-manual-fv1-cccccccccccc.zip",
	}
	preRestoreNames := []string{
		"uruni-20260901-010000-pre-restore-fv1-555555555555.zip",
		"uruni-20260902-010000-pre-restore-fv1-666666666666.zip",
		"uruni-20260903-010000-pre-restore-fv1-777777777777.zip",
	}
	for _, n := range dailyNames {
		writeDumpFile(t, dir, n)
	}
	for _, n := range manualNames {
		writeDumpFile(t, dir, n)
	}
	for _, n := range preRestoreNames {
		writeDumpFile(t, dir, n)
	}
	const foreignName = "operators-own-file.txt"
	writeDumpFile(t, dir, foreignName)

	if err := applyRetention(dir, "", time.Now(), 2, 2, 1); err != nil {
		t.Fatalf("applyRetention() = %v, want no error", err)
	}

	remaining, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir() = %v, want no error", err)
	}
	names := map[string]bool{}
	for _, e := range remaining {
		names[e.Name()] = true
	}

	if !names[foreignName] {
		t.Errorf("foreign file %s was removed - retention must only ever touch its own dump files", foreignName)
	}
	for _, want := range []string{dailyNames[2], dailyNames[3]} {
		if !names[want] {
			t.Errorf("newest daily dump %s was removed, want it kept", want)
		}
	}
	for _, gone := range []string{dailyNames[0], dailyNames[1]} {
		if names[gone] {
			t.Errorf("old daily dump %s was kept, want it pruned past the quota", gone)
		}
	}
	for _, want := range manualNames[1:] {
		if !names[want] {
			t.Errorf("newest manual dump %s was removed, want it kept", want)
		}
	}
	if names[manualNames[0]] {
		t.Errorf("oldest manual dump %s was kept, want it pruned past its own quota", manualNames[0])
	}
	if !names[preRestoreNames[2]] {
		t.Errorf("newest pre-restore dump %s was removed, want it kept", preRestoreNames[2])
	}
	for _, gone := range []string{preRestoreNames[0], preRestoreNames[1]} {
		if names[gone] {
			t.Errorf("old pre-restore dump %s was kept, want it pruned past its own separate quota", gone)
		}
	}
}

func TestNeedsFormatVersionDumpWhenNoDumpsExistYet(t *testing.T) {
	t.Parallel()
	needed, err := needsFormatVersionDump(t.TempDir(), time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("needsFormatVersionDump() = %v, want no error", err)
	}
	if !needed {
		t.Error("needed = false with an empty backup directory, want true - a fresh instance has no restorable dump yet")
	}
}

func TestNeedsFormatVersionDumpWhenNewestMatchesCurrentVersion(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeDumpFile(t, dir, BuildDumpName(jakartaTime(2026, 9, 30, 1, 0, 0), KindScheduled, FormatVersion, "aaaaaaaaaaaaaaaa"))

	needed, err := needsFormatVersionDump(dir, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("needsFormatVersionDump() = %v, want no error", err)
	}
	if needed {
		t.Error("needed = true when the newest dump already matches FormatVersion, want false")
	}
}

func TestNeedsFormatVersionDumpWhenNewestIsAnOlderFormat(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeDumpFile(t, dir, BuildDumpName(jakartaTime(2026, 9, 29, 1, 0, 0), KindScheduled, FormatVersion, "aaaaaaaaaaaaaaaa"))
	writeDumpFile(t, dir, BuildDumpName(jakartaTime(2026, 9, 30, 1, 0, 0), KindScheduled, FormatVersion-1, "bbbbbbbbbbbbbbbb"))

	needed, err := needsFormatVersionDump(dir, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("needsFormatVersionDump() = %v, want no error", err)
	}
	if !needed {
		t.Error("needed = false when the newest dump is an older format, want true")
	}
}

// TestWriteDumpWritesThenRenamesLeavingNoTempFile: after WriteDump the backup
// directory holds exactly the finished dump under its final name, no leftover
// ".uruni-backup-tmp-*" from the write-then-rename.
func TestWriteDumpWritesThenRenamesLeavingNoTempFile(t *testing.T) {
	t.Parallel()
	sqlDB := newTestDB(t)
	uploadsDir := t.TempDir()
	buildFixture(t, sqlDB, uploadsDir)
	backupDir := t.TempDir()
	ctx := context.Background()

	name, err := WriteDump(ctx, sqlDB, uploadsDir, backupDir, KindScheduled, jakartaTime(2026, 9, 30, 10, 0, 0))
	if err != nil {
		t.Fatalf("WriteDump() = %v, want no error", err)
	}

	entries, err := os.ReadDir(backupDir)
	if err != nil {
		t.Fatalf("ReadDir() = %v, want no error", err)
	}
	if len(entries) != 1 {
		t.Fatalf("backupDir has %d entries, want exactly 1: %v", len(entries), entries)
	}
	if entries[0].Name() != name {
		t.Errorf("backupDir's only entry is %q, want the returned name %q (a leftover temp file, or a mismatch)", entries[0].Name(), name)
	}
	if !ValidDumpName(name) {
		t.Errorf("WriteDump returned %q, which is not a valid dump name", name)
	}
}

func TestWriteDailyIfNeededSkipsWhenTodaysDumpAlreadyExists(t *testing.T) {
	t.Parallel()
	sqlDB := newTestDB(t)
	uploadsDir := t.TempDir()
	buildFixture(t, sqlDB, uploadsDir)
	backupDir := t.TempDir()
	ctx := context.Background()

	now := jakartaTime(2026, 9, 30, 8, 0, 0)
	// A sound dump already exists for today, earlier, of a state the fund has
	// since left: the window check short-circuits before the hash is compared.
	// It is a real dump, since a hand-made file would fail its proof (ADR-065).
	if _, err := WriteDump(ctx, sqlDB, uploadsDir, backupDir, KindScheduled, jakartaTime(2026, 9, 30, 1, 0, 0)); err != nil {
		t.Fatalf("WriteDump() = %v", err)
	}
	addTransaction(t, sqlDB, 2500)

	name, written, err := writeDailyIfNeeded(ctx, sqlDB, uploadsDir, backupDir, now, testDiscardLogger())
	if err != nil {
		t.Fatalf("writeDailyIfNeeded() = %v, want no error", err)
	}
	if written {
		t.Errorf("written = true, want false (today already has a dump); name = %q", name)
	}

	entries, err := os.ReadDir(backupDir)
	if err != nil {
		t.Fatalf("ReadDir() = %v, want no error", err)
	}
	if len(entries) != 1 {
		t.Errorf("backupDir has %d entries, want 1 (no new dump written)", len(entries))
	}
}

func TestWriteDailyIfNeededSkipsWhenFundUnchangedSinceLastDailyDump(t *testing.T) {
	t.Parallel()
	sqlDB := newTestDB(t)
	uploadsDir := t.TempDir()
	buildFixture(t, sqlDB, uploadsDir)
	backupDir := t.TempDir()
	ctx := context.Background()

	yesterday := jakartaTime(2026, 9, 29, 3, 0, 0)
	firstName, written, err := writeDailyIfNeeded(ctx, sqlDB, uploadsDir, backupDir, yesterday, testDiscardLogger())
	if err != nil {
		t.Fatalf("writeDailyIfNeeded(yesterday) = %v, want no error", err)
	}
	if !written {
		t.Fatal("written = false on the very first call, want true (backupDir was empty)")
	}

	today := jakartaTime(2026, 9, 30, 3, 0, 0)
	secondName, written, err := writeDailyIfNeeded(ctx, sqlDB, uploadsDir, backupDir, today, testDiscardLogger())
	if err != nil {
		t.Fatalf("writeDailyIfNeeded(today) = %v, want no error", err)
	}
	if written {
		t.Errorf("written = true on an unchanged fund, want false; wrote %q on top of %q", secondName, firstName)
	}
}

func TestWriteDailyIfNeededWritesWhenFundChangedAcrossTheDayBoundary(t *testing.T) {
	t.Parallel()
	sqlDB := newTestDB(t)
	uploadsDir := t.TempDir()
	buildFixture(t, sqlDB, uploadsDir)
	backupDir := t.TempDir()
	ctx := context.Background()
	q := store.New(sqlDB)

	yesterday := jakartaTime(2026, 9, 29, 3, 0, 0)
	if _, written, err := writeDailyIfNeeded(ctx, sqlDB, uploadsDir, backupDir, yesterday, testDiscardLogger()); err != nil || !written {
		t.Fatalf("writeDailyIfNeeded(yesterday) = (written=%v, err=%v), want (true, nil)", written, err)
	}

	// The fund changes: a fresh transaction posted through store.Queries
	// (buildFixture's pattern; its doc comment says why fixtures here avoid
	// internal/ledger's time.Now() stamps), against the one fund and account
	// buildFixture created.
	funds, err := q.ListFunds(ctx)
	if err != nil || len(funds) != 1 {
		t.Fatalf("ListFunds() = (%v, %v), want exactly 1 fund", funds, err)
	}
	accounts, err := q.ListAccountsByFund(ctx, funds[0].ID)
	if err != nil || len(accounts) == 0 {
		t.Fatalf("ListAccountsByFund() = (%v, %v), want at least 1 account", accounts, err)
	}
	purposes, err := q.ListPurposesByFund(ctx, funds[0].ID)
	if err != nil || len(purposes) == 0 {
		t.Fatalf("ListPurposesByFund() = (%v, %v), want at least 1 purpose", purposes, err)
	}
	if _, err := q.CreateTransaction(ctx, store.CreateTransactionParams{
		FundID: funds[0].ID, AccountID: accounts[0].ID,
		PurposeID: purposes[0].ID, Direction: "in", Amount: 12345,
		OccurredOn: "2026-09-30", Kind: "normal", CreatedAt: 1700000600,
	}); err != nil {
		t.Fatalf("CreateTransaction (fund change): %v", err)
	}

	today := jakartaTime(2026, 9, 30, 3, 0, 0)
	name, written, err := writeDailyIfNeeded(ctx, sqlDB, uploadsDir, backupDir, today, testDiscardLogger())
	if err != nil {
		t.Fatalf("writeDailyIfNeeded(today) = %v, want no error", err)
	}
	if !written {
		t.Error("written = false after the fund changed, want true")
	}
	if !ValidDumpName(name) {
		t.Errorf("writeDailyIfNeeded returned %q, which is not a valid dump name", name)
	}
}

// TestWriteDailyIfNeededDateIsAsiaJakartaAcrossTheUTCMidnightBoundary: a UTC
// container clock must still date the dump by the treasurer's WIB day.
// 2026-09-29T18:00:00Z is 2026-09-30T01:00 WIB (UTC+7): the 30th in Jakarta,
// the 29th in UTC.
func TestWriteDailyIfNeededDateIsAsiaJakartaAcrossTheUTCMidnightBoundary(t *testing.T) {
	t.Parallel()
	sqlDB := newTestDB(t)
	uploadsDir := t.TempDir()
	buildFixture(t, sqlDB, uploadsDir)
	backupDir := t.TempDir()
	ctx := context.Background()

	utcJustBeforeJakartaMidnight := time.Date(2026, 9, 29, 18, 0, 0, 0, time.UTC)
	name, written, err := writeDailyIfNeeded(ctx, sqlDB, uploadsDir, backupDir, utcJustBeforeJakartaMidnight, testDiscardLogger())
	if err != nil {
		t.Fatalf("writeDailyIfNeeded() = %v, want no error", err)
	}
	if !written {
		t.Fatal("written = false, want true (empty backupDir)")
	}

	info, ok := parseDumpName(name)
	if !ok {
		t.Fatalf("parseDumpName(%q) ok = false", name)
	}
	wantDate := "2026-09-30"
	gotDate := info.When.In(jakarta).Format("2006-01-02")
	if gotDate != wantDate {
		t.Errorf("dump dated %s (from a UTC clock reading %s), want %s - the treasurer's WIB day, not the server's UTC day",
			gotDate, utcJustBeforeJakartaMidnight.Format(time.RFC3339), wantDate)
	}

	// The complementary edge: a UTC time still the same day in WIB (23:00 WIB,
	// same date) must not roll over early.
	utcStillSameJakartaDay := time.Date(2026, 9, 29, 16, 0, 0, 0, time.UTC) // 23:00 WIB, 2026-09-29
	backupDir2 := t.TempDir()
	name2, written2, err := writeDailyIfNeeded(ctx, sqlDB, uploadsDir, backupDir2, utcStillSameJakartaDay, testDiscardLogger())
	if err != nil {
		t.Fatalf("writeDailyIfNeeded() (second) = %v, want no error", err)
	}
	if !written2 {
		t.Fatal("written = false, want true (empty backupDir2)")
	}
	info2, ok := parseDumpName(name2)
	if !ok {
		t.Fatalf("parseDumpName(%q) ok = false", name2)
	}
	if got := info2.When.In(jakarta).Format("2006-01-02"); got != "2026-09-29" {
		t.Errorf("dump dated %s, want 2026-09-29 (still the same WIB day)", got)
	}
}

func TestWritePreRestoreDumpWritesAndAppliesItsOwnQuota(t *testing.T) {
	t.Parallel()
	sqlDB := newTestDB(t)
	uploadsDir := t.TempDir()
	buildFixture(t, sqlDB, uploadsDir)
	backupDir := t.TempDir()
	ctx := context.Background()

	var names []string
	for i := 0; i < PreRestoreRetention+2; i++ {
		when := jakartaTime(2026, 9, 20+i, 12, 0, 0)
		name, err := WritePreRestoreDump(ctx, sqlDB, uploadsDir, backupDir, when, testDiscardLogger())
		if err != nil {
			t.Fatalf("WritePreRestoreDump() = %v, want no error", err)
		}
		names = append(names, name)
		// A different state each time: an unchanged fund would reuse its newest
		// pre-restore dump instead of writing one (ADR-057).
		addTransaction(t, sqlDB, int64(1000+i))
	}

	dumps, err := ListDumps(backupDir)
	if err != nil {
		t.Fatalf("ListDumps() = %v, want no error", err)
	}
	if len(dumps) != PreRestoreRetention {
		t.Fatalf("len(dumps) = %d, want %d (its own retention quota, applied after every write)", len(dumps), PreRestoreRetention)
	}
	for _, d := range dumps {
		if d.Kind != KindPreRestore {
			t.Errorf("dump %s has kind %q, want %q", d.Name, d.Kind, KindPreRestore)
		}
	}
	// The most recent write survived pruning.
	lastName := names[len(names)-1]
	found := false
	for _, d := range dumps {
		if d.Name == lastName {
			found = true
		}
	}
	if !found {
		t.Errorf("most recent pre-restore dump %q was pruned, want it kept", lastName)
	}
}

// TestRemoveStaleTempsClearsOnlyOwnTempFiles: a crash between write and rename
// leaves a tempPrefix file; the next boot removes it and nothing else: not a
// dump, a foreign file, or a directory sharing the prefix.
func TestRemoveStaleTempsClearsOnlyOwnTempFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatalf("writing %s: %v", name, err)
		}
	}
	write(tempPrefix + "123456")
	write(tempPrefix + "789")
	write("uruni-20260930-171544-daily-fv1-08e78d29f809.zip")
	write("notes.txt")
	if err := os.Mkdir(filepath.Join(dir, tempPrefix+"dir"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	removed, err := removeStaleTemps(dir)
	if err != nil {
		t.Fatalf("removeStaleTemps() = %v, want no error", err)
	}
	if removed != 2 {
		t.Errorf("removed = %d, want 2", removed)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir() = %v", err)
	}
	var left []string
	for _, e := range entries {
		left = append(left, e.Name())
	}
	want := []string{tempPrefix + "dir", "notes.txt", "uruni-20260930-171544-daily-fv1-08e78d29f809.zip"}
	if strings.Join(left, ",") != strings.Join(want, ",") {
		t.Errorf("left = %v, want %v", left, want)
	}
}

func TestEnsureFormatVersionDumpWritesWhenNoneExistAndSkipsOnceCurrent(t *testing.T) {
	t.Parallel()
	sqlDB := newTestDB(t)
	uploadsDir := t.TempDir()
	buildFixture(t, sqlDB, uploadsDir)
	backupDir := t.TempDir()
	ctx := context.Background()
	logger := testDiscardLogger()

	if _, written, err := EnsureFormatVersionDump(ctx, sqlDB, uploadsDir, backupDir, jakartaTime(2026, 9, 30, 0, 5, 0), logger); err != nil || !written {
		t.Fatalf("EnsureFormatVersionDump() (first pass) = written %v, %v, want a dump and no error", written, err)
	}
	first, err := ListDumps(backupDir)
	if err != nil {
		t.Fatalf("ListDumps() = %v, want no error", err)
	}
	if len(first) != 1 {
		t.Fatalf("len(dumps) = %d after the first pass, want 1", len(first))
	}

	// A second pass, format version unchanged: no second dump.
	if _, written, err := EnsureFormatVersionDump(ctx, sqlDB, uploadsDir, backupDir, jakartaTime(2026, 9, 30, 0, 10, 0), logger); err != nil || written {
		t.Fatalf("EnsureFormatVersionDump() (second pass) = written %v, %v, want nothing written and no error", written, err)
	}
	second, err := ListDumps(backupDir)
	if err != nil {
		t.Fatalf("ListDumps() = %v, want no error", err)
	}
	if len(second) != 1 {
		t.Fatalf("len(dumps) = %d after the second pass, want still 1 (format version unchanged)", len(second))
	}
}

// TestSweepStaleTempsRemovesLeftoverRestoreStaging (#344): a restart between an
// inspect and its confirm leaves a restore-staging file with no one to
// confirm it. There is no separate sweep: CreateRestoreStagingTemp uses
// removeStaleTemps' tempPrefix, so SweepStaleTemps (serve's boot call) removes
// it as any interrupted write, and writes no dump.
func TestSweepStaleTempsRemovesLeftoverRestoreStaging(t *testing.T) {
	t.Parallel()
	backupDir := t.TempDir()
	logger := testDiscardLogger()

	staged, err := CreateRestoreStagingTemp(backupDir)
	if err != nil {
		t.Fatalf("CreateRestoreStagingTemp() = %v, want no error", err)
	}
	stagingPath := staged.Name()
	if _, err := staged.WriteString("a leftover staged upload"); err != nil {
		t.Fatalf("writing the leftover staging file: %v", err)
	}
	if err := staged.Close(); err != nil {
		t.Fatalf("closing the leftover staging file: %v", err)
	}

	SweepStaleTemps(backupDir, logger)

	if _, err := os.Stat(stagingPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("os.Stat(staging file) after boot = %v, want it removed", err)
	}
	if dumps, err := ListDumps(backupDir); err != nil || len(dumps) != 0 {
		t.Errorf("ListDumps() after the boot sweep = %v, %v, want no dump: a boot writes none", dumps, err)
	}
}

func TestEnsureFormatVersionDumpWritesAgainWhenFormatVersionChanged(t *testing.T) {
	t.Parallel()
	sqlDB := newTestDB(t)
	uploadsDir := t.TempDir()
	buildFixture(t, sqlDB, uploadsDir)
	backupDir := t.TempDir()
	ctx := context.Background()
	logger := testDiscardLogger()

	writeDumpFile(t, backupDir, BuildDumpName(jakartaTime(2026, 9, 29, 0, 0, 0), KindScheduled, FormatVersion-1, "aaaaaaaaaaaaaaaa"))

	if _, written, err := EnsureFormatVersionDump(ctx, sqlDB, uploadsDir, backupDir, jakartaTime(2026, 9, 30, 0, 5, 0), logger); err != nil || !written {
		t.Fatalf("EnsureFormatVersionDump() = written %v, %v, want a dump and no error", written, err)
	}

	dumps, err := ListDumps(backupDir)
	if err != nil {
		t.Fatalf("ListDumps() = %v, want no error", err)
	}
	if len(dumps) != 2 {
		t.Fatalf("len(dumps) = %d, want 2 (the old-format dump plus a fresh current-format one)", len(dumps))
	}
	if dumps[0].FormatVersion != FormatVersion {
		t.Errorf("newest dump's FormatVersion = %d, want %d", dumps[0].FormatVersion, FormatVersion)
	}
}

// TestDumpNameEdgeCases covers shapes the pattern lets through but the parse
// must refuse, and hash and sort details a real directory rarely exercises.
func TestDumpNameEdgeCases(t *testing.T) {
	t.Parallel()
	// The pattern only checks digit counts: month 13 or a format version too large
	// for int64 matches it and must not parse.
	for _, name := range []string{
		"uruni-20261340-140501-daily-fv1-3f9a2c8e10b4.zip",
		"uruni-20260930-140501-daily-fv99999999999999999999-3f9a2c8e10b4.zip",
	} {
		if _, ok := parseDumpName(name); ok {
			t.Errorf("parseDumpName(%q) = ok, want refused", name)
		}
	}

	// A hash shorter than the prefix length is used whole.
	if got := shortHash("abc"); got != "abc" {
		t.Errorf("shortHash(%q) = %q, want it unchanged", "abc", got)
	}

	// Two dumps in one second (a scheduled and a pre-restore can collide) sort
	// deterministically, the kind written later first (newerDump), then by name; a
	// subdirectory is never a dump.
	dir := t.TempDir()
	when := time.Date(2026, 9, 30, 14, 5, 1, 0, time.UTC)
	a := BuildDumpName(when, KindScheduled, FormatVersion, "aaaaaaaaaaaa")
	b := BuildDumpName(when, KindPreRestore, FormatVersion, "bbbbbbbbbbbb")
	for _, name := range []string{a, b} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatalf("writing %s: %v", name, err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "uruni-20260930-140501-daily-fv1-cccccccccccc.zip"), 0o700); err != nil {
		t.Fatalf("creating a directory named like a dump: %v", err)
	}
	dumps, err := ListDumps(dir)
	if err != nil {
		t.Fatalf("ListDumps() = %v, want no error", err)
	}
	if len(dumps) != 2 || dumps[0].Name != b || dumps[1].Name != a {
		t.Errorf("ListDumps() = %v, want [%s %s]", dumps, b, a)
	}

	// The same instant: a press's manual dump reads as newer than the scheduled one before
	// it, so the change check compares against the press (the demo press test relies on it).
	m := BuildDumpName(when, KindManual, FormatVersion, "dddddddddddd")
	if err := os.WriteFile(filepath.Join(dir, m), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	dumps, err = ListDumps(dir)
	if err != nil || len(dumps) != 3 || dumps[0].Name != b || dumps[1].Name != m || dumps[2].Name != a {
		t.Errorf("ListDumps() = %v, %v, want [pre-restore manual scheduled]", dumps, err)
	}
}

// An unchanged fund reuses its newest pre-restore dump rather than writing a
// copy of the same state (ADR-057 section 3); a changed one gets a fresh dump.
// Only the newest pre-restore dump counts, and a daily dump of the same state
// does not stand in for one.
func TestWritePreRestoreDumpReusesTheNewestWhenTheFundIsUnchanged(t *testing.T) {
	t.Parallel()
	sqlDB := newTestDB(t)
	uploadsDir := t.TempDir()
	buildFixture(t, sqlDB, uploadsDir)
	backupDir := t.TempDir()
	ctx := context.Background()

	if _, err := WriteDump(ctx, sqlDB, uploadsDir, backupDir, KindScheduled, jakartaTime(2026, 9, 19, 12, 0, 0)); err != nil {
		t.Fatalf("WriteDump(daily) = %v", err)
	}
	first, err := WritePreRestoreDump(ctx, sqlDB, uploadsDir, backupDir, jakartaTime(2026, 9, 20, 12, 0, 0), testDiscardLogger())
	if err != nil {
		t.Fatalf("WritePreRestoreDump() = %v", err)
	}
	if info, ok := parseDumpName(first); !ok || info.Kind != KindPreRestore {
		t.Fatalf("first = %q, want a fresh pre-restore dump (a daily one does not count)", first)
	}
	again, err := WritePreRestoreDump(ctx, sqlDB, uploadsDir, backupDir, jakartaTime(2026, 9, 21, 12, 0, 0), testDiscardLogger())
	if err != nil {
		t.Fatalf("WritePreRestoreDump(again) = %v", err)
	}
	if again != first {
		t.Errorf("unchanged fund: WritePreRestoreDump = %q, want the newest one reused, %q", again, first)
	}

	addTransaction(t, sqlDB, 2500)
	fresh, err := WritePreRestoreDump(ctx, sqlDB, uploadsDir, backupDir, jakartaTime(2026, 9, 22, 12, 0, 0), testDiscardLogger())
	if err != nil {
		t.Fatalf("WritePreRestoreDump(changed) = %v", err)
	}
	if fresh == first {
		t.Errorf("changed fund: WritePreRestoreDump reused %q, want a fresh dump", fresh)
	}
	dumps, err := ListDumps(backupDir)
	if err != nil {
		t.Fatalf("ListDumps() = %v", err)
	}
	var pre int
	for _, d := range dumps {
		if d.Kind == KindPreRestore {
			pre++
		}
	}
	if pre != 2 {
		t.Errorf("pre-restore dumps on disk = %d, want 2 (one reused, one fresh)", pre)
	}
}
