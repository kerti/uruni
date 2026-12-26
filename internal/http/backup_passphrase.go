package http

import (
	"log/slog"
	"net/http"
	"time"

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

// passphraseListTimeout bounds the listing a passphrase change makes. It is short
// because the listing is best effort: the change goes ahead without it.
const passphraseListTimeout = 10 * time.Second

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
// A different value raises the key generation (nextGeneration) and signals the
// uploader: every local dump is uploaded again under the new N. The same value
// changes nothing: no listing, no write, no bump, no event.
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
	defer a.offsiteMu.Unlock()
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
	next.KeyGeneration = a.nextGeneration(r, cur)
	// A changed passphrase clears every user's last-mailed marks, the hash and the
	// instant (ADR-058 M16), so the next pass mails the newest backup under the new
	// one; the last failure stays, as a passphrase does not change why a send failed.
	// A first set has no earlier mail to supersede, but clearing is harmless then.
	// The file and the marks cannot be one act, so the marks go FIRST: if clearing
	// them fails nothing has changed and the caller is told, and the same value sent
	// again is still a change, so a retry clears them. If the file write fails after
	// it, the marks were cleared against a passphrase that did not change: the next
	// pass mails once more under the old one, correctly encrypted, which costs one
	// mail. The other order has the worse failure, a new passphrase with the old
	// marks, so nothing is mailed until the data changes, and a retry finds the
	// passphrase already set and clears nothing. The off-site lock is held throughout.
	if err := a.queries.ClearAllMailedMarks(r.Context()); err != nil {
		writeError(w, a.log(r), err)
		return
	}
	if err := a.writeOffsite(r, next); err != nil {
		writeError(w, a.log(r), err)
		return
	}
	a.securityEvent(r, slog.LevelInfo, "backup_passphrase_changed")
	a.offsiteSettingsChanged(next)
	writeJSON(w, http.StatusOK, passphraseView(next))
}

// nextGeneration is N for a new passphrase (ADR-058 M15): the stored N plus one, or
// one past the highest found in the bucket when that is larger, so the catch-up
// never takes files under another passphrase for uploaded.
//
// The listing is best effort (#1018, ruling K2). With no destination there is none;
// when it fails, runs out of time or finds an N past maxKeyGeneration, the answer is
// the stored N plus one: an outage or a hostile bucket must never stop the treasurer
// from replacing a leaked passphrase.
func (a *api) nextGeneration(r *http.Request, cur offsite.Settings) int {
	next := cur.KeyGeneration + 1
	if !cur.HasDestination() {
		return next
	}
	highest, err := a.highestGeneration(r.Context(), cur, passphraseListTimeout)
	if err != nil {
		// A client that went away is not the bucket's failure; the caller's next
		// database call stops the request.
		if r.Context().Err() == nil {
			a.log(r).Warn("the bucket could not be listed for a passphrase change, so the key generation goes up by one",
				"category", offsiteCategory(err), "error", err)
		}
		return next
	}
	if highest+1 > maxKeyGeneration {
		a.log(r).Warn("the bucket's key generation is too high, so a passphrase change ignores it", "highest", highest)
		return next
	}
	return max(next, highest+1)
}

// clearBackupPassphrase is POST /api/backups/passphrase/clear: removes the
// passphrase and keeps its key generation, so setting one again goes on from N.
// It answers 204, and 204 again when none is set, so a repeat is harmless.
//
// It is refused with 409 while something still uses the passphrase, so clearing
// it and removing the destination are never one action (ADR-058 M17): first
// `backup_passphrase_used_by_offsite` while a destination is set, then
// `backup_passphrase_used_by_mail` while any user has backups by mail on and the
// instance sends mail (L6). The password is asked first, so a refusal tells a caller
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
	defer a.offsiteMu.Unlock()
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
	// The second refusal (M17): backups by mail cannot work without a passphrase. The
	// count and the write are under the off-site lock, which a turn-on of backups by
	// mail also holds from its check of the passphrase to its write. It counts only
	// while this instance sends mail (L6 on #1012): with SMTP off the mail settings
	// answer mail_not_enabled and cannot be turned off, so a choice left from before
	// must not hold the passphrase. When mail returns, the send pass (#1014) refuses
	// a user still on with no passphrase and records it as their last failure.
	if a.mailEnabled {
		n, err := a.queries.CountUsersWithBackupsByMail(r.Context())
		if err != nil {
			writeError(w, a.log(r), err)
			return
		}
		if n > 0 {
			writeAPIError(w, http.StatusConflict, "backup_passphrase_used_by_mail",
				"The passphrase is still used by backups by mail. Turn them off first.")
			return
		}
	}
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
