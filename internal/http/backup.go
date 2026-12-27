package http

// POST /api/backup (ADR-012): the whole fund as one zip, uruni.json plus every
// receipt image under its stored name. It is a POST because it asks the current
// password first (ADR-057 section 7), as does POST /api/backups/{name}. The work lives in internal/backup; this
// file is the thin route that streams what it builds.
//
// GET /api/backups and POST /api/backups/{name} (ADR-012/013) list and
// download the server-side dumps internal/backup's scheduler and boot check
// write to URUNI_BACKUP_DIR. Neither builds anything, they only read the
// directory, which is why they are separate from the singular /api/backup.

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/kerti/uruni/internal/backup"
	"github.com/kerti/uruni/internal/tz"
)

// resolveStoredBackupPath validates name against backup.ValidDumpName and
// resolves it to a path inside a.backupDir: the one place a client-supplied
// backup name becomes a filesystem path, shared by downloadStoredBackup and
// restore.go's inspectStoredBackup (#326). Both address a dump by this
// identifier, never a client path.
//
// Two checks, both on purpose: ValidDumpName alone refuses every
// path-traversal shape (no "/" or ".." in dumpNamePattern), but resolving the
// joined path and requiring it stay inside a.backupDir matches the
// belt-and-suspenders internal/http applies wherever a path is built from
// request input, and costs nothing.
func (a *api) resolveStoredBackupPath(name string) (string, bool) {
	if !backup.ValidDumpName(name) {
		return "", false
	}
	full := filepath.Join(a.backupDir, name)
	if rel, err := filepath.Rel(a.backupDir, full); err != nil || strings.HasPrefix(rel, "..") {
		return "", false
	}
	return full, true
}

// wireTimeLayout is the one form a backup timestamp travels in (ADR-057 section 6): UTC,
// whole seconds, a literal Z. The client formats it in the fund's zone.
const wireTimeLayout = "2006-01-02T15:04:05Z"

// wireTime renders t in wireTimeLayout: converted to UTC and cut to whole seconds, so no
// offset, no fraction and no zone of the server's ever reaches the client.
func wireTime(t time.Time) string {
	return t.UTC().Truncate(time.Second).Format(wireTimeLayout)
}

// The wire's two location words (ADR-057 section 6): a dump on this server, or on this
// server and in the bucket too.
const (
	locationServer           = "server"
	locationServerAndOffsite = "server_and_offsite"
)

// The wire's offsite_state words (ADR-057 section 6) on GET /api/backups.
const (
	offsiteStateNotSet         = "not_set"
	offsiteStateSet            = "set"
	offsiteStateFailing        = "failing"
	offsiteStateNeedsAttention = "needs_attention"
)

// backupListItem is one dump's wire shape (GET /api/backups): enough for the
// Cadangan card to render a row (time, kind, whether it can be restored) and for
// the download route to be given the name to ask for. All
// of it is read off DumpInfo, parsed from the file's name
// (internal/backup/dumps.go); nothing is derived a second way.
type backupListItem struct {
	Name          string `json:"name"`
	Kind          string `json:"kind"`     // "scheduled" | "manual" | "pre_restore"
	TakenAt       string `json:"taken_at"` // wireTime of the name's instant
	FormatVersion int64  `json:"format_version"`
	SizeBytes     int64  `json:"size_bytes"`
	// Location is "server", or "server_and_offsite" when the uploader knows the
	// bucket holds this dump under the current key generation (scheduled and manual
	// dumps only; a pre-restore dump is always "server"). Never omitted.
	Location string `json:"location"`
	// Uruni's own fields (ADR-057 section 6 lets an app add some).
	IsCurrentFormat bool `json:"is_current_format"` // written by this build's format; false for an older one
	// CanRestore is true for any format the importer can read or upgrade
	// (ADR-012, ADR-040): the restore button follows this, not is_current_format.
	CanRestore bool `json:"can_restore"`
}

