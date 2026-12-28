package http

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/kerti/uruni/internal/auth"
	"github.com/kerti/uruni/internal/backup"
	"github.com/kerti/uruni/internal/offsite"
)

// The off-site backup settings (ADR-053, "Settings: one screen, one file, nothing
// in the database"): GET /api/offsite, PUT /api/offsite, POST /api/offsite/remove
// and POST /api/offsite/test. The state is one file beside the database
// (offsite.LoadSettings, shared with the backup passphrase), read fresh on every
// request, so an unreadable file is never a boot failure: it is a status of
// "needs_attention" here.
//
// No response holds a secret. The access key and the secret key are reported as
// set or not and nothing else; a save with one of them blank keeps the stored
// value. The passphrase is not part of these routes (ADR-058, #1011): it has a
// resource of its own (backup_passphrase.go) and a save here needs one to exist.

// offsiteCallTimeout bounds the network work of one request: the bucket listing a
// save of a new destination makes, or the connection test's four calls and two
// encryptions (which queue behind any upload or restore holding the scrypt slot).
const offsiteCallTimeout = 90 * time.Second

// maxKeyGeneration is the highest key generation a bucket's listing may lead to
// (#1018, ruling K1). N rises by one for a new passphrase or a used bucket, so a
// real one never comes near it; a name that would push N past it is foreign or
// planted, and following it would run N up to where object names no longer parse.
const maxKeyGeneration = 1_000_000

// The settings' status, as GET reports it.
const (
	offsiteOff            = "off"             // nothing configured
	offsiteReady          = "ready"           // configured; the shape is valid
	offsiteNeedsAttention = "needs_attention" // the file is there and cannot be used
)

// categoryNotConfigured is the connection test's answer when there is nothing to
// test. It is not an offsite.Category: no request was made.
const categoryNotConfigured = "not_configured"

// offsiteResponse is GET /api/offsite's body, and the body of a successful save
// and remove. key_generation is not here: it is not the treasurer's to see.
type offsiteResponse struct {
	Status       string `json:"status"`
	Endpoint     string `json:"endpoint"`
	Bucket       string `json:"bucket"`
	Region       string `json:"region"`
	PathStyle    bool   `json:"path_style"`
	AccessKeySet bool   `json:"access_key_set"`
	SecretKeySet bool   `json:"secret_key_set"`
}

// saveOffsiteRequest is PUT /api/offsite's body. The first five are the whole of
// the destination; a blank access_key or secret_key keeps what is stored. There is
// no passphrase here: a key that is sent is refused like any unknown one.
// current_password is required when the request changes anything, and ignored when it
// changes nothing (ADR-057 section 7).
type saveOffsiteRequest struct {
	Endpoint        string `json:"endpoint"`
	Bucket          string `json:"bucket"`
	Region          string `json:"region"`
	PathStyle       bool   `json:"path_style"`
	AccessKey       string `json:"access_key"`
	SecretKey       string `json:"secret_key"`
	CurrentPassword string `json:"current_password"`
}

// removeOffsiteRequest is POST /api/offsite/remove's body.
type removeOffsiteRequest struct {
	CurrentPassword string `json:"current_password"`
}

// offsiteTested is POST /api/offsite/test's body. A test that ran and failed carries
// steps, one answer per permission; one that could not run at all carries the category
// of why instead. Never the provider's message.
type offsiteTested struct {
	OK       bool          `json:"ok"`
	Category string        `json:"category,omitempty"`
	Steps    *offsiteSteps `json:"steps,omitempty"`
}

type offsiteSteps struct {
	Put  offsiteStep `json:"put"`
	List offsiteStep `json:"list"`
	Get  offsiteStep `json:"get"`
}

// offsiteStep is how one step ended; Category comes only with stepFailed.
type offsiteStep struct {
	Status   string `json:"status"`
	Category string `json:"category,omitempty"`
}

const (
	stepOK       = "ok"
	stepFailed   = "failed"
	stepNotTried = "not_tried"
)

func newOffsiteClient(cfg offsite.Config) (offsite.Store, error) {
	c, err := offsite.New(cfg)
	if err != nil {
		return nil, err
	}
	return c, nil
}

