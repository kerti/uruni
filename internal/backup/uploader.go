package backup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"sync"
	"time"

	"github.com/kerti/uruni/internal/offsite"
	"github.com/kerti/uruni/internal/stack"
)

// The off-site uploader (ADR-053, "What uploads" and "Catch-up, not fire-once").
//
// It lives here, beside the dump names it has to read and build; internal/offsite
// is only the transport behind the offsite.Store seam. It reads finished dump
// files and never touches the database: a slow upload cannot hold the one
// connection ADR-004 gives the app.

// remoteListPrefix narrows the bucket listing to what this app writes: every dump
// name starts with it. Foreign files and the connection-test object are ignored by
// ParseRemoteName whether or not they match.
const remoteListPrefix = "uruni-"

// The kinds of result a "Cadangkan sekarang" run ends with.
const (
	ResultNothingNew       = "nothing_new"       // (a) unchanged, and the newest dump is already off-site
	ResultUploadedExisting = "uploaded_existing" // (b) unchanged, but dumps were missing and are now sent
	ResultUploadedFresh    = "uploaded_fresh"    // (c) the fund changed: a fresh dump was written and sent
	ResultFailed           = "failed"            // the run stopped; Category says why
)

// ButtonResult is how the last "Cadangkan sekarang" run ended.
type ButtonResult struct {
	Kind     string // one of the Result constants
	Category string // offsite.Category text, only for ResultFailed
	At       time.Time
}

// OffsiteFailure is the failure the uploader is in the middle of, cleared by the
// next run that ends without one.
type OffsiteFailure struct {
	Category string    // offsite.Category text
	Since    time.Time // the first failed run of this streak
	At       time.Time // the latest failed run
}

// OffsiteStatus is the uploader's whole state, in memory, no file (ADR-053,
// "Status is a line and two /healthz fields"): everything in it is derivable
// from the bucket's listing, which every run refills, so a restart blanks it for
// the few seconds until the boot tick's run finishes.
type OffsiteStatus struct {
	// Running is true while a run is in progress.
	Running bool
	// Pending is true from a "Cadangkan sekarang" press until the run that answers it ends.
	Pending bool
	// Button is how the last button run ended, nil when none has since the start.
	Button *ButtonResult
	// LastOffsiteAt is the instant of the newest daily dump the bucket is known to
	// hold under the current key generation, uploaded by a run or found in its
	// listing. The zero time when none is known.
	LastOffsiteAt time.Time
	// Failure is the current failure streak, nil when the last run ended well.
	Failure *OffsiteFailure
}

// RequestOutcome is what asking for a button run answered.
type RequestOutcome string

// The two answers to RequestBackupNow.
const (
	// RunRequested: the scheduler has been asked for a tick and the run follows.
	RunRequested RequestOutcome = "requested"
	// RunAlreadyPending: an earlier press has not finished; nothing new was asked.
	RunAlreadyPending RequestOutcome = "already_pending"
)

// UploaderConfig is everything an Uploader needs from outside.
type UploaderConfig struct {
	// BackupDir is URUNI_BACKUP_DIR: the dumps are read from it and the encrypted
	// temp file is written in it (under the dumps' temp prefix, so the boot sweep
	// covers a crash).
	BackupDir string
	// SettingsDir is offsite.DirFor(URUNI_DB). Ignored when LoadSettings is set.
	SettingsDir string
	// LoadSettings reads the saved settings, fresh on every run. nil reads
	// SettingsDir. An absent file is the zero Settings and a nil error;
	// offsite.ErrInvalidSettings is a file that cannot be used. Both mean the
	// feature is off.
	LoadSettings func() (offsite.Settings, error)
	// NewStore builds the S3 client for a set of settings. nil is the real client;
	// tests inject a fake behind the same interface.
	NewStore func(offsite.Config) (offsite.Store, error)
	Logger   *slog.Logger
	// Now defaults to time.Now.
	Now func() time.Time
}