// backupListResponse is GET /api/backups's body (ADR-057 section 6).
type backupListResponse struct {
	Items []backupListItem `json:"items"`
	// OffsiteState is always present: not_set, set, failing or needs_attention.
	OffsiteState string `json:"offsite_state"`
	// LastBackupAt is the taken_at of the newest scheduled or manual dump not dated later
	// than now (ADR-062), and absent when there is none. A pre-restore dump never counts.
	LastBackupAt string `json:"last_backup_at,omitempty"`
	// Undo is Uruni's own field (ADR-057 section 7): present only while the last
	// restore can still be undone.
	Undo *backupUndo `json:"undo,omitempty"`
}

// backupUndo is the undo offer on the wire: the pre_restore dump to restore and when the
// restore it undoes happened (wireTime).
type backupUndo struct {
	Name       string `json:"name"`
	RestoredAt string `json:"restored_at"`
}

// listBackups is GET /api/backups: every dump backup.ListDumps recognises in
// URUNI_BACKUP_DIR, newest first: the Cadangan card's list, with no dialog or
// filter ("one thing to browse, not to edit", see Backup.tsx). Unscoped by
// fund like /api/backup: a dump is a whole-instance file (ADR-012's restore
// scope).
func (a *api) listBackups(w http.ResponseWriter, r *http.Request) {
	dumps, err := backup.ListDumps(a.backupDir)
	if err != nil {
		a.log(r).Error("listing backups", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "Something went wrong.")
		return
	}

	// Always an array, never "null", for an instance with no dumps (as
	// getBalances and backup.buildDocument's slices).
	out := backupListResponse{Items: make([]backupListItem, 0, len(dumps)), OffsiteState: a.offsiteState()}
	for _, d := range dumps { // newest first
		item, err := a.backupItem(d)
		if err != nil {
			a.log(r).Error("statting backup", "name", d.Name, "error", err)
			writeAPIError(w, http.StatusInternalServerError, "internal_error", "Something went wrong.")
			return
		}
		out.Items = append(out.Items, item)
	}

	if at, ok := backup.NewestUploadableDump(a.backupDir, a.now()); ok {
		out.LastBackupAt = wireTime(at)
	}

	offer, ok, err := backup.CurrentUndo(r.Context(), a.sqlDB, a.uploadsDir, a.backupDir)
	if err != nil {
		a.log(r).Error("reading the undo offer", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "Something went wrong.")
		return
	}
	if ok {
		out.Undo = &backupUndo{Name: offer.Name, RestoredAt: wireTime(offer.RestoredAt)}
	}

	writeJSON(w, http.StatusOK, out)
}

// offsiteState is the one word GET /api/backups says about the destination: the
// settings file cannot be used (needs_attention), nothing is set up (not_set), the
// uploader's status for the current destination holds a failure (failing), or set.
// Before any run, and right after a settings change, the status holds no failure, so
// it is set.
func (a *api) offsiteState() string {
	if a.offsiteDir == "" {
		// No settings directory is wired, so nothing could ever be set up.
		return offsiteStateNotSet
	}
	s, state, _ := a.loadOffsite()
	switch {
	case state != offsiteFileOK:
		return offsiteStateNeedsAttention
	case !s.HasDestination():
		return offsiteStateNotSet
	case a.offsiteRunner != nil && a.offsiteRunner.Status().Failure != nil:
		return offsiteStateFailing
	default:
		return offsiteStateSet
	}
}

// backupItem is one dump's wire shape, the one GET /api/backups lists and
// POST /api/backups answers with.
func (a *api) backupItem(d backup.DumpInfo) (backupListItem, error) {
	info, err := os.Stat(filepath.Join(a.backupDir, d.Name))
	if err != nil {
		return backupListItem{}, err
	}
	return backupListItem{
		Name:            d.Name,
		Kind:            string(d.Kind),
		TakenAt:         wireTime(d.When),
		FormatVersion:   d.FormatVersion,
		SizeBytes:       info.Size(),
		Location:        a.backupLocation(d),
		IsCurrentFormat: d.FormatVersion == backup.FormatVersion,
		CanRestore:      backup.CanUpgradeFormat(d.FormatVersion),
	}, nil
}

