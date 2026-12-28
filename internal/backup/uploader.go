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

// refreshAfter is how old the bucket's copy of the newest dump may get, by its
// LastModified against this server's clock, before a run uploads it again under the
// same name (ADR-056, "Keep the bucket's newest copy fresh"). With the lifecycle rule
// at 30 days or more (SELF-HOSTING.md) that leaves the operator at least 23 days.
const refreshAfter = 7 * 24 * time.Hour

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
// the few seconds until the boot listing (ListAtBoot) finishes. The one exception
// is when a run of failures began, which the streak file keeps (streak.go).
type OffsiteStatus struct {
	// Running is true while a run is in progress.
	Running bool
	// Pending is true from a "Cadangkan sekarang" press until the run that answers it ends.
	Pending bool
	// Button is how the last button run ended, nil when none has since the start.
	Button *ButtonResult
	// LastOffsiteAt is the instant of the newest scheduled or manual dump the bucket is
	// known to hold under the current key generation, uploaded by a run or found in
	// its listing, read from the dump's name and never from LastModified. A name dated
	// later than the app's clock is ignored. The zero time when none is known.
	LastOffsiteAt time.Time
	// Failure is the current failure streak, nil when the last run ended well.
	Failure *OffsiteFailure
}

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
	// Notify is told when the off-site failure streak has lasted long enough to alert
	// about, and when an alerted streak ends (ADR-058 section 3). nil sends nothing; the
	// streak file (SettingsDir) is kept either way. It is called on the uploader's own
	// goroutine, outside the status lock, so a slow relay holds up the next run and
	// nothing else.
	Notify OffsiteNotifier
	// Prove reads a dump in full and checks it against its name before it is
	// uploaded or refreshed (ADR-065); a damaged one is moved aside and answered
	// with ErrDumpDamaged. nil is ProveDump on BackupDir; tests over hand-made
	// dump files pass one that accepts them.
	Prove func(name string) error
}

// OffsiteNotifier is what the uploader needs of the alert mails (internal/alerts).
type OffsiteNotifier interface {
	// OffsiteFailing sends the alert for a streak that began at since, naming the
	// failure category, and reports whether at least one recipient's send was accepted
	// (M3: only then does the streak count as alerted). With mail off, or no one to tell,
	// it is false.
	OffsiteFailing(ctx context.Context, since time.Time, category string) bool
	// OffsiteRecovered sends the recovery mail for a streak that ended at at, and reports
	// whether it is done with: true once a recipient's send was accepted or there is no
	// one to tell, false with mail off or every send refused, so the next good run tries
	// again (M3, applied to the recovery mail by the maintainer on #1013).
	OffsiteRecovered(ctx context.Context, at time.Time) bool
}

