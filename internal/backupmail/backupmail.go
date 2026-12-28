// Package backupmail mails a user the newest backup, encrypted (ADR-058 section 4):
// the scheduled pass behind the daily and weekly choice, and "Send a backup now".
// It reads dump files and never writes one (M19); a plain backup is never mailed,
// on any path.
//
// No settings lock is held while encrypting or sending. The marks are written
// afterwards, under the lock, and only if the passphrase and the account email are
// still the ones the mail was made with; the worst case is one extra mail.
//
// Logs carry codes and the user's id: never an address, a passphrase or the
// relay's words.
package backupmail

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync"
	"time"

	"github.com/kerti/uruni/internal/alerts"
	"github.com/kerti/uruni/internal/backup"
	"github.com/kerti/uruni/internal/email"
	"github.com/kerti/uruni/internal/offsite"
	"github.com/kerti/uruni/internal/stack"
	"github.com/kerti/uruni/internal/store"
)

// The failure codes this package records beside email.Code's own.
const (
	CodeNoPassphrase       = "no_passphrase"
	CodeSettingsUnreadable = "settings_unreadable"
	CodeBackupUnprepared   = "backup_unprepared"
)

// The two cadences as user_mail_settings stores them, and their windows (ADR-057
// section 3: every window has the pass tolerance taken off).
const (
	modeDaily  = "daily"
	modeWeekly = "weekly"

	dailyWindow  = 24*time.Hour - backup.PassTolerance
	weeklyWindow = 7*24*time.Hour - backup.PassTolerance
)

// markTimeout bounds the writes after a send, the wait for the settings lock
// included: a save listing a slow bucket holds it for up to 90 seconds.
const markTimeout = 2 * time.Minute

// defaultSendTimeout bounds one mail to the relay (P5, the same in Afloat). The
// mailer's own limit is on stalling, so a relay that takes a little every few
// seconds would otherwise hold the pass for hours.
const defaultSendTimeout = 5 * time.Minute

// defaultInProgressWait is how long a send now waits behind another mail to the
// same user before it says one is still going (P6).
const defaultInProgressWait = 15 * time.Second

// SendNow's refusals. None of them is recorded as a failed send.
var (
	ErrMailOff            = errors.New("backupmail: this instance sends no mail")
	ErrNoPassphrase       = errors.New("backupmail: no backup passphrase is set")
	ErrNoBackup           = errors.New("backupmail: there is no backup to send")
	ErrInProgress         = errors.New("backupmail: another mail to this user is still sending")
	ErrSettingsUnreadable = errors.New("backupmail: the settings file cannot be read")
)

// TooSoonError is SendNow's refusal inside the minimum gap (M21).
type TooSoonError struct{ Wait time.Duration }

func (e *TooSoonError) Error() string { return "backupmail: a backup was mailed too recently" }

// FailedError is a send that was tried and failed, by its code.
type FailedError struct{ Code string }

func (e *FailedError) Error() string { return "backupmail: sending failed: " + e.Code }

// Config is everything a Sender needs from outside.
type Config struct {
	// Mailer sends. Enabled is whether this instance relays mail (URUNI_SMTP_HOST
	// set, not the demo); off, nothing is read or sent.
	Mailer  email.Mailer
	Enabled bool
	// Catalog words the mails.
	Catalog *alerts.Alerter
	Queries store.Querier
	// BackupDir is URUNI_BACKUP_DIR: the dumps are read from it and the encrypted
	// temp file is written in it.
	BackupDir string
	// SettingsDir is offsite.DirFor(URUNI_DB). Ignored when LoadSettings is set.
	SettingsDir  string
	LoadSettings func() (offsite.Settings, error)
	// SettingsLock is the one the settings routes hold. nil: a private one.
	SettingsLock offsite.SettingsLock
	// MaxAttachmentBytes is the largest file attached.
	MaxAttachmentBytes int64
	// SendNowGap is the least time since the last mailed instant before SendNow
	// sends again. Zero is no limit.
	SendNowGap time.Duration
	// SendTimeout defaults to defaultSendTimeout.
	SendTimeout time.Duration
	// InProgressWait defaults to defaultInProgressWait.
	InProgressWait time.Duration
	// Encrypt defaults to offsite.Encrypt; a test swaps in a cheap stand-in.
	Encrypt func(ctx context.Context, dst io.Writer, src io.Reader, passphrase string) error
	// Now defaults to time.Now.
	Now    func() time.Time
	Logger *slog.Logger
	// Prove reads a dump in full and checks it against its name before it is
	// encrypted for mail (ADR-065); a damaged one is moved aside and never sent.
	// nil is backup.ProveDump on BackupDir; tests over hand-made dump files pass
	// one that accepts them.
	Prove func(name string) error
}

