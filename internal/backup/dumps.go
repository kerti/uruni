// dumps.go adds the daily server-side copy ADR-012 and ADR-013 describe, on
// top of export.go's document and zip. Nothing here writes to the database
// (as in export.go): it reads through buildDocument and streams zip files
// (assembleZip) into URUNI_BACKUP_DIR.
//
// (A blank line separates this from `package backup` so revive does not read
// it as a second package doc comment; export.go carries the real one.)

package backup

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/kerti/uruni/internal/db"
	"github.com/kerti/uruni/internal/store"
	"github.com/kerti/uruni/internal/tz"
)

// Kind is a dump's kind (ADR-012's "date and kind"): what wrote it, not how it
// is scheduled. These are the three values the Cadangan card shows
// (copy.settings.backup.kindDaily / kindManual / kindPreRestore in web/src/copy/id.ts),
// and the strings they travel as on the wire (ADR-057 section 2). A file name
// spells the third one with a hyphen (fileWord) and reads the first from two
// words, the old "daily" and the new "scheduled".
type Kind string

const (
	// KindScheduled is the scheduled dump, at most one per rolling 24h (ADR-057), and
	// also what the boot-time format-version dump writes: in substance, the
	// current scheduled copy. Names written before ADR-057 call it "daily"; both
	// read as this kind, so old and new dumps share one retention quota.
	KindScheduled Kind = "scheduled"
	// KindManual is the dump "Cadangkan sekarang" asks for (ADR-056): written only when
	// the fund changed since the newest scheduled or manual dump, with a quota of its own so
	// a busy afternoon of presses never pushes the week's scheduled history out.
	KindManual Kind = "manual"
	// KindPreRestore is the safety-net dump ADR-012's restore path takes
	// immediately before it changes anything (WritePreRestoreDump).
	KindPreRestore Kind = "pre_restore"
)

// fileWord is the kind as a dump's file name spells it: "pre-restore" keeps its
// hyphen there (the underscore is the wire's alone, ADR-057).
func (k Kind) fileWord() string {
	if k == KindPreRestore {
		return "pre-restore"
	}
	return string(k)
}

// kindForFileWord is fileWord read backwards, with the old name of the scheduled
// kind: "daily" (every name written before ADR-057) is KindScheduled.
func kindForFileWord(word string) Kind {
	switch word {
	case "daily", "scheduled":
		return KindScheduled
	case "manual":
		return KindManual
	default:
		return KindPreRestore
	}
}

// ScheduledRetention, ManualRetention and PreRestoreRetention are ADR-012's three
// retention quotas (ADR-056 added the manual one), counted in versions per kind,
// never calendar days: a day on which the fund did not change writes no dump, so
// "last 7" can span more than 7 days (ADR-012: "retention counts versions, not
// days"). Each kind has its own quota: a dump of one kind never evicts another's.
const (
	ScheduledRetention  = 7
	ManualRetention     = 3
	PreRestoreRetention = 3
)

// dumpNamePattern is the one definition of a dump's filename. ListDumps,
// ValidDumpName (the download route's path-traversal guard) and
// applyRetention (which must touch nothing this package did not write) all
// go through it.
//
// uruni-<date>-<time>[-<zone token>]-<kind>-fv<format version>-<hash12>.zip,
// e.g. uruni-20261224-012345-utc-scheduled-fv3-3f9a2c8e10b4.zip. Every field is
// in the name rather than a separate index file:
//   - date+time (YYYYMMDD-HHMMSS): retention counts versions, so a boot dump or a
//     same-day change after the scheduled dump needs a name of its own; the name
//     cannot be dated to the day alone. New names are stamped in UTC (ADR-057
//     section 1); older ones in the fund's zone of the day.
//   - zone token: "utc" (UTC, every name written since ADR-057), "utc8"
//     (Asia/Makassar) or "utc9" (Asia/Jayapura) (ADR-041). A wall-clock time
//     without its zone is ambiguous. A name with no token is Asia/Jakarta, so
//     every dump written before ADR-057 keeps its meaning. The parse reads the
//     stamp in its own zone, so the instant stays exact whatever the fund's
//     zone is now.
//   - kind word: "scheduled", "manual" or "pre-restore" (Kind.fileWord), plus
//     "daily", the old word for scheduled, which still parses, so retention can
//     group by kind from the name alone and an old dump counts in the same quota
//     as a new one.
//   - format version: readable without opening the zip, so
//     needsFormatVersionDump does not unzip every dump once per boot.
//   - a 12-hex-char prefix of changeHash: lets ListDumps compare "did the
//     fund change since the last scheduled dump" without re-hashing old dumps.
//
// The character classes contain no path separator and no "..", so a full
// match already rules out path traversal; ValidDumpName adds no allowlist.
var dumpNamePattern = regexp.MustCompile(`^uruni-(\d{8})-(\d{6})(?:-(utc8|utc9|utc))?-(daily|scheduled|manual|pre-restore)-fv(\d+)-([0-9a-f]{12})\.zip$`)