// Uploader copies every scheduled and manual dump the bucket lacks to the bucket,
// encrypted. Run is its goroutine; AfterTick is what it hangs on the scheduler;
// PressRequested and Status are the HTTP layer's.
type Uploader struct {
	cfg UploaderConfig

	// wake holds one remembered signal: one that arrives while a run is in
	// progress is not lost and not queued twice, the run goes again when it ends.
	wake chan struct{}
	// full and list say what the remembered signal is for, so two signals that
	// collapse into one are never answered by the smaller run. full is a run that
	// uploads: a pass's end, a press, a settings save. list is the boot's listing
	// alone (ListAtBoot). A run clears both as it starts and is full when full was
	// set, a listing only when only list was. Guarded by mu.
	full, list bool

	// encrypt is offsite.Encrypt; a test swaps in one that does not spend a
	// 128 MiB scrypt derivation per call.
	encrypt func(ctx context.Context, dst io.Writer, src io.Reader, passphrase string) error

	mu      sync.Mutex
	running bool
	pending bool // a press waits for its result
	// pressGen is the id of the latest press that armed a tick (Presses numbers them in
	// arming order). AfterTick takes only that tick's end as the press's, and a run
	// answers only the press that was pending when it started: if another armed meanwhile, the run's view of the
	// bucket predates that press's own dump, and it cannot say (a) or (c) truthfully.
	pressGen int
	// tickDone is set when the press's own tick has finished: the next run to start
	// answers the press. tickWrote and tickErr are how that tick ended.
	tickDone  bool
	tickWrote bool
	tickErr   error
	// streakWrote is set when a press re-arms while an earlier one is still
	// pending and an earlier press's tick wrote a dump: the answer keeps it, so a
	// second press after a first that wrote is still (c) (ADR-056, settled with
	// Afloat). pressUploads likewise counts from the first press of the streak.
	streakWrote bool
	// pressUploads counts the uploads made since the press, by whichever run made
	// them: a pass's run that was in flight when the button was pressed and sent the
	// backlog still makes the answer "sent", not "nothing new".
	pressUploads int
	button       *ButtonResult
	lastAt       time.Time
	failure      *OffsiteFailure
	// held is the set of dump names the bucket is known to hold under the current key
	// generation: the last successful listing plus this uploader's own uploads since
	// (the Cadangan list's "di server ini dan di luar"). It is nil until the first
	// listing succeeds after a start, and dropped with the destination.
	held map[string]bool
	// fingerprint names the destination everything above was learned about (see
	// destinationFingerprint); epoch counts the resets, so a run that straddles one
	// does not write what it learned about the old destination into the new state.
	fingerprint string
	epoch       int

	// streakMu orders every read-modify-write of the streak file against a Remove's
	// delete: both take it, and a write re-checks under it that the streak on disk is
	// still the one it read, so a run that began before a Remove can never put the
	// file back after it.
	streakMu sync.Mutex
	// alertedSince and recoveredSince name, by its start, the last streak whose alert
	// and whose recovery mail were accepted. The file says so too, but a data folder
	// that cannot be written (a full disk) would otherwise send the same mail again
	// at every pass. Touched only by the run goroutine.
	alertedSince, recoveredSince time.Time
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
	if cfg.Prove == nil {
		dir, logger := cfg.BackupDir, cfg.Logger
		cfg.Prove = func(name string) error { return ProveDump(dir, name, logger) }
	}
	return &Uploader{cfg: cfg, wake: make(chan struct{}, 1), encrypt: offsite.Encrypt}
}

// AfterTick is SchedulerHooks.AfterTick: it wakes the uploader and returns at once.
//
// It also records how the press's own tick ended. Only the tick of the latest armed
// press counts: a pass that was running when the button was pressed ends first
// and must not answer, or "nothing new" would be said before the press's own tick had
// written its dump; and a press that arrived while an earlier press tick was running
// armed a later tick, so the earlier tick's end (which may have checked for changes
// before the newest entry) is not its answer. The id the scheduler carries from
// PressRequested into the TickResult is how the two are told apart.
func (u *Uploader) AfterTick(r TickResult) {
	u.mu.Lock()
	if r.Press && r.PressID == u.pressGen && u.pending && !u.tickDone {
		u.tickDone, u.tickWrote, u.tickErr = true, r.WroteDump, r.Err
	} else if r.Press && r.PressID < u.pressGen && u.pending && r.WroteDump {
		// An earlier press's tick, ending after a re-arm: it never answers, but the
		// dump it wrote belongs to the streak (streakWrote).
		u.streakWrote = true
	}
	u.mu.Unlock()
	u.signal()
}

// ListAtBoot is serve's one boot-time ask of the uploader (ADR-057 section 3):
// list the bucket now, and upload nothing. A boot waits for the scheduler's set
// minute for everything else (the backups, the uploads and the 7-day refresh),
// but the status line and /healthz's last_offsite_at need only the listing, which
// takes no scrypt, so they are right within seconds of the start. The listing
// takes no run number and answers no press: a press made meanwhile is answered
// by the next full run, which the press's own tick starts at once (AfterTick).
// Call it before Run starts.
func (u *Uploader) ListAtBoot() {
	u.mu.Lock()
	u.list = true
	u.mu.Unlock()
	u.wakeOnce()
}

// signal asks for a full run: one that uploads.
func (u *Uploader) signal() {
	u.mu.Lock()
	u.full = true
	u.mu.Unlock()
	u.wakeOnce()
}

func (u *Uploader) wakeOnce() {
	select {
	case u.wake <- struct{}{}:
	default: // one is remembered already
	}
}

