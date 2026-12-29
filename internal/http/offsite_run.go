package http

import (
	"net/http"

	"github.com/kerti/uruni/internal/backup"
	"github.com/kerti/uruni/internal/offsite"
)

// The off-site uploader's status route (ADR-053, "Status is a line and two /healthz
// fields"): GET /api/offsite/status, which the Cadangan card polls. It carries no
// secret, no destination and no provider's words, and it is never refused, the demo
// included (ADR-056). The button itself is POST /api/backups (backup.go).

// OffsiteRunner is what the routes need of the uploader (backup.Uploader).
type OffsiteRunner interface {
	// PressRequested marks a "Cadangkan sekarang" press that armed a new tick (id) as
	// pending and clears the last button result (ADR-056).
	PressRequested(id int)
	// Status is the uploader's state, in memory.
	Status() backup.OffsiteStatus
	// SettingsChanged is told what is now stored after a save or a removal (the
	// zero Settings after a removal): the status of another destination is dropped
	// at once and a run is signalled.
	SettingsChanged(offsite.Settings)
	// Held reports whether the bucket is known to hold the dump under the current
	// key generation (Cadangan's "location").
	Held(name string) bool
}

// offsiteButtonResult is how the last "Cadangkan sekarang" run ended: result is
// nothing_new, uploaded_existing, uploaded_fresh or failed, category (the
// offsite.Category text) only with failed.
type offsiteButtonResult struct {
	Result   string `json:"result"`
	Category string `json:"category,omitempty"`
	At       string `json:"at"` // wireTime (ADR-057)
}

// offsiteFailure is the failure streak the status line names.
type offsiteFailure struct {
	Category string `json:"category"`
	Since    string `json:"since"` // wireTime (ADR-057)
	At       string `json:"at"`
}

// offsiteStatusResponse is GET /api/offsite/status's body. With off-site backups
// not set up it is the blank state (nothing running, every optional field absent),
// whatever the uploader remembers of an earlier setup. An unknown field is left out,
// never sent as null, as the list route and the mail settings do (#1067).
type offsiteStatusResponse struct {
	Running       bool                 `json:"running"`
	Pending       bool                 `json:"pending"`
	Button        *offsiteButtonResult `json:"button,omitempty"`
	LastOffsiteAt *string              `json:"last_offsite_at,omitempty"` // wireTime (ADR-057)
	Failure       *offsiteFailure      `json:"failure,omitempty"`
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
	return state == offsiteFileOK && s.HasDestination()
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
		out.Button = &offsiteButtonResult{Result: st.Button.Kind, Category: st.Button.Category, At: wireTime(st.Button.At)}
	}
	if !st.LastOffsiteAt.IsZero() {
		at := wireTime(st.LastOffsiteAt)
		out.LastOffsiteAt = &at
	}
	if st.Failure != nil {
		out.Failure = &offsiteFailure{Category: st.Failure.Category, Since: wireTime(st.Failure.Since), At: wireTime(st.Failure.At)}
	}
	writeJSON(w, http.StatusOK, out)
}