// Uploader copies every daily dump the bucket lacks to the bucket, encrypted.
// Run is its goroutine; AfterTick and RunNow() are what it hangs on the scheduler;
// RequestBackupNow and Status are the HTTP layer's.
type Uploader struct {
	cfg UploaderConfig

	// wake holds one remembered signal: one that arrives while a run is in
	// progress is not lost and not queued twice, the run goes again when it ends.
	wake chan struct{}
	// runNow is the scheduler's RunNow, one slot.
	runNow chan struct{}

	// encrypt is offsite.Encrypt; a test swaps in one that does not spend a
	// 128 MiB scrypt derivation per call.
	encrypt func(ctx context.Context, dst io.Writer, src io.Reader, passphrase string) error

	mu      sync.Mutex
	running bool
	pending bool // a press waits for its result
	// tickDone is set when the press's own tick has finished: the next run answers
	// the press. tickWrote and tickErr are how that tick ended.
	tickDone  bool
	tickWrote bool
	tickErr   error
	// pressUploads counts the uploads made since the press, by whichever run made
	// them: an hourly run that was in flight when the button was pressed and sent the
	// backlog still makes the answer "sent", not "nothing new".
	pressUploads int
	// answering is true while the run in flight is the one that answers the press.
	answering bool
	button    *ButtonResult
	lastAt    time.Time
	failure   *OffsiteFailure
	// fingerprint names the destination everything above was learned about (see
	// destinationFingerprint); epoch counts the resets, so a run that straddles one
	// does not write what it learned about the old destination into the new state.
	fingerprint string
	epoch       int
}

func (u *Uploader) currentFingerprint() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.fingerprint
}

// NewUploader builds an Uploader. It starts nothing.
func NewUploader(cfg UploaderConfig) *Uploader {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	if cfg.NewStore == nil {
		cfg.NewStore = func(c offsite.Config) (offsite.Store, error) {
			client, err := offsite.New(c)
			if err != nil {
				return nil, err
			}
			return client, nil
		}
	}
	if cfg.LoadSettings == nil {
		dir := cfg.SettingsDir
		cfg.LoadSettings = func() (offsite.Settings, error) { return offsite.LoadSettings(dir) }
	}
	return &Uploader{cfg: cfg, wake: make(chan struct{}, 1), runNow: make(chan struct{}, 1), encrypt: offsite.Encrypt}
}

// RunNow is the channel for SchedulerHooks.RunNow.
func (u *Uploader) RunNow() <-chan struct{} { return u.runNow }

// AfterTick is SchedulerHooks.AfterTick: it wakes the uploader and returns at once.
//
// It also decides whether the tick that just ended was the one a "Cadangkan
// sekarang" press asked for. The loop is sequential, so that tick is the first one
// to end after the press's request left the channel; while it is still in the
// channel (the press arrived during an ordinary tick, whose end this is) the
// result must wait for the next. Without that, an hourly tick that was already
// running would answer the press with "nothing new" before the press's own tick had
// written its fresh dump. How that tick ended is kept for the answer: whether it
// wrote a dump, and whether it failed to.
func (u *Uploader) AfterTick(r TickResult) {
	u.mu.Lock()
	if u.pending && !u.tickDone && len(u.runNow) == 0 {
		u.tickDone, u.tickWrote, u.tickErr = true, r.WroteDump, r.Err
	}
	u.mu.Unlock()
	u.signal()
}

func (u *Uploader) signal() {
	select {
	case u.wake <- struct{}{}:
	default: // one is remembered already
	}
}

// RequestBackupNow is "Cadangkan sekarang": it asks the scheduler's goroutine for a
// tick (never writes a dump itself) and returns at once, doing no I/O. The caller
// has checked the feature is set up. A press while one is still pending asks
// nothing and says so.
func (u *Uploader) RequestBackupNow() RequestOutcome {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.pending {
		return RunAlreadyPending
	}
	u.pending = true
	u.tickDone, u.tickWrote, u.tickErr, u.pressUploads = false, false, nil, 0
	select {
	case u.runNow <- struct{}{}:
	default: // cannot happen with pending false; harmless if it did
	}
	return RunRequested
}

// SettingsChanged is what a save or a removal of the settings tells the uploader
// (s is what is now stored; the zero Settings after a removal). When the
// destination differs from the one the remembered status was learned about, that
// status is dropped on the spot, so Status and /healthz never answer from the old
// setup; then a run is signalled either way, so a new destination, a new
// passphrase or a corrected key is tried now and not at the next hourly tick.
func (u *Uploader) SettingsChanged(s offsite.Settings) {
	u.adopt(destinationFingerprint(s))
	u.signal()
}

