package http

// Restore from an uploaded backup (ADR-012) or one of the server's stored
// dumps: three routes over internal/backup's ParseUpload/BuildPreview/Restore
// trio. POST /api/restore/inspect decodes an upload; POST
// /api/restore/inspect-stored/{name} reads a dump already in backupDir. Both
// stream their input to disk and share one tail (stageAndInspect) that
// validates it, stages it, and builds the preview (date, funds, total, a
// per-fund kept/removed/added line) before the treasurer types anything. POST
// /api/restore/confirm takes her password and the token back, and is the only
// route that changes anything.
//
// Two steps, with a server-side stash, so a treasurer on a phone does not
// re-upload a backup of up to 256 MB just to type her password.
// restoreStage is that stash: a random token naming one slot (a
// single-treasurer app has one session that could be mid-restore, ADR-030,
// so a map of pending uploads gains nothing).
//
// The stash holds only the small decoded Document plus a path: the zip and
// every receipt a restore might extract (up to 1 GB decompressed) stay on
// disk in a uniquely-named file (backup.CreateRestoreStagingTemp) that
// dumps.go can never mistake for a dump, since it never matches
// dumpNamePattern.
//
// Every inspect gets its own file, never a shared name: two concurrent
// inspects renaming onto one slot could leave a token naming the wrong bytes.
// restoreStage owns a file once an inspect stages it, replacing the previous
// one under its mutex, so "one slot" is restoreStage's bookkeeping, not a
// filesystem path two requests could collide on. A restart drops the
// in-memory half (the file is swept by backup.removeStaleTemps at boot), which just
// means the upload step runs again. An abandoned stage - inspected, never
// confirmed, never replaced - is removed by its own timer when it expires
// (#531), so up to 256 MB does not sit on disk until the next inspect.
import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"mime/multipart"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/kerti/uruni/internal/alerts"
	"github.com/kerti/uruni/internal/backup"
	"github.com/kerti/uruni/internal/offsite"
)

// restoreStageTTL is how long an inspected upload stays valid for
// confirmation: long enough to read the dialog and type a password, short
// enough that an abandoned upload does not hold its disk for long.
const restoreStageTTL = 10 * time.Minute

// restoreStage is the one-slot stash described at the top of this file: one
// stage at a time, enforced by this type's mutex, never by a shared path.
// Safe for concurrent use; in practice one session reaches these routes
// (ADR-030), but that treasurer can open the confirm dialog in two tabs.
type restoreStage struct {
	mu      sync.Mutex
	token   string
	parsed  backup.ParsedUpload
	from    restoreFrom
	expires time.Time
	// sweep removes the current stage's file at expiry; replaced with the stage.
	sweep *time.Timer
	ttl   time.Duration
}

func newRestoreStage() *restoreStage {
	return &restoreStage{ttl: restoreStageTTL}
}

// stage installs parsed as the current stage under the mutex and, in the same
// critical section, removes the file the previous stage owned. That is what
// makes "one slot" true without a shared filesystem name: of two concurrent
// inspects, the one taking the lock second wins the token and deletes the
// loser's file, so the current token never names one file while a different
// file sits at "the" staging path.
func (s *restoreStage) stage(parsed backup.ParsedUpload) (string, error) {
	return s.stageFrom(parsed, restoreFrom{Kind: alerts.KindUpload})
}

// stageFrom is stage with where the backup came from, which the restore alert names.
func (s *restoreStage) stageFrom(parsed backup.ParsedUpload, from restoreFrom) (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	token := hex.EncodeToString(buf)

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token != "" {
		_ = os.Remove(s.parsed.StagingPath)
	}
	s.token = token
	s.parsed = parsed
	s.from = from
	s.expires = time.Now().Add(s.ttl)
	if s.sweep != nil {
		s.sweep.Stop()
	}
	s.sweep = time.AfterFunc(s.ttl, func() { s.expire(token) })
	return token, nil
}

// expire is the sweep timer's callback: it removes token's stage and its file,
// unless that stage was already taken or replaced, which the token check
// settles under the mutex whatever order the timer and a request arrive in.
func (s *restoreStage) expire(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token != token {
		return
	}
	_ = os.Remove(s.parsed.StagingPath)
	s.token, s.parsed, s.from = "", backup.ParsedUpload{}, restoreFrom{}
}