// DumpInfo is one dump file's identity, parsed from its name, never from a
// database row or sidecar index, so the metadata cannot drift from the file.
type DumpInfo struct {
	Name          string
	Kind          Kind
	FormatVersion int64
	Hash          string
	Zone          string    // the zone the name is stamped in: one of tz.Names(), or zoneUTC
	When          time.Time // in Zone
}

// zoneUTC is the zone of every name written since ADR-057, and the one zone a dump
// name can carry that tz.Names() does not list: tz is the fund's three zones, and
// UTC is nobody's zone but the backup's.
const zoneUTC = "UTC"

// tokenZones maps the zone token of a dump name to its zone. No token is Asia/Jakarta
// (ADR-041): every name from before ADR-057 that carries none keeps its meaning.
var tokenZones = map[string]string{"": tz.Jakarta, "utc8": tz.Makassar, "utc9": tz.Jayapura, "utc": zoneUTC}

// zoneLocation loads a name's zone: zoneUTC, or one of the fund's three.
func zoneLocation(zone string) (*time.Location, error) {
	if zone == zoneUTC {
		return time.UTC, nil
	}
	return tz.Load(zone)
}

// nameStampFormat is the date and time a dump name carries.
const nameStampFormat = "20060102-150405"

// InstanceZone is the zone an instance-wide job reckons its day in: the first
// fund's, by the rule resolveFund applies (ADR-030, ADR-041), or tz.Default when
// no fund exists yet (the download's file name before setup). A zone tz.Load
// refuses is an error, not a fallback. A dump's own name no longer uses it: those
// are stamped in UTC (BuildDumpName).
func InstanceZone(ctx context.Context, q store.Querier) (string, error) {
	funds, err := q.ListFunds(ctx)
	if err != nil {
		return "", fmt.Errorf("backup: reading the fund's time zone: %w", err)
	}
	if len(funds) == 0 {
		return tz.Default, nil
	}
	if _, err := tz.Load(funds[0].TimeZone); err != nil {
		return "", fmt.Errorf("backup: fund %d: %w", funds[0].ID, err)
	}
	return funds[0].TimeZone, nil
}

// hashPrefixLen is how much of changeHash's sha256 hex digest goes into a
// dump's filename (BuildDumpName), the one place the truncation happens.
// Every comparison against a hash parsed from a filename must go through
// shortHash, or a 12-character prefix is compared with a 64-character digest
// and never matches.
const hashPrefixLen = 12

// shortHash truncates changeHash's digest to the length a filename carries
// (dumpNamePattern's last group), so comparisons are between equal-length
// values.
func shortHash(hash string) string {
	if len(hash) > hashPrefixLen {
		return hash[:hashPrefixLen]
	}
	return hash
}

// BuildDumpName renders a DumpInfo's filename; see dumpNamePattern. when is
// stamped in UTC with the "utc" token, whatever zone it carries and whatever the
// fund's zone is (ADR-057 section 1: the name is the backup's, the day is the
// fund's, and the client formats the instant in the fund's zone).
// hash is changeHash's full hex digest; only shortHash's prefix goes in the name.
func BuildDumpName(when time.Time, kind Kind, formatVersion int64, hash string) string {
	return fmt.Sprintf("uruni-%s-utc-%s-fv%d-%s.zip", when.UTC().Format(nameStampFormat), kind.fileWord(), formatVersion, shortHash(hash))
}

// parseDumpName is BuildDumpName's inverse. ok is false for anything that
// does not fully match dumpNamePattern: a foreign file in the backup
// directory, a half-written temp file a crash left behind, or a name from a
// differently-shaped future version.
func parseDumpName(name string) (DumpInfo, bool) {
	m := dumpNamePattern.FindStringSubmatch(name)
	if m == nil {
		return DumpInfo{}, false
	}
	zone := tokenZones[m[3]]
	loc, err := zoneLocation(zone)
	if err != nil {
		return DumpInfo{}, false
	}
	when, err := time.ParseInLocation(nameStampFormat, m[1]+"-"+m[2], loc)
	if err != nil {
		return DumpInfo{}, false
	}
	var formatVersion int64
	if _, err := fmt.Sscanf(m[5], "%d", &formatVersion); err != nil {
		return DumpInfo{}, false
	}
	return DumpInfo{Name: name, Kind: kindForFileWord(m[4]), FormatVersion: formatVersion, Hash: m[6], Zone: zone, When: when}, true
}