// Sender mails backups. Run is its goroutine; AfterTick is what it hangs on the
// scheduler; SendNow is the HTTP layer's.
type Sender struct {
	cfg Config
	// wake holds one remembered signal: one that arrives during a pass is not lost
	// and not queued twice.
	wake chan struct{}
	// life ends at shutdown and cancels every send in flight.
	life context.Context
	stop context.CancelFunc

	mu     sync.Mutex
	closed bool
	// guards holds a one-slot lock per user, so two sends to one user never overlap.
	guards map[int64]chan struct{}
	// lastSent is when a mail to each user was last accepted. The stored mark says so
	// too, but a change of email or passphrase clears it, and the minimum gap must not
	// be reset by either (P8): it bounds what one login can make the relay send. A
	// restart forgets it.
	lastSent map[int64]time.Time
	// inflight counts SendNow calls; Run joins them.
	inflight sync.WaitGroup
}

// New builds a Sender. It starts nothing.
func New(cfg Config) *Sender {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	if cfg.SendTimeout == 0 {
		cfg.SendTimeout = defaultSendTimeout
	}
	if cfg.InProgressWait == 0 {
		cfg.InProgressWait = defaultInProgressWait
	}
	if cfg.Encrypt == nil {
		cfg.Encrypt = offsite.Encrypt
	}
	if cfg.LoadSettings == nil {
		dir := cfg.SettingsDir
		cfg.LoadSettings = func() (offsite.Settings, error) { return offsite.LoadSettings(dir) }
	}
	if cfg.Prove == nil {
		dir, logger := cfg.BackupDir, cfg.Logger
		cfg.Prove = func(name string) error { return backup.ProveDump(dir, name, logger) }
	}
	if cfg.SettingsLock == nil {
		cfg.SettingsLock = offsite.NewSettingsLock()
	}
	life, stop := context.WithCancel(context.Background())
	return &Sender{cfg: cfg, wake: make(chan struct{}, 1), life: life, stop: stop, guards: map[int64]chan struct{}{}, lastSent: map[int64]time.Time{}}
}

// AfterTick is half of SchedulerHooks.AfterTick: an ordinary pass's tick, whether
// or not its own dump failed, asks for a send pass and returns at once, so a slow
// relay never delays a dump or an upload. A press's tick asks for nothing.
func (s *Sender) AfterTick(r backup.TickResult) {
	if !s.cfg.Enabled || r.Press {
		return
	}
	select {
	case s.wake <- struct{}{}:
	default: // one is remembered already
	}
}

// Run is the sender's goroutine: one pass at a time, each after a signal. ctx
// ending cancels every send in flight, SendNow's included, and Run returns once
// they have all stopped.
func (s *Sender) Run(ctx context.Context) {
	defer context.AfterFunc(ctx, s.stop)()
	defer s.close()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		}
		if ctx.Err() != nil {
			return
		}
		s.pass(s.life)
	}
}

func (s *Sender) close() {
	s.stop()
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.inflight.Wait()
}

// pass sends to every user who is due. One user's failure never stops the next.
func (s *Sender) pass(ctx context.Context) {
	if !s.cfg.Enabled {
		return
	}
	ids, err := s.cfg.Queries.ListBackupByMailUsers(ctx)
	if err != nil {
		s.cfg.Logger.Warn("backups by mail: who has them on could not be read", "error", err)
		return
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		s.passUser(ctx, id)
	}
}