// PressRequested is what a "Cadangkan sekarang" press that arms a new tick tells the
// uploader (Presses.Press's onArm, with the arming's id), with off-site set up: the press is pending, and
// the last button result is cleared before anything answers, so the Cadangan card
// waits for pending to clear and reads whatever button then holds. Nothing here does
// I/O. Everything the previous press had gathered goes with it: this press is
// answered by a run that starts after its own tick has ended.
func (u *Uploader) PressRequested(id int) {
	u.mu.Lock()
	defer u.mu.Unlock()
	streakWrote, uploads := false, 0
	if u.pending {
		streakWrote, uploads = u.tickWrote || u.streakWrote, u.pressUploads
	}
	u.pending = true
	u.button = nil
	u.pressGen = id
	u.tickDone, u.tickWrote, u.tickErr = false, false, nil
	u.streakWrote, u.pressUploads = streakWrote, uploads
}

// SettingsChanged is what a save or a removal of the settings tells the uploader
// (s is what is now stored; the zero Settings after a removal). When the
// destination differs from the one the remembered status was learned about, that
// status is dropped on the spot, so Status and /healthz never answer from the old
// setup. A save then signals a run, so a new destination, a new passphrase or a
// corrected key is tried now and not at the next pass. A removal signals
// nothing (ADR-057 section 5): with no destination there is nothing to try.
func (u *Uploader) SettingsChanged(s offsite.Settings) {
	u.adopt(destinationFingerprint(s))
	if !s.HasDestination() {
		// Remove ends the streak with no mail (M2): there is no destination to have
		// been failing. A change of destination, key or passphrase does not come here.
		u.endStreak()
		return
	}
	// Maintainer's ruling, 2026-12-25 (#1007): a save keeps starting a full run at
	// once, off the set minute. A save is a person's action, like the press, not the
	// reboot burst the set minute exists to spread (ADR-057 section 3).
	u.signal()
}