// ParseDumpName is parseDumpName for callers outside the package (the restore
// alert reads the kind and instant a stored dump's name carries).
func ParseDumpName(name string) (DumpInfo, bool) { return parseDumpName(name) }

// ValidDumpName reports whether name is exactly a filename this package could
// have produced. The download route (internal/http/backup.go) checks this,
// and that ListDumps returns it, before joining it onto URUNI_BACKUP_DIR;
// the pattern has no "/" or "..", so a match forecloses path traversal.
func ValidDumpName(name string) bool {
	return dumpNamePattern.MatchString(name)
}

// ListDumps reads backupDir and returns every dump matching the naming
// pattern, newest first. A non-matching file (including a crash's temp file)
// is skipped, never an error: the scheduler (every tick) and the list route
// both read this, and a stray file must not break either.
func ListDumps(backupDir string) ([]DumpInfo, error) {
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		return nil, fmt.Errorf("backup: reading %s: %w", backupDir, err)
	}

	dumps := make([]DumpInfo, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, ok := parseDumpName(e.Name())
		if !ok {
			continue
		}
		dumps = append(dumps, info)
	}

	sort.Slice(dumps, func(i, j int) bool { return newerDump(dumps[i], dumps[j]) })
	return dumps, nil
}

// DatedBy is dumps without the ones dated later than now, in the same order. Such a name
// was written while the server's clock was ahead. Its dump is a backup like any other
// (listed, restorable, kept up to a quota of its own), but it is never the latest one (ADR-062):
// whatever asks for the newest dump asks among these.
func DatedBy(dumps []DumpInfo, now time.Time) []DumpInfo {
	out := make([]DumpInfo, 0, len(dumps))
	for _, d := range dumps {
		if !d.When.After(now) {
			out = append(out, d)
		}
	}
	return out
}

// newerDump is the one "newest first" order: by instant, and for two names that share a
// second, the kind that is written after the other one in a tick or a press (a
// pre-restore dump, then a manual one, then a scheduled one), then the name's own text,
// descending. A name carries whole seconds, so a press can land in the same second as the
// scheduled dump before it; the change check must then read the press's dump as the
// newest, or it would write a second one for the same state. (Before ADR-057 the kind
// words sorted into this order by themselves; "scheduled" would sort the other way.)
func newerDump(a, b DumpInfo) bool {
	if !a.When.Equal(b.When) {
		return a.When.After(b.When)
	}
	if ra, rb := kindTieRank(a.Kind), kindTieRank(b.Kind); ra != rb {
		return ra > rb
	}
	return a.Name > b.Name
}

// kindTieRank orders kinds for newerDump: higher is later within a second.
func kindTieRank(k Kind) int {
	switch k {
	case KindPreRestore:
		return 2
	case KindManual:
		return 1
	default:
		return 0
	}
}