// take consumes the staged upload if token matches and it has not expired.
// One-shot, like a nonce: a second confirm with the same token (a retry, a
// double-tap) finds nothing rather than restoring twice. On a match it clears
// the stage and hands the caller the path and the parsed Document; the caller
// now owns that file, and s.parsed is zeroed so nothing restoreStage does
// later can reference or remove it. confirmRestore removes it once
// backup.Restore has read it, success or failure. An expired stage (the
// dialog sat past restoreStageTTL) is noticed here, and this access also
// removes its staging file.
func (s *restoreStage) take(token string) (backup.ParsedUpload, bool) {
	parsed, _, ok := s.takeFrom(token)
	return parsed, ok
}

// takeFrom is take with where the backup came from.
func (s *restoreStage) takeFrom(token string) (backup.ParsedUpload, restoreFrom, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if token == "" || s.token == "" {
		return backup.ParsedUpload{}, restoreFrom{}, false
	}
	if time.Now().After(s.expires) {
		_ = os.Remove(s.parsed.StagingPath)
		s.token, s.parsed, s.from = "", backup.ParsedUpload{}, restoreFrom{}
		return backup.ParsedUpload{}, restoreFrom{}, false
	}
	if s.token != token {
		return backup.ParsedUpload{}, restoreFrom{}, false
	}
	parsed, from := s.parsed, s.from
	s.token, s.parsed, s.from = "", backup.ParsedUpload{}, restoreFrom{}
	s.sweep.Stop()
	return parsed, from, true
}

// restoreFrom is where a staged backup came from, for the restore alert (ADR-058
// section 3): the kind and the instant a stored dump's name carries, or an uploaded
// file's own date. Nothing here is typed by anyone: the kind is one of the four fixed
// words and the date comes from the file's content or a dump's name.
type restoreFrom struct {
	Kind alerts.BackupKind
	At   time.Time // a stored dump's instant, zero for an upload
	Day  string    // the day of an upload's newest record, "YYYY-MM-DD", empty for a dump
}

// fromDump is where the stored dump called name came from. A name that does not
// parse (it was validated before it got here) reads as an upload, whose date the
// file supplies.
func fromDump(name string) restoreFrom {
	d, ok := backup.ParseDumpName(name)
	if !ok {
		return restoreFrom{Kind: alerts.KindUpload}
	}
	return restoreFrom{Kind: alerts.BackupKind(d.Kind), At: d.When}
}

// restoreInspectResponse is POST /api/restore/inspect's body: the token the
// confirm step must send back, and the preview to show meanwhile.
type restoreInspectResponse struct {
	Token   string         `json:"token"`
	Preview backup.Preview `json:"preview"`
}

// inspectRestoreUpload is POST /api/restore/inspect: a streamed multipart
// upload, capped at 256 MB of compressed body via http.MaxBytesReader, then
// validated by backup.ParseUpload (unzipped-bytes and entry-count caps,
// format version, per-image decode). Nothing is written but the staging file
// stageAndInspect commits to after ParseUpload proves a valid backup; a
// failed inspect leaves no trace.
//
// r.MultipartReader() (streamed), not r.ParseMultipartForm: that spills past
// maxMemory to os.TempDir, which the distroless image does not guarantee,
// and holds the whole upload in memory below that point. Streaming the
// "file" part into the staging file means this handler never holds more than
// one io.Copy buffer.
func (a *api) inspectRestoreUpload(w http.ResponseWriter, r *http.Request) {
	// The ceiling is the largest thing this route accepts: an age file, which is
	// its zip plus age's framing. A plain zip is held to MaxUploadBytes by
	// capPlainUpload below, so the larger ceiling lets nothing more through.
	r.Body = http.MaxBytesReader(w, r.Body, offsite.CiphertextLimit(backup.MaxUploadBytes)+restoreFormAllowance)

	mr, err := r.MultipartReader()
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_argument", "The request is not a valid file upload.")
		return
	}

	// An encrypted file (ADR-053) travels with its passphrase in this one form
	// body, never a URL or a header. The "passphrase" part must come BEFORE "file":
	// the file is streamed, not held, so what opens it has to be known when it
	// starts. A form that sends them the other way round is answered as one with
	// no passphrase.
	var (
		part       *multipart.Part
		passphrase string
	)
	for {
		p, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			writeRestoreStreamError(w, err)
			return
		}
		switch p.FormName() {
		case "passphrase":
			raw, err := io.ReadAll(io.LimitReader(p, maxPassphraseFieldBytes+1))
			_ = p.Close()
			if err != nil {
				writeRestoreStreamError(w, err)
				return
			}
			if len(raw) > maxPassphraseFieldBytes {
				writeAPIError(w, http.StatusBadRequest, "invalid_argument", "The passphrase is too long.")
				return
			}
			passphrase = string(raw)
			continue
		case "file":
			part = p
		default:
			_ = p.Close()
			continue
		}
		break
	}
	if part == nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_argument", "A backup file is required.")
		return
	}
	// No deferred part.Close(): it reads what is left of the part to its end, which
	// would read an over-cap upload through after it was cut off. An unread rest is
	// the server's to discard or hang up on.

	br := bufio.NewReaderSize(part, 4096)
	head, err := br.Peek(len(ageHeaderPrefix))
	if err != nil && !errors.Is(err, io.EOF) {
		writeRestoreStreamError(w, err)
		return
	}
	if string(head) == ageHeaderPrefix {
		a.inspectAgeUpload(w, r, br, passphrase)
		return
	}
	a.stageAndInspect(w, r, capPlainUpload(br), restoreFrom{Kind: alerts.KindUpload})
}