// destinationFingerprint is a hash of what names the bucket and the key
// generation a status was learned under: endpoint, bucket, region, path style,
// access key and N. A hash, so no secret sits in the struct in clear. The
// passphrase is not in it: changing it bumps N. The secret key is not either:
// changing only that moves nothing the status is about. Switched off is "".
func destinationFingerprint(s offsite.Settings) string {
	if s.IsEmpty() {
		return ""
	}
	h := sha256.New()
	for _, part := range []string{s.Endpoint, s.Bucket, s.Region, strconv.FormatBool(s.PathStyle), s.AccessKey, strconv.Itoa(s.KeyGeneration)} {
		_, _ = io.WriteString(h, part)
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// adopt makes fp the destination the status is about. If another destination was
// remembered the whole status goes, the press waiting for an answer included, and
// the epoch moves on. Nothing remembered yet (a boot, or a first setup) has
// nothing to drop, and a press that is waiting must keep waiting. It returns the
// epoch the caller's work belongs to.
func (u *Uploader) adopt(fp string) int {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.fingerprint != fp {
		if u.fingerprint != "" {
			u.lastAt, u.failure, u.button = time.Time{}, nil, nil
			u.pending, u.tickDone, u.tickWrote, u.tickErr, u.pressUploads = false, false, false, nil, 0
			u.epoch++
		}
		u.fingerprint = fp
	}
	return u.epoch
}

func (u *Uploader) noteUpload() {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.pending {
		u.pressUploads++
	}
}

// Status is a copy of the uploader's state.
func (u *Uploader) Status() OffsiteStatus {
	u.mu.Lock()
	defer u.mu.Unlock()
	st := OffsiteStatus{Running: u.running, Pending: u.pending, LastOffsiteAt: u.lastAt}
	if u.button != nil {
		b := *u.button
		st.Button = &b
	}
	if u.failure != nil {
		f := *u.failure
		st.Failure = &f
	}
	return st
}

// Run is the uploader's goroutine: one run at a time, each after a signal. It
// returns when ctx is cancelled, after the run in flight has stopped: the PUT in
// flight is cancelled through ctx and its temp file removed.
func (u *Uploader) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-u.wake:
		}
		if ctx.Err() != nil {
			return
		}
		u.safeRun(ctx)
	}
}

// safeRun is one run behind a recover: this goroutine sits outside chi's Recoverer,
// so an unrecovered panic would take the process down.
func (u *Uploader) safeRun(ctx context.Context) {
	defer func() {
		v := recover()
		if v == nil {
			return
		}
		u.cfg.Logger.Error("off-site upload run panicked", "panic", stack.Describe(v), "stack", stack.WithoutArgs(debug.Stack()))
		u.mu.Lock()
		defer u.mu.Unlock()
		u.running = false
		// A press this run was answering must not wait for ever: it is told the
		// run failed, which is true, and not why (the panic is the operator's).
		if u.answering && u.pending {
			u.pending = false
			u.button = &ButtonResult{Kind: ResultFailed, Category: string(offsite.CategoryOther), At: u.cfg.Now()}
		}
		u.answering = false
	}()
	u.runOnce(ctx)
}

// runResult is what one catch-up found and did.
type runResult struct {
	off         bool // no usable settings: nothing was done
	interrupted bool // ctx ended the run
	generation  int
	// known is the newest daily dump the bucket is known to hold under the current
	// generation (the zero time when it holds none); listed is false when the
	// listing never succeeded, which leaves what was known before as it was.
	known    time.Time
	listed   bool
	uploaded int
	// epoch is the uploader's epoch once this run adopted its destination; a
	// different one at the end means the settings were replaced meanwhile.
	epoch    int
	err      error
	category offsite.Category
}