// changeHash is the change-only check (ADR-012: "a hash of uruni.json plus
// the receipt file list"): the exact bytes uruni.json is marshaled to
// (docBytes, from marshalDocument, the same bytes the zip holds), plus which
// of the document's receipt files are missing from the uploads volume
// (missing, from planDump's stat; sorted here so order never matters).
//
// Document carries no wall-clock field (see backup.go), so docBytes is
// deterministic for an unchanged database: two exports of an untouched fund
// hash the same. missing is folded in because it is the one fact about the
// zip's contents docBytes lacks: a receipt added, removed or re-pathed
// changes docBytes, but a photo vanishing from disk (never from a row) is
// still a real change to what the next dump holds. Receipt contents are not
// hashed: a stored receipt is written once under a fresh random name and
// never rewritten (ADR-011), so its name identifies its bytes.
func changeHash(docBytes []byte, missing []string) string {
	sorted := append([]string(nil), missing...)
	sort.Strings(sorted)

	h := sha256.New()
	h.Write(docBytes)
	for _, m := range sorted {
		h.Write([]byte{0})
		h.Write([]byte(m))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// dumpPlan is everything a dump decision needs and nothing expensive: the
// document, its exact bytes, which receipt files are gone from disk, and the
// change hash over those. Building one reads the database and stats the
// receipt files; it never reads a receipt's contents and builds no zip.
type dumpPlan struct {
	doc      Document
	docBytes []byte
	receipts []store.Receipt
	missing  []string
	hash     string
}

// planDump is the cheap half of every producer, and the only part the hourly
// scheduler runs on an unchanged fund. The document is read in one
// transaction (buildDocument), then, before any zip is built or file
// touched, its totals are recomputed from its rows (checkTotals, #496): a
// self-contradicting document is refused, so a bad dump is never written and
// the caller's error log is the operator's signal. Restore is the worst
// moment to learn a backup was torn; this is the cheapest.
//
// The hash is changeHash over the document bytes and the receipts whose file
// is missing from the uploads volume, found by os.Stat. Receipt paths are
// inside docBytes, so a receipt added, removed or replaced changes the hash
// through the document; the stat adds the one fact the document cannot carry.
func planDump(ctx context.Context, read documentReader, uploadsDir string) (dumpPlan, error) {
	doc, receipts, err := read(ctx)
	if err != nil {
		return dumpPlan{}, err
	}
	if err := checkTotals(doc); err != nil {
		return dumpPlan{}, fmt.Errorf("backup: refusing to write a document that disagrees with its own totals: %w", err)
	}
	docBytes, err := marshalDocument(doc)
	if err != nil {
		return dumpPlan{}, err
	}
	missing, err := missingReceipts(uploadsDir, receipts)
	if err != nil {
		return dumpPlan{}, err
	}
	return dumpPlan{doc: doc, docBytes: docBytes, receipts: receipts, missing: missing, hash: changeHash(docBytes, missing)}, nil
}

// missingReceipts names the receipts whose file is absent from uploadsDir, by
// stat alone (the ErrNotExist test addReceiptToZip applies, without the
// read). Any other stat error is a real fault and fails.
func missingReceipts(uploadsDir string, receipts []store.Receipt) ([]string, error) {
	var missing []string
	for _, r := range receipts {
		//nolint:gosec // r.Path is a server-generated receipt filename, see addReceiptToZip
		if _, err := os.Stat(filepath.Join(uploadsDir, r.Path)); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				missing = append(missing, r.Path)
				continue
			}
			return nil, fmt.Errorf("backup: checking receipt %s: %w", r.Path, err)
		}
	}
	return missing, nil
}

// writeTo streams the plan's zip into a dump named name in backupDir, through
// writeThenRename's temp file: the archive goes from the receipt files to the
// disk, never through memory (#533). A photo that vanished between planDump's
// stat and this copy is skipped, as Export skips one, and shows as a changed
// hash on the next tick.
func (p dumpPlan) writeTo(assemble zipAssembler, uploadsDir, backupDir, name string) error {
	return writeThenRename(backupDir, name, func(w io.Writer) error {
		_, err := assemble(w, p.docBytes, p.receipts, uploadsDir)
		return err
	})
}

// tempPrefix names writeThenRename's in-flight files. removeStaleTemps
// matches exactly this prefix.
const tempPrefix = ".uruni-backup-tmp-"

// removeStaleTemps deletes what a crash between writeThenRename's write and
// rename leaves behind: regular files in backupDir with tempPrefix, nothing
// else. Called only at boot, by SweepStaleTemps, before RunScheduler and the
// uploader start, so no write of this process can be in flight. It returns how many it removed; a
// file it cannot remove is an error.
func removeStaleTemps(backupDir string) (int, error) {
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		return 0, fmt.Errorf("backup: reading %s: %w", backupDir, err)
	}
	removed := 0
	for _, e := range entries {
		if !e.Type().IsRegular() || !strings.HasPrefix(e.Name(), tempPrefix) {
			continue
		}
		if err := os.Remove(filepath.Join(backupDir, e.Name())); err != nil {
			return removed, fmt.Errorf("backup: removing stale temp %s: %w", e.Name(), err)
		}
		removed++
	}
	return removed, nil
}

// writeThenRename is every dump write's shape: fill the whole file under a
// temp name in backupDir, sync it, rename it into its final name, and sync
// backupDir (WriteFileAtomic, atomic.go, says why each sync is there). A
// crash can only leave a temp file behind, never a file under a dump name,
// and with the syncs never a dump name pointing at an empty file.
func writeThenRename(backupDir, name string, fill func(io.Writer) error) error {
	if err := WriteFileAtomic(backupDir, tempPrefix+"*", name, fill); err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	return nil
}