// ageHeaderPrefix is what every age file starts with, armored or not being the
// format's business: Uruni writes binary, which begins this way.
const ageHeaderPrefix = "age-encryption.org/v1"

// maxPassphraseFieldBytes bounds the passphrase part of the upload form. A
// passphrase is typed; a part past this is not one.
const maxPassphraseFieldBytes = 4096

// restoreFormAllowance is what the upload form adds to its file: the multipart
// framing and the passphrase part.
const restoreFormAllowance = 64 << 10

// capPlainUpload holds a plain zip to backup.MaxUploadBytes while it streams, as
// the request body limit did before encrypted files raised that ceiling, failing
// with the *http.MaxBytesError writeRestoreStreamError already answers.
func capPlainUpload(r io.Reader) io.Reader {
	return &plainCap{r: r, left: backup.MaxUploadBytes}
}

type plainCap struct {
	r    io.Reader
	left int64
}

func (c *plainCap) Read(p []byte) (int, error) {
	if c.left < 0 {
		return 0, &http.MaxBytesError{Limit: backup.MaxUploadBytes}
	}
	if int64(len(p)) > c.left+1 {
		p = p[:c.left+1]
	}
	n, err := c.r.Read(p)
	c.left -= int64(n)
	if c.left < 0 {
		return 0, &http.MaxBytesError{Limit: backup.MaxUploadBytes}
	}
	return n, err
}

// inspectStoredBackup is POST /api/restore/inspect-stored/{name}: the same
// inspect step as inspectRestoreUpload, with the zip coming from a dump in
// backupDir instead of an upload. name goes through resolveStoredBackupPath
// (backup.go), the validation GET /api/backups/{name} uses: the client names
// a dump by the string listBackups gave it, never a path, and a valid name
// not on disk (unknown, or pruned since the list was fetched) is a 404.
//
// Past that point it is backup.ParseUpload and the same errors and
// writeRestoreParseError mapping. A dump is judged exactly as an uploaded zip of
// the same format is, so ParseUpload is the one place judging format version.
//
// The dump is streamed into a staging file rather than read into memory. This
// also fixes a correctness gap: WritePreRestoreDump's prune,
// inside Restore, could prune the very dump being restored if confirm read
// the original path. Confirm reads only the staged copy, so the original can
// be pruned or deleted after this request answers.
func (a *api) inspectStoredBackup(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	full, ok := a.resolveStoredBackupPath(name)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "invalid_argument", "That is not a valid backup name.")
		return
	}

	//nolint:gosec // full is validated by resolveStoredBackupPath as downloadStoredBackup's read is
	f, err := os.Open(full)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			writeAPIError(w, http.StatusNotFound, "not_found", "The requested resource was not found.")
			return
		}
		a.log(r).Error("opening stored backup for restore", "name", name, "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "Something went wrong.")
		return
	}
	defer func() { _ = f.Close() }()

	a.stageAndInspect(w, r, f, fromDump(name))
}

