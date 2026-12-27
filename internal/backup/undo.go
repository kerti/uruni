// undo.go keeps the one offer ADR-057 section 7 describes: after a restore,
// "Kembalikan data sebelumnya" restores the pre_restore dump that restore wrote
// (or reused). The offer is a small JSON file in the backup directory, not a
// database row and not part of any backup or change hash, so it survives a
// new sign-in and a process restart, and a restore of any backup can never carry
// or erase it.
//
// It holds only while the fund's records still hash to what the restore loaded
// (recordsHash), so Undo never throws away work done after the restore. The login is
// not one of them: no restore touches it, so changing it does not end the offer
// (ADR-060). A read that finds
// it no longer holds, or finds its dump gone, treats the offer as absent and deletes
// the file. Nothing here edits or deletes a posted row: undoing is one more restore.

package backup

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// UndoFileName is the record's name in the backup directory. It does not match
// dumpNamePattern, so ListDumps, retention and the off-site uploader never see it,
// and it does not start with tempPrefix, so the boot sweep leaves it alone.
const UndoFileName = "undo-restore.json"

// undoTimeLayout is restored_at on disk: UTC, whole seconds, a literal Z (the
// wire's own form for backup times, ADR-057 section 6).
const undoTimeLayout = "2006-01-02T15:04:05Z"

// undoRecord is the file's shape.
type undoRecord struct {
	// PreRestore is the dump's name (a KindPreRestore name in the backup directory).
	PreRestore string `json:"pre_restore"`
	// LoadedHash is recordsHash of the live fund right after the restore committed:
	// the offer holds only while the fund still hashes to this.
	LoadedHash string `json:"loaded_hash"`
	// RestoredAt is the restore's instant, UTC, whole seconds.
	RestoredAt string `json:"restored_at"`
}

// UndoOffer is a record that still holds: the dump to restore and when the restore
// it undoes happened.
type UndoOffer struct {
	Name       string
	RestoredAt time.Time
	// loadedHash is what the fund must still hash to when the undo runs.
	loadedHash string
}

// ErrUndoGone is Restore's refusal of an undo whose offer stopped holding: the fund
// changed after CurrentUndo read it. Nothing was changed.
var ErrUndoGone = errors.New("backup: the data changed since the restore, so it can no longer be undone")

// readUndoRecord reads the file as it stands. A missing, unreadable-as-JSON or
// incomplete file is no record (ok false) and is not an error: the next restore
// overwrites it and the next valid read removes it.
func readUndoRecord(backupDir string) (rec undoRecord, ok bool, err error) {
	//nolint:gosec // UndoFileName is a constant inside the operator's own backup directory
	raw, err := os.ReadFile(filepath.Join(backupDir, UndoFileName))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return undoRecord{}, false, nil
		}
		return undoRecord{}, false, fmt.Errorf("backup: reading the undo record: %w", err)
	}
	if err := json.Unmarshal(raw, &rec); err != nil || rec.PreRestore == "" || rec.LoadedHash == "" || rec.RestoredAt == "" {
		return undoRecord{}, false, nil
	}
	return rec, true, nil
}

// protectedDump is the dump name retention must keep, or "" when there is no
// record. Retention has no database to ask whether the record still holds, so a
// record that is on disk protects its dump; CurrentUndo removes one that no longer holds.
// unreadable is true when a record may be there and could not be read: which dump it
// names is unknown then, so retention keeps them all.
func protectedDump(backupDir string) (name string, unreadable bool) {
	rec, ok, err := readUndoRecord(backupDir)
	if err != nil {
		return "", true
	}
	if !ok {
		return "", false
	}
	return rec.PreRestore, false
}

// removeUndoRecord deletes the file; one that is already gone is fine.
func removeUndoRecord(backupDir string) error {
	if err := os.Remove(filepath.Join(backupDir, UndoFileName)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("backup: removing the undo record: %w", err)
	}
	return nil
}

// recordsHash is the change hash of everything a restore writes: the plan's, with the
// logins left out. It is not the hash a dump's name carries, which covers the login
// because the dump holds it.
func (p dumpPlan) recordsHash() (string, error) {
	doc := p.doc
	doc.Users = []User{}
	docBytes, err := marshalDocument(doc)
	if err != nil {
		return "", err
	}
	return changeHash(docBytes, p.missing), nil
}

// recordUndo writes the offer for a restore that has just committed: the hash is
// read from the live fund as it now stands. temp + rename, so a crash leaves the old file or the new one.
func recordUndo(ctx context.Context, read documentReader, uploadsDir, backupDir, preRestore string, now time.Time) error {
	plan, err := planDump(ctx, read, uploadsDir)
	if err != nil {
		return err
	}
	loaded, err := plan.recordsHash()
	if err != nil {
		return err
	}
	rec := undoRecord{PreRestore: preRestore, LoadedHash: loaded, RestoredAt: now.UTC().Truncate(time.Second).Format(undoTimeLayout)}
	body, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("backup: encoding the undo record: %w", err)
	}
	if err := WriteFileAtomic(backupDir, tempPrefix+"*", UndoFileName, func(w io.Writer) error {
		_, err := w.Write(body)
		return err
	}); err != nil {
		return fmt.Errorf("backup: writing the undo record: %w", err)
	}
	return nil
}

// CurrentUndo is the offer as it stands: ok true only when a record exists, the
// fund's records still hash to what the restore loaded, and the
// pre_restore dump is still on disk. Otherwise there is no offer, and a record that
// can no longer hold is deleted. It reads the whole fund once, so callers ask it
// only when something needs the answer.
func CurrentUndo(ctx context.Context, sqlDB *sql.DB, uploadsDir, backupDir string) (UndoOffer, bool, error) {
	return currentUndoWith(ctx, readDocumentFrom(sqlDB), uploadsDir, backupDir)
}

func currentUndoWith(ctx context.Context, read documentReader, uploadsDir, backupDir string) (UndoOffer, bool, error) {
	rec, ok, err := readUndoRecord(backupDir)
	if err != nil {
		return UndoOffer{}, false, err
	}
	if !ok {
		// Absent, or a file that is not a record: either way there is nothing to keep.
		if _, statErr := os.Stat(filepath.Join(backupDir, UndoFileName)); statErr == nil {
			return UndoOffer{}, false, removeUndoRecord(backupDir)
		}
		return UndoOffer{}, false, nil
	}
	when, parseErr := time.Parse(undoTimeLayout, rec.RestoredAt)
	if parseErr != nil || !ValidDumpName(rec.PreRestore) {
		return UndoOffer{}, false, removeUndoRecord(backupDir)
	}
	if d, valid := parseDumpName(rec.PreRestore); !valid || d.Kind != KindPreRestore {
		return UndoOffer{}, false, removeUndoRecord(backupDir)
	}
	if _, err := os.Stat(filepath.Join(backupDir, rec.PreRestore)); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return UndoOffer{}, false, removeUndoRecord(backupDir)
		}
		return UndoOffer{}, false, fmt.Errorf("backup: checking the undo dump: %w", err)
	}
	plan, err := planDump(ctx, read, uploadsDir)
	if err != nil {
		return UndoOffer{}, false, err
	}
	live, err := plan.recordsHash()
	if err != nil {
		return UndoOffer{}, false, err
	}
	if live != rec.LoadedHash {
		return UndoOffer{}, false, removeUndoRecord(backupDir)
	}
	return UndoOffer{Name: rec.PreRestore, RestoredAt: when, loadedHash: rec.LoadedHash}, true, nil
}
