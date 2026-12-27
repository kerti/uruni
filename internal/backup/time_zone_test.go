package backup

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kerti/uruni/internal/store"
	"github.com/kerti/uruni/internal/tz"
)

// ADR-041 in the backup package: format 2 carries fund.time_zone, a dump's name
// carries a utc8/utc9 token outside WIB, "has today a dump" is read in the fund's
// zone, and the operator's files keep their Asia/Jakarta stamp. Instants are
// named by an explicit wall clock; CI is UTC.

func zoneTime(loc *time.Location, year int, month time.Month, day, hour, minute, second int) time.Time {
	return time.Date(year, month, day, hour, minute, second, 0, loc)
}

func setZone(t *testing.T, sqlDB *sql.DB, zone string) {
	t.Helper()
	q := store.New(sqlDB)
	funds, err := q.ListFunds(context.Background())
	if err != nil || len(funds) == 0 {
		t.Fatalf("ListFunds() = %v, %v", funds, err)
	}
	if _, err := q.UpdateFund(context.Background(), store.UpdateFundParams{ID: funds[0].ID, TimeZone: &zone}); err != nil {
		t.Fatalf("UpdateFund(time_zone=%q) = %v", zone, err)
	}
}

// touch writes an empty file under a dump name: ListDumps reads names alone.
func touch(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

// --- the dump name grammar ---------------------------------------------------

// ADR-057 section 1: a name written now is stamped in UTC with the "utc" token and the
// kind word "scheduled", whatever zone the instant arrives in and whatever the fund's
// zone is. "pre-restore" keeps its hyphen in a file name; the underscore is the wire's.
func TestBuildDumpNameIsStampedInUTC(t *testing.T) {
	t.Parallel()
	hash := "3f9a2c8e10b4deadbeef"
	inst := time.Date(2026, 12, 24, 1, 23, 45, 0, time.UTC)
	for _, loc := range []*time.Location{time.UTC, jakarta, makassar, jayapura} {
		for kind, want := range map[Kind]string{
			KindScheduled:  "uruni-20261224-012345-utc-scheduled-fv3-3f9a2c8e10b4.zip",
			KindManual:     "uruni-20261224-012345-utc-manual-fv3-3f9a2c8e10b4.zip",
			KindPreRestore: "uruni-20261224-012345-utc-pre-restore-fv3-3f9a2c8e10b4.zip",
		} {
			name := BuildDumpName(inst.In(loc), kind, 3, hash)
			if name != want {
				t.Errorf("BuildDumpName(%s, %s) = %q, want %q", loc, kind, name, want)
			}
			if !ValidDumpName(name) {
				t.Errorf("ValidDumpName(%q) = false", name)
			}
			info, ok := parseDumpName(name)
			if !ok || !info.When.Equal(inst) || info.Zone != zoneUTC || info.Kind != kind || info.FormatVersion != 3 || info.Hash != hash[:12] {
				t.Errorf("parseDumpName(%q) = %+v, %v, want UTC at %v, kind %s", name, info, ok, inst, kind)
			}
		}
	}
}

// Every form a dump name has ever had still parses, to the instant it always meant
// (ADR-041: no token is Asia/Jakarta whatever its date; utc8 and utc9 are WITA and WIT)
// and, since ADR-057, the old "daily" word reads as the scheduled kind.
func TestParseDumpNameReadsEveryOldAndNewForm(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		kind Kind
		zone string
		at   time.Time
	}{
		{"uruni-20260930-233000-daily-fv1-3f9a2c8e10b4.zip", KindScheduled, tz.Jakarta, time.Date(2026, 9, 30, 16, 30, 0, 0, time.UTC)},
		{"uruni-20261001-233000-utc8-daily-fv2-3f9a2c8e10b4.zip", KindScheduled, tz.Makassar, time.Date(2026, 10, 1, 15, 30, 0, 0, time.UTC)},
		{"uruni-20261002-003000-utc9-daily-fv2-3f9a2c8e10b4.zip", KindScheduled, tz.Jayapura, time.Date(2026, 10, 1, 15, 30, 0, 0, time.UTC)},
		{"uruni-20261002-003000-manual-fv2-3f9a2c8e10b4.zip", KindManual, tz.Jakarta, time.Date(2026, 10, 1, 17, 30, 0, 0, time.UTC)},
		{"uruni-20261002-003000-utc8-manual-fv2-3f9a2c8e10b4.zip", KindManual, tz.Makassar, time.Date(2026, 10, 1, 16, 30, 0, 0, time.UTC)},
		{"uruni-20261002-003000-pre-restore-fv2-3f9a2c8e10b4.zip", KindPreRestore, tz.Jakarta, time.Date(2026, 10, 1, 17, 30, 0, 0, time.UTC)},
		{"uruni-20261002-003000-utc9-pre-restore-fv2-3f9a2c8e10b4.zip", KindPreRestore, tz.Jayapura, time.Date(2026, 10, 1, 15, 30, 0, 0, time.UTC)},
		{"uruni-20261224-012345-utc-scheduled-fv3-3f9a2c8e10b4.zip", KindScheduled, zoneUTC, time.Date(2026, 12, 24, 1, 23, 45, 0, time.UTC)},
		{"uruni-20261224-012345-utc-manual-fv3-3f9a2c8e10b4.zip", KindManual, zoneUTC, time.Date(2026, 12, 24, 1, 23, 45, 0, time.UTC)},
		{"uruni-20261224-012345-utc-pre-restore-fv3-3f9a2c8e10b4.zip", KindPreRestore, zoneUTC, time.Date(2026, 12, 24, 1, 23, 45, 0, time.UTC)},
	}
	for _, tc := range cases {
		info, ok := parseDumpName(tc.name)
		if !ok || !ValidDumpName(tc.name) {
			t.Errorf("parseDumpName(%q) ok = %v, want it read", tc.name, ok)
			continue
		}
		if info.Kind != tc.kind || info.Zone != tc.zone || !info.When.Equal(tc.at) || info.Name != tc.name {
			t.Errorf("parseDumpName(%q) = %+v, want %s in %s at %v", tc.name, info, tc.kind, tc.zone, tc.at)
		}
	}
}