// backupLocation is where a local dump also lives: off-site only when the uploader
// holds it in its set for the current key generation.
func (a *api) backupLocation(d backup.DumpInfo) string {
	if a.offsiteRunner != nil && (d.Kind == backup.KindScheduled || d.Kind == backup.KindManual) && a.offsiteSetUp() && a.offsiteRunner.Held(d.Name) {
		return locationServerAndOffsite
	}
	return locationServer
}

// BackupPresser is what POST /api/backups needs of the scheduler (backup.Presses).
type BackupPresser interface {
	// Press asks the scheduler's goroutine for a tick and waits for how it ended. onArm
	// runs only if this press armed a new tick rather than joining one that has not yet
	// started, and is told that tick's id.
	Press(ctx context.Context, onArm func(id int)) (backup.PressOutcome, error)
}

// createBackup is POST /api/backups, "Cadangkan sekarang" (ADR-056). It takes no body
// and no password. It writes no dump itself: it asks the scheduler's goroutine for a
// tick and waits for how that tick ended (the one-writer rule, ADR-053). Presses that
// arrive before that tick has started share it and its answer; one that arrives once
// it has started gets a tick of its own, since the first may have checked for changes
// before the newest entry.
//
//   - 201 with the new dump's entry: the fund changed since the newest scheduled or
//     manual dump, and a manual dump was written.
//   - 200 with the newest dump's entry: nothing changed, nothing was written.
//   - 500 backup_write_failed: the dump could not be written. Logged as a tick
//     failure is, and never the off-site failure line's business.
//
// The answer is the same with or without off-site storage; with it set, the press also
// marks itself pending on the uploader, and the card reads the outcome from
// GET /api/offsite/status. If the client goes away, the tick and the upload after it
// still finish.
func (a *api) createBackup(w http.ResponseWriter, r *http.Request) {
	if a.presses == nil {
		a.log(r).Error("a backup was asked for but no scheduler is wired")
		writeAPIError(w, http.StatusInternalServerError, "backup_write_failed", "The backup could not be written.")
		return
	}
	var onArm func(id int)
	if a.offsiteRunner != nil && a.offsiteSetUp() {
		onArm = a.offsiteRunner.PressRequested
	}
	out, err := a.presses.Press(r.Context(), onArm)
	switch {
	case r.Context().Err() != nil:
		// Nobody is left to answer. The tick finishes on its own.
		return
	case err != nil:
		// The tick's own error was logged where it happened (the scheduler), without
		// the request's ID; this line ties the failure to the press.
		a.log(r).Error("backup press failed", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "backup_write_failed", "The backup could not be written.")
		return
	}
	item, err := a.backupItem(out.Dump)
	if err == nil && out.Dump.Name == "" {
		err = errors.New("the tick answered with no dump")
	}
	if err != nil {
		a.log(r).Error("statting the backup a press answered with", "name", out.Dump.Name, "error", err)
		writeAPIError(w, http.StatusInternalServerError, "backup_write_failed", "The backup could not be written.")
		return
	}
	status := http.StatusOK
	if out.Wrote {
		status = http.StatusCreated
	}
	writeJSON(w, status, item)
}

