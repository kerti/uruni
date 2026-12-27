package http

// Undo the last restore (ADR-057 section 7): POST /api/restore/undo restores the
// pre_restore dump the last restore wrote, after the same password check a download
// or an off-site change asks. The offer itself is internal/backup's undo record
// (a file in the backup directory); this route only asks whether it still holds and
// then takes the stored-restore path: the dump is staged, parsed and restored as any
// stored dump is, so the restore it makes writes a fresh pre_restore dump and a fresh
// offer, and undoing an undo is one more restore with no case of its own.

import (
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"

	"github.com/kerti/uruni/internal/backup"
)

// currentPasswordRequest is the body of every route that re-asks the password and
// takes nothing else: the two downloads.
type currentPasswordRequest struct {
	CurrentPassword string `json:"current_password"`
}

// undoRestoreRequest is POST /api/restore/undo's body. name is the offer's, as
// GET /api/backups gave it.
type undoRestoreRequest struct {
	Name            string `json:"name"`
	CurrentPassword string `json:"current_password"`
}

// undoRestore is POST /api/restore/undo. Order: the body, the password (one budget
// with every other re-ask, confirmCurrentPassword), the session, then the offer. Asking the
// password first means a caller without it learns nothing about whether an offer exists.
//
// The request names the dump it goes back to (#1025). An undo leaves an offer of its
// own, so a stale screen or a repeated press would otherwise undo the undo while
// saying the opposite. A name that is not the current offer's, or none, is refused as
// no offer is, and nothing changes.
func (a *api) undoRestore(w http.ResponseWriter, r *http.Request) {
	var req undoRestoreRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if !a.confirmCurrentPassword(w, r, "restore_undo_refused", req.CurrentPassword) {
		return
	}

	r, gone, done := outliveClient(r)
	defer done()

	// Before the offer: another device's restore ends both, and that the person has been
	// signed out is the reason that explains the other (ADR-063).
	if err := backup.RequireSession(r.Context(), a.queries, a.sessionManager.Token(r.Context())); err != nil {
		writeRestoreCommitError(w, a.log(r), err)
		return
	}

	offer, ok, err := backup.CurrentUndo(r.Context(), a.sqlDB, a.uploadsDir, a.backupDir)
	if err != nil {
		a.log(r).Error("reading the undo offer", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "Something went wrong.")
		return
	}
	if !ok || req.Name != offer.Name {
		writeAPIError(w, http.StatusGone, "restore_undo_unavailable",
			"There is no restore to undo: the data has changed since the last restore.")
		return
	}

	full, valid := a.resolveStoredBackupPath(offer.Name)
	if !valid {
		a.log(r).Error("the undo offer names an invalid dump", "name", offer.Name)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "Something went wrong.")
		return
	}
	parsed, err := a.stageStoredDump(full)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			writeAPIError(w, http.StatusGone, "restore_undo_unavailable",
				"There is no restore to undo: the data has changed since the last restore.")
			return
		}
		writeRestoreParseError(w, a.log(r), err)
		return
	}
	a.securityEvent(r, slog.LevelInfo, "restore_undo_requested")
	a.finishRestore(w, r, gone, parsed, restoreNote{undo: &offer})
}

// stageStoredDump copies the dump at full into a fresh staging file and parses it,
// as inspectStoredBackup does, so the restore reads a copy that a prune of the
// original cannot take away. On success the caller owns parsed.StagingPath; on an
// error nothing is left behind.
func (a *api) stageStoredDump(full string) (backup.ParsedUpload, error) {
	//nolint:gosec // full comes from resolveStoredBackupPath
	src, err := os.Open(full)
	if err != nil {
		return backup.ParsedUpload{}, err
	}
	defer func() { _ = src.Close() }()

	tmp, err := backup.CreateRestoreStagingTemp(a.backupDir)
	if err != nil {
		return backup.ParsedUpload{}, err
	}
	path := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(path)
		}
	}()
	if _, err := io.Copy(tmp, src); err != nil {
		_ = tmp.Close()
		return backup.ParsedUpload{}, err
	}
	if err := tmp.Close(); err != nil {
		return backup.ParsedUpload{}, err
	}
	parsed, err := backup.ParseUpload(filepath.Clean(path))
	if err != nil {
		return backup.ParsedUpload{}, err
	}
	ok = true
	return parsed, nil
}