func TestOnlyKnownZoneTokensAndKindWordsParse(t *testing.T) {
	t.Parallel()
	for _, name := range []string{
		"uruni-20261001-223005-utc7-daily-fv2-3f9a2c8e10b4.zip",  // WIB is the absence of a token
		"uruni-20261001-223005-utc10-daily-fv2-3f9a2c8e10b4.zip", // not an Indonesian zone
		"uruni-20261001-223005-UTC8-daily-fv2-3f9a2c8e10b4.zip",
		"uruni-20261001-223005-UTC-scheduled-fv3-3f9a2c8e10b4.zip",
		"uruni-20261001-223005-wita-daily-fv2-3f9a2c8e10b4.zip", // a file name is not copy
		"uruni-20261001-223005-daily-utc8-fv2-3f9a2c8e10b4.zip", // the token sits after the time
		"uruni-20261001-223005-utc8-utc9-daily-fv2-3f9a2c8e10b4.zip",
		"uruni-20261001-223005-utc-utc-scheduled-fv3-3f9a2c8e10b4.zip",
		"uruni-20261001-223005-utc-pre_restore-fv3-3f9a2c8e10b4.zip", // the underscore is the wire's alone
		"uruni-20261001-223005-utc-weekly-fv3-3f9a2c8e10b4.zip",
	} {
		if _, ok := parseDumpName(name); ok || ValidDumpName(name) {
			t.Errorf("%q parses/validates, want it refused", name)
		}
	}
}