// WriteDump writes one fresh dump of kind unconditionally; the change-only
// check is writeDailyIfNeeded's job. The boot-time format-version dump and
// the restore safety net call this because both always want a fresh dump.
func WriteDump(ctx context.Context, sqlDB *sql.DB, uploadsDir, backupDir string, kind Kind, now time.Time) (name string, err error) {
	return writeDump(ctx, readDocumentFrom(sqlDB), assembleZip, uploadsDir, backupDir, kind, now)
}

// writeDump is WriteDump over an injectable document reader and zip assembler,
func writeDump(ctx context.Context, read documentReader, assemble zipAssembler, uploadsDir, backupDir string, kind Kind, now time.Time) (name string, err error) {
	plan, err := planDump(ctx, read, uploadsDir)
	if err != nil {
		return "", err
	}
	name = BuildDumpName(now, kind, plan.doc.FormatVersion, plan.hash)
	if err := plan.writeTo(assemble, uploadsDir, backupDir, name); err != nil {
		return "", err
	}
	return name, nil
}

// writeDailyIfNeeded is the scheduler's pass (scheduler.go, writePass): write a fresh
// "scheduled" dump exactly when both are true -
//
//  1. no scheduled dump was taken in the last ScheduledWindow, 23h55m
//     (withinScheduledWindow, ADR-057: a rolling window, read from instants, so no
//     zone and no zone change moves it; the format-version dump counts as the
//     window's scheduled copy). Only scheduled
//     dumps count: a manual one does not stand in for the scheduled dump
//     (ADR-056); and
//  2. the fund has changed since the newest scheduled or manual dump of any date
//     (changeHash against that DumpInfo's Hash, parsed from its filename,
//     never recomputed from the old dump). A press that already dumped the
//     current state therefore leaves the scheduled tick nothing to write.
//
// Both, not either: a restart when nothing changed since the last dump writes
// nothing (ADR-012: retention counts versions, not days), and a fund that
// changed twice inside 24h still gets one scheduled dump.
//
// A write that happens ends by pruning (pruneAfterWrite): the caller never
// calls applyRetention itself, and a prune that fails is logged on logger, not
// returned, because the dump it follows exists. logger must not be nil.
func writeDailyIfNeeded(ctx context.Context, sqlDB *sql.DB, uploadsDir, backupDir string, now time.Time, logger *slog.Logger) (name string, written bool, err error) {
	dump, written, err := writeKind(ctx, sqlDB, uploadsDir, backupDir, now, KindScheduled, logger)
	return dump.Name, written, err
}

// writeManualIfChanged is "Cadangkan sekarang"'s tick (ADR-056): a "manual" dump
// when the fund changed since the newest scheduled or manual dump, with the scheduled
// window not applying at all. The DumpInfo is the dump written, or when the fund
// is unchanged the newest scheduled or manual dump (what the press answers with).
func writeManualIfChanged(ctx context.Context, sqlDB *sql.DB, uploadsDir, backupDir string, now time.Time, logger *slog.Logger) (dump DumpInfo, written bool, err error) {
	return writeKind(ctx, sqlDB, uploadsDir, backupDir, now, KindManual, logger)
}

// writeKind is the two producers over the real database, with the prune after a write.
func writeKind(ctx context.Context, sqlDB *sql.DB, uploadsDir, backupDir string, now time.Time, kind Kind, logger *slog.Logger) (dump DumpInfo, written bool, err error) {
	check := func(ctx context.Context) error { return db.QuickCheck(ctx, sqlDB) }
	prove := func(name string) error { return proveDumpRecorded(backupDir, name, logger) }
	dump, written, err = writeKindWith(ctx, readDocumentFrom(sqlDB), assembleZip, check, prove, uploadsDir, backupDir, now, kind)
	if err != nil || !written {
		return dump, written, err
	}
	pruneAfterWrite(backupDir, dump.Name, now, logger)
	return dump, true, nil
}

// writeDailyIfNeededWith is writeDailyIfNeeded over an injectable document reader,
// zip assembler and integrity check (nil skips the check).
func writeDailyIfNeededWith(ctx context.Context, read documentReader, assemble zipAssembler, check func(context.Context) error, uploadsDir, backupDir string, now time.Time) (name string, written bool, err error) {
	dump, written, err := writeKindWith(ctx, read, assemble, check, nil, uploadsDir, backupDir, now, KindScheduled)
	return dump.Name, written, err
}