// destinationFingerprint is a hash of what names the bucket and the key
// generation a status was learned under: endpoint, bucket, region, path style,
// access key and N. A hash, so no secret sits in the struct in clear. The
// passphrase is not in it: changing it bumps N. The secret key is not either:
// changing only that moves nothing the status is about. Switched off is "".
func destinationFingerprint(s offsite.Settings) string {
	if !s.HasDestination() {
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
// remembered the whole status goes and the epoch moves on; a press waiting for an
// answer is told it failed (category other), since the bucket it was to be sent to is
// not the one saved now, and it must not wait for ever. Nothing remembered yet (a boot, or a first setup) has
// nothing to drop, and a press that is waiting must keep waiting. It returns the
// epoch the caller's work belongs to.
func (u *Uploader) adopt(fp string) int {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.fingerprint != fp {
		u.held = nil
		// Any change of destination drops what was learned about the old one, a
		// button left over from it included (so a later setup never opens on a stale
		// answer). A press still pending is answered failed when another destination
		// replaced its own, and dropped when nothing is set any more: the status is
		// blank then, as ADR-056 settled with Afloat.
		pendingWas := u.pending
		u.button = nil
		if u.fingerprint != "" {
			u.lastAt, u.failure = time.Time{}, nil
			if pendingWas && fp != "" {
				u.button = &ButtonResult{Kind: ResultFailed, Category: string(offsite.CategoryOther), At: u.cfg.Now()}
			}
			u.pending, u.tickDone, u.tickWrote, u.tickErr, u.pressUploads = false, false, false, nil, 0
			u.streakWrote = false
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

// Held reports whether the bucket is known to hold the dump called name under the
// current key generation, from the last successful listing and the uploads since.
// False before the first listing after a start, after the destination changed, and
// with off-site backups not set up.
func (u *Uploader) Held(name string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.held[name]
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
		u.mu.Lock()
		listOnly := u.list && !u.full
		u.full, u.list = false, false
		u.mu.Unlock()
		u.safeRun(ctx, listOnly)
	}
}

// safeRun is one run behind a recover: this goroutine sits outside chi's Recoverer,
// so an unrecovered panic would take the process down. The run's own finaliser
// (runOnce) has already freed a press by the time this sees the panic.
func (u *Uploader) safeRun(ctx context.Context, listOnly bool) {
	defer func() {
		if v := recover(); v != nil {
			u.cfg.Logger.Error("off-site upload run panicked", "panic", stack.Describe(v), "stack", stack.WithoutArgs(debug.Stack()))
		}
	}()
	u.runOnce(ctx, listOnly)
}

// runResult is what one catch-up found and did.
type runResult struct {
	off         bool // no usable settings: nothing was done
	interrupted bool // ctx ended the run
	generation  int
	// known is the newest scheduled or manual dump the bucket is known to hold under the
	// current generation, by name and no later than now (the zero time when it holds
	// none); listed is false when the listing never succeeded, which leaves what was
	// known before as it was.
	known    time.Time
	listed   bool
	held     map[string]bool // names held in the bucket under the current generation; set with listed
	uploaded int
	// epoch is the uploader's epoch once this run adopted its destination; a
	// different one at the end means the settings were replaced meanwhile.
	epoch    int
	err      error
	category offsite.Category
	// noDestination is set when the settings file holds no destination at all: the
	// failure streak, if one is on disk, has nothing left to be about.
	noDestination bool
	// streakSince is the saved streak's start for a failed run, so the status line says
	// when the failures began and not when this process last saw one (M4). Zero when
	// there is no streak file to read (no SettingsDir, or it could not be written).
	streakSince time.Time
}

// runOnce is one run. Whatever happens in it, a press it was to answer is answered
// before it ends (the deferred finaliser): an unreadable settings file, a Save or
// Remove that replaced the destination mid-run, a shutdown or a recovered panic all
// answer it failed, category other. pending never sticks.
//
// listOnly is the boot's listing (ListAtBoot): it fills the status and uploads
// nothing, and it never answers a press or touches the press's bookkeeping, so
// the full run the press's own tick signals still finds everything as it was.
func (u *Uploader) runOnce(ctx context.Context, listOnly bool) {
	res, finished := u.runRecorded(ctx, listOnly)
	if finished {
		// Outside u.mu and after a waiting press was answered: a mail waits on a relay.
		u.afterRun(ctx, res, listOnly)
	}
}

// runRecorded is the run itself, up to and including recording it in the status. It
// reports what the run found, and whether it finished (a panic does not return).
func (u *Uploader) runRecorded(ctx context.Context, listOnly bool) (runResult, bool) {
	u.mu.Lock()
	u.running = true
	// Only a full run that starts after the press's own tick has ended answers it.
	answer := !listOnly && u.pending && u.tickDone
	gen := u.pressGen
	tickWrote, tickErr := u.tickWrote || u.streakWrote, u.tickErr
	if answer {
		u.tickDone = false
	}
	u.mu.Unlock()

	var res runResult
	finished := false
	defer func() {
		u.mu.Lock()
		defer u.mu.Unlock()
		u.running = false
		if finished {
			u.record(res, answer && u.pressGen == gen, tickWrote, tickErr)
		}
		if answer && u.pending && u.pressGen == gen {
			u.pending = false
			u.button = &ButtonResult{Kind: ResultFailed, Category: string(offsite.CategoryOther), At: u.cfg.Now()}
		}
	}()
	res = u.catchUp(ctx, listOnly)
	res.streakSince = u.noteFailure(res)
	finished = true
	return res, true
}

// record applies a finished run to the status, with u.mu held. answer is true when
// this run is the one that answers the pending press.
func (u *Uploader) record(res runResult, answer bool, tickWrote bool, tickErr error) {
	if res.interrupted || res.epoch != u.epoch {
		// Shutdown, or the settings were replaced while this ran: what it learned is
		// about a destination that is no longer the saved one, and the replacement
		// signalled a run of its own.
		return
	}
	if res.off {
		// adopt("") dropped whatever was remembered; the finaliser answers a press.
		return
	}
	now := u.cfg.Now()
	if res.listed {
		u.lastAt = res.known
		u.held = res.held
	}
	if res.err != nil {
		if u.failure == nil {
			// The streak's saved start when there is one (M4): a restart, or a change of
			// destination, does not make the failures begin again.
			since := now
			if !res.streakSince.IsZero() {
				since = res.streakSince
			}
			u.failure = &OffsiteFailure{Since: since}
		}
		u.failure.Category, u.failure.At = string(res.category), now
	} else {
		u.failure = nil
	}
	if !answer || !u.pending {
		return
	}
	u.pending, u.streakWrote = false, false
	// (c) the press's own tick (or an earlier press's, before a re-arm) wrote a dump and the run held it in the bucket; (b)
	// that tick wrote nothing and something was sent since the press; (a) neither.
	// A refresh of the newest copy is not a send (ADR-056): a run that only
	// refreshed is still (a). A local failure of the tick is the button's failure
	// alone: it never reaches the off-site failure line above.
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

// catchUp is the run: settings, the listing, an upload for every local scheduled or
// manual dump the bucket lacks under the current generation, newest first, and then
// the refresh of the newest copy if the bucket's has gone stale. The first
// failure of the network or the provider ends it (one failed object is almost never
// specific to that object); the next tick is the retry. No backoff inside a run.
//
// With listOnly it stops after the listing: it reads no local dump and uploads and
// refreshes nothing, so it needs no scrypt and the status is right within seconds
// of a boot (ListAtBoot).
func (u *Uploader) catchUp(ctx context.Context, listOnly bool) runResult {
	log := u.cfg.Logger
	s, err := u.cfg.LoadSettings()
	switch {
	case errors.Is(err, offsite.ErrInvalidSettings):
		log.Warn("off-site backups are off: the settings file cannot be used, so nothing was uploaded", "error", err)
		return runResult{off: true, epoch: u.adopt("")}
	case err != nil:
		log.Warn("off-site settings could not be read, so nothing was uploaded", "error", err)
		return runResult{err: err, category: offsite.CategoryOther, epoch: u.adopt(u.currentFingerprint())}
	case !s.HasDestination() || s.KeyGeneration < 1:
		return runResult{off: true, noDestination: !s.HasDestination(), epoch: u.adopt("")}
	}
	// What this run learns is about the destination the settings name now.
	res := runResult{generation: s.KeyGeneration, epoch: u.adopt(destinationFingerprint(s))}

	store, err := u.cfg.NewStore(s.Config())
	if err != nil {
		log.Error("the saved off-site settings were refused by the client", "error", err)
		return u.fail(res, err)
	}

	var local []DumpInfo
	if !listOnly {
		local, err = localUploadableDumps(u.cfg.BackupDir)
		if err != nil {
			log.Warn("off-site upload could not read the backup directory", "error", err)
			return u.fail(res, err)
		}
	}

	started := time.Now()
	objects, err := store.List(ctx, offsite.ListOptions{Prefix: RemoteNamePrefix})
	if err != nil {
		return u.failCall(ctx, res, "", "ListObjectsV2", started, err)
	}
	res.listed = true
	now := u.cfg.Now()
	have := map[string]time.Time{} // dump name -> the object's LastModified, under the current generation
	res.held = map[string]bool{}
	for _, o := range objects {
		d, n, ok := ParseRemoteName(o.Key)
		if !ok || n != s.KeyGeneration || !uploadsOffsite(d.Kind) {
			continue
		}
		have[d.Name] = o.LastModified
		res.held[d.Name] = true
		res.noteKnown(d.When, now)
	}
	if listOnly {
		return res
	}

	for _, d := range local { // newest first
		if _, held := have[d.Name]; held {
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
		case errors.Is(err, ErrDumpDamaged):
			// Moved aside and logged by Prove; never sent. The next scheduled pass
			// writes a fresh dump of the same state, which this loop then sends.
			continue
		case err != nil:
			return u.failCall(ctx, res, d.Name, "PutObject", started, err)
		}
		res.uploaded++
		res.held[d.Name] = true
		u.noteUpload()
		res.noteKnown(d.When, now)
		log.Info("uploaded a backup off-site", "name", d.Name, "call", "PutObject", "bytes", size, "duration", time.Since(started).String())
	}

	// Keep the newest copy fresh (ADR-056): the bucket's lifecycle rule counts from
	// the object's last write, so a fund that never changes would let its only
	// off-site copy age out. The same name, the same plaintext, fresh age ciphertext;
	// no local dump, no extra slot, no delete. By the server's clock, so a skewed
	// provider clock is irrelevant at a threshold of days. An object with no
	// LastModified is left alone rather than refreshed on every run.
	// The newest by the same clamped rule as last_offsite_at: a name dated later
	// than now (a clock that jumped ahead) is neither counted nor refreshed.
	var newest DumpInfo
	if dated := DatedBy(local, now); len(dated) > 0 {
		newest = dated[0]
	}
	if newest.Name != "" {
		if modified, held := have[newest.Name]; held && !modified.IsZero() && now.Sub(modified) > refreshAfter {
			if key, ok := BuildRemoteName(newest.Name, s.KeyGeneration); ok {
				started := time.Now()
				size, err := u.upload(ctx, store, s.Passphrase, newest.Name, key)
				switch {
				case errors.Is(err, errDumpGone):
					log.Debug("a dump was pruned before it could be refreshed, skipping it", "name", newest.Name)
				case errors.Is(err, ErrDumpDamaged):
					// Never put over the bucket's good copy of the same name (ADR-065).
				case err != nil:
					return u.failCall(ctx, res, newest.Name, "PutObject", started, err)
				default:
					// Not noteUpload, and not res.uploaded: a refresh sends nothing new.
					log.Info("refreshed the newest backup off-site", "name", newest.Name, "call", "PutObject", "bytes", size, "duration", time.Since(started).String())
				}
			}
		}
	}
	return res
}

// noteKnown records that the bucket holds the dump dated when, unless that name is
// dated later than now (clock trouble, or an object someone put in the bucket): the
// dump is still listed and restorable, but the status must never claim a backup
// newer than the app's own clock.
func (r *runResult) noteKnown(when, now time.Time) {
	if when.After(now) {
		return
	}
	if when.After(r.known) {
		r.known = when
	}
}

// uploadsOffsite reports whether dumps of this kind go to the bucket (ADR-053, ADR-056):
// the scheduled dump (the boot dump included) and the manual one. A pre-restore dump is a
// short-lived undo point and a pre-upgrade snapshot is not a dump at all; neither
// belongs in a bucket kept for history.
func uploadsOffsite(k Kind) bool { return k == KindScheduled || k == KindManual }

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
	if err := u.cfg.Prove(dumpName); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, errDumpGone
		}
		return 0, err
	}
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

// localUploadableDumps is every dump of a kind that uploads (scheduled and manual) in
// dir, newest first.
func localUploadableDumps(dir string) ([]DumpInfo, error) {
	all, err := ListDumps(dir)
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, d := range all {
		if uploadsOffsite(d.Kind) {
			out = append(out, d)
		}
	}
	return out, nil
}

// NewestUploadableDump is the instant of the newest local scheduled or manual dump that
// is not dated later than now, for
// /healthz: the same set of dumps LastOffsiteAt is about, so that when the two are
// equal the newest dump is off-site.
func NewestUploadableDump(dir string, now time.Time) (time.Time, bool) {
	d, ok, err := NewestSendableDump(dir, now)
	return d.When, ok && err == nil
}

// currentEpoch is the destination epoch as it stands now.
func (u *Uploader) currentEpoch() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.epoch
}

// live reports whether a run's findings are still about the saved destination: not
// interrupted, not off, and no change of destination since it began.
func (u *Uploader) live(res runResult) bool {
	return !res.interrupted && !res.off && res.epoch == u.currentEpoch()
}

// noteFailure is the first half of the streak, run for every finished run before the
// status records it: a failed run makes sure the streak is on disk and returns its
// start; a run that found no destination at all drops the streak. It reads and writes
// only the streak file, so it holds no status lock. A streak that cannot be written
// is logged and the run goes on with the in-memory failure alone, as before: a
// backup run is never failed by its own bookkeeping.
func (u *Uploader) noteFailure(res runResult) time.Time {
	dir := u.cfg.SettingsDir
	if dir == "" {
		return time.Time{}
	}
	if res.noDestination && !res.interrupted && res.epoch == u.currentEpoch() {
		u.endStreak()
		return time.Time{}
	}
	if res.err == nil || !u.live(res) {
		return time.Time{}
	}
	u.streakMu.Lock()
	defer u.streakMu.Unlock()
	if res.epoch != u.currentEpoch() {
		return time.Time{}
	}
	s, ok, err := LoadStreak(dir)
	if err != nil {
		u.cfg.Logger.Warn("the off-site failure streak could not be read", "error", err)
		return time.Time{}
	}
	if ok && !u.recoveredSince.Equal(s.Since) {
		now := u.cfg.Now().UTC().Truncate(time.Second)
		if s.RecoveredAt.IsZero() && !s.Since.After(now) {
			return s.Since
		}
		// The streak goes on, counted from now, its mark kept, in two cases. One written
		// while the clock was ahead: left alone, the alert would wait until the real time
		// caught up. And one whose recovery mail is still owed (#1033): people were told
		// that off-site is failing and never that it worked again, so what they know is
		// true once more. No second alert goes, and the recovery mail goes when it works.
		if u.alertedSince.Equal(s.Since) {
			u.alertedSince = now
		}
		s.Since, s.RecoveredAt = now, time.Time{}
		if err := SaveStreak(dir, s); err != nil {
			u.cfg.Logger.Warn("the off-site failure streak could not be saved", "error", err)
		}
		return s.Since
	}
	s = Streak{Since: u.cfg.Now().UTC().Truncate(time.Second)}
	if err := SaveStreak(dir, s); err != nil {
		u.cfg.Logger.Warn("the off-site failure streak could not be saved", "error", err)
		return time.Time{}
	}
	return s.Since
}

// endStreak removes the streak file with no mail: Remove, or a settings file that
// holds no destination (M2). Safe with no SettingsDir.
func (u *Uploader) endStreak() {
	dir := u.cfg.SettingsDir
	if dir == "" {
		return
	}
	u.streakMu.Lock()
	defer u.streakMu.Unlock()
	if err := RemoveStreak(dir); err != nil {
		u.cfg.Logger.Warn("the off-site failure streak could not be removed", "error", err)
	}
}

// afterRun is the second half of the streak, once the status has recorded the run:
// the alert for a streak that has lasted long enough, and the recovery mail for an
// alerted one that has ended. listOnly is the boot's listing, which uploads nothing
// and so never ends a streak (it can only start or extend one, through noteFailure).
//
// The alert goes once per streak: the saved mark moves only when a recipient's send
// was accepted, so a pass that finds no one to tell, or a relay that refuses, tries
// again at the next one (M3). With no Notify, or mail off (the notifier says false),
// nothing is sent and the mark stays: a streak that crossed the line while mail was
// off alerts at the first failing run once mail is on, if it is still failing.
func (u *Uploader) afterRun(ctx context.Context, res runResult, listOnly bool) {
	dir := u.cfg.SettingsDir
	if dir == "" || !u.live(res) {
		return
	}
	now := u.cfg.Now()
	switch {
	case res.err != nil:
		s, ok, err := LoadStreak(dir)
		if err != nil || !ok || s.Alerted || !s.RecoveredAt.IsZero() {
			return
		}
		if !u.alertedSince.Equal(s.Since) {
			if now.Sub(s.Since) < OffsiteAlertAfter || u.cfg.Notify == nil || !u.cfg.Notify.OffsiteFailing(ctx, s.Since, string(res.category)) {
				return
			}
			u.alertedSince = s.Since
		}
		s.Alerted = true
		u.saveStreak(s)
	case !listOnly:
		s, ok, err := LoadStreak(dir)
		if err != nil || !ok {
			return
		}
		// The recovery mail is owed only for an alerted streak, and is retried until it
		// is done with: the streak's file stays, marked recovered at the first good run,
		// and the instant the mail names is that first one, not the retry's.
		if (s.Alerted || u.alertedSince.Equal(s.Since)) && !u.recoveredSince.Equal(s.Since) {
			s.Alerted = true
			if s.RecoveredAt.IsZero() {
				s.RecoveredAt = now.UTC().Truncate(time.Second)
			}
			if u.cfg.Notify == nil || !u.cfg.Notify.OffsiteRecovered(ctx, s.RecoveredAt) {
				u.saveStreak(s)
				return
			}
			u.recoveredSince = s.Since
		}
		u.streakMu.Lock()
		defer u.streakMu.Unlock()
		if !u.streakOnDisk(s) {
			return
		}
		if err := RemoveStreak(dir); err != nil {
			u.cfg.Logger.Warn("the off-site failure streak could not be removed", "error", err)
		}
	}
}

// saveStreak writes s over the saved streak, unless a Remove ended that streak while
// its mail was sending. A change of destination, key or passphrase meanwhile does not
// stop it: the mark is the streak's, not the destination's (M2).
func (u *Uploader) saveStreak(s Streak) {
	u.streakMu.Lock()
	defer u.streakMu.Unlock()
	if !u.streakOnDisk(s) {
		return
	}
	if err := SaveStreak(u.cfg.SettingsDir, s); err != nil {
		u.cfg.Logger.Warn("the off-site failure streak could not be saved", "error", err)
	}
}

// streakOnDisk reports whether the saved streak is still s, known by its start. With
// streakMu held.
func (u *Uploader) streakOnDisk(s Streak) bool {
	saved, ok, err := LoadStreak(u.cfg.SettingsDir)
	return err == nil && ok && saved.Since.Equal(s.Since)
}
