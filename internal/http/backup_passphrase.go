package http

import (
	"log/slog"
	"net/http"

	"github.com/kerti/uruni/internal/offsite"
)

// The backup passphrase as a setting of its own (ADR-058, #1011): GET, PUT and
// POST .../clear on /api/backups/passphrase. It locks every backup that leaves the
// server, the bucket's copies today and the mailed ones from #1014, so it is no
// longer a field of the off-site form. It lives in the same flat settings file as
// the destination (offsite.Settings), read and written under the same lock, and it
// outlives removing the destination.
//
// Nothing here ever returns or logs the passphrase: the body of a response is
// {set, key_generation} and a log line holds an event name.

// backupPassphraseRefused is the security event every refused password check on
// these routes logs.
const backupPassphraseRefused = "backup_passphrase_change_refused"

// passphraseResponse is the body of all three routes. key_generation is N, the
// `k<N>` in a locked backup's name; it is 0 while none was ever chosen.
type passphraseResponse struct {
	Set           bool `json:"set"`
	KeyGeneration int  `json:"key_generation"`
}

// setPassphraseRequest is PUT /api/backups/passphrase's body.
type setPassphraseRequest struct {
	CurrentPassword string `json:"current_password"`
	Passphrase      string `json:"passphrase"`
}

// clearPassphraseRequest is POST /api/backups/passphrase/clear's body.
type clearPassphraseRequest struct {
	CurrentPassword string `json:"current_password"`
}

func passphraseView(s offsite.Settings) passphraseResponse {
	return passphraseResponse{Set: s.Passphrase != "", KeyGeneration: s.KeyGeneration}
}

// getBackupPassphrase is GET /api/backups/passphrase. A settings file that cannot
// be used reads as no passphrase (the off-site status carries the notice, and a
// write replaces an invalid file as a save does); it is a debug line, not a
// warning per read.
func (a *api) getBackupPassphrase(w http.ResponseWriter, r *http.Request) {
	s, state, err := a.loadOffsite()
	if state != offsiteFileOK {
		a.log(r).Debug("the off-site settings file cannot be used", "error", err)
		writeJSON(w, http.StatusOK, passphraseResponse{})
		return
	}
	writeJSON(w, http.StatusOK, passphraseView(s))
}

// setBackupPassphrase is PUT /api/backups/passphrase: sets the passphrase or
// changes it.
//
// Order: the shape of the new passphrase (the rules of offsite.ValidatePassphrase,
// 400 naming `passphrase`), the current password, the lock, then the stored file.
// The comparison with the stored value comes after the password, so a caller who
// does not know it cannot learn whether a guess matched.
//
// A different value raises the key generation by one and signals the uploader, as
// a passphrase change always did: every local dump is uploaded again under the new
// N. The same value changes nothing: no write, no bump, no event. It does not list
// the bucket: the destination, when there is one, was listed when it was saved, and
// one bucket belongs to one instance (ADR-053).
func (a *api) setBackupPassphrase(w http.ResponseWriter, r *http.Request) {
	var req setPassphraseRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := offsite.ValidatePassphrase(req.Passphrase); err != nil {
		writeInvalidArgument(w, &offsite.FieldError{Field: "passphrase", Err: err})
		return
	}
	if !a.confirmCurrentPassword(w, r, backupPassphraseRefused, req.CurrentPassword) {
		return
	}

	if !a.lockOffsite(w, r) {
		return
	}
	defer a.offsiteMu.unlock()
	cur, ok := a.readOffsiteForWrite(w, r)
	if !ok {
		return
	}
	if cur.Passphrase == req.Passphrase {
		writeJSON(w, http.StatusOK, passphraseView(cur))
		return
	}

	next := cur
	next.Passphrase = req.Passphrase
	next.KeyGeneration = cur.KeyGeneration + 1
	if err := a.writeOffsite(r, next); err != nil {
		writeError(w, a.log(r), err)
		return
	}
	// #1012 clears every Member's last-mailed marks here (ADR-058 M16): a changed
	// passphrase means the next pass mails the newest backup under the new one. A
	// first set has no earlier mail to supersede, but clearing is harmless then.
	a.securityEvent(r, slog.LevelInfo, "backup_passphrase_changed")
	a.offsiteSettingsChanged(next)
	writeJSON(w, http.StatusOK, passphraseView(next))
}

// clearBackupPassphrase is POST /api/backups/passphrase/clear: removes the
// passphrase and keeps its key generation, so setting one again goes on from N.
// It answers 204, and 204 again when none is set, so a repeat is harmless.
//
// It is refused with 409 while something still uses the passphrase, so clearing
// it and removing the destination are never one action (ADR-058 M17): first
// `backup_passphrase_used_by_offsite` while a destination is set, then `backup_passphrase_used_by_mail` while any Member
// has backups by mail on. The password is asked first, so a refusal tells a caller
// who does not hold it nothing.
func (a *api) clearBackupPassphrase(w http.ResponseWriter, r *http.Request) {
	var req clearPassphraseRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if !a.confirmCurrentPassword(w, r, backupPassphraseRefused, req.CurrentPassword) {
		return
	}

	if !a.lockOffsite(w, r) {
		return
	}
	defer a.offsiteMu.unlock()
	cur, state, err := a.loadOffsite()
	if state == offsiteFileUnreadable {
		a.log(r).Error("the off-site settings file cannot be read, so the passphrase was not cleared", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "Something went wrong.")
		return
	}
	if cur.HasDestination() {
		writeAPIError(w, http.StatusConflict, "backup_passphrase_used_by_offsite",
			"The passphrase is still used by off-site backups. Remove the off-site settings first.")
		return
	}
	// #1014 adds the second refusal here, once backups by mail exist: 409
	// backup_passphrase_used_by_mail while any Member has them on. The code and its
	// copy are already in the lists (error-codes.json, copy/id.ts); the check and its
	// test come with the mail settings.
	if cur.Passphrase == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err := a.writeOffsite(r, offsite.Settings{KeyGeneration: cur.KeyGeneration}); err != nil {
		writeError(w, a.log(r), err)
		return
	}
	a.securityEvent(r, slog.LevelInfo, "backup_passphrase_cleared")
	a.offsiteSettingsChanged(offsite.Settings{})
	w.WriteHeader(http.StatusNoContent)
}