// ScheduledWindow is the least time between two scheduled dumps (ADR-057 section
// 3): a rolling 24h less PassTolerance (23h55m), not a calendar day, so the rule
// needs no time zone and reads the same for one fund or many tenants. The
// tolerance is what keeps the daily time from creeping an hour later: a pass
// that comes a little sooner than the day before still finds the window open.
const ScheduledWindow = 24*time.Hour - PassTolerance

// withinScheduledWindow reports whether a scheduled dump taken at when still
// holds the window at now: it was taken less than ScheduledWindow ago. A dump
// dated after now (a clock set back) does not: it cannot have been taken in the
// window, and letting it block would stop scheduled dumps until the clock caught
// up with it.
func withinScheduledWindow(when, now time.Time) bool {
	age := now.Sub(when)
	return age >= 0 && age < ScheduledWindow
}

// isChangeBaseline reports whether a dump's hash is what "did the fund change"
// compares against: the newest scheduled or manual dump. A pre-restore dump is a safety
// net for a state the treasurer is about to replace, never the fund's own history.
func isChangeBaseline(k Kind) bool { return k == KindScheduled || k == KindManual }

// writeKindWith is the one decision both producers go through, kind being KindScheduled
// (the scheduled tick) or KindManual (a press).
//
// The change check is the same for both: no write unless the fund differs from the
// newest scheduled or manual dump, decided from the hash alone. The scheduled window
// (withinScheduledWindow, ADR-057) applies to the scheduled kind only, and counts
// scheduled dumps only: a press neither waits for it nor resets it.
//
// The DumpInfo is the dump written; with nothing written it is the newest scheduled or
// manual dump when the fund is unchanged, and the zero value when the scheduled window
// said no. (A press on a fund with no scheduled or manual dump always writes.)
//
// Neither "nothing new" nor the window is taken on the name alone (ADR-065): prove
// checks the dump that would decide it, and a dump it fails (moved aside as
// damaged, or gone meanwhile) decides nothing, so this same call writes a fresh
// one. nil prove skips the proof (tests over hand-made dump files).
func writeKindWith(ctx context.Context, read documentReader, assemble zipAssembler, check func(context.Context) error, prove func(name string) error, uploadsDir, backupDir string, now time.Time, kind Kind) (dump DumpInfo, written bool, err error) {
	sound := func(d DumpInfo) bool { return prove == nil || prove(d.Name) == nil }
	dumps, err := ListDumps(backupDir)
	if err != nil {
		return DumpInfo{}, false, err
	}

	var newest DumpInfo
	haveNewest := false
	for _, d := range DatedBy(dumps, now) { // newest first
		if isChangeBaseline(d.Kind) && !haveNewest {
			newest, haveNewest = d, true
		}
		if kind == KindScheduled && d.Kind == KindScheduled && withinScheduledWindow(d.When, now) && sound(d) {
			return DumpInfo{}, false, nil
		}
	}

	// Decide from the hash alone (#501): an unchanged fund assembles no zip and
	// reads no receipt contents, however often this is called.
	plan, err := planDump(ctx, read, uploadsDir)
	if err != nil {
		return DumpInfo{}, false, err
	}
	if haveNewest && shortHash(plan.hash) == newest.Hash && sound(newest) {
		return newest, false, nil
	}
	// Only a dump that will be written pays for the integrity check (#505), so it
	// runs at most about once a day. A damaged file is refused: dumping it would count
	// against a retention quota and could push the last good backups out.
	if check != nil {
		if err := check(ctx); err != nil {
			return DumpInfo{}, false, fmt.Errorf("backup: not writing a %s dump: %w", kind, err)
		}
	}
	name := BuildDumpName(now, kind, plan.doc.FormatVersion, plan.hash)
	if err := plan.writeTo(assemble, uploadsDir, backupDir, name); err != nil {
		return DumpInfo{}, false, err
	}
	info, ok := parseDumpName(name)
	if !ok {
		return DumpInfo{}, false, fmt.Errorf("backup: the dump just written, %s, does not read back as a dump name", name)
	}
	return info, true, nil
}

// WritePreRestoreDump is the safety-net dump ADR-012's restore path takes
// before it changes a row. Restore calls it before its transaction opens,
// and `migrate down` before it rolls a step back.
//
// It reuses rather than writes when the newest pre-restore dump already holds
// the live state, in this build's format (ADR-057 section 3): a retried
// restore, or a second one before anything changed, would otherwise push the
// older safety nets out of the three slots with copies of one state. The name
// is the dump that now stands as the safety net, written or reused.
//
// A write ends by pruning (pruneAfterWrite) so callers need not know about
// applyRetention. A prune that fails is logged on logger and never returned:
// once the dump is on disk the safety net exists, and an old dump that cannot
// be deleted must not refuse the restore or rollback it was taken for. An error
// here means no safety net exists. logger must not be nil.
func WritePreRestoreDump(ctx context.Context, sqlDB *sql.DB, uploadsDir, backupDir string, now time.Time, logger *slog.Logger) (name string, err error) {
	name, _, err = writePreRestorePlan(ctx, sqlDB, uploadsDir, backupDir, "", now, logger)
	return name, err
}