func offsiteView(s offsite.Settings) offsiteResponse {
	status := offsiteReady
	if !s.HasDestination() {
		status = offsiteOff
	}
	return offsiteResponse{
		Status:       status,
		Endpoint:     s.Endpoint,
		Bucket:       s.Bucket,
		Region:       s.Region,
		PathStyle:    s.PathStyle,
		AccessKeySet: s.AccessKey != "",
		SecretKeySet: s.SecretKey != "",
	}
}

// offsiteFile is what reading the settings found.
type offsiteFile int

const (
	offsiteFileOK         offsiteFile = iota // absent (nothing set up) or valid
	offsiteFileInvalid                       // there, and not something we will use: a save may replace it
	offsiteFileUnreadable                    // could not be read at all: a save must not touch it
)

// loadOffsite reads the settings and says what it found. Boot never reads the
// file, and an unusable one is a status, never a failure. The two unusable kinds
// are told apart because they are not the same risk: a file whose content is bad
// is the treasurer's to replace by saving, while one that cannot be read (EIO,
// EACCES) may be perfectly good, and overwriting it would lose the stored
// key_generation and the keys. Callers log; this does not, so reading the status
// is not a log line per poll.
func (a *api) loadOffsite() (offsite.Settings, offsiteFile, error) {
	if a.offsiteDir == "" {
		return offsite.Settings{}, offsiteFileUnreadable, errors.New("no off-site settings directory is configured")
	}
	s, err := offsite.LoadSettings(a.offsiteDir)
	switch {
	case err == nil:
		return s, offsiteFileOK, nil
	case errors.Is(err, offsite.ErrInvalidSettings):
		return offsite.Settings{}, offsiteFileInvalid, err
	default:
		return offsite.Settings{}, offsiteFileUnreadable, err
	}
}

// getOffsite is GET /api/offsite.
func (a *api) getOffsite(w http.ResponseWriter, r *http.Request) {
	s, state, err := a.loadOffsite()
	if state != offsiteFileOK {
		// Debug, not Warn: the screen reads this on every visit, and one unusable
		// file would otherwise be a warning per read. The writes below log it.
		a.log(r).Debug("the off-site settings file cannot be used", "error", err)
		writeJSON(w, http.StatusOK, offsiteResponse{Status: offsiteNeedsAttention})
		return
	}
	writeJSON(w, http.StatusOK, offsiteView(s))
}

// lockOffsite takes the one lock that serialises read-modify-write of the file. A
// request that is cancelled or runs out of time while queued gives up, answered
// here, and the caller returns without unlocking.
func (a *api) lockOffsite(w http.ResponseWriter, r *http.Request) bool {
	err := a.offsiteMu.Lock(r.Context())
	if err == nil {
		return true
	}
	if errors.Is(err, context.DeadlineExceeded) {
		// Another save or a slow bucket held it for the whole deadline: busy, not broken.
		w.Header().Set("Retry-After", "1")
		writeAPIError(w, http.StatusServiceUnavailable, "server_busy", "The server is busy. Try again in a moment.")
		return false
	}
	writeError(w, a.log(r), err)
	return false
}

// refuseOffsiteUnreadable answers a request that needs the settings file when it
// cannot be read: a code of its own (ADR-057 section 6), because a retry does not help
// and only the server's operator can repair the file. outcome ends the log line.
func (a *api) refuseOffsiteUnreadable(w http.ResponseWriter, r *http.Request, outcome string, err error) {
	a.log(r).Error("the off-site settings file cannot be read, so "+outcome, "error", err)
	writeAPIError(w, http.StatusConflict, "offsite_settings_unreadable", "The backup settings on the server cannot be read, so nothing was changed.")
}

// readOffsiteForWrite loads the file for a save or remove. An unreadable file is
// answered here (409, nothing written, nothing reset) and reported as not ok; an
// invalid one is logged and comes back as the zero Settings, for the write to
// replace once writeOffsite has moved it aside.
func (a *api) readOffsiteForWrite(w http.ResponseWriter, r *http.Request) (offsite.Settings, bool) {
	s, state, err := a.loadOffsite()
	switch state {
	case offsiteFileUnreadable:
		a.refuseOffsiteUnreadable(w, r, "nothing was changed", err)
		return offsite.Settings{}, false
	case offsiteFileInvalid:
		a.log(r).Warn("the off-site settings file is not valid, so this write moves it aside and replaces it", "error", err)
	case offsiteFileOK:
	}
	return s, true
}