// Old and new names sort together by instant, newest first, whatever zone and kind word
// each carries: a WIT-stamped "daily" of 00:30 on 1 October (15:30Z on the 30th) is older than
// a WIB-stamped one of 23:00 on the 30th (16:00Z), and both are older than the UTC "scheduled"
// taken after them. Equal instants break on the name's text, descending.
func TestOldAndNewNamesSortNewestFirstByInstant(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	oldestWIT := legacyDumpName(zoneTime(jakarta, 2026, 9, 30, 22, 30, 0), tz.Jayapura, "daily", 2, "aaaaaaaaaaaa") // utc9, 20261001-003000
	middleWIB := legacyDumpName(zoneTime(jakarta, 2026, 9, 30, 23, 0, 0), tz.Jakarta, "daily", 2, "bbbbbbbbbbbb")   // no token, 20260930-230000
	newestUTC := BuildDumpName(time.Date(2026, 10, 1, 16, 30, 0, 0, time.UTC), KindScheduled, 3, "cccccccccccc")
	tieOld := legacyDumpName(time.Date(2026, 10, 1, 18, 0, 0, 0, time.UTC), tz.Jakarta, "manual", 3, "dddddddddddd")
	tieNew := BuildDumpName(time.Date(2026, 10, 1, 18, 0, 0, 0, time.UTC), KindManual, 3, "dddddddddddd")
	for _, n := range []string{oldestWIT, middleWIB, newestUTC, tieOld, tieNew} {
		touch(t, dir, n)
	}

	dumps, err := ListDumps(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range dumps {
		got = append(got, d.Name)
	}
	// tieOld's wall clock is 01:00 on the 2nd, so as text it is greater than tieNew's.
	want := []string{tieOld, tieNew, newestUTC, middleWIB, oldestWIT}
	if !slices.Equal(got, want) {
		t.Errorf("ListDumps() = %v, want %v", got, want)
	}
}

// Old "daily" and new "scheduled" dumps are one kind with one quota of seven, each
// by instant; the manual and pre-restore quotas are their own, whichever words they use.
func TestRetentionCountsOldAndNewScheduledNamesInOneQuota(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	day := func(n int) time.Time { return time.Date(2026, 12, n, 3, 0, 0, 0, time.UTC) }
	var olds, news []string
	for n := 1; n <= 5; n++ { // five old dailies, Dec 1-5, in each zone in turn
		zone := []string{tz.Jakarta, tz.Makassar, tz.Jayapura}[n%3]
		olds = append(olds, legacyDumpName(day(n), zone, "daily", 2, fmt.Sprintf("%012d", n)))
	}
	for n := 6; n <= 9; n++ { // four new scheduled, Dec 6-9
		news = append(news, BuildDumpName(day(n), KindScheduled, 3, fmt.Sprintf("%012d", n)))
	}
	var manuals, pres []string
	for n := 1; n <= 4; n++ {
		manuals = append(manuals, BuildDumpName(day(n), KindManual, 3, fmt.Sprintf("%012d", 100+n)))
		pres = append(pres, legacyDumpName(day(n), tz.Jakarta, "pre-restore", 2, fmt.Sprintf("%012d", 200+n)))
	}
	for _, n := range slices.Concat(olds, news, manuals, pres) {
		touch(t, dir, n)
	}

	if err := applyRetention(dir, "", time.Now(), ScheduledRetention, ManualRetention, PreRestoreRetention); err != nil {
		t.Fatal(err)
	}
	remaining := map[string]bool{}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		remaining[e.Name()] = true
	}
	// Nine scheduled-kind dumps, quota seven: the two oldest (the first two old names) go.
	for i, n := range slices.Concat(olds, news) {
		if want := i >= 2; remaining[n] != want {
			t.Errorf("scheduled-kind dump #%d %q kept = %v, want %v", i, n, remaining[n], want)
		}
	}
	// Four manual, quota three: the oldest goes. Four pre-restore, quota three: the oldest goes.
	for i, n := range manuals {
		if want := i >= 1; remaining[n] != want {
			t.Errorf("manual dump #%d kept = %v, want %v", i, remaining[n], want)
		}
	}
	for i, n := range pres {
		if want := i >= 1; remaining[n] != want {
			t.Errorf("pre-restore dump #%d kept = %v, want %v", i, remaining[n], want)
		}
	}
}