// downloadStoredBackup is POST /api/backups/{name}: after the current password (the
// body's current_password, the same re-ask and budget as an off-site change), streams one written dump
// back byte for byte, from the file to the response through one small buffer
// (#533), never read whole. name must be a filename backup.ListDumps returned,
// never trusted as a bare path segment however chi routed it;
// resolveStoredBackupPath validates it, and the open error below
// (fs.ErrNotExist) turns a valid but unknown or since-pruned name into a 404
// instead of a 500.
func (a *api) downloadStoredBackup(w http.ResponseWriter, r *http.Request) {
	var req currentPasswordRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if !a.confirmCurrentPassword(w, r, "backup_download_refused", req.CurrentPassword) {
		return
	}
	name := chi.URLParam(r, "name")
	full, ok := a.resolveStoredBackupPath(name)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "invalid_argument", "That is not a valid backup name.")
		return
	}

	//nolint:gosec // full is a.backupDir joined with name, and name has just
	// been proven to match dumpNamePattern in full (ValidDumpName) - the
	// same trust boundary internal/backup/export.go's own addReceiptToZip
	// already relies on for a server-generated filename.
	f, err := os.Open(full)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			writeAPIError(w, http.StatusNotFound, "not_found", "The requested resource was not found.")
			return
		}
		a.log(r).Error("opening stored backup", "name", name, "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "Something went wrong.")
		return
	}
	defer func() { _ = f.Close() }()

	a.securityEvent(r, slog.LevelInfo, "backup_downloaded", "kind", "stored", "name", name)
	a.serveZip(w, r, f, name)
}

// downloadBackup is POST /api/backup: after the current password (as
// downloadStoredBackup), it answers with a fresh zip, Content-Disposition set so the
// browser saves it under backup.ZipFilename's dated name rather than opening
// it. Session-gated like every route in this group (api.go's second
// r.Group); Pengaturan's Cadangan card tells the treasurer the file carries
// the login, so this route has nothing to warn about.
//
// Unscoped by fund on purpose: ADR-012's restore scope is the whole instance,
// so the download is too; backup.Export walks every fund ListFunds returns,
// not the one resolveFund would answer with.
//
// The zip is streamed into a temp file in backupDir, then from the file to the
// response (#533): memory holds one buffer, never the archive. Building it
// first is what keeps a failure an honest 500 - a zip streamed straight to the
// response would already have answered 200 when a receipt read failed - and it
// lets the response carry its length. The cost is disk: one more backup's size
// in backupDir for as long as the download runs (SELF-HOSTING.md).
func (a *api) downloadBackup(w http.ResponseWriter, r *http.Request) {
	var req currentPasswordRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if !a.confirmCurrentPassword(w, r, "backup_download_refused", req.CurrentPassword) {
		return
	}
	// The name's date is the fund's day (ADR-041); the download is instance-wide,
	// so the zone is the first fund's, or tz.Default with none.
	zone, err := backup.InstanceZone(r.Context(), a.queries)
	if err != nil {
		a.log(r).Error("reading the fund's time zone", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "Something went wrong.")
		return
	}
	loc, err := tz.Load(zone)
	if err != nil {
		a.log(r).Error("fund has an unusable time zone", "time_zone", zone, "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "Something went wrong.")
		return
	}

	tmp, err := backup.CreateDownloadTemp(a.backupDir)
	if err != nil {
		a.log(r).Error("creating the download's temp file", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "Something went wrong.")
		return
	}
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
	}()

	missing, err := backup.Export(r.Context(), a.sqlDB, a.uploadsDir, tmp)
	if err != nil {
		a.log(r).Error("building backup zip", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "Something went wrong.")
		return
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		a.log(r).Error("rewinding the download's temp file", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "Something went wrong.")
		return
	}

	if len(missing) > 0 {
		// Skipped, not failed (backup.Export): the operator learns a photo is gone
		// from the uploads volume; the treasurer still gets her backup.
		a.log(r).Warn("backup: receipt images missing from uploads dir", "count", len(missing), "paths", missing)
	}

	a.securityEvent(r, slog.LevelInfo, "backup_downloaded", "kind", "fresh")
	a.serveZip(w, r, tmp, backup.ZipFilename(a.now().In(loc)))
}

// serveZip writes a finished zip file to the response as an attachment named
// name, with its length, copying from f rather than reading it whole.
func (a *api) serveZip(w http.ResponseWriter, r *http.Request, f *os.File, name string) {
	info, err := f.Stat()
	if err != nil {
		a.log(r).Error("reading the backup's size", "name", name, "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "Something went wrong.")
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(w, f); err != nil {
		// The status is already sent; a cut-off copy is the client's to notice,
		// and usually the client is why it was cut off.
		a.log(r).Info("backup download ended early", "name", name, "error", err)
	}
}