func (u *Uploader) runOnce(ctx context.Context) {
	u.mu.Lock()
	u.running = true
	answer := u.pending && u.tickDone
	tickWrote, tickErr := u.tickWrote, u.tickErr
	if answer {
		u.tickDone, u.answering = false, true
	}
	u.mu.Unlock()

	res := u.catchUp(ctx)

	u.mu.Lock()
	defer u.mu.Unlock()
	u.running, u.answering = false, false
	if res.interrupted || res.epoch != u.epoch {
		// Shutdown, or the settings were replaced while this ran: what it learned is
		// about a destination that is no longer the saved one, and the replacement
		// signalled a run of its own.
		return
	}
	if res.off {
		// adopt("") dropped whatever was remembered; a press this run answers has
		// nothing to be told (the handler refuses a press when nothing is set up),
		// and must not stay pending for ever.
		if answer {
			u.pending = false
		}
		return
	}
	now := u.cfg.Now()
	if res.listed {
		u.lastAt = res.known
	}
	if res.err != nil {
		if u.failure == nil {
			u.failure = &OffsiteFailure{Since: now}
		}
		u.failure.Category, u.failure.At = string(res.category), now
	} else {
		u.failure = nil
	}
	if !answer || !u.pending {
		return
	}
	u.pending = false
	// (c) the press's own tick wrote a dump and the run held it in the bucket; (b)
	// that tick wrote nothing and something was sent since the press; (a) neither.
	// A local failure of the tick is the button's failure alone: it never reaches
	// the off-site failure line above.
	switch {
	case tickErr != nil:
		u.button = &ButtonResult{Kind: ResultFailed, Category: string(offsite.CategoryOther), At: now}
	case res.err != nil:
		u.button = &ButtonResult{Kind: ResultFailed, Category: string(res.category), At: now}
	case tickWrote:
		u.button = &ButtonResult{Kind: ResultUploadedFresh, At: now}
	case u.pressUploads > 0:
		u.button = &ButtonResult{Kind: ResultUploadedExisting, At: now}
	default:
		u.button = &ButtonResult{Kind: ResultNothingNew, At: now}
	}
}

// catchUp is the run: settings, the listing, and an upload for every local daily
// dump the bucket lacks under the current generation, newest first. The first
// failure of the network or the provider ends it (one failed object is almost never
// specific to that object); the next tick is the retry. No backoff inside a run.
func (u *Uploader) catchUp(ctx context.Context) runResult {
	log := u.cfg.Logger
	s, err := u.cfg.LoadSettings()
	switch {
	case errors.Is(err, offsite.ErrInvalidSettings):
		log.Warn("off-site backups are off: the settings file cannot be used, so nothing was uploaded", "error", err)
		return runResult{off: true, epoch: u.adopt("")}
	case err != nil:
		log.Warn("off-site settings could not be read, so nothing was uploaded", "error", err)
		return runResult{err: err, category: offsite.CategoryOther, epoch: u.adopt(u.currentFingerprint())}
	case s.IsEmpty() || s.KeyGeneration < 1:
		return runResult{off: true, epoch: u.adopt("")}
	}
	// What this run learns is about the destination the settings name now.
	res := runResult{generation: s.KeyGeneration, epoch: u.adopt(destinationFingerprint(s))}

	store, err := u.cfg.NewStore(s.Config())
	if err != nil {
		log.Error("the saved off-site settings were refused by the client", "error", err)
		return u.fail(res, err)
	}

	local, err := localDailyDumps(u.cfg.BackupDir)
	if err != nil {
		log.Warn("off-site upload could not read the backup directory", "error", err)
		return u.fail(res, err)
	}

	started := time.Now()
	objects, err := store.List(ctx, offsite.ListOptions{Prefix: remoteListPrefix})
	if err != nil {
		return u.failCall(ctx, res, "", "ListObjectsV2", started, err)
	}
	res.listed = true
	have := map[string]bool{}
	for _, o := range objects {
		d, n, ok := ParseRemoteName(o.Key)
		if !ok || n != s.KeyGeneration || d.Kind != KindDaily {
			continue
		}
		have[d.Name] = true
		if d.When.After(res.known) {
			res.known = d.When
		}
	}

	for _, d := range local { // newest first
		if have[d.Name] {
			continue
		}
		key, ok := BuildRemoteName(d.Name, s.KeyGeneration)
		if !ok {
			continue
		}
		started := time.Now()
		size, err := u.upload(ctx, store, s.Passphrase, d.Name, key)
		switch {
		case errors.Is(err, errDumpGone):
			log.Debug("a dump was pruned before it could be uploaded, skipping it", "name", d.Name)
			continue
		case err != nil:
			return u.failCall(ctx, res, d.Name, "PutObject", started, err)
		}
		res.uploaded++
		u.noteUpload()
		if d.When.After(res.known) {
			res.known = d.When
		}
		log.Info("uploaded a backup off-site", "name", d.Name, "call", "PutObject", "bytes", size, "duration", time.Since(started).String())
	}
	return res
}