// writePreRestorePlan is WritePreRestoreDump that also returns the state the dump
// holds, for Restore to compare with the live rows once its transaction is open. With
// wantHash set, a fund whose recordsHash is no longer that is ErrUndoGone and nothing is written.
func writePreRestorePlan(ctx context.Context, sqlDB *sql.DB, uploadsDir, backupDir, wantHash string, now time.Time, logger *slog.Logger) (name string, plan dumpPlan, err error) {
	prove := func(name string) error { return ProveDump(backupDir, name, logger) }
	name, plan, written, err := writePreRestoreWith(ctx, readDocumentFrom(sqlDB), assembleZip, prove, uploadsDir, backupDir, wantHash, now)
	if err != nil {
		return "", dumpPlan{}, err
	}
	if written {
		pruneAfterWrite(backupDir, name, now, logger)
	}
	return name, plan, nil
}

// writePreRestoreWith is WritePreRestoreDump's decision over an injectable
// document reader and zip assembler: the newest
// pre-restore dump when its hash and format match the live state, otherwise a
// fresh one. Only the newest is compared: it is the one a retry would have
// written, and the one that stays longest in its slots. It is reused only once
// prove has read it in full (ADR-065): a damaged one is moved aside and a fresh
// one written, so a restore never stands on a safety net its undo cannot load.
// nil prove skips the proof.
func writePreRestoreWith(ctx context.Context, read documentReader, assemble zipAssembler, prove func(name string) error, uploadsDir, backupDir, wantHash string, now time.Time) (name string, plan dumpPlan, written bool, err error) {
	dumps, err := ListDumps(backupDir)
	if err != nil {
		return "", dumpPlan{}, false, err
	}
	plan, err = planDump(ctx, read, uploadsDir)
	if err != nil {
		return "", dumpPlan{}, false, err
	}
	if wantHash != "" {
		live, err := plan.recordsHash()
		if err != nil {
			return "", dumpPlan{}, false, err
		}
		if live != wantHash {
			return "", dumpPlan{}, false, ErrUndoGone
		}
	}
	for _, d := range DatedBy(dumps, now) { // newest first
		if d.Kind != KindPreRestore {
			continue
		}
		if d.Hash == shortHash(plan.hash) && d.FormatVersion == plan.doc.FormatVersion && (prove == nil || prove(d.Name) == nil) {
			return d.Name, plan, false, nil
		}
		break
	}
	name = BuildDumpName(now, KindPreRestore, plan.doc.FormatVersion, plan.hash)
	if err := plan.writeTo(assemble, uploadsDir, backupDir, name); err != nil {
		return "", dumpPlan{}, false, err
	}
	return name, plan, true, nil
}

// removeOldDump deletes one dump file for applyRetention. It is os.Remove; a
// variable only so a test can make one deletion fail, which no portable
// filesystem trick does for a file its own process just created in a directory
// it can write (ListDumps skips directories, and the write that precedes every
// prune needs the same directory permission a delete does).
var removeOldDump = os.Remove

// pruneAfterWrite is the one prune every dump write ends with: applyRetention
// at the standing quotas, sparing written, the dump it follows. A failure is a
// warning, never the write's failure: the dump the caller asked for exists,
// repeated failures only pile dumps up and keep warning, and a full disk fails
// the next write itself. logger must not be nil.
func pruneAfterWrite(backupDir, written string, now time.Time, logger *slog.Logger) {
	if err := applyRetention(backupDir, written, now, ScheduledRetention, ManualRetention, PreRestoreRetention); err != nil {
		logger.Warn("backup: pruning old dumps failed", "error", err, "backup_dir", backupDir)
	}
}

// needsFormatVersionDump is the check behind EnsureFormatVersionDump (ADR-012:
// the first pass after a boot writes a fresh dump when the newest dump's
// format_version differs from its own, so a restorable backup in the current
// format always exists): true when
// backupDir holds no dump dated by now, or the newest such dump (by write time, any
// kind) was written by a different FormatVersion.
func needsFormatVersionDump(backupDir string, now time.Time) (bool, error) {
	dumps, err := ListDumps(backupDir)
	if err != nil {
		return false, err
	}
	dumps = DatedBy(dumps, now)
	if len(dumps) == 0 {
		return true, nil
	}
	return dumps[0].FormatVersion != FormatVersion, nil
}