// The boot check reads the newest dump's format version off an old name as it does a new one.
func TestNeedsFormatVersionDumpReadsOldNamesToo(t *testing.T) {
	t.Parallel()
	for _, name := range []string{
		legacyDumpName(time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC), tz.Jakarta, "daily", FormatVersion, "aaaaaaaaaaaa"),
		legacyDumpName(time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC), tz.Makassar, "daily", FormatVersion, "aaaaaaaaaaaa"),
		BuildDumpName(time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC), KindScheduled, FormatVersion, "aaaaaaaaaaaa"),
	} {
		dir := t.TempDir()
		touch(t, dir, name)
		if needed, err := needsFormatVersionDump(dir, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)); err != nil || needed {
			t.Errorf("needsFormatVersionDump with %q = %v, %v, want false", name, needed, err)
		}
	}
	dir := t.TempDir()
	touch(t, dir, legacyDumpName(time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC), tz.Jakarta, "daily", FormatVersion-1, "aaaaaaaaaaaa"))
	if needed, err := needsFormatVersionDump(dir, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)); err != nil || !needed {
		t.Errorf("needsFormatVersionDump with an old-format old name = %v, %v, want true", needed, err)
	}
}

// --- writing dumps ------------------------------------------------------------

// A dump written now is stamped in UTC with the "utc" token and the "scheduled" word, in
// every fund zone: the fund's zone no longer reaches the name (ADR-057 section 1).
func TestWriteDumpIsStampedInUTCWhateverTheFundsZone(t *testing.T) {
	t.Parallel()
	instant := time.Date(2026, 9, 29, 17, 0, 0, 0, time.UTC) // 00:00 WIB, 01:00 WITA, 02:00 WIT on 30 September
	for _, zone := range tz.Names() {
		t.Run(zone, func(t *testing.T) {
			t.Parallel()
			sqlDB := newTestDB(t)
			buildFixture(t, sqlDB, t.TempDir())
			setZone(t, sqlDB, zone)
			name, written, err := writeDailyIfNeeded(context.Background(), sqlDB, t.TempDir(), t.TempDir(), instant, testDiscardLogger())
			if err != nil || !written {
				t.Fatalf("writeDailyIfNeeded() = %q, %v, %v", name, written, err)
			}
			if want := "uruni-20260929-170000-utc-scheduled-"; !strings.HasPrefix(name, want) {
				t.Errorf("dump name = %q, want prefix %q", name, want)
			}
			wd, err := WriteDump(context.Background(), sqlDB, t.TempDir(), t.TempDir(), KindPreRestore, instant)
			if want := "uruni-20260929-170000-utc-pre-restore-"; err != nil || !strings.HasPrefix(wd, want) {
				t.Errorf("WriteDump(pre_restore) = %q, %v, want prefix %q", wd, err, want)
			}
		})
	}
}

// Before any fund exists (the first pass's dump on a fresh instance) the name is the same UTC one.
func TestTheFirstDumpBeforeSetupIsStampedInUTC(t *testing.T) {
	t.Parallel()
	sqlDB := newTestDB(t)
	zone, err := InstanceZone(context.Background(), store.New(sqlDB))
	if err != nil || zone != tz.Default {
		t.Fatalf("InstanceZone(no fund) = %q, %v, want %q", zone, err, tz.Default)
	}
	name, err := WriteDump(context.Background(), sqlDB, t.TempDir(), t.TempDir(), KindScheduled, zoneTime(jakarta, 2026, 9, 30, 10, 0, 0))
	if err != nil {
		t.Fatalf("WriteDump() = %v", err)
	}
	if !strings.HasPrefix(name, fmt.Sprintf("uruni-20260930-030000-utc-scheduled-fv%d-", FormatVersion)) {
		t.Errorf("first dump name = %q, want a UTC name", name)
	}
}

func TestInstanceZoneIsTheFirstFundsAndRefusesABrokenOne(t *testing.T) {
	t.Parallel()
	sqlDB := newTestDB(t)
	buildFixture(t, sqlDB, t.TempDir())
	setZone(t, sqlDB, tz.Makassar)
	if zone, err := InstanceZone(context.Background(), store.New(sqlDB)); err != nil || zone != tz.Makassar {
		t.Errorf("InstanceZone() = %q, %v, want %q", zone, err, tz.Makassar)
	}
}

