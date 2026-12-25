package http

// Restore from the bucket (ADR-053, "Restore from the bucket, inside the app"),
// and the encrypted half of the upload route: two routes beside restore.go's three,
// sharing its token, its staging slot and its confirm step. Everything after
// decryption is the path a stored dump takes; what is added is what stands in front
// of ParseUpload.
//
//	GET  /api/offsite/backups               the bucket's dumps, one row each
//	POST /api/restore/inspect-offsite/{name} fetch, decrypt and inspect one dump (by its plain name)
//
// and, on the existing POST /api/restore/inspect, a file that starts with
// "age-encryption.org/v1" (inspectRestoreUpload).
//
// The passphrase is never in a URL, a header or a log line. The stored one is read
// from the settings file per request; a typed one arrives in a JSON body (the
// bucket route) or a multipart part (the upload) and is used for that one call.
// A restore never writes the settings file: nothing here or in confirmRestore
// touches it.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/kerti/uruni/internal/alerts"
	"github.com/kerti/uruni/internal/backup"
	"github.com/kerti/uruni/internal/offsite"
)

// offsiteBackupItem is one row of GET /api/offsite/backups (ADR-057 section 6): one
// dump, at the highest key generation the bucket holds it under. name is the dump's
// plain file name, the string POST /api/restore/inspect-offsite/{name} is asked for:
// the server strips the object key's .k<N>.zip.age and, on the way back, picks the
// generation itself. size_bytes is the listed (ciphertext) size. CurrentPassphrase is
// true when that generation is the current one, that is, the stored passphrase opens
// it; false means a restore will ask for the older passphrase.
//
// is_current_format and can_restore are Uruni's own (ADR-057 lets an app add fields):
// a bucket-only row has no local file to read them from, and the card labels an older
// format and withholds Pulihkan from one the importer cannot read.
type offsiteBackupItem struct {
	Name              string `json:"name"`
	Kind              string `json:"kind"`
	TakenAt           string `json:"taken_at"`
	SizeBytes         int64  `json:"size_bytes"`
	CurrentPassphrase bool   `json:"current_passphrase"`
	IsCurrentFormat   bool   `json:"is_current_format"`
	CanRestore        bool   `json:"can_restore"`
}

// offsiteBackupsResponse is GET /api/offsite/backups's body (ADR-057 section 6):
// items only, always an array, empty unless off-site backups are set up and usable.
// Where the setup stands is GET /api/backups's offsite_state.
type offsiteBackupsResponse struct {
	Items []offsiteBackupItem `json:"items"`
}

// offsiteRestoreRequest is POST /api/restore/inspect-offsite/{name}'s optional
// body: the passphrase of that object, typed after the stored one failed.
type offsiteRestoreRequest struct {
	Passphrase string `json:"passphrase"`
}

// openOffsiteStore loads the settings and builds the client for them. When there is
// nothing to talk to it answers and returns ok false, with the status a list
// reports for it.
func (a *api) openOffsiteStore(r *http.Request) (store offsite.Store, s offsite.Settings, status string, err error) {
	s, state, loadErr := a.loadOffsite()
	if state != offsiteFileOK {
		a.log(r).Debug("the off-site settings file cannot be used", "error", loadErr)
		return nil, offsite.Settings{}, offsiteNeedsAttention, nil
	}
	if !s.HasDestination() {
		return nil, offsite.Settings{}, offsiteOff, nil
	}
	store, err = a.offsiteStore(s.Config())
	return store, s, offsiteReady, err
}

// listOffsiteBackups is GET /api/offsite/backups: the bucket's dumps beside the
// local ones in Cadangan. The listing is the whole bucket (offsite.Client follows
// the continuation tokens, in pages, up to its own object cap); a name that does not
// parse is ignored.
func (a *api) listOffsiteBackups(w http.ResponseWriter, r *http.Request) {
	store, settings, _, err := a.openOffsiteStore(r)
	if err != nil {
		// The file passed Validate on load, so New refusing it is a disagreement
		// between the two, not the treasurer's input.
		a.log(r).Error("the saved off-site settings were refused by the client", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "Something went wrong.")
		return
	}
	if store == nil {
		writeJSON(w, http.StatusOK, offsiteBackupsResponse{Items: []offsiteBackupItem{}})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), offsiteCallTimeout)
	defer cancel()
	objects, err := store.List(ctx, offsite.ListOptions{Prefix: backup.RemoteNamePrefix})
	if err != nil {
		a.answerBucketUnreachable(w, r, err)
		return
	}
	rows := backup.LatestRemoteDumps(objects)
	items := make([]offsiteBackupItem, 0, len(rows))
	for _, d := range rows {
		items = append(items, offsiteBackupItem{
			Name:              d.Dump.Name,
			Kind:              string(d.Dump.Kind),
			TakenAt:           wireTime(d.Dump.When),
			SizeBytes:         d.Size,
			CurrentPassphrase: d.KeyGeneration == settings.KeyGeneration,
			IsCurrentFormat:   d.Dump.FormatVersion == backup.FormatVersion,
			CanRestore:        backup.CanUpgradeFormat(d.Dump.FormatVersion),
		})
	}
	writeJSON(w, http.StatusOK, offsiteBackupsResponse{Items: items})
}