// passUser is the pass for one user, behind a recover: this goroutine sits outside
// chi's Recoverer. It takes the user's guard first and reads after, so a SendNow
// that was in flight has moved the marks by the time they are judged.
func (s *Sender) passUser(ctx context.Context, userID int64) {
	defer func() {
		if v := recover(); v != nil {
			s.cfg.Logger.Error("a backup mail panicked", "panic", stack.Describe(v), "stack", stack.WithoutArgs(debug.Stack()))
		}
	}()
	release, err := s.acquire(ctx, userID)
	if err != nil {
		return
	}
	defer release()

	row, found, err := s.marks(ctx, userID)
	if err != nil {
		s.cfg.Logger.Warn("backups by mail: a user's settings could not be read", "user_id", userID, "error", err)
		return
	}
	if !found {
		return
	}
	now := s.cfg.Now()
	if !due(row, now) {
		return
	}

	user, err := s.cfg.Queries.GetUserByID(ctx, userID)
	if err != nil {
		s.cfg.Logger.Warn("backups by mail: a user could not be read", "user_id", userID, "error", err)
		return
	}
	// Before the backup is looked at: with no passphrase she is told so, whether or
	// not there is anything new to send.
	set, err := s.cfg.LoadSettings()
	switch {
	case errors.Is(err, offsite.ErrInvalidSettings):
		// An invalid file reads as no passphrase, as SendNow and the settings routes read
		// it: setting one again replaces the file. One that cannot be read is the
		// operator's to repair, and has the other code.
		s.cfg.Logger.Warn("backups by mail: the settings file is not valid", "error", err)
		s.recordFailure(ctx, userID, user.Email, CodeNoPassphrase)
		return
	case err != nil:
		s.cfg.Logger.Warn("backups by mail: the settings file cannot be used", "error", err)
		s.recordFailure(ctx, userID, user.Email, CodeSettingsUnreadable)
		return
	case set.Passphrase == "":
		// L6: the choice can outlive the passphrase while mail is off. Never a plain send.
		s.recordFailure(ctx, userID, user.Email, CodeNoPassphrase)
		return
	}
	dump, ok, err := backup.NewestSendableDump(s.cfg.BackupDir, now)
	if err != nil {
		s.cfg.Logger.Warn("backups by mail: the backup directory could not be read", "error", err)
		s.recordFailure(ctx, userID, user.Email, CodeBackupUnprepared)
		return
	}
	// Unchanged since the last one mailed: nothing to send, and nothing to say.
	if !ok || (row.LastMailedHash12 != nil && *row.LastMailedHash12 == dump.Hash) {
		return
	}
	_, _ = s.send(ctx, userID, user.Email, set, dump, true)
}

// due reports whether the user has backups by mail on and the window since the last
// one has passed.
func due(row store.UserMailSetting, now time.Time) bool {
	var window time.Duration
	switch row.BackupsByMail {
	case modeDaily:
		window = dailyWindow
	case modeWeekly:
		window = weeklyWindow
	default:
		return false
	}
	if row.LastMailedAt == nil {
		return true
	}
	// A mark dated in the future (a clock that was ahead) does not hold her back.
	last := time.Unix(*row.LastMailedAt, 0)
	return last.After(now) || now.Sub(last) >= window
}

// SendNow mails userID the newest backup, changed or not, and reports whether the
// file was attached (false: it was too big, and the mail says so). It waits a little
// for a send to this user already in flight, then gives up. ctx bounds that wait only: a client that
// hangs up does not cancel a send in progress; shutdown does.
//
// The error is ErrInProgress, ErrNoPassphrase, ErrNoBackup, *TooSoonError or ErrSettingsUnreadable
// for a refusal, *FailedError for a send that failed, anything else a fault of the
// server's own.
func (s *Sender) SendNow(ctx context.Context, userID int64) (attached bool, err error) {
	if !s.cfg.Enabled {
		return false, ErrMailOff
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return false, &FailedError{Code: string(email.CodeCanceled)}
	}
	s.inflight.Add(1)
	s.mu.Unlock()
	defer s.inflight.Done()

	waitCtx, stopWaiting := context.WithTimeout(ctx, s.cfg.InProgressWait)
	defer stopWaiting()
	release, err := s.acquire(waitCtx, userID)
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		return false, ErrInProgress
	}
	if err != nil {
		return false, err
	}
	defer release()

	sendCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	defer context.AfterFunc(s.life, cancel)()

	set, err := s.cfg.LoadSettings()
	switch {
	case errors.Is(err, offsite.ErrInvalidSettings):
		// An invalid file reads as no passphrase, as the settings routes read it.
		return false, ErrNoPassphrase
	case err != nil:
		return false, fmt.Errorf("%w: %w", ErrSettingsUnreadable, err)
	case set.Passphrase == "":
		return false, ErrNoPassphrase
	}
	user, err := s.cfg.Queries.GetUserByID(sendCtx, userID)
	if err != nil {
		return false, fmt.Errorf("backupmail: reading the user: %w", err)
	}
	now := s.cfg.Now()
	dump, ok, err := backup.NewestSendableDump(s.cfg.BackupDir, now)
	if err != nil {
		s.cfg.Logger.Warn("backups by mail: the backup directory could not be read", "error", err)
		s.recordFailure(sendCtx, userID, user.Email, CodeBackupUnprepared)
		return false, &FailedError{Code: CodeBackupUnprepared}
	}
	if !ok {
		return false, ErrNoBackup
	}
	row, found, err := s.marks(sendCtx, userID)
	if err != nil {
		return false, fmt.Errorf("backupmail: reading the marks: %w", err)
	}
	s.mu.Lock()
	sent := []time.Time{s.lastSent[userID]}
	s.mu.Unlock()
	if found && row.LastMailedAt != nil {
		sent = append(sent, time.Unix(*row.LastMailedAt, 0))
	}
	var wait time.Duration
	for _, last := range sent {
		// An instant in the future does not block: it would otherwise hold her for as
		// long as the clock was ahead, far past one gap.
		if !last.After(now) {
			wait = max(wait, last.Add(s.cfg.SendNowGap).Sub(now))
		}
	}
	if s.cfg.SendNowGap > 0 && wait > 0 {
		return false, &TooSoonError{Wait: wait}
	}
	return s.send(sendCtx, userID, user.Email, set, dump, false)
}

