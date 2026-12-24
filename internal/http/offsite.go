package http

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/kerti/uruni/internal/auth"
	"github.com/kerti/uruni/internal/backup"
	"github.com/kerti/uruni/internal/offsite"
)

// The off-site backup settings (ADR-053, "Settings: one screen, one file, nothing
// in the database"): GET /api/offsite, PUT /api/offsite, POST /api/offsite/remove
// and POST /api/offsite/test. The state is one file beside the database
// (offsite.LoadSettings), read fresh on every request, so an unreadable file is
// never a boot failure: it is a status of "needs_attention" here.
//
// No response holds a secret. The access key, the secret key and the passphrase
// are reported as set or not and nothing else; a save with one of them blank keeps
// the stored value.

// offsiteCallTimeout bounds the network work of one request: the bucket listing a
// first passphrase save makes, or the connection test's four calls and two
// encryptions (which queue behind any upload or restore holding the scrypt slot).
const offsiteCallTimeout = 90 * time.Second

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
	Status        string `json:"status"`
	Endpoint      string `json:"endpoint"`
	Bucket        string `json:"bucket"`
	Region        string `json:"region"`
	PathStyle     bool   `json:"path_style"`
	AccessKeySet  bool   `json:"access_key_set"`
	SecretKeySet  bool   `json:"secret_key_set"`
	PassphraseSet bool   `json:"passphrase_set"`
}

// saveOffsiteRequest is PUT /api/offsite's body. The first six are the whole of
// the settings; a blank access_key, secret_key or passphrase keeps what is stored.
// current_password is required when the request changes endpoint, access_key,
// secret_key or passphrase, and ignored otherwise.
type saveOffsiteRequest struct {
	Endpoint        string `json:"endpoint"`
	Bucket          string `json:"bucket"`
	Region          string `json:"region"`
	PathStyle       bool   `json:"path_style"`
	AccessKey       string `json:"access_key"`
	SecretKey       string `json:"secret_key"`
	Passphrase      string `json:"passphrase"`
	CurrentPassword string `json:"current_password"`
}

// removeOffsiteRequest is POST /api/offsite/remove's body.
type removeOffsiteRequest struct {
	CurrentPassword string `json:"current_password"`
}

// offsiteTested is POST /api/offsite/test's body: ok, or the category of what
// failed. Never the provider's message.
type offsiteTested struct {
	OK       bool   `json:"ok"`
	Category string `json:"category,omitempty"`
}

func newOffsiteClient(cfg offsite.Config) (offsite.Store, error) {
	c, err := offsite.New(cfg)
	if err != nil {
		return nil, err
	}
	return c, nil
}