// writeOffsite writes the settings. A directory fsync that failed after the rename
// means the file is in place, so the write happened: it is logged and not
// reported as a failure.
//
// An invalid file is moved aside first (ADR-065 section 5), checked here, at the
// write, so a request refused earlier (a wrong password, a bad field) never moves
// it. It may hold the only copy of the passphrase that opens the backups already
// in the bucket. If it cannot be moved, nothing is written.
func (a *api) writeOffsite(r *http.Request, s offsite.Settings) error {
	if _, state, _ := a.loadOffsite(); state == offsiteFileInvalid {
		to, err := offsite.SetAside(a.offsiteDir)
		switch {
		case to == "":
			return err
		case err != nil:
			a.log(r).Warn("the invalid off-site settings file was moved aside, but not durably", "moved_to", filepath.Base(to), "error", err)
		default:
			a.log(r).Warn("moved the invalid off-site settings file aside", "moved_to", filepath.Base(to))
		}
	}
	err := a.offsiteSave(a.offsiteDir, s)
	if errors.Is(err, offsite.ErrNotDurable) {
		a.log(r).Warn("the off-site settings were saved but the directory could not be synced", "error", err)
		return nil
	}
	return err
}

// saveOffsite is PUT /api/offsite.
//
// Order: no passphrase set (409 backup_passphrase_not_set, nothing stored: a
// destination never stands without one, ADR-058 M17), then the shape of what was
// sent, then the current password if anything changed, then, when the
// destination changed, the one listing that chooses the key generation, then the
// write. Each later step is more expensive or more consequential than the one
// before, and none runs for a request an earlier one refused.
//
// A file whose content is invalid is replaced, not an obstacle: saving is how the
// treasurer fixes it. Everything is then "changed", so the password is asked, and
// the stored generation is gone, so the bucket is listed to choose it again. A file
// that cannot be read at all is not replaced.
func (a *api) saveOffsite(w http.ResponseWriter, r *http.Request) {
	var req saveOffsiteRequest
	if !decodeJSON(w, r, &req) {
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

	// A destination is only ever stored beside a passphrase. A file that was invalid
	// reads as no passphrase here, which is right: the treasurer sets one first.
	if cur.Passphrase == "" {
		writeAPIError(w, http.StatusConflict, "backup_passphrase_not_set", "Set the backup passphrase before saving off-site settings.")
		return
	}

	next := cur
	next.Endpoint = strings.TrimSpace(req.Endpoint)
	next.Bucket = strings.TrimSpace(req.Bucket)
	next.Region = strings.TrimSpace(req.Region)
	next.PathStyle = req.PathStyle
	if req.AccessKey != "" {
		next.AccessKey = req.AccessKey
	}
	if req.SecretKey != "" {
		next.SecretKey = req.SecretKey
	}
	if err := next.RequireComplete(); err != nil {
		writeInvalidArgument(w, err)
		return
	}

	// Every change asks (ADR-057 section 7): a bucket is where the backups go as much as
	// an endpoint is.
	changed := next != cur
	if changed && !a.confirmCurrentPassword(w, r, "offsite_change_refused", req.CurrentPassword) {
		return
	}

	// The key generation N (ADR-058 M15; the passphrase, which is what raises N for
	// good, is changed on its own route). A save that keeps the passphrase keeps N
	// too, unless a new destination (endpoint or bucket) already holds .k<N>.
	// objects at N or above, from another instance or another passphrase, that the
	// catch-up would take for uploaded: it lists that bucket once and takes the
	// larger of the stored N and one past the highest found. Removing the
	// destination and adding one under the same passphrase therefore keeps N when
	// the new bucket holds nothing at or above it. A bucket that would push N past
	// maxKeyGeneration is refused and nothing is stored: skipping its files would
	// leave names the catch-up may take for uploaded.
	destinationChanged := next.Endpoint != cur.Endpoint || next.Bucket != cur.Bucket
	next.KeyGeneration = cur.KeyGeneration
	if destinationChanged {
		highest, err := a.highestGeneration(r.Context(), next, offsiteCallTimeout)
		if err != nil {
			a.answerOffsiteUnreachable(w, r, err)
			return
		}
		if highest+1 > cur.KeyGeneration && highest+1 > maxKeyGeneration {
			a.log(r).Warn("the bucket's key generation is too high, so the off-site settings were not saved", "highest", highest)
			writeAPIError(w, http.StatusConflict, "offsite_generation_too_high",
				"The bucket holds backup files with an implausibly high number, so the settings were not saved.")
			return
		}
		next.KeyGeneration = max(cur.KeyGeneration, highest+1)
	}

	if err := a.writeOffsite(r, next); err != nil {
		writeError(w, a.log(r), err)
		return
	}
	if changed {
		a.securityEvent(r, slog.LevelInfo, "offsite_changed")
	}
	a.offsiteSettingsChanged(next)
	writeJSON(w, http.StatusOK, offsiteView(next))
}

// highestGeneration lists the whole bucket s names, once, and returns the highest
// key generation among the names that parse, or 0 when none does. It gives up after
// timeout.
func (a *api) highestGeneration(ctx context.Context, s offsite.Settings, timeout time.Duration) (int, error) {
	store, err := a.offsiteStore(s.Config())
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	objects, err := store.List(ctx, offsite.ListOptions{Prefix: backup.RemoteNamePrefix})
	if err != nil {
		return 0, err
	}
	highest := 0
	for _, o := range objects {
		if _, n, ok := backup.ParseRemoteName(o.Key); ok && n > highest {
			highest = n
		}
	}
	return highest, nil
}

// removeOffsite is POST /api/offsite/remove: clears the destination (endpoint,
// bucket, region, path style and the two keys) and keeps the passphrase and its
// key_generation (ADR-058, #1011), so a destination added again under the same
// passphrase keeps N and backups by mail keep their key. Clearing the passphrase
// is its own act, refused while a destination stands. It always asks the current
// password: it deletes the only copy of the keys on the server and silently stops
// every later upload. It also clears any temp file an interrupted write left,
// which holds the same secrets.
func (a *api) removeOffsite(w http.ResponseWriter, r *http.Request) {
	var req removeOffsiteRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if !a.confirmCurrentPassword(w, r, "offsite_change_refused", req.CurrentPassword) {
		return
	}

	if !a.lockOffsite(w, r) {
		return
	}
	defer a.offsiteMu.Unlock()
	cur, state, err := a.loadOffsite()
	if state == offsiteFileUnreadable {
		a.refuseOffsiteUnreadable(w, r, "nothing was removed", err)
		return
	}
	// No destination and no invalid file standing in the way (a fresh instance, a
	// destination already removed, a passphrase alone): nothing to write, and a
	// fresh instance is not given a directory by pressing remove. Nothing was
	// removed, so no event either.
	if state == offsiteFileOK && !cur.HasDestination() {
		offsite.SweepTemps(a.offsiteDir)
		writeJSON(w, http.StatusOK, offsiteView(offsite.Settings{}))
		return
	}
	if err := a.writeOffsite(r, cur.WithoutDestination()); err != nil {
		writeError(w, a.log(r), err)
		return
	}
	a.securityEvent(r, slog.LevelInfo, "offsite_removed")
	a.offsiteSettingsChanged(offsite.Settings{})
	writeJSON(w, http.StatusOK, offsiteView(offsite.Settings{}))
}

// testOffsite is POST /api/offsite/test: it tests the SAVED settings and answers
// 200 with ok, or how each step went (ADR-057 section 5). A failed test is a successful result.
func (a *api) testOffsite(w http.ResponseWriter, r *http.Request) {
	s, state, _ := a.loadOffsite()
	if state != offsiteFileOK || !s.HasDestination() {
		writeJSON(w, http.StatusOK, offsiteTested{Category: categoryNotConfigured})
		return
	}
	store, err := a.offsiteStore(s.Config())
	if err != nil {
		// The file passed Validate on load, so New refusing it is a disagreement
		// between the two, not the treasurer's input.
		a.log(r).Error("the saved off-site settings were refused by the client", "error", err)
		writeJSON(w, http.StatusOK, offsiteTested{Category: string(offsite.CategoryOther)})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), offsiteCallTimeout)
	defer cancel()
	report, err := offsite.CheckConnection(ctx, store, s.Passphrase)
	if r.Context().Err() != nil {
		writeError(w, a.log(r), r.Context().Err())
		return
	}
	if err != nil {
		category := offsiteCategory(err)
		a.log(r).Warn("an off-site call failed", "category", category, "error", err)
		writeJSON(w, http.StatusOK, offsiteTested{Category: category})
		return
	}
	if report.OK() {
		writeJSON(w, http.StatusOK, offsiteTested{OK: true})
		return
	}
	step := func(name string, res offsite.StepResult) offsiteStep {
		switch {
		case !res.Tried:
			return offsiteStep{Status: stepNotTried}
		case res.Err == nil:
			return offsiteStep{Status: stepOK}
		}
		category := offsiteCategory(res.Err)
		a.log(r).Warn("an off-site call failed", "step", name, "category", category, "error", res.Err)
		return offsiteStep{Status: stepFailed, Category: category}
	}
	writeJSON(w, http.StatusOK, offsiteTested{Steps: &offsiteSteps{
		Put: step("put", report.Put), List: step("list", report.List), Get: step("get", report.Get),
	}})
}