// readOptionalPassphrase reads the typed passphrase from an optional JSON body:
// none (an empty body) is the stored one. It answers a malformed body itself.
func readOptionalPassphrase(w http.ResponseWriter, r *http.Request) (string, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeAPIError(w, http.StatusRequestEntityTooLarge, "request_too_large", "The request body is too large.")
			return "", false
		}
		writeAPIError(w, http.StatusBadRequest, "invalid_json", "The request body could not be read.")
		return "", false
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return "", true
	}
	var req offsiteRestoreRequest
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_json", "The request body is not valid JSON.")
		return "", false
	}
	return req.Passphrase, true
}

// inspectOffsiteBackup is POST /api/restore/inspect-offsite/{name}: fetch one
// object from the bucket, decrypt it into staging, and answer as inspectStoredBackup
// does (a token and the preview), after which POST /api/restore/confirm is the one
// route that changes anything.
//
// name is a dump's plain name as GET /api/offsite/backups gave it; it must parse as
// a dump name and is never a path. The server finds the object itself: the one with
// the highest key generation the bucket holds that dump under (the rule the list
// shows), so the client never sees or builds an object key. The object's size comes
// from a listing narrowed to that dump's own prefix, and is checked against the
// ciphertext cap before the GET, so an oversized object is never fetched; both
// caps are enforced again while reading (backup.ParseEncryptedUpload).
//
// The stored passphrase is tried unless the body carries a typed one. When the
// stored one does not open the object the answer is restore_passphrase_required
// (it was written under an older passphrase, which is what the highest-N rule
// offers after a change) and the caller asks again with the body
// {"passphrase": "..."}; a typed one that does not open it is
// restore_wrong_passphrase. The typed passphrase is used for this call only.
func (a *api) inspectOffsiteBackup(w http.ResponseWriter, r *http.Request) {
	prefix, ok := backup.RemoteListPrefix(chi.URLParam(r, "name"))
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "invalid_argument", "That is not a valid backup name.")
		return
	}
	typed, ok := readOptionalPassphrase(w, r)
	if !ok {
		return
	}

	store, settings, _, err := a.openOffsiteStore(r)
	if err != nil {
		a.log(r).Error("the saved off-site settings were refused by the client", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "Something went wrong.")
		return
	}
	if store == nil {
		writeAPIError(w, http.StatusConflict, "offsite_not_configured", "Off-site backups are not set up.")
		return
	}

	// The size is the listing's, checked before any byte is fetched.
	listCtx, cancel := context.WithTimeout(r.Context(), offsiteCallTimeout)
	objects, err := store.List(listCtx, offsite.ListOptions{Prefix: prefix})
	cancel()
	if err != nil {
		a.answerBucketUnreachable(w, r, err)
		return
	}
	listed, found := backup.RemoteDumpNamed(objects, chi.URLParam(r, "name"))
	if !found {
		writeAPIError(w, http.StatusNotFound, "not_found", "The requested resource was not found.")
		return
	}
	key := listed.Key
	limit := offsite.CiphertextLimit(backup.MaxUploadBytes)
	if listed.Size > limit {
		writeRestoreTooLarge(w)
		return
	}

	passphrase, usedTyped := settings.Passphrase, typed != ""
	if usedTyped {
		passphrase = typed
	}
	if passphrase == "" {
		writePassphraseRequired(w)
		return
	}

	obj, err := store.Get(r.Context(), key)
	if err != nil {
		var oe *offsite.Error
		if errors.As(err, &oe) && oe.Category == offsite.CategoryNotFound {
			writeAPIError(w, http.StatusNotFound, "not_found", "The requested resource was not found.")
			return
		}
		a.answerBucketUnreachable(w, r, err)
		return
	}
	defer func() { _ = obj.Body.Close() }()
	if obj.Size > limit {
		writeRestoreTooLarge(w)
		return
	}

	parsed, err := backup.ParseEncryptedUpload(r.Context(), obj.Body, passphrase, a.backupDir)
	if err != nil {
		a.writeEncryptedRestoreError(w, r, err, usedTyped)
		return
	}
	if !a.inspectParsed(w, r, parsed, "offsite", fromDump(chi.URLParam(r, "name"))) {
		_ = os.Remove(parsed.StagingPath)
	}
}