// stageAndInspect is the shared tail of inspectRestoreUpload and
// inspectStoredBackup: stream src into a fresh, uniquely-named staging file,
// validate it with backup.ParseUpload, then, only on success, build the
// preview against the live database and hand the parsed result (staging path
// included) to restoreStage.stage. src is never read into a []byte; it moves
// through io.Copy's bounded buffer once.
//
// Every call gets its own file from backup.CreateRestoreStagingTemp, so a
// failed validation just removes that file, and success hands ownership to
// restoreStage.stage, the only place a previous stage's file is removed.
func (a *api) stageAndInspect(w http.ResponseWriter, r *http.Request, src io.Reader, from restoreFrom) {
	tmp, err := backup.CreateRestoreStagingTemp(a.backupDir)
	if err != nil {
		a.log(r).Error("creating restore staging temp file", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "Something went wrong.")
		return
	}
	tmpPath := tmp.Name()
	staged := false
	defer func() {
		if !staged {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := io.Copy(tmp, src); err != nil {
		_ = tmp.Close()
		writeRestoreStreamError(w, err)
		return
	}
	if err := tmp.Close(); err != nil {
		a.log(r).Error("closing restore staging temp file", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "Something went wrong.")
		return
	}

	parsed, err := backup.ParseUpload(tmpPath)
	if err != nil {
		writeRestoreParseError(w, a.log(r), err)
		return
	}

	staged = a.inspectParsed(w, r, parsed, "", from)
}

// inspectParsed is the tail every inspect route shares once ParseUpload has
// proved a zip: build the preview against the live database, hand the parsed
// result (staging path included) to restoreStage.stage, and answer with the token
// and the preview. It answers an error itself and reports false, and then the
// staging file is still the caller's to remove; on true restoreStage owns it.
// source names where the zip came from in the security event ("" for an upload
// or a stored dump).
func (a *api) inspectParsed(w http.ResponseWriter, r *http.Request, parsed backup.ParsedUpload, source string, from restoreFrom) bool {
	preview, err := backup.BuildPreview(r.Context(), a.queries, parsed.Document)
	if err != nil {
		a.log(r).Error("building restore preview", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "Something went wrong.")
		return false
	}

	if from.Kind == alerts.KindUpload && from.Day == "" {
		// An uploaded file is dated by what it holds, as the preview dates it.
		from.Day = preview.Date
	}
	if !from.At.IsZero() {
		preview.TakenAt = wireTime(from.At)
	}
	token, err := a.restoreStage.stageFrom(parsed, from)
	if err != nil {
		a.log(r).Error("staging restore upload", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "Something went wrong.")
		return false
	}

	if source == "" {
		a.securityEvent(r, slog.LevelInfo, "restore_inspected")
	} else {
		a.securityEvent(r, slog.LevelInfo, "restore_inspected", "source", source)
	}
	writeJSON(w, http.StatusOK, restoreInspectResponse{Token: token, Preview: preview})
	return true
}

// writeRestoreStreamError maps a streaming read failure (finding the "file"
// part, or copying it) onto the two codes inspectRestoreUpload always had:
// restore_file_too_large when http.MaxBytesReader stopped the read,
// invalid_argument otherwise.
func writeRestoreStreamError(w http.ResponseWriter, err error) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		// restore_file_too_large, not receipts.go's payload_too_large: that code's
		// copy ("Ukuran foto lebih dari 10 MB") names a photo and a 10 MB limit, and
		// copy.common.errors is one shared map keyed by code, so a backup upload
		// needs its own.
		writeAPIError(w, http.StatusRequestEntityTooLarge, "restore_file_too_large", "The backup file is larger than the 256 MB limit.")
		return
	}
	writeAPIError(w, http.StatusBadRequest, "invalid_argument", "The backup file could not be read.")
}