// send prepares and sends one mail and records how it ended. address is the user's
// email as read before preparing. ctx ends only at shutdown, so a failure with ctx
// done is the server's own stop: it is logged and not recorded.
func (s *Sender) send(ctx context.Context, userID int64, address string, set offsite.Settings, dump backup.DumpInfo, scheduled bool) (attached bool, err error) {
	file, code := s.prepare(ctx, set, dump)
	if code == "" {
		defer func() { _ = os.Remove(file.path) }()
		// Encrypting takes its time and may wait its turn, so who to send to, and
		// whether a scheduled mail is still wanted, is read again here.
		var wanted bool
		if address, wanted, err = s.recipient(ctx, userID, scheduled); err != nil {
			s.cfg.Logger.Warn("backups by mail: a user could not be read before sending", "user_id", userID, "error", err)
			return false, err
		}
		if !wanted {
			s.cfg.Logger.Info("a backup mail was dropped: the user's settings changed meanwhile", "user_id", userID)
			return false, nil
		}
		attached, code = s.deliver(ctx, address, file, dump)
	}
	if code != "" {
		if ctx.Err() != nil {
			s.cfg.Logger.Info("a backup mail was interrupted by shutdown", "user_id", userID)
			return false, &FailedError{Code: string(email.CodeCanceled)}
		}
		s.cfg.Logger.Warn("a backup mail was not sent", "user_id", userID, "code", code)
		s.recordFailure(ctx, userID, address, code)
		return false, &FailedError{Code: code}
	}
	s.mu.Lock()
	s.lastSent[userID] = s.cfg.Now()
	s.mu.Unlock()
	s.cfg.Logger.Info("mailed a backup", "user_id", userID, "name", dump.Name, "attached", attached)
	s.recordSent(ctx, userID, address, set.Passphrase, dump.Hash)
	return attached, nil
}

// recipient is the user's email as it stands now, and whether the mail is still
// wanted: a scheduled one only while the user is still due.
func (s *Sender) recipient(ctx context.Context, userID int64, scheduled bool) (address string, wanted bool, err error) {
	if scheduled {
		row, found, err := s.marks(ctx, userID)
		if err != nil || !found || !due(row, s.cfg.Now()) {
			return "", false, err
		}
	}
	user, err := s.cfg.Queries.GetUserByID(ctx, userID)
	return user.Email, err == nil, err
}

// encrypted is a dump encrypted to a temp file, which the caller removes.
type encrypted struct {
	path string
	name string // what the recipient sees
	size int64
}

// prepare encrypts dump to a temp file. code is "" when it did; the temp file is
// already gone when it did not.
func (s *Sender) prepare(ctx context.Context, set offsite.Settings, dump backup.DumpInfo) (file encrypted, code string) {
	unprepared := func(err error) (encrypted, string) {
		if ctx.Err() == nil {
			s.cfg.Logger.Warn("a backup could not be prepared for mail", "name", dump.Name, "error", err)
		}
		return encrypted{}, CodeBackupUnprepared
	}
	name, ok := backup.BuildRemoteName(dump.Name, set.KeyGeneration)
	if !ok {
		return unprepared(errors.New("no key generation to name the file with"))
	}
	// A damaged dump is never mailed (ADR-065). Prove has moved it aside and
	// logged it; the user's last failure says the backup could not be prepared,
	// and the next try finds the fresh dump the next scheduled pass writes.
	if err := s.cfg.Prove(dump.Name); err != nil {
		return unprepared(err)
	}
	//nolint:gosec // dump.Name came from ListDumps, which only returns names matching the dump pattern
	src, err := os.Open(filepath.Join(s.cfg.BackupDir, dump.Name))
	if err != nil {
		return unprepared(err)
	}
	defer func() { _ = src.Close() }()
	tmp, err := backup.CreateTemp(s.cfg.BackupDir)
	if err != nil {
		return unprepared(err)
	}
	done := false
	defer func() {
		_ = tmp.Close()
		if !done {
			_ = os.Remove(tmp.Name())
		}
	}()
	if err := s.cfg.Encrypt(ctx, tmp, src, set.Passphrase); err != nil {
		return unprepared(err)
	}
	info, err := tmp.Stat()
	if err != nil {
		return unprepared(err)
	}
	if err := tmp.Close(); err != nil {
		return unprepared(err)
	}
	done = true
	return encrypted{path: tmp.Name(), name: name, size: info.Size()}, ""
}