func offsiteView(s offsite.Settings) offsiteResponse {
	status := offsiteReady
	if s.IsEmpty() {
		status = offsiteOff
	}
	return offsiteResponse{
		Status:        status,
		Endpoint:      s.Endpoint,
		Bucket:        s.Bucket,
		Region:        s.Region,
		PathStyle:     s.PathStyle,
		AccessKeySet:  s.AccessKey != "",
		SecretKeySet:  s.SecretKey != "",
		PassphraseSet: s.Passphrase != "",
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
	err := a.offsiteMu.lock(r.Context())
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

// readOffsiteForWrite loads the file for a save or remove. An unreadable file is
// answered here (500, nothing written, nothing reset) and reported as not ok; an
// invalid one is logged and comes back as the zero Settings, for the write to
// replace.
func (a *api) readOffsiteForWrite(w http.ResponseWriter, r *http.Request) (offsite.Settings, bool) {
	s, state, err := a.loadOffsite()
	switch state {
	case offsiteFileUnreadable:
		a.log(r).Error("the off-site settings file cannot be read, so nothing was changed", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "Something went wrong.")
		return offsite.Settings{}, false
	case offsiteFileInvalid:
		a.log(r).Warn("the off-site settings file is not valid, so this write replaces it", "error", err)
	case offsiteFileOK:
	}
	return s, true
}

// writeOffsite writes the settings. A directory fsync that failed after the rename
// means the file is in place, so the write happened: it is logged and not
// reported as a failure.
func (a *api) writeOffsite(r *http.Request, s offsite.Settings) error {
	err := a.offsiteSave(a.offsiteDir, s)
	if errors.Is(err, offsite.ErrNotDurable) {
		a.log(r).Warn("the off-site settings were saved but the directory could not be synced", "error", err)
		return nil
	}
	return err
}

// saveOffsite is PUT /api/offsite.
//
// Order: the shape of what was sent, then the current password if anything it
// guards changed, then, when the destination or the passphrase changed in a way
// that needs a new key generation chosen from the bucket, the one listing, then the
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
	defer a.offsiteMu.unlock()
	cur, ok := a.readOffsiteForWrite(w, r)
	if !ok {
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
	if req.Passphrase != "" {
		next.Passphrase = req.Passphrase
	}
	if err := next.RequireComplete(); err != nil {
		writeInvalidArgument(w, err)
		return
	}

	// Bucket, region and path style hand nothing over, so they do not ask.
	passphraseChanged := next.Passphrase != cur.Passphrase
	guarded := next.Endpoint != cur.Endpoint || next.AccessKey != cur.AccessKey ||
		next.SecretKey != cur.SecretKey || passphraseChanged
	if guarded && !a.confirmCurrentPassword(w, r, "offsite_change_refused", req.CurrentPassword) {
		return
	}

	// The key generation N (ADR-053): a passphrase change bumps it; a new
	// destination (endpoint or bucket) lists that bucket and takes the larger of
	// the bump and one past the highest N already there, because it may hold .k<N>.
	// objects from another instance or another passphrase that the catch-up would
	// take for uploaded. One bump when both change. With no stored N (a first set,
	// or a file that was lost) the passphrase rule lists too.
	destinationChanged := next.Endpoint != cur.Endpoint || next.Bucket != cur.Bucket
	next.KeyGeneration = cur.KeyGeneration
	switch {
	case destinationChanged || (passphraseChanged && cur.KeyGeneration == 0):
		highest, err := a.highestGeneration(r.Context(), next)
		if err != nil {
			a.answerOffsiteUnreachable(w, r, err)
			return
		}
		next.KeyGeneration = max(cur.KeyGeneration+1, highest+1)
	case passphraseChanged:
		next.KeyGeneration = cur.KeyGeneration + 1
	}

	if err := a.writeOffsite(r, next); err != nil {
		writeError(w, a.log(r), err)
		return
	}
	if guarded {
		a.securityEvent(r, slog.LevelInfo, "offsite_changed")
	}
	a.offsiteSettingsChanged(next)
	writeJSON(w, http.StatusOK, offsiteView(next))
}

// highestGeneration lists the whole bucket s names, once, and returns the highest
// key generation among the names that parse, or 0 when none does.
func (a *api) highestGeneration(ctx context.Context, s offsite.Settings) (int, error) {
	store, err := a.offsiteStore(s.Config())
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, offsiteCallTimeout)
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

// removeOffsite is POST /api/offsite/remove: clears the endpoint, keys and
// passphrase and leaves the file holding only key_generation, so setting a
// passphrase again bumps it and a bucket never meets two passphrases under one N.
// It always asks the current password: it deletes the only copy of the keys on the
// server and silently stops every later upload. It also clears any temp file an
// interrupted write left, which holds the same secrets.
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
	defer a.offsiteMu.unlock()
	cur, state, err := a.loadOffsite()
	if state == offsiteFileUnreadable {
		a.log(r).Error("the off-site settings file cannot be read, so nothing was removed", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "Something went wrong.")
		return
	}
	// Nothing was ever set up and no invalid file stands in the way: nothing to
	// write, and a fresh instance is not given a directory by pressing remove.
	// Nothing was removed, so no event either.
	if state == offsiteFileOK && cur.IsEmpty() && cur.KeyGeneration == 0 {
		offsite.SweepTemps(a.offsiteDir)
		writeJSON(w, http.StatusOK, offsiteView(offsite.Settings{}))
		return
	}
	if err := a.writeOffsite(r, offsite.Settings{KeyGeneration: cur.KeyGeneration}); err != nil {
		writeError(w, a.log(r), err)
		return
	}
	a.securityEvent(r, slog.LevelInfo, "offsite_removed")
	a.offsiteSettingsChanged(offsite.Settings{})
	writeJSON(w, http.StatusOK, offsiteView(offsite.Settings{}))
}

// testOffsite is POST /api/offsite/test: it tests the SAVED settings and answers
// 200 with ok or a category only. A failed test is a successful result.
func (a *api) testOffsite(w http.ResponseWriter, r *http.Request) {
	s, state, _ := a.loadOffsite()
	if state != offsiteFileOK || s.IsEmpty() {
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
	if err := offsite.CheckConnection(ctx, store, s.Passphrase); err != nil {
		if r.Context().Err() != nil {
			writeError(w, a.log(r), r.Context().Err())
			return
		}
		category := offsiteCategory(err)
		a.log(r).Warn("an off-site call failed", "category", category, "error", err)
		writeJSON(w, http.StatusOK, offsiteTested{Category: category})
		return
	}
	writeJSON(w, http.StatusOK, offsiteTested{OK: true})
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

// ctxLock is a one-slot lock that can be abandoned: a request queued behind a slow
// save (a bucket listing can take a minute) gives up when its context ends instead
// of holding a connection for as long as the one in front.
type ctxLock chan struct{}

func newCtxLock() ctxLock { return make(ctxLock, 1) }

func (l ctxLock) lock(ctx context.Context) error {
	// A cancelled context never wins a free slot: select picks at random between
	// ready cases.
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case l <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l ctxLock) unlock() { <-l }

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
