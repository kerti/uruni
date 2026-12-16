package http

import (
	"net/http"
	"time"

	"github.com/kerti/uruni/internal/backup"
	"github.com/kerti/uruni/internal/offsite"
)

// The off-site uploader's two routes (ADR-053, "Cadangkan sekarang" and "Status is
// a line and two /healthz fields"): GET /api/offsite/status, which the Cadangan
// card polls, and POST /api/offsite/backup-now, which asks for a run and returns at
// once. Neither carries a secret, a destination or a provider's words.

// OffsiteRunner is what the routes need of the uploader (backup.Uploader).
type OffsiteRunner interface {
	// RequestBackupNow asks the scheduler's goroutine for a tick and the uploader
	// for the run after it.
	RequestBackupNow() backup.RequestOutcome
	// Status is the uploader's state, in memory.
	Status() backup.OffsiteStatus
	// SettingsChanged is told what is now stored after a save or a removal (the
	// zero Settings after a removal): the status of another destination is dropped
	// at once and a run is signalled.
	SettingsChanged(offsite.Settings)
}

// The answers POST /api/offsite/backup-now gives, all 200: the card reads the state.
const (
	backupNowRequested      = "requested"       // the run was asked for; poll the status
	backupNowAlreadyPending = "already_pending" // an earlier press has not finished
	backupNowNotSetUp       = "not_set_up"      // nothing to send to
)

// offsiteBackupNowResponse is POST /api/offsite/backup-now's body.
type offsiteBackupNowResponse struct {
	State string `json:"state"`
}

// offsiteButtonResult is how the last "Cadangkan sekarang" run ended: result is
// nothing_new, uploaded_existing, uploaded_fresh or failed, category (the
// offsite.Category text) only with failed.
type offsiteButtonResult struct {
	Result   string    `json:"result"`
	Category string    `json:"category,omitempty"`
	At       time.Time `json:"at"`
}

// offsiteFailure is the failure streak the status line names.
type offsiteFailure struct {
	Category string    `json:"category"`
	Since    time.Time `json:"since"`
	At       time.Time `json:"at"`
}

// offsiteStatusResponse is GET /api/offsite/status's body. With off-site backups
// not set up it is the blank state (nothing running, every pointer null), whatever
// the uploader remembers of an earlier setup.
type offsiteStatusResponse struct {
	Running       bool                 `json:"running"`
	Pending       bool                 `json:"pending"`
	Button        *offsiteButtonResult `json:"button"`
	LastOffsiteAt *time.Time           `json:"last_offsite_at"`
	Failure       *offsiteFailure      `json:"failure"`
}

// offsiteSettingsChanged tells the uploader the settings file was written. It runs
// inside the save's lock, after the file is in place, so the status never outlives
// the destination it was about.
func (a *api) offsiteSettingsChanged(s offsite.Settings) {
	if a.offsiteRunner != nil {
		a.offsiteRunner.SettingsChanged(s)
	}
}

// offsiteSetUp reports whether saved, usable settings exist.
func (a *api) offsiteSetUp() bool {
	s, state, _ := a.loadOffsite()
	return state == offsiteFileOK && !s.IsEmpty()
}

// getOffsiteStatus is GET /api/offsite/status.
func (a *api) getOffsiteStatus(w http.ResponseWriter, _ *http.Request) {
	if a.offsiteRunner == nil || !a.offsiteSetUp() {
		writeJSON(w, http.StatusOK, offsiteStatusResponse{})
		return
	}
	st := a.offsiteRunner.Status()
	out := offsiteStatusResponse{Running: st.Running, Pending: st.Pending}
	if st.Button != nil {
		out.Button = &offsiteButtonResult{Result: st.Button.Kind, Category: st.Button.Category, At: st.Button.At}
	}
	if !st.LastOffsiteAt.IsZero() {
		at := st.LastOffsiteAt
		out.LastOffsiteAt = &at
	}
	if st.Failure != nil {
		out.Failure = &offsiteFailure{Category: st.Failure.Category, Since: st.Failure.Since, At: st.Failure.At}
	}
	writeJSON(w, http.StatusOK, out)
}

// offsiteBackupNow is POST /api/offsite/backup-now. It writes no dump and makes no
// request to the bucket: it sends on the scheduler's RunNow channel and answers.
// The demo refuses it (refuseOffsiteInDemo).
func (a *api) offsiteBackupNow(w http.ResponseWriter, _ *http.Request) {
	if a.offsiteRunner == nil || !a.offsiteSetUp() {
		writeJSON(w, http.StatusOK, offsiteBackupNowResponse{State: backupNowNotSetUp})
		return
	}
	state := backupNowRequested
	if a.offsiteRunner.RequestBackupNow() == backup.RunAlreadyPending {
		state = backupNowAlreadyPending
	}
	writeJSON(w, http.StatusOK, offsiteBackupNowResponse{State: state})
}
