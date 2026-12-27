package http

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/kerti/uruni/internal/backupmail"
)

// "Send a backup now" (ADR-058 section 4, #1014): POST /api/user/mail/send-now,
// for the caller only. It answers once the relay has.

// sendNowRefusedEvent is the security event a refused password check here logs.
const sendNowRefusedEvent = "send_now_refused"

// BackupMailer is the sender as this route uses it (backupmail.Sender).
type BackupMailer interface {
	SendNow(ctx context.Context, userID int64) (attached bool, err error)
}

// sendNowRequest is the route's body.
type sendNowRequest struct {
	CurrentPassword string `json:"current_password"`
}

// sendNowResponse is GET /api/user/mail's shape, as it stands after the send, plus
// whether the file went with the mail (false: too big, and the mail says so).
type sendNowResponse struct {
	mailSettingsResponse
	Attached bool `json:"attached"`
}

// sendMailNow refuses in this order, each reachable only when the one before
// passed: the shape of the body, mail_not_enabled, the current password (the
// downloads' throttle), then the sender's own: another mail still sending, no passphrase, no backup, too soon.
// A send that fails is 502 send_now_failed with its code in `category`.
func (a *api) sendMailNow(w http.ResponseWriter, r *http.Request) {
	var req sendNowRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if a.refuseMailOff(w) {
		return
	}
	if !a.confirmCurrentPassword(w, r, sendNowRefusedEvent, req.CurrentPassword) {
		return
	}
	if a.backupMail == nil {
		writeError(w, a.log(r), errors.New("no backup mail sender is configured"))
		return
	}

	userID := a.sessionManager.GetInt64(r.Context(), sessionKeyUserID)
	attached, err := a.backupMail.SendNow(r.Context(), userID)
	var soon *backupmail.TooSoonError
	var failed *backupmail.FailedError
	switch {
	case err == nil:
	case errors.Is(err, backupmail.ErrInProgress):
		writeAPIError(w, http.StatusConflict, "send_now_in_progress", "Another backup is still being mailed. Try again when it has finished.")
		return
	case errors.Is(err, backupmail.ErrNoPassphrase):
		writeAPIError(w, http.StatusConflict, "send_now_needs_passphrase", "Sending a backup needs a backup passphrase. Set one first.")
		return
	case errors.Is(err, backupmail.ErrSettingsUnreadable):
		a.refuseOffsiteUnreadable(w, r, "no backup was mailed", err)
		return
	case errors.Is(err, backupmail.ErrNoBackup):
		writeAPIError(w, http.StatusConflict, "send_now_no_backup", "There is no backup to send yet.")
		return
	case errors.As(err, &soon):
		// Whole seconds, rounded up: a retry at the named second is accepted.
		w.Header().Set("Retry-After", strconv.FormatInt(int64((soon.Wait+time.Second-1)/time.Second), 10))
		writeAPIError(w, http.StatusTooManyRequests, "send_now_too_soon", "A backup was mailed recently. Try again later.")
		return
	case errors.As(err, &failed):
		writeAPICategoryError(w, http.StatusBadGateway, "send_now_failed", failed.Code, "The backup could not be sent.")
		return
	default:
		writeError(w, a.log(r), err)
		return
	}

	row, found, err := a.readMail(r, userID)
	if err != nil {
		writeError(w, a.log(r), err)
		return
	}
	writeJSON(w, http.StatusOK, sendNowResponse{mailSettingsResponse: mailView(row, found), Attached: attached})
}