// The scheduled window is a rolling 23h55m (24h less PassTolerance) from the newest
// scheduled dump (ADR-057 section 3), not a calendar day: neither the fund's zone nor the zone the dump
// was stamped in, nor the word its name uses ("daily" before ADR-057), moves it.
// A dump dated in the future (a clock set back) never holds the window.
func TestTheScheduledWindowIsRollingWhateverTheOldOrNewName(t *testing.T) {
	t.Parallel()
	taken := zoneTime(jakarta, 2026, 9, 30, 22, 30, 0)
	legacy := func(zone string) func(time.Time) string {
		return func(at time.Time) string { return legacyDumpName(at, zone, "daily", FormatVersion, "ffffffffffff") }
	}
	current := func(at time.Time) string { return BuildDumpName(at, KindScheduled, FormatVersion, "ffffffffffff") }
	cases := []struct {
		name        string
		existing    func(time.Time) string // the dump on disk
		now         time.Time
		wantWritten bool
	}{
		{"old WIB daily, after WIB midnight but inside 24h", legacy(tz.Jakarta), zoneTime(jakarta, 2026, 10, 1, 0, 10, 0), false},
		{"old WIB daily, a minute short of the window", legacy(tz.Jakarta), taken.Add(ScheduledWindow - time.Minute), false},
		{"old WIB daily, exactly the window", legacy(tz.Jakarta), taken.Add(ScheduledWindow), true},
		{"old WITA daily, past 24h", legacy(tz.Makassar), taken.Add(25 * time.Hour), true},
		{"old WIT daily, inside 24h", legacy(tz.Jayapura), zoneTime(jakarta, 2026, 10, 1, 12, 0, 0), false},
		{"new UTC scheduled, a minute short of the window", current, taken.Add(ScheduledWindow - time.Minute), false},
		{"new UTC scheduled, exactly the window", current, taken.Add(ScheduledWindow), true},
		{"new UTC scheduled, 23h54m59s", current, taken.Add(23*time.Hour + 54*time.Minute + 59*time.Second), false},
		{"new UTC scheduled, 23h55m", current, taken.Add(23*time.Hour + 55*time.Minute), true},
		{"a dump dated in the future does not hold the window", legacy(tz.Jakarta), taken.Add(-time.Hour), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sqlDB := newTestDB(t)
			buildFixture(t, sqlDB, t.TempDir())
			dir := t.TempDir()
			touch(t, dir, tc.existing(taken))

			// The fund's own hash differs from the placeholder, so the change check
			// never hides the window.
			_, written, err := writeDailyIfNeededWith(context.Background(), readDocumentFrom(sqlDB), assembleZip, nil, t.TempDir(), dir, tc.now)
			if err != nil {
				t.Fatalf("writeDailyIfNeededWith() = %v", err)
			}
			if written != tc.wantWritten {
				t.Errorf("written = %v, want %v", written, tc.wantWritten)
			}
		})
	}
}