// offsiteCategory is what to tell the treasurer about a failed off-site call.
func offsiteCategory(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return string(offsite.CategoryCannotConnect)
	}
	return string(offsite.CategoryOf(err))
}

// answerOffsiteUnreachable answers a save that could not list the bucket: 502
// offsite_unreachable with the category in the envelope, and nothing written. The
// log line carries the operation, the category, the status and the S3 Code
// (offsite.Error's text) and never a credential or a provider's message. If the
// client went away it is answered as any handler's cancellation is.
func (a *api) answerOffsiteUnreachable(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil {
		writeError(w, a.log(r), r.Context().Err())
		return
	}
	category := offsiteCategory(err)
	a.log(r).Warn("an off-site call failed", "category", category, "error", err)
	writeAPICategoryError(w, http.StatusBadGateway, "offsite_unreachable", category,
		"The bucket could not be reached, so the settings were not saved.")
}

// confirmCurrentPassword is the password re-ask every guarded off-site change, both
// backup downloads, the undo and the restore confirm make, with the mechanics of the
// two login changes (user.go credentialChange):
// the same rate-limit keys, so guessing the password through email, password and
// off-site changes spends one budget; the attempt reserved before the check, kept
// for a wrong password and handed back for anything that was not a guess; the
// network key cleared on success. It answers and returns false on any failure.
// Unlike a login change it keeps every session as it is: nothing about the
// credential changed.
func (a *api) confirmCurrentPassword(w http.ResponseWriter, r *http.Request, refusedEvent, password string) bool {
	userID := a.sessionManager.GetInt64(r.Context(), sessionKeyUserID)
	if userID == 0 {
		a.log(r).Error("password check without a session identity", "event", refusedEvent)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "Something went wrong.")
		return false
	}
	network := "user-ip:" + a.clientNetwork(r)
	reservation, ok := a.loginLimiter.reserveRules(
		keyRule{key: network, rule: a.loginLimiter.rule},
		keyRule{key: userKey(userID), rule: limitRule{limit: loginIdentifierCeiling, window: loginIdentifierCeilingWindow}},
	)
	if !ok {
		a.securityEvent(r, slog.LevelWarn, refusedEvent, "reason", "locked_out")
		writeAPIError(w, http.StatusTooManyRequests, "too_many_requests", "Too many attempts. Try again later.")
		return false
	}
	if err := a.auth.VerifyCurrentPassword(r.Context(), userID, password); err != nil {
		if errors.Is(err, auth.ErrWrongCurrentPassword) {
			a.securityEvent(r, slog.LevelWarn, refusedEvent, "reason", "wrong_password")
		} else {
			reservation.release()
		}
		writeError(w, a.log(r), err)
		return false
	}
	a.loginLimiter.reset(network)
	return true
}