// writeRestoreParseError maps ParseUpload's sentinel errors onto distinct
// wire codes; a newer or older format_version is refused with distinct copy.
func writeRestoreParseError(w http.ResponseWriter, logger interface {
	Error(msg string, args ...any)
}, err error) {
	switch {
	case errors.Is(err, backup.ErrFormatVersionNewer):
		writeAPIError(w, http.StatusUnprocessableEntity, "restore_format_too_new",
			"This backup was made by a newer version of Uruni. Update the server, then try again.")
	case errors.Is(err, backup.ErrFormatVersionOlder):
		writeAPIError(w, http.StatusUnprocessableEntity, "restore_format_too_old",
			"This backup was made by an older version of Uruni that this server can no longer read.")
	case errors.Is(err, backup.ErrDocumentTooLarge):
		// Its own sentinel and message (#531), the same code: to her it is the
		// same answer, a file larger than any backup Uruni makes.
		writeAPIError(w, http.StatusRequestEntityTooLarge, "restore_file_too_large",
			"This backup's data file is larger than 64 MB, more than a Uruni backup ever holds.")
	case errors.Is(err, backup.ErrTooManyEntries), errors.Is(err, backup.ErrUnzippedTooLarge), errors.Is(err, backup.ErrUploadTooLarge):
		writeAPIError(w, http.StatusRequestEntityTooLarge, "restore_file_too_large",
			"This file is larger than a Uruni backup ever should be.")
	case errors.Is(err, backup.ErrBadReceiptImage):
		writeAPIError(w, http.StatusUnprocessableEntity, "restore_bad_image",
			"One of the backup's receipt photos could not be read.")
	case errors.Is(err, backup.ErrTotalsMismatch):
		// The file disagrees with itself (#496): its totals block does not match its
		// rows. A separate code from restore_totals_mismatch, which is the
		// rolled-back-restore message.
		writeAPIError(w, http.StatusUnprocessableEntity, "restore_file_inconsistent",
			"The backup's totals do not match its own entries, so it cannot be restored.")
	case errors.Is(err, backup.ErrMalformedBackup):
		writeAPIError(w, http.StatusUnprocessableEntity, "restore_invalid_file",
			"That file is not a valid Uruni backup.")
	default:
		logger.Error("parsing restore upload", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "Something went wrong.")
	}
}

// restoreConfirmRequest is POST /api/restore/confirm's body: the token
// inspect handed back, and the treasurer's current password (ADR-012: this
// checks the CURRENT password, never anything decoded out of the file). The field
// is current_password, as on every route that re-asks it (ADR-057 section 7).
type restoreConfirmRequest struct {
	Token           string `json:"token"`
	CurrentPassword string `json:"current_password"`
}

// confirmRestore is POST /api/restore/confirm: verify the current password,
// take the staged upload, and restore. It is the one route that can discard
// the live database's history in favour of a file's.
//
// The password check is confirmCurrentPassword, the one every re-ask shares (the
// downloads, the undo, the off-site changes, the login changes): one wait after a
// wrong one, so this route cannot be used to brute-force the password through a
// different path, and a wrong or empty password is wrong_current_password.
func (a *api) confirmRestore(w http.ResponseWriter, r *http.Request) {
	var req restoreConfirmRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if !a.confirmCurrentPassword(w, r, "restore_confirm_refused", req.CurrentPassword) {
		return
	}

	parsed, from, ok := a.restoreStage.takeFrom(req.Token)
	if !ok {
		writeAPIError(w, http.StatusGone, "restore_upload_expired", "This upload has expired. Upload the backup again.")
		return
	}
	r, gone, done := outliveClient(r)
	defer done()
	a.finishRestore(w, r, gone, parsed, restoreNote{from: from})
}

// restoreNote is what finishRestore tells the alert about the restore it makes: where
// the backup came from, or, for an undo, the restore that is being undone.
type restoreNote struct {
	from restoreFrom
	undo *backup.UndoOffer
}

// alertRestore sends the restore (or undo) alert after a restore committed. It is the
// tripwire (ADR-058 section 3): sent whenever mail is set up, whatever any alerts
// switch, to the logins as they stand now and, in before, as they stood when the
// restore began (a guard: an in-app restore keeps the live login, ADR-012, so the two
// match today).
//
// It runs on a goroutine of its own, not inline. The restore has committed and the
// answer does not depend on the mail, while a slow or hung relay holds a send for up
// to 30 seconds per recipient, and the treasurer is waiting on a phone to be told it
// worked. Nothing here reads the session this request carried, whose token has just
// been renewed: the send needs the database for the recipients and the fund's zone, and
// the mailer. A failure is logged by its code and changes nothing (best effort).
func (a *api) alertRestore(r *http.Request, at time.Time, note restoreNote, before []string) {
	a.alerts.Detach(r.Context(), func(ctx context.Context) {
		if note.undo != nil {
			a.alerts.RestoreUndone(ctx, at, note.undo.RestoredAt, before)
			return
		}
		a.alerts.RestoreDone(ctx, alerts.RestoreDone{
			At: at, Kind: note.from.Kind, BackupAt: note.from.At, BackupDay: note.from.Day, By: alerts.ActorApp, Also: before,
		})
	})
}