// An old "daily" dump is the change baseline as a new scheduled one is: a fund that
// has not changed since it writes nothing, a pre-restore dump never stands in for it.
func TestAnOldDailyDumpIsTheChangeBaseline(t *testing.T) {
	t.Parallel()
	sqlDB := newTestDB(t)
	buildFixture(t, sqlDB, t.TempDir())
	read := readDocumentFrom(sqlDB)
	plan, err := planDump(context.Background(), read, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	touch(t, dir, legacyDumpName(time.Date(2026, 9, 1, 3, 0, 0, 0, time.UTC), tz.Makassar, "daily", plan.doc.FormatVersion, shortHash(plan.hash)))
	// A newer pre-restore dump with a different hash must not hide it.
	touch(t, dir, BuildDumpName(time.Date(2026, 9, 2, 3, 0, 0, 0, time.UTC), KindPreRestore, plan.doc.FormatVersion, "000000000000"))
	_, written, err := writeDailyIfNeededWith(context.Background(), read, assembleZip, nil, t.TempDir(), dir, time.Date(2026, 9, 30, 3, 0, 0, 0, time.UTC))
	if err != nil || written {
		t.Errorf("writeDailyIfNeededWith() = written %v, %v, want nothing written for an unchanged fund", written, err)
	}
}

// --- the operator's files stay WIB --------------------------------------------

// The pre-upgrade snapshot and the old database a rebuild sets aside are written
// before any fund can be read, and are not days of the fund's: they keep
// Asia/Jakarta, whatever zone the instant arrives in.
func TestOperatorFilesAreStampedInWIBWhateverTheInstantsZone(t *testing.T) {
	t.Parallel()
	instant := zoneTime(jakarta, 2026, 10, 14, 23, 30, 0) // 01:30 WIT on the 15th
	if got := buildPreUpgradeName(instant.In(jayapura), "v0.9.0", "v0.10.0"); got != "uruni-pre-upgrade-20261014-233000_from-v0.9.0_to-v0.10.0.sqlite" {
		t.Errorf("buildPreUpgradeName = %q, want the WIB stamp", got)
	}
	if got := PreRebuildName("/data/uruni.db", "v0.10.0", instant.In(makassar)); got != "uruni.db.pre-v0.10.0-20261014-233000" {
		t.Errorf("PreRebuildName = %q, want the WIB stamp", got)
	}
	info, ok := parsePreUpgradeName("uruni-pre-upgrade-20261014-233000_from-v0.9.0_to-v0.10.0.sqlite")
	if !ok || !info.When.Equal(instant) {
		t.Errorf("parsePreUpgradeName = %+v, %v, want the WIB instant", info, ok)
	}
}

// --- format 2 carries the zone --------------------------------------------------

func TestExportCarriesTheFundsZoneAndItRoundTripsThroughRestore(t *testing.T) {
	t.Parallel()
	for _, zone := range []string{tz.Makassar, tz.Jayapura} {
		t.Run(zone, func(t *testing.T) {
			t.Parallel()
			srcDB := newTestDB(t)
			srcUploads := t.TempDir()
			buildFixture(t, srcDB, srcUploads)
			if err := os.WriteFile(filepath.Join(srcUploads, receiptFilename), realJPEGBytes(t), 0o600); err != nil {
				t.Fatalf("replacing the fixture receipt with a real image: %v", err)
			}
			setZone(t, srcDB, zone)
			zipBytes, doc := exportFixture(t, srcDB, srcUploads)
			if doc.Funds[0].TimeZone != zone {
				t.Fatalf("exported fund time_zone = %q, want %q", doc.Funds[0].TimeZone, zone)
			}

			parsed, err := parseUploadBytes(t, zipBytes)
			if err != nil {
				t.Fatalf("ParseUpload() = %v, want no error", err)
			}
			destDB := newTestDB(t)
			restoreOrFatal(t, destDB, t.TempDir(), t.TempDir(), parsed)

			funds, err := store.New(destDB).ListFunds(context.Background())
			if err != nil || len(funds) != 1 || funds[0].TimeZone != zone {
				t.Errorf("restored funds = %+v, %v, want one fund in %q", funds, err, zone)
			}
			got, _, err := buildDocument(context.Background(), destDB)
			if err != nil {
				t.Fatal(err)
			}
			assertDocumentsEqual(t, got, doc)
		})
	}
}

// docWithZone is a valid v2 document whose one fund carries zone.
func docWithZone(t *testing.T, zone string) Document {
	t.Helper()
	doc := minimalDocWithOneFund(t)
	doc.Funds[0].TimeZone = zone
	return doc
}

func zipOfDocument(t *testing.T, doc Document) []byte {
	t.Helper()
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return zipOf(t, raw, nil)
}

// ParseUpload refuses a zone tz.Load refuses, the empty string a missing v2 field
// reads as included, at inspect (the preview cannot date a file without one).
func TestParseUploadRefusesAZoneOutsideTheThree(t *testing.T) {
	t.Parallel()
	for _, zone := range []string{"", "UTC", "Asia/Tokyo", "WIB", "asia/jakarta"} {
		if _, err := parseUploadBytes(t, zipOfDocument(t, docWithZone(t, zone))); !errors.Is(err, ErrMalformedBackup) {
			t.Errorf("ParseUpload(time_zone=%q) = %v, want ErrMalformedBackup", zone, err)
		}
	}
	for _, zone := range tz.Names() {
		if _, err := parseUploadBytes(t, zipOfDocument(t, docWithZone(t, zone))); err != nil {
			t.Errorf("ParseUpload(time_zone=%q) = %v, want no error", zone, err)
		}
	}
}

// A v2 file whose fund has no time_zone key at all is the same refusal.
func TestParseUploadRefusesAV2FundWithNoTimeZoneKey(t *testing.T) {
	t.Parallel()
	raw, err := json.Marshal(docWithZone(t, tz.Jakarta))
	if err != nil {
		t.Fatal(err)
	}
	stripped := strings.Replace(string(raw), `"time_zone":"Asia/Jakarta",`, "", 1)
	if stripped == string(raw) {
		t.Fatal("fixture: the time_zone key was not found to strip")
	}
	if _, err := parseUploadBytes(t, zipOf(t, []byte(stripped), nil)); !errors.Is(err, ErrMalformedBackup) {
		t.Errorf("ParseUpload(v2 without time_zone) = %v, want ErrMalformedBackup", err)
	}
}

// The schema's CHECK is the backstop behind ParseUpload: a document that never
// went through it (a hand-built one) is refused by the database and leaves it
// as it was.
func TestRestoreRefusesAZoneOutsideTheThreeThroughTheCheck(t *testing.T) {
	t.Parallel()
	destDB := newTestDB(t)
	buildFixture(t, destDB, t.TempDir())
	before, _, err := buildDocument(context.Background(), destDB)
	if err != nil {
		t.Fatal(err)
	}

	bad := docWithZone(t, "Asia/Tokyo")
	path := filepath.Join(t.TempDir(), "x.zip")
	if err := os.WriteFile(path, zipOfDocument(t, bad), 0o600); err != nil {
		t.Fatal(err)
	}
	err = Restore(context.Background(), RestoreParams{DB: destDB, UploadsDir: t.TempDir(), BackupDir: t.TempDir(), Parsed: ParsedUpload{Document: bad, StagingPath: path}, Now: time.Unix(1800000000, 0), Logger: testDiscardLogger()})
	if err == nil || !strings.Contains(err.Error(), "CHECK") {
		t.Fatalf("Restore(time_zone=Asia/Tokyo) = %v, want the CHECK to refuse it", err)
	}
	after, _, err := buildDocument(context.Background(), destDB)
	if err != nil {
		t.Fatal(err)
	}
	assertDocumentsEqual(t, after, before)
}

// A v1 backup restores as WIB: the v1 -> v2 step fills Asia/Jakarta, and a fund
// that was WIT before the restore is WIB after, as it carries the file's name and
// report link with it (ADR-041).
func TestAVersion1BackupRestoresAsWIB(t *testing.T) {
	t.Parallel()
	srcDB := newTestDB(t)
	buildFixture(t, srcDB, t.TempDir())
	_, doc := exportFixture(t, srcDB, t.TempDir())

	parsed, err := parseUploadBytes(t, v1Zip(t, v1Of(doc)))
	if err != nil {
		t.Fatalf("ParseUpload(v1) = %v, want no error", err)
	}
	if got := parsed.Document.Funds[0].TimeZone; got != tz.Jakarta {
		t.Fatalf("upgraded fund time_zone = %q, want Asia/Jakarta", got)
	}

	destDB := newTestDB(t)
	buildFixture(t, destDB, t.TempDir())
	setZone(t, destDB, tz.Jayapura)
	restoreOrFatal(t, destDB, t.TempDir(), t.TempDir(), parsed)
	funds, err := store.New(destDB).ListFunds(context.Background())
	if err != nil || len(funds) != 1 || funds[0].TimeZone != tz.Jakarta {
		t.Errorf("fund after restoring a v1 file = %+v, %v, want WIB", funds, err)
	}
}

// A v1 file carrying a time_zone is not a v1 file: the field did not exist.
func TestAVersion1FileCannotCarryATimeZone(t *testing.T) {
	t.Parallel()
	srcDB := newTestDB(t)
	buildFixture(t, srcDB, t.TempDir())
	_, doc := exportFixture(t, srcDB, t.TempDir())
	raw, _ := json.Marshal(v1Of(doc))
	withZone := strings.Replace(string(raw), `"currency":"IDR",`, `"currency":"IDR","time_zone":"Asia/Jakarta",`, 1)
	if withZone == string(raw) {
		t.Fatal("fixture: no currency key to extend")
	}
	if _, err := parseUploadBytes(t, zipOf(t, []byte(withZone), nil)); !errors.Is(err, ErrMalformedBackup) {
		t.Errorf("ParseUpload(v1 with time_zone) = %v, want ErrMalformedBackup", err)
	}
}
