package http

import (
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/kerti/uruni/internal/store"
)

// The signed-in user's own mail settings (ADR-058, #1012; rulings L1 to L5):
// GET and PUT /api/user/mail. Only the caller's: the user comes from the session,
// never from the path or the body. The settings and their marks are in a table of
// their own (user_mail_settings), outside the backup and the change hash, and no
// write here touches "user".
//
// Both routes answer 409 mail_not_enabled while this instance sends no mail (the
// demo included), the same fact GET /api/user's mail_enabled tells the client.

// The three words backups_by_mail takes, and the default of a user with no row.
const (
	mailOff    = "off"
	mailDaily  = "daily"
	mailWeekly = "weekly"
)

// mailRefusedEvent is the security event a refused password check on PUT logs.
const mailRefusedEvent = "backups_by_mail_change_refused"

// mailSettingsResponse is the body of both routes. last_mailed_at is absent until a
// backup was mailed; last_failure is absent after a success, and holds the code and
// the instant of the last failed send. The mark of WHICH backup was mailed (its
// hash12) is the sender's to read and never goes on the wire. Instants are whole
// seconds UTC (ADR-057), like every backup route's.
type mailSettingsResponse struct {
	BackupAlerts  bool                 `json:"backup_alerts"`
	BackupsByMail string               `json:"backups_by_mail"`
	LastMailedAt  *string              `json:"last_mailed_at,omitempty"`
	LastFailure   *mailFailureResponse `json:"last_failure,omitempty"`
}

type mailFailureResponse struct {
	Code string `json:"code"`
	At   string `json:"at"`
}

// putMailRequest is PUT /api/user/mail's body. Both settings are required, so a
// body that names one cannot silently reset the other. current_password is read
// only when backups by mail goes from off to daily or weekly (L2).
type putMailRequest struct {
	BackupAlerts    *bool   `json:"backup_alerts"`
	BackupsByMail   *string `json:"backups_by_mail"`
	CurrentPassword string  `json:"current_password"`
}

// mailView is a row on the wire, or the defaults for a user with none.
func mailView(row store.UserMailSetting, found bool) mailSettingsResponse {
	if !found {
		return mailSettingsResponse{BackupAlerts: true, BackupsByMail: mailOff}
	}
	out := mailSettingsResponse{BackupAlerts: row.BackupAlerts != 0, BackupsByMail: row.BackupsByMail}
	if row.LastMailedAt != nil {
		at := wireTime(time.Unix(*row.LastMailedAt, 0))
		out.LastMailedAt = &at
	}
	if row.LastFailureCode != nil && row.LastFailureAt != nil {
		out.LastFailure = &mailFailureResponse{Code: *row.LastFailureCode, At: wireTime(time.Unix(*row.LastFailureAt, 0))}
	}
	return out
}

// readMail is the caller's row, found=false when there is none.
func (a *api) readMail(r *http.Request, userID int64) (row store.UserMailSetting, found bool, err error) {
	row, err = a.queries.GetUserMailSettings(r.Context(), userID)
	if errors.Is(err, sql.ErrNoRows) {
		return store.UserMailSetting{}, false, nil
	}
	return row, err == nil, err
}

// refuseMailOff answers 409 mail_not_enabled and reports true while this instance
// sends no mail. It is a fact about the instance, so it comes before anything that
// would spend an attempt at the password.
func (a *api) refuseMailOff(w http.ResponseWriter) bool {
	if a.mailEnabled {
		return false
	}
	writeAPIError(w, http.StatusConflict, "mail_not_enabled", "This server is not set up to send mail.")
	return true
}

// getMail is GET /api/user/mail: the caller's settings and marks, the defaults for
// a user with no row. Reading writes nothing.
func (a *api) getMail(w http.ResponseWriter, r *http.Request) {
	if a.refuseMailOff(w) {
		return
	}
	row, found, err := a.readMail(r, a.sessionManager.GetInt64(r.Context(), sessionKeyUserID))
	if err != nil {
		writeError(w, a.log(r), err)
		return
	}
	writeJSON(w, http.StatusOK, mailView(row, found))
}

// putMail is PUT /api/user/mail: sets the two settings and answers with the GET's
// shape. In this order, each reachable only when the one before passed, and a
// refusal writes nothing:
//
//  1. the shape of the body (400 invalid_argument, naming the field);
//  2. mail_not_enabled (409);
//  3. when backups by mail goes from off to daily or weekly (L2) and only then: the
//     current password (403 / 429, the downloads' throttle), then the passphrase
//     (409 backups_by_mail_needs_passphrase, L3);
//  4. the write.
//
// A turn-on holds the off-site lock from the passphrase check to the write, the lock
// Clear holds from its check of who uses the passphrase to its write, so a turn-on
// and a Clear cannot both pass their checks and leave backups by mail on with no
// passphrase (M17). Anything that is not a turn-on needs neither the lock nor the
// passphrase: turning it off, switching between daily and weekly and the alerts
// switch send nothing new.
func (a *api) putMail(w http.ResponseWriter, r *http.Request) {
	var req putMailRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.BackupAlerts == nil {
		writeAPIFieldError(w, http.StatusBadRequest, "invalid_argument", "backup_alerts", "The request contains an invalid argument.")
		return
	}
	if req.BackupsByMail == nil || !validMailMode(*req.BackupsByMail) {
		writeAPIFieldError(w, http.StatusBadRequest, "invalid_argument", "backups_by_mail", "The request contains an invalid argument.")
		return
	}
	if a.refuseMailOff(w) {
		return
	}
	userID := a.sessionManager.GetInt64(r.Context(), sessionKeyUserID)
	mode := *req.BackupsByMail

	if mode != mailOff {
		// Every request that leaves backups by mail on takes the lock, a daily to
		// weekly switch included: it is one cheap file read, and it keeps the
		// decision below made under the same lock as the write.
		if !a.lockOffsite(w, r) {
			return
		}
		defer a.offsiteMu.Unlock()
	}

	cur, found, err := a.readMail(r, userID)
	if err != nil {
		writeError(w, a.log(r), err)
		return
	}
	curMode := mailOff
	if found {
		curMode = cur.BackupsByMail
	}
	turnsOn := curMode == mailOff && mode != mailOff
	if turnsOn {
		if !a.confirmCurrentPassword(w, r, mailRefusedEvent, req.CurrentPassword) {
			return
		}
		s, state, loadErr := a.loadOffsite()
		if state == offsiteFileUnreadable {
			a.log(r).Error("the off-site settings file cannot be read, so backups by mail were not turned on", "error", loadErr)
			writeAPIError(w, http.StatusInternalServerError, "internal_error", "Something went wrong.")
			return
		}
		// An invalid file reads as no passphrase, as GET /api/backups/passphrase does.
		if s.Passphrase == "" {
			writeAPIError(w, http.StatusConflict, "backups_by_mail_needs_passphrase",
				"Backups by mail need a backup passphrase. Set one first.")
			return
		}
	}

	alerts := int64(0)
	if *req.BackupAlerts {
		alerts = 1
	}
	row, err := a.queries.UpsertUserMailSettings(r.Context(), store.UpsertUserMailSettingsParams{
		UserID: userID, BackupAlerts: alerts, BackupsByMail: mode,
	})
	if err != nil {
		writeError(w, a.log(r), err)
		return
	}
	if turnsOn {
		a.securityEvent(r, slog.LevelInfo, "backups_by_mail_turned_on", "mode", mode)
	}
	writeJSON(w, http.StatusOK, mailView(row, true))
}

func validMailMode(s string) bool {
	return s == mailOff || s == mailDaily || s == mailWeekly
}