// fail ends a run with err, outside the cases that a context decides.
func (u *Uploader) fail(res runResult, err error) runResult {
	res.err, res.category = err, offsite.CategoryOf(err)
	return res
}

// failCall ends a run on a failed call. A cancelled ctx is shutdown, not a
// failure; anything else is logged with the dump's name, the call, the numeric
// status, the S3 Code, the category and the duration, and nothing a provider wrote.
func (u *Uploader) failCall(ctx context.Context, res runResult, dump, call string, started time.Time, err error) runResult {
	if ctx.Err() != nil {
		u.cfg.Logger.Info("off-site upload interrupted by shutdown", "call", call)
		res.interrupted = true
		return res
	}
	res.err, res.category = err, offsite.CategoryOf(err)
	attrs := []any{"call", call, "category", string(res.category), "duration", time.Since(started).String()}
	if dump != "" {
		attrs = append(attrs, "name", dump)
	}
	var oe *offsite.Error
	if errors.As(err, &oe) {
		attrs = append(attrs, "status", oe.Status, "code", oe.Code)
	}
	// offsite.Error's text is made safe to log (see its doc): never a credential, a
	// signed header or a provider's message. Any other error here is local (the
	// disk, the encryption) and holds none of them either.
	attrs = append(attrs, "error", err)
	u.cfg.Logger.Warn("off-site upload failed", attrs...)
	return res
}

// errDumpGone is upload's answer for a dump pruned between the listing and the open.
var errDumpGone = errors.New("backup: dump no longer on disk")

// upload encrypts one dump to a 0600 temp file in the backup directory, hashing as
// it writes, and PUTs it. The temp file is removed on every path; a crash leaves
// it under tempPrefix, which the boot sweep clears. It returns the object's size.
func (u *Uploader) upload(ctx context.Context, store offsite.Store, passphrase, dumpName, key string) (int64, error) {
	//nolint:gosec // dumpName came from ListDumps, which only returns names matching dumpNamePattern
	src, err := os.Open(filepath.Join(u.cfg.BackupDir, dumpName))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, errDumpGone
		}
		return 0, fmt.Errorf("backup: opening %s: %w", dumpName, err)
	}
	defer func() { _ = src.Close() }()

	tmp, err := os.CreateTemp(u.cfg.BackupDir, tempPrefix+"*") // 0600
	if err != nil {
		return 0, fmt.Errorf("backup: creating the encrypted temp file: %w", err)
	}
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
	}()

	h := sha256.New()
	counted := &countingWriter{w: io.MultiWriter(tmp, h)}
	if err := u.encrypt(ctx, counted, src, passphrase); err != nil {
		return 0, err
	}
	if err := store.Put(ctx, key, tmp, counted.n, hex.EncodeToString(h.Sum(nil))); err != nil {
		return 0, err
	}
	return counted.n, nil
}

type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// localDailyDumps is every dump of kind daily in dir, newest first. Pre-restore
// dumps never upload, and the pre-upgrade .sqlite snapshots do not match the dump
// pattern at all.
func localDailyDumps(dir string) ([]DumpInfo, error) {
	all, err := ListDumps(dir)
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, d := range all {
		if d.Kind == KindDaily {
			out = append(out, d)
		}
	}
	return out, nil
}

// NewestDailyDump is the instant of the newest local daily dump, for /healthz.
func NewestDailyDump(dir string) (time.Time, bool) {
	local, err := localDailyDumps(dir)
	if err != nil || len(local) == 0 {
		return time.Time{}, false
	}
	return local[0].When, true
}