// deliver mails file, or the too-big mail when it is over the limit. code is "" when
// the relay accepted the mail.
func (s *Sender) deliver(ctx context.Context, address string, file encrypted, dump backup.DumpInfo) (attached bool, code string) {
	attached = file.size <= s.cfg.MaxAttachmentBytes
	msg, err := s.cfg.Catalog.BackupMail(ctx, address, alerts.BackupNote{
		TakenAt: dump.When, Kind: alerts.BackupKind(dump.Kind), Size: file.size, TooBig: !attached,
	})
	if err != nil {
		return false, string(email.CodeOf(err))
	}
	if attached {
		msg.Attachment = &email.Attachment{Name: file.name, Path: file.path}
	}
	// A context of its own: ctx being done means shutdown, and this limit is not that.
	sendCtx, cancel := context.WithTimeout(ctx, s.cfg.SendTimeout)
	defer cancel()
	if err := s.cfg.Mailer.Send(sendCtx, msg); err != nil {
		return false, string(email.CodeOf(err))
	}
	return attached, ""
}

// recordSent moves both marks, under the settings lock and only while the stored
// passphrase and the account email are the ones the mail was made with. The mail
// has gone, so it is written even as shutdown starts.
func (s *Sender) recordSent(ctx context.Context, userID int64, address, passphrase, hash12 string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), markTimeout)
	defer cancel()
	if err := s.cfg.SettingsLock.Lock(ctx); err != nil {
		s.cfg.Logger.Warn("a backup was mailed but not marked: the settings were busy", "user_id", userID)
		return
	}
	defer s.cfg.SettingsLock.Unlock()
	set, err := s.cfg.LoadSettings()
	if err != nil || set.Passphrase != passphrase {
		s.cfg.Logger.Info("a backup was mailed but not marked: the passphrase changed meanwhile or cannot be read", "user_id", userID)
		return
	}
	n, err := s.cfg.Queries.RecordMailSent(ctx, store.RecordMailSentParams{
		Hash12: hash12, MailedAt: s.cfg.Now().Unix(), UserID: userID, Email: address,
	})
	switch {
	case err != nil:
		s.cfg.Logger.Warn("a backup was mailed but not marked", "user_id", userID, "error", err)
	case n == 0:
		s.cfg.Logger.Info("a backup was mailed but not marked: the account email changed meanwhile", "user_id", userID)
	}
}

// recordFailure writes the one failure mark, unless the account email has changed
// since address was read.
func (s *Sender) recordFailure(ctx context.Context, userID int64, address, code string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), markTimeout)
	defer cancel()
	if _, err := s.cfg.Queries.RecordMailFailure(ctx, store.RecordMailFailureParams{
		Code: code, FailedAt: s.cfg.Now().Unix(), UserID: userID, Email: address,
	}); err != nil {
		s.cfg.Logger.Warn("a failed backup mail could not be recorded", "user_id", userID, "code", code, "error", err)
	}
}

func (s *Sender) marks(ctx context.Context, userID int64) (row store.UserMailSetting, found bool, err error) {
	row, err = s.cfg.Queries.GetUserMailSettings(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return store.UserMailSetting{}, false, nil
	}
	return row, err == nil, err
}

// acquire takes userID's guard, giving up when ctx ends or shutdown starts.
func (s *Sender) acquire(ctx context.Context, userID int64) (release func(), err error) {
	s.mu.Lock()
	guard := s.guards[userID]
	if guard == nil {
		guard = make(chan struct{}, 1)
		s.guards[userID] = guard
	}
	s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case guard <- struct{}{}:
		return func() { <-guard }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.life.Done():
		return nil, &FailedError{Code: string(email.CodeCanceled)}
	}
}