// inspectAgeUpload is inspectRestoreUpload's branch for a file that starts with the
// age header: the same decrypt-then-ParseUpload path as the bucket's, with the
// passphrase from the form. Without one it answers restore_passphrase_required,
// which is how the dialog learns to show its field. The demo refuses it before any
// scrypt runs.
func (a *api) inspectAgeUpload(w http.ResponseWriter, r *http.Request, src io.Reader, passphrase string) {
	if a.refuseAgeUploadInDemo(w) {
		return
	}
	if passphrase == "" {
		writePassphraseRequired(w)
		return
	}
	// The form part is read from the client's connection, so a read that fails
	// (a cut or malformed body, the body ceiling) is the client's, not a damaged
	// backup and not a server fault: it is answered as the plain upload path
	// answers it.
	src = &trackedReader{r: src}
	parsed, err := backup.ParseEncryptedUpload(r.Context(), src, passphrase, a.backupDir)
	if err != nil {
		if tr := src.(*trackedReader); tr.err != nil && r.Context().Err() == nil {
			writeRestoreStreamError(w, tr.err)
			return
		}
		a.writeEncryptedRestoreError(w, r, err, true)
		return
	}
	if !a.inspectParsed(w, r, parsed, "age_upload", restoreFrom{Kind: alerts.KindUpload}) {
		_ = os.Remove(parsed.StagingPath)
	}
}

// trackedReader keeps the first error its source returned, other than io.EOF, so
// a caller can tell a failing source from what was read from it.
type trackedReader struct {
	r   io.Reader
	err error
}

func (t *trackedReader) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) && t.err == nil {
		t.err = err
	}
	return n, err
}

func writePassphraseRequired(w http.ResponseWriter) {
	writeAPIError(w, http.StatusUnprocessableEntity, "restore_passphrase_required",
		"This backup is encrypted. Enter the passphrase it was made with.")
}

func writeRestoreTooLarge(w http.ResponseWriter) {
	writeAPIError(w, http.StatusRequestEntityTooLarge, "restore_file_too_large", "This file is larger than a Uruni backup ever should be.")
}

// writeEncryptedRestoreError answers a failure of backup.ParseEncryptedUpload: the
// errors the decryption adds are mapped here, anything else is ParseUpload's and
// goes to writeRestoreParseError as for any restore. typed says the passphrase
// came from the caller and not from the settings, which is the difference between
// "ask for one" and "that one is wrong".
func (a *api) writeEncryptedRestoreError(w http.ResponseWriter, r *http.Request, err error, typed bool) {
	var tooLarge *http.MaxBytesError
	var remote *offsite.Error
	switch {
	case r.Context().Err() != nil:
		writeError(w, a.log(r), r.Context().Err())
	case errors.As(err, &tooLarge), errors.Is(err, offsite.ErrCiphertextTooLarge), errors.Is(err, offsite.ErrPlaintextTooLarge):
		writeRestoreTooLarge(w)
	case errors.Is(err, offsite.ErrWorkFactor):
		// Any file made with `age -p`. Opens with `age -d` outside Uruni.
		writeAPIError(w, http.StatusUnprocessableEntity, "restore_age_work_factor",
			"This file was encrypted with a stronger setting than Uruni opens. Decrypt it with `age -d`, then upload the zip.")
	case errors.Is(err, offsite.ErrWrongPassphrase):
		if typed {
			writeAPIError(w, http.StatusUnprocessableEntity, "restore_wrong_passphrase", "That passphrase does not open this backup.")
		} else {
			writePassphraseRequired(w)
		}
	case errors.Is(err, offsite.ErrDamaged):
		writeAPIError(w, http.StatusUnprocessableEntity, "restore_file_damaged", "This backup is damaged or incomplete, so nothing was restored.")
	case errors.As(err, &remote), errors.Is(err, offsite.ErrStalled):
		a.answerBucketUnreachable(w, r, err)
	default:
		writeRestoreParseError(w, a.log(r), err)
	}
}

// answerBucketUnreachable answers a list or a fetch that failed: 502
// offsite_bucket_unreachable with the category in the envelope, and never the
// provider's message. A client that went away is answered as any handler's
// cancellation is.
func (a *api) answerBucketUnreachable(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil {
		writeError(w, a.log(r), r.Context().Err())
		return
	}
	category := offsiteCategory(err)
	a.log(r).Warn("an off-site call failed", "category", category, "error", err)
	writeAPICategoryError(w, http.StatusBadGateway, "offsite_bucket_unreachable", category,
		"The bucket could not be reached.")
}