// finishRestore is what every restore route does once the password is proven and
// parsed names a staged, validated zip: restore it, remove the staging file,
// renew this session and answer. The caller hands over parsed.StagingPath, and an r that
// outlives the client (outliveClient, ADR-061); gone says whether the client has left.
func (a *api) finishRestore(w http.ResponseWriter, r *http.Request, gone func() bool, parsed backup.ParsedUpload, note restoreNote) {
	// The caller handed this function sole ownership of parsed.StagingPath, so it
	// must remove it once backup.Restore has read it, on success and failure
	// alike: nothing could still confirm with this token.
	// The logins before the restore, for the alert: the restore replaces them.
	before := a.alerts.Recipients(r.Context())
	at := a.now()
	restoreErr := backup.Restore(r.Context(), backup.RestoreParams{
		DB: a.sqlDB, UploadsDir: a.uploadsDir, BackupDir: a.backupDir, Parsed: parsed, Now: at, Logger: a.log(r), Undo: note.undo,
		KeepSession: a.sessionManager.Token(r.Context()),
	})
	if err := os.Remove(parsed.StagingPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		a.log(r).Error("removing restore staging file after confirm", "error", err)
		// Not a reason to report the restore as failed, like the token renewal
		// below.
	}
	if restoreErr != nil {
		a.securityEvent(r, slog.LevelWarn, "restore_confirm_failed")
		writeRestoreCommitError(w, a.log(r), restoreErr)
		return
	}

	// The restore ended every other session and kept this one, whose login it did not
	// touch (ADR-059). It goes on under a fresh token, as after a credential change
	// (user.go): the old one stops working. The restore has already committed, so a
	// renewal that fails is not a reason to report it as failed; it leaves the old token.
	// A client that has left can never receive the new one, so it keeps the old, and is
	// still signed in when it comes back.
	if gone() {
		a.log(r).Info("a restore finished after its client had left")
	} else if err := a.sessionManager.RenewToken(r.Context()); err != nil {
		a.log(r).Error("renewing the session token after a restore", "error", err)
	}

	a.securityEvent(r, slog.LevelWarn, "restore_confirmed")
	a.alertRestore(r, at, note, before)
	writeJSON(w, http.StatusOK, struct{}{})
}

func writeRestoreCommitError(w http.ResponseWriter, logger interface {
	Error(msg string, args ...any)
}, err error) {
	if errors.Is(err, backup.ErrSessionEnded) {
		// The answer sessionRequired gives: the session ended after that check (ADR-063).
		writeAPIError(w, http.StatusUnauthorized, "unauthenticated", "You must be logged in to do that.")
		return
	}
	if errors.Is(err, backup.ErrDataChanged) {
		writeAPIError(w, http.StatusConflict, "restore_data_changed",
			"The data changed while the restore was running, so nothing was restored. Start the restore again.")
		return
	}
	if errors.Is(err, backup.ErrRestoreTooSlow) {
		logger.Error("a restore passed its time limit and was rolled back", "limit", backup.RestoreLimit, "error", err)
		writeAPIError(w, http.StatusConflict, "restore_too_slow",
			"The restore took too long, so it was stopped and nothing was changed. Start it again.")
		return
	}
	if errors.Is(err, backup.ErrUndoGone) {
		writeAPIError(w, http.StatusGone, "restore_undo_unavailable",
			"There is no restore to undo: the data has changed since the last restore.")
		return
	}
	if errors.Is(err, backup.ErrTotalsMismatch) {
		writeAPIError(w, http.StatusUnprocessableEntity, "restore_totals_mismatch",
			"The restored totals did not match the file, so nothing was changed.")
		return
	}
	logger.Error("restoring backup", "error", err)
	writeAPIError(w, http.StatusInternalServerError, "internal_error", "The restore could not be completed - nothing was changed.")
}