// applyRetention deletes every dump beyond each kind's quota, newest kept:
// scheduledKeep for KindScheduled, manualKeep for KindManual, preRestoreKeep for
// KindPreRestore (ADR-012, ADR-056). The quotas are separate: a dump of one kind
// never evicts another's. Nor does a dump dated later than now evict one dated by now:
// each kind has its quota of both, counted separately (ADR-064). It only removes names ListDumps matched against
// dumpNamePattern, never globs, so a foreign file in backupDir is safe.
//
// written is the dump the caller has just written, or "". It is never removed
// (#1024), so a prune can never take away the backup just reported, or a restore's
// only safety net, whatever the names around it say.
func applyRetention(backupDir, written string, now time.Time, scheduledKeep, manualKeep, preRestoreKeep int) error {
	dumps, err := ListDumps(backupDir) // newest first
	if err != nil {
		return err
	}

	quota := map[Kind]int{KindScheduled: scheduledKeep, KindManual: manualKeep, KindPreRestore: preRestoreKeep}
	type group struct {
		kind   Kind
		future bool
	}
	seen := map[group]int{}
	// The dump an undo offer points to stays while the offer's file does (undo.go), and
	// every pre-restore dump does while that file cannot be read (#1028).
	keep, unreadable := protectedDump(backupDir)

	for _, d := range dumps {
		g := group{d.Kind, d.When.After(now)}
		seen[g]++
		if seen[g] <= quota[d.Kind] || d.Name == keep || d.Name == written || (unreadable && d.Kind == KindPreRestore) {
			continue
		}
		if err := removeOldDump(filepath.Join(backupDir, d.Name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("backup: removing old dump %s: %w", d.Name, err)
		}
	}
	return nil
}

// SweepStaleTemps is serve's boot-time call (cmd/uruni/main.go): remove what a
// crash between a dump's write and its rename left in backupDir, and any
// restore-staging file a restart between an inspect and its confirm left behind
// (CreateRestoreStagingTemp uses tempPrefix, so a leftover stage is just another
// interrupted write). It runs before the scheduler and the uploader start, so no
// write of this process can be in flight. A failure is a warning, never a refusal
// to boot. logger must not be nil.
//
// It writes no dump: the format-version dump ADR-012 promises comes with the
// first pass, at the set minute (EnsureFormatVersionDump), and the pre-upgrade
// database copy taken at boot covers the wait (ADR-057 section 3).
func SweepStaleTemps(backupDir string, logger *slog.Logger) {
	if removed, err := removeStaleTemps(backupDir); err != nil {
		logger.Warn("backup: could not clear stale temp files", "error", err)
	} else if removed > 0 {
		logger.Info("backup: removed temp files left by an interrupted dump", "count", removed)
	}
}

// EnsureFormatVersionDump is the first thing an ordinary pass does (writePass):
// write a fresh scheduled dump, then prune (pruneAfterWrite), when
// needsFormatVersionDump says the newest one (or none) is not in the running
// binary's format. It writes unconditionally, with no change check, as ADR-012's
// boot dump always did, and the dump counts as the window's scheduled copy. It
// returns an error only when the dump was not written; a prune that fails is
// logged as a warning, not returned. logger must not be nil.
func EnsureFormatVersionDump(ctx context.Context, sqlDB *sql.DB, uploadsDir, backupDir string, now time.Time, logger *slog.Logger) (DumpInfo, bool, error) {
	needed, err := needsFormatVersionDump(backupDir, now)
	if err != nil {
		return DumpInfo{}, false, err
	}
	if !needed {
		return DumpInfo{}, false, nil
	}
	name, err := WriteDump(ctx, sqlDB, uploadsDir, backupDir, KindScheduled, now)
	if err != nil {
		return DumpInfo{}, false, err
	}
	info, ok := parseDumpName(name)
	if !ok {
		return DumpInfo{}, false, fmt.Errorf("backup: the dump just written, %s, does not read back as a dump name", name)
	}
	// One message for both triggers needsFormatVersionDump covers, so the log
	// never says a version changed when none did.
	logger.Info("wrote backup dump (none yet in the current format)", "name", name, "format_version", FormatVersion)
	pruneAfterWrite(backupDir, info.Name, now, logger)
	return info, true, nil
}
