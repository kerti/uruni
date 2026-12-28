package backupmail

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kerti/uruni/internal/alerts"
	"github.com/kerti/uruni/internal/backup"
	"github.com/kerti/uruni/internal/db"
	"github.com/kerti/uruni/internal/email"
	"github.com/kerti/uruni/internal/offsite"
	"github.com/kerti/uruni/internal/store"
)

// ADR-058 section 4 (#1014): backups by mail.

const (
	address    = "bendahara@example.org"
	passphrase = "a passphrase of some length"
	newPhrase  = "another passphrase entirely"
)

// now is 25 Desember 2026, 07:05:00 UTC: 14.05 WIB.
var now = time.Date(2026, 12, 25, 7, 5, 0, 0, time.UTC)

// sent is one mail as the fake relay saw it, the file read while it was sent.
type sent struct {
	msg  email.Message
	name string
	file []byte
}

type fakeMailer struct {
	mu   sync.Mutex
	got  []sent
	fail error
	// during runs inside Send, before it answers.
	during func(ctx context.Context, msg email.Message) error
}

func (m *fakeMailer) Send(ctx context.Context, msg email.Message) error {
	s := sent{msg: msg}
	if msg.Attachment != nil {
		data, err := os.ReadFile(msg.Attachment.Path)
		if err != nil {
			return &email.SendError{Code: email.CodeInvalidMessage}
		}
		s.name, s.file = msg.Attachment.Name, data
	}
	m.mu.Lock()
	during, fail := m.during, m.fail
	m.mu.Unlock()
	if during != nil {
		if err := during(ctx, msg); err != nil {
			return err
		}
	}
	if fail != nil {
		return fail
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.got = append(m.got, s)
	return nil
}

func (m *fakeMailer) mails() []sent {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]sent(nil), m.got...)
}

// plainCopy stands in for age where the test is not about it: the "ciphertext" is
// the plaintext behind a mark, so sizes are exact and nothing spends scrypt.
func plainCopy(_ context.Context, dst io.Writer, src io.Reader, _ string) error {
	if _, err := io.WriteString(dst, "ENC:"); err != nil {
		return err
	}
	_, err := io.Copy(dst, src)
	return err
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

type fixture struct {
	t         *testing.T
	sqlDB     *sql.DB
	q         *store.Queries
	mailer    *fakeMailer
	dir       string // backups
	settings  string
	lock      offsite.SettingsLock
	logs      *lockedBuffer
	mu        sync.Mutex
	clock     time.Time
	cfg       Config
	s         *Sender
	userID    int64
	dumpCount int
}

func (f *fixture) now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.clock
}

func (f *fixture) at(t time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clock = t
}

// newFixture is one login, a WIB fund, a saved passphrase and no dump yet.
func newFixture(t *testing.T, tweak func(*Config)) *fixture {
	t.Helper()
	sqlDB, err := db.Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := db.Up(context.Background(), sqlDB, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	f := &fixture{
		t: t, sqlDB: sqlDB, q: store.New(sqlDB), mailer: &fakeMailer{}, dir: t.TempDir(),
		settings: filepath.Join(t.TempDir(), offsite.SettingsDirName), lock: offsite.NewSettingsLock(),
		logs: &lockedBuffer{}, clock: now,
	}
	if _, err := sqlDB.Exec(`INSERT INTO fund (name, report_slug, created_at) VALUES ('Kas', 'aaaaaaaaaaaaaaaaaaaaaaaa', 1)`); err != nil {
		t.Fatal(err)
	}
	f.userID = f.addUser(address)
	f.savePassphrase(passphrase, 2)
	// No time on the lines: a test that looks for a relay's "550" would find it in the clock.
	logger := slog.New(slog.NewTextHandler(f.logs, &slog.HandlerOptions{
		Level: slog.LevelDebug,
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if len(groups) == 0 && a.Key == slog.TimeKey {
				return slog.Attr{}
			}
			return a
		},
	}))
	f.cfg = Config{
		Mailer: f.mailer, Enabled: true, Queries: f.q, BackupDir: f.dir, SettingsDir: f.settings, SettingsLock: f.lock,
		Catalog:            alerts.New(alerts.Config{Mailer: f.mailer, Enabled: true, Queries: f.q, BaseURL: "https://uruni.example.org", Logger: logger}),
		MaxAttachmentBytes: 1 << 20, SendNowGap: 10 * time.Minute, Encrypt: plainCopy, Now: f.now, Logger: logger,
		Prove: func(string) error { return nil }, // f.dump writes hand-made bytes, not zips
	}
	if tweak != nil {
		tweak(&f.cfg)
	}
	f.s = New(f.cfg)
	return f
}

func (f *fixture) addUser(addr string) int64 {
	f.t.Helper()
	res, err := f.sqlDB.Exec(`INSERT INTO "user" (email, password_hash, created_at) VALUES (?, 'x', 1)`, addr)
	if err != nil {
		f.t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func (f *fixture) savePassphrase(p string, n int) {
	f.t.Helper()
	if err := offsite.SaveSettings(f.settings, offsite.Settings{Passphrase: p, KeyGeneration: n}); err != nil {
		f.t.Fatal(err)
	}
}

// dump writes a dump file taken at when and returns its name, hash and bytes.
func (f *fixture) dump(when time.Time, kind backup.Kind, size int) (name, hash string, data []byte) {
	f.t.Helper()
	f.dumpCount++
	hash = fmt.Sprintf("%012x", f.dumpCount)
	name = backup.BuildDumpName(when, kind, 3, hash)
	data = bytes.Repeat([]byte{byte(f.dumpCount % 256)}, size) //nolint:gosec // reduced to a byte
	if err := os.WriteFile(filepath.Join(f.dir, name), data, 0o600); err != nil {
		f.t.Fatal(err)
	}
	return name, hash, data
}

// mode gives the user a row with this cadence and no marks.
func (f *fixture) mode(id int64, mode string) {
	f.t.Helper()
	if _, err := f.q.UpsertUserMailSettings(context.Background(), store.UpsertUserMailSettingsParams{UserID: id, BackupAlerts: 1, BackupsByMail: mode}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) mark(id int64, hash string, at time.Time) {
	f.t.Helper()
	if _, err := f.sqlDB.Exec(`UPDATE user_mail_settings SET last_mailed_hash12 = ?, last_mailed_at = ? WHERE user_id = ?`, hash, at.Unix(), id); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) row(id int64) (row store.UserMailSetting, found bool) {
	f.t.Helper()
	row, err := f.q.GetUserMailSettings(context.Background(), id)
	if errors.Is(err, sql.ErrNoRows) {
		return row, false
	}
	if err != nil {
		f.t.Fatal(err)
	}
	return row, true
}

func (f *fixture) failure(id int64) string {
	f.t.Helper()
	row, _ := f.row(id)
	if row.LastFailureCode == nil {
		return ""
	}
	return *row.LastFailureCode
}

func (f *fixture) wantMarks(id int64, hash string, at time.Time) {
	f.t.Helper()
	row, _ := f.row(id)
	if row.LastMailedHash12 == nil || row.LastMailedAt == nil || *row.LastMailedHash12 != hash || *row.LastMailedAt != at.Unix() {
		f.t.Errorf("marks = (%v, %v), want (%s, %d)", deref(row.LastMailedHash12), deref(row.LastMailedAt), hash, at.Unix())
	}
}

func (f *fixture) wantNoMarks(id int64) {
	f.t.Helper()
	if row, _ := f.row(id); row.LastMailedHash12 != nil || row.LastMailedAt != nil {
		f.t.Errorf("marks = (%v, %v), want none", deref(row.LastMailedHash12), deref(row.LastMailedAt))
	}
}

func deref[T any](p *T) any {
	if p == nil {
		return nil
	}
	return *p
}

// noTemps fails when anything but dumps is left in the backup directory.
func (f *fixture) noTemps() {
	f.t.Helper()
	entries, err := os.ReadDir(f.dir)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, e := range entries {
		if _, ok := backup.ParseDumpName(e.Name()); !ok {
			f.t.Errorf("%s was left in the backup directory", e.Name())
		}
	}
}

func (f *fixture) pass() { f.s.pass(context.Background()) }

func (f *fixture) sendNow() (bool, error) { return f.s.SendNow(context.Background(), f.userID) }

func codeOf(err error) string {
	var failed *FailedError
	if errors.As(err, &failed) {
		return failed.Code
	}
	return ""
}

// --- what is mailed ------------------------------------------------------------

// The one test with real encryption: the mailed file opens with the passphrase to
// the dump's exact bytes, under the name the bucket would hold it by.
func TestTheMailedFileDecryptsToTheDump(t *testing.T) {
	t.Parallel()
	f := newFixture(t, func(c *Config) { c.Encrypt = nil })
	name, hash, data := f.dump(now.Add(-time.Hour), backup.KindScheduled, 70_000)

	attached, err := f.sendNow()
	if err != nil || !attached {
		t.Fatalf("SendNow() = %v, %v, want attached", attached, err)
	}
	mails := f.mailer.mails()
	if len(mails) != 1 {
		t.Fatalf("%d mails", len(mails))
	}
	var plain bytes.Buffer
	if err := offsite.Decrypt(context.Background(), &plain, bytes.NewReader(mails[0].file), passphrase, 1<<20); err != nil {
		t.Fatalf("Decrypt() = %v", err)
	}
	if !bytes.Equal(plain.Bytes(), data) {
		t.Error("the decrypted file is not the dump")
	}
	if bytes.Contains(mails[0].file, data[:64]) {
		t.Error("the mailed file holds the dump in the clear")
	}
	if want, _ := backup.BuildRemoteName(name, 2); mails[0].name != want {
		t.Errorf("attached as %q, want %q", mails[0].name, want)
	}
	f.wantMarks(f.userID, hash, now)
	f.noTemps()
}

func TestTheBackupMailSaysWhenWhatAndHowBig(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.cfg.MaxAttachmentBytes = 1 << 23
	f.s = New(f.cfg)
	// 3.2 MB as the mail counts it, the four bytes of the stand-in's mark included.
	f.dump(now.Add(-time.Hour), backup.KindScheduled, 3355443-4)
	if _, err := f.sendNow(); err != nil {
		t.Fatal(err)
	}
	msg := f.mailer.mails()[0].msg
	if msg.To != address || msg.Subject != "Uruni: cadangan data" {
		t.Errorf("To, Subject = %q, %q", msg.To, msg.Subject)
	}
	want := "Uruni\n\nCadangan data Uruni terlampir di email ini.\n\n" +
		"Dibuat: 25 Desember 2026, 13.05 WIB\n\nJenis: Harian\n\nUkuran: 3,2 MB\n\n" +
		"File ini dikunci dengan frasa sandi cadangan. Untuk memulihkannya, buka halaman Cadangan, pilih Pulihkan dari file, lalu masukkan frasa sandinya: https://uruni.example.org/settings/backup.\n\n" +
		"--\nPengiriman cadangan lewat email bisa diatur di halaman Cadangan.\n"
	if msg.Text != want {
		t.Errorf("text =\n%s\nwant\n%s", msg.Text, want)
	}
}

// Exactly at the limit is attached; one byte over goes without the file, says so,
// counts as sent and moves both marks.
func TestTooBigAtTheLimitAndOneOver(t *testing.T) {
	t.Parallel()
	const limit = 2048
	for _, c := range []struct {
		size     int
		attached bool
	}{{limit - 4, true}, {limit - 3, false}} {
		f := newFixture(t, func(cfg *Config) { cfg.MaxAttachmentBytes = limit })
		_, hash, _ := f.dump(now.Add(-time.Hour), backup.KindManual, c.size)
		f.mode(f.userID, modeDaily)
		f.pass()
		mails := f.mailer.mails()
		if len(mails) != 1 {
			t.Fatalf("size %d: %d mails, want one", c.size, len(mails))
		}
		if got := mails[0].msg.Attachment != nil; got != c.attached {
			t.Errorf("size %d: attached = %v, want %v", c.size, got, c.attached)
		}
		if !c.attached {
			msg := mails[0].msg
			want := "Uruni\n\nCadangan terbaru terlalu besar untuk dilampirkan, jadi email ini tidak membawa file.\n\n" +
				"Dibuat: 25 Desember 2026, 13.05 WIB\n\nJenis: Manual\n\nUkuran: 0,1 MB\n\n" +
				"Cadangannya tetap tersimpan di server. Unduh dari halaman Cadangan: https://uruni.example.org/settings/backup. Supaya selalu ada salinan di luar server, atur juga cadangan di luar server.\n\n" +
				"--\nPengiriman cadangan lewat email bisa diatur di halaman Cadangan.\n"
			if msg.Subject != "Uruni: cadangan terlalu besar untuk email" || msg.Text != want {
				t.Errorf("subject %q, text =\n%s\nwant\n%s", msg.Subject, msg.Text, want)
			}
		}
		f.wantMarks(f.userID, hash, now)
		f.noTemps()
	}
}

func TestSendNowSaysWhetherTheFileWentWithIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t, func(c *Config) { c.MaxAttachmentBytes = 10 })
	f.dump(now.Add(-time.Hour), backup.KindScheduled, 100)
	if attached, err := f.sendNow(); err != nil || attached {
		t.Errorf("SendNow() = %v, %v, want not attached and no error", attached, err)
	}
}

// Only the newest scheduled or manual dump not dated later than now; never a
// pre-restore one, and never one written for the occasion.
func TestTheNewestSendableDumpIsMailed(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.dump(now.Add(-48*time.Hour), backup.KindScheduled, 10)
	want, _, _ := f.dump(now.Add(-24*time.Hour), backup.KindManual, 10)
	f.dump(now.Add(-time.Hour), backup.KindPreRestore, 10)
	f.dump(now.Add(time.Hour), backup.KindScheduled, 10)
	if _, err := f.sendNow(); err != nil {
		t.Fatal(err)
	}
	if name, _ := backup.BuildRemoteName(want, 2); f.mailer.mails()[0].name != name {
		t.Errorf("mailed %s, want %s", f.mailer.mails()[0].name, name)
	}
	f.noTemps()
}

// --- the cadence ---------------------------------------------------------------

func TestTheWindowOnBothSidesOfItsBoundary(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		mode string
		ago  time.Duration
		due  bool
	}{
		{modeDaily, 23*time.Hour + 55*time.Minute, true},
		{modeDaily, 23*time.Hour + 55*time.Minute - time.Second, false},
		{modeWeekly, 7*24*time.Hour - 5*time.Minute, true},
		{modeWeekly, 7*24*time.Hour - 5*time.Minute - time.Second, false},
		{modeDaily, -time.Second, true}, // a mark dated in the future
		{modeWeekly, -30 * 24 * time.Hour, true},
	} {
		f := newFixture(t, nil)
		f.dump(now.Add(-time.Hour), backup.KindScheduled, 10)
		f.mode(f.userID, c.mode)
		f.mark(f.userID, "ffffffffffff", now.Add(-c.ago))
		f.pass()
		if got := len(f.mailer.mails()) == 1; got != c.due {
			t.Errorf("%s, mailed %v ago: sent = %v, want %v", c.mode, c.ago, got, c.due)
		}
	}
}

func TestAnUnchangedBackupIsNotMailedAgain(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	_, hash, _ := f.dump(now.Add(-time.Hour), backup.KindScheduled, 10)
	f.mode(f.userID, modeDaily)
	f.pass()
	f.wantMarks(f.userID, hash, now)

	f.at(now.Add(72 * time.Hour))
	f.pass()
	if n := len(f.mailer.mails()); n != 1 {
		t.Fatalf("%d mails of an unchanged backup", n)
	}
	// Send now sends it whether it changed or not.
	if _, err := f.sendNow(); err != nil {
		t.Fatal(err)
	}
	if n := len(f.mailer.mails()); n != 2 {
		t.Errorf("%d mails after send now, want 2", n)
	}
	f.wantMarks(f.userID, hash, now.Add(72*time.Hour))
}

func TestAFailedSendIsTriedAgainAtTheNextPass(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	_, hash, _ := f.dump(now.Add(-time.Hour), backup.KindScheduled, 10)
	f.mode(f.userID, modeWeekly)
	f.mailer.fail = &email.SendError{Code: email.CodeAuth}
	f.pass()
	f.wantNoMarks(f.userID)
	row, _ := f.row(f.userID)
	if f.failure(f.userID) != "auth" || *row.LastFailureAt != now.Unix() {
		t.Errorf("failure = %q at %v", f.failure(f.userID), deref(row.LastFailureAt))
	}

	// No back-off: the very next pass tries again, and its failure overwrites.
	f.at(now.Add(time.Hour))
	f.mailer.fail = &email.SendError{Code: email.CodeDial}
	f.pass()
	if f.failure(f.userID) != "dial" {
		t.Errorf("failure = %q, want the latest", f.failure(f.userID))
	}

	f.at(now.Add(2 * time.Hour))
	f.mailer.fail = nil
	f.pass()
	f.wantMarks(f.userID, hash, now.Add(2*time.Hour))
	if f.failure(f.userID) != "" {
		t.Errorf("a success left the failure %q", f.failure(f.userID))
	}
	f.noTemps()
}

func TestOffAndNoRowMeanNothingIsSent(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.dump(now.Add(-time.Hour), backup.KindScheduled, 10)
	f.pass()
	f.mode(f.userID, "off")
	f.pass()
	if n := len(f.mailer.mails()); n != 0 {
		t.Errorf("%d mails", n)
	}
}

func TestWithNoBackupThePassSaysNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.mode(f.userID, modeDaily)
	f.pass()
	if len(f.mailer.mails()) != 0 || f.failure(f.userID) != "" {
		t.Errorf("mails %d, failure %q", len(f.mailer.mails()), f.failure(f.userID))
	}
}

func TestMailOffSendsNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t, func(c *Config) { c.Enabled = false })
	f.dump(now.Add(-time.Hour), backup.KindScheduled, 10)
	f.mode(f.userID, modeDaily)
	f.pass()
	f.s.AfterTick(backup.TickResult{})
	if len(f.s.wake) != 0 {
		t.Error("a tick was remembered with mail off")
	}
	if _, err := f.sendNow(); !errors.Is(err, ErrMailOff) {
		t.Errorf("SendNow() = %v, want ErrMailOff", err)
	}
	if len(f.mailer.mails()) != 0 || f.failure(f.userID) != "" {
		t.Error("something was sent or recorded with mail off")
	}
}

// One user's failure, a panic included, never stops the next.
func TestOneUsersFailureDoesNotStopTheNext(t *testing.T) {
	t.Parallel()
	for _, panics := range []bool{false, true} {
		f := newFixture(t, nil)
		second := f.addUser("kedua@example.org")
		third := f.addUser("ketiga@example.org")
		f.dump(now.Add(-time.Hour), backup.KindScheduled, 10)
		for _, id := range []int64{f.userID, second, third} {
			f.mode(id, modeDaily)
		}
		f.mailer.during = func(_ context.Context, msg email.Message) error {
			switch {
			case msg.To != "kedua@example.org":
				return nil
			case panics:
				panic("relay library fault")
			}
			return &email.SendError{Code: email.CodeRcpt}
		}
		f.pass()
		if n := len(f.mailer.mails()); n != 2 {
			t.Errorf("panics %v: %d mails, want the other two users'", panics, n)
		}
		f.noTemps()
		// The guard was freed even by the panic.
		f.mailer.during = nil
		f.pass()
		if n := len(f.mailer.mails()); n != 3 {
			t.Errorf("panics %v: %d mails after the retry, want 3", panics, n)
		}
	}
}

// --- failures ------------------------------------------------------------------

func TestEachFailureIsRecordedByItsCode(t *testing.T) {
	t.Parallel()
	type setup struct {
		name  string
		code  string
		fault func(f *fixture)
	}
	cases := []setup{}
	for _, c := range []email.Code{
		email.CodeInvalidMessage, email.CodeDial, email.CodeTimeout, email.CodeCanceled, email.CodeGreeting, email.CodeStartTLS,
		email.CodeAuthUnsupported, email.CodeAuth, email.CodeMailFrom, email.CodeRcpt, email.CodeData, email.CodeUnknown,
	} {
		cases = append(cases, setup{string(c), string(c), func(f *fixture) { f.mailer.fail = &email.SendError{Code: c} }})
	}
	cases = append(cases,
		setup{"an error that is no SendError", "unknown", func(f *fixture) { f.mailer.fail = errors.New("boom") }},
		setup{"encryption fails", CodeBackupUnprepared, func(f *fixture) {
			f.cfg.Encrypt = func(context.Context, io.Writer, io.Reader, string) error { return errors.New("disk full") }
			f.s = New(f.cfg)
		}},
		setup{"the dump is damaged", CodeBackupUnprepared, func(f *fixture) {
			f.cfg.Prove = func(string) error { return backup.ErrDumpDamaged }
			f.s = New(f.cfg)
		}},
		setup{"the dump cannot be read", CodeBackupUnprepared, func(f *fixture) {
			dumps, err := backup.ListDumps(f.dir)
			if err != nil || len(dumps) != 1 {
				f.t.Fatalf("ListDumps() = %v, %v", dumps, err)
			}
			if err := os.Chmod(filepath.Join(f.dir, dumps[0].Name), 0); err != nil {
				f.t.Fatal(err)
			}
		}},
	)
	for _, c := range cases {
		for _, how := range []string{"pass", "send now"} {
			f := newFixture(t, nil)
			f.dump(now.Add(-time.Hour), backup.KindScheduled, 10)
			f.mode(f.userID, modeDaily)
			c.fault(f)
			if how == "pass" {
				f.pass()
			} else if _, err := f.sendNow(); codeOf(err) != c.code {
				t.Errorf("%s: SendNow() = %v, want the code %s", c.name, err, c.code)
			}
			if got := f.failure(f.userID); got != c.code {
				t.Errorf("%s, %s: recorded %q, want %q", c.name, how, got, c.code)
			}
			f.wantNoMarks(f.userID)
			f.noTemps()
		}
	}
}

func TestAnUnreadableBackupDirectoryIsRecorded(t *testing.T) {
	t.Parallel()
	f := newFixture(t, func(c *Config) { c.BackupDir = filepath.Join(c.BackupDir, "gone") })
	f.mode(f.userID, modeDaily)
	f.pass()
	if got := f.failure(f.userID); got != CodeBackupUnprepared {
		t.Errorf("pass: recorded %q", got)
	}
	if _, err := f.sendNow(); codeOf(err) != CodeBackupUnprepared {
		t.Errorf("SendNow() = %v", err)
	}
}

// L6 and the settings file: the pass records why it sent nothing; send now
// refuses and records nothing, and an unreadable file is the server's fault.
func TestNoPassphraseAndAnUnusableSettingsFile(t *testing.T) {
	t.Parallel()
	settingsFile := func(f *fixture) string { return filepath.Join(f.settings, offsite.SettingsFileName) }
	for _, c := range []struct {
		name    string
		fault   func(f *fixture)
		code    string
		refusal error
	}{
		{"no passphrase (L6)", func(f *fixture) { f.savePassphrase("", 2) }, CodeNoPassphrase, ErrNoPassphrase},
		{"an invalid file", func(f *fixture) {
			if err := os.WriteFile(settingsFile(f), []byte("{not json"), 0o600); err != nil {
				f.t.Fatal(err)
			}
		}, CodeNoPassphrase, ErrNoPassphrase},
		{"an unreadable file", func(f *fixture) {
			// A directory where the file should be: it opens and cannot be read.
			if err := os.Remove(settingsFile(f)); err != nil {
				f.t.Fatal(err)
			}
			if err := os.Mkdir(settingsFile(f), 0o700); err != nil {
				f.t.Fatal(err)
			}
		}, CodeSettingsUnreadable, ErrSettingsUnreadable},
	} {
		f := newFixture(t, nil)
		f.dump(now.Add(-time.Hour), backup.KindScheduled, 10)
		f.mode(f.userID, modeDaily)
		c.fault(f)

		if _, err := f.sendNow(); !errors.Is(err, c.refusal) {
			t.Errorf("%s: SendNow() = %v, want %v", c.name, err, c.refusal)
		}
		if got := f.failure(f.userID); got != "" {
			t.Errorf("%s: a refusal of send now recorded %q", c.name, got)
		}
		f.pass()
		if got := f.failure(f.userID); got != c.code {
			t.Errorf("%s: the pass recorded %q, want %q", c.name, got, c.code)
		}
		if len(f.mailer.mails()) != 0 {
			t.Errorf("%s: something was mailed", c.name)
		}
		f.noTemps()
	}
}

// --- send now ------------------------------------------------------------------

func TestSendNowRefusalsRecordNothingAndSendNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	if _, err := f.sendNow(); !errors.Is(err, ErrNoBackup) {
		t.Errorf("SendNow() with no dump = %v", err)
	}
	f.savePassphrase("", 2)
	if _, err := f.sendNow(); !errors.Is(err, ErrNoPassphrase) {
		t.Errorf("SendNow() with neither = %v, want the passphrase first", err)
	}
	if _, found := f.row(f.userID); found {
		t.Error("a refusal made a row")
	}
}

// A user on the defaults has no row: the send makes one, with the defaults.
func TestSendNowForAUserWithNoRowMakesOneWithTheDefaults(t *testing.T) {
	t.Parallel()
	for _, fail := range []bool{false, true} {
		f := newFixture(t, nil)
		_, hash, _ := f.dump(now.Add(-time.Hour), backup.KindScheduled, 10)
		if fail {
			f.mailer.fail = &email.SendError{Code: email.CodeDial}
		}
		_, _ = f.sendNow()
		row, found := f.row(f.userID)
		if !found || row.BackupAlerts != 1 || row.BackupsByMail != "off" {
			t.Fatalf("fail %v: row = %+v, found %v, want the defaults", fail, row, found)
		}
		if fail {
			f.wantNoMarks(f.userID)
			if f.failure(f.userID) != "dial" {
				t.Errorf("failure = %q", f.failure(f.userID))
			}
		} else {
			f.wantMarks(f.userID, hash, now)
		}
	}
}

func TestTheMinimumGap(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		gap  time.Duration
		ago  time.Duration
		wait time.Duration
	}{
		{"just mailed", 10 * time.Minute, 0, 10 * time.Minute},
		{"one second short", 10 * time.Minute, 10*time.Minute - time.Second, time.Second},
		{"at the gap", 10 * time.Minute, 10 * time.Minute, 0},
		{"no limit", 0, 0, 0},
		{"a mark in the future", 10 * time.Minute, -48 * time.Hour, 0},
	} {
		f := newFixture(t, func(cfg *Config) { cfg.SendNowGap = c.gap })
		f.dump(now.Add(-time.Hour), backup.KindScheduled, 10)
		// A scheduled mail's mark counts like any other.
		f.mode(f.userID, modeDaily)
		f.mark(f.userID, "ffffffffffff", now.Add(-c.ago))
		_, err := f.sendNow()
		var soon *TooSoonError
		switch {
		case c.wait == 0 && err != nil:
			t.Errorf("%s: SendNow() = %v, want it sent", c.name, err)
		case c.wait > 0 && (!errors.As(err, &soon) || soon.Wait != c.wait):
			t.Errorf("%s: SendNow() = %v, want too soon by %v", c.name, err, c.wait)
		case c.wait > 0 && f.failure(f.userID) != "":
			t.Errorf("%s: a refusal was recorded", c.name)
		}
	}
}

// --- P1: nothing is locked while sending, and the marks follow what was sent ------

func TestTheSettingsLockIsFreeWhileEncryptingAndSending(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	free := func(where string) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := f.lock.Lock(ctx); err != nil {
			t.Errorf("the settings lock is held while %s", where)
			return
		}
		f.lock.Unlock()
	}
	f.cfg.Encrypt = func(ctx context.Context, dst io.Writer, src io.Reader, p string) error {
		free("encrypting")
		return plainCopy(ctx, dst, src, p)
	}
	f.s = New(f.cfg)
	f.mailer.during = func(context.Context, email.Message) error { free("sending"); return nil }
	f.dump(now.Add(-time.Hour), backup.KindScheduled, 10)
	f.mode(f.userID, modeDaily)
	f.pass()
	if len(f.mailer.mails()) != 1 {
		t.Fatal("nothing was sent")
	}
}

// The marks are written under the lock: while another holds it, they wait.
func TestTheMarksWaitForTheSettingsLock(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	_, hash, _ := f.dump(now.Add(-time.Hour), backup.KindScheduled, 10)
	f.mode(f.userID, modeDaily)
	if err := f.lock.Lock(context.Background()); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { f.pass(); close(done) }()
	select {
	case <-done:
		t.Fatal("the marks were written without the lock")
	case <-time.After(300 * time.Millisecond):
	}
	f.wantNoMarks(f.userID)
	f.lock.Unlock()
	<-done
	f.wantMarks(f.userID, hash, now)
}

func TestAChangeDuringASendLeavesTheMarksClear(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(f *fixture){
		"the passphrase changed":     func(f *fixture) { f.savePassphrase(newPhrase, 3) },
		"the passphrase was cleared": func(f *fixture) { f.savePassphrase("", 2) },
		"the account email changed": func(f *fixture) {
			if _, err := f.sqlDB.Exec(`UPDATE "user" SET email = 'baru@example.org' WHERE id = ?`, f.userID); err != nil {
				f.t.Fatal(err)
			}
		},
	} {
		for _, hadRow := range []bool{true, false} {
			f := newFixture(t, nil)
			f.dump(now.Add(-time.Hour), backup.KindScheduled, 10)
			if hadRow {
				f.mode(f.userID, modeDaily)
			}
			f.mailer.during = func(context.Context, email.Message) error { change(f); return nil }
			if _, err := f.sendNow(); err != nil {
				t.Fatalf("%s: SendNow() = %v", name, err)
			}
			f.wantNoMarks(f.userID)
		}
	}
}

// A failure is about the address it was sent to: an email change drops it.
func TestAnEmailChangeDuringAFailedSendRecordsNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.dump(now.Add(-time.Hour), backup.KindScheduled, 10)
	f.mode(f.userID, modeDaily)
	f.mailer.during = func(context.Context, email.Message) error {
		if _, err := f.sqlDB.Exec(`UPDATE "user" SET email = 'baru@example.org' WHERE id = ?`, f.userID); err != nil {
			f.t.Fatal(err)
		}
		return &email.SendError{Code: email.CodeRcpt}
	}
	f.pass()
	if got := f.failure(f.userID); got != "" {
		t.Errorf("recorded %q against the new address", got)
	}
}

// --- overlap, ticks and shutdown ------------------------------------------------

// held blocks every send until release is closed, and counts how many are inside
// at once.
type held struct {
	mu      sync.Mutex
	inside  int
	most    int
	entered chan struct{}
	release chan struct{}
}

func holdSends(f *fixture) *held {
	h := &held{entered: make(chan struct{}, 10), release: make(chan struct{})}
	f.mailer.during = func(ctx context.Context, _ email.Message) error {
		h.mu.Lock()
		h.inside++
		h.most = max(h.most, h.inside)
		h.mu.Unlock()
		defer func() { h.mu.Lock(); h.inside--; h.mu.Unlock() }()
		h.entered <- struct{}{}
		select {
		case <-h.release:
			return nil
		case <-ctx.Done():
			return &email.SendError{Code: email.CodeCanceled}
		}
	}
	return h
}

func TestTwoSendsToOneUserNeverOverlap(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.dump(now.Add(-time.Hour), backup.KindScheduled, 10)
	f.mode(f.userID, modeDaily)
	h := holdSends(f)

	passed := make(chan struct{})
	go func() { f.pass(); close(passed) }()
	<-h.entered
	second := make(chan error, 1)
	go func() { _, err := f.sendNow(); second <- err }()
	select {
	case err := <-second:
		t.Fatalf("send now did not wait for the send in flight: %v", err)
	case <-h.entered:
		t.Fatal("two sends at once")
	case <-time.After(300 * time.Millisecond):
	}
	close(h.release)
	<-passed
	// It waited, then ran its checks against what the first send left.
	var soon *TooSoonError
	if err := <-second; !errors.As(err, &soon) {
		t.Errorf("send now after the pass = %v, want too soon", err)
	}
	if h.most != 1 || len(f.mailer.mails()) != 1 {
		t.Errorf("most at once %d, mails %d", h.most, len(f.mailer.mails()))
	}
}

func TestAHangUpDoesNotCancelASendButEndsAWait(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	_, hash, _ := f.dump(now.Add(-time.Hour), backup.KindScheduled, 10)
	h := holdSends(f)
	ctx, hangUp := context.WithCancel(context.Background())
	first := make(chan error, 1)
	go func() { _, err := f.s.SendNow(ctx, f.userID); first <- err }()
	<-h.entered

	waiting, giveUp := context.WithCancel(context.Background())
	second := make(chan error, 1)
	go func() { _, err := f.s.SendNow(waiting, f.userID); second <- err }()
	giveUp()
	if err := <-second; !errors.Is(err, context.Canceled) {
		t.Errorf("a queued send now whose client left = %v", err)
	}

	hangUp()
	select {
	case err := <-first:
		t.Fatalf("the hang-up ended the send: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	close(h.release)
	if err := <-first; err != nil {
		t.Fatalf("SendNow() = %v", err)
	}
	f.wantMarks(f.userID, hash, now)
}

// Shutdown cancels a send in flight, Run waits for it, and nothing is recorded.
func TestShutdownCancelsASendAndRecordsNothing(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"pass", "send now"} {
		f := newFixture(t, nil)
		f.dump(now.Add(-time.Hour), backup.KindScheduled, 10)
		f.mode(f.userID, modeDaily)
		h := holdSends(f)
		ctx, shutdown := context.WithCancel(context.Background())
		stopped := make(chan struct{})
		go func() { f.s.Run(ctx); close(stopped) }()
		result := make(chan error, 1)
		if how == "pass" {
			f.s.AfterTick(backup.TickResult{})
		} else {
			go func() { _, err := f.sendNow(); result <- err }()
		}
		<-h.entered
		shutdown()
		select {
		case <-stopped:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: Run did not return", how)
		}
		if how == "send now" {
			select {
			case err := <-result:
				if codeOf(err) != "canceled" {
					t.Errorf("SendNow() = %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("send now did not return")
			}
			if _, err := f.sendNow(); codeOf(err) != "canceled" {
				t.Errorf("SendNow() after shutdown = %v", err)
			}
		}
		h.mu.Lock()
		inside := h.inside
		h.mu.Unlock()
		if inside != 0 {
			t.Errorf("%s: Run returned with a send still in flight", how)
		}
		if got := f.failure(f.userID); got != "" {
			t.Errorf("%s: shutdown recorded %q", how, got)
		}
		f.wantNoMarks(f.userID)
		f.noTemps()
		if !strings.Contains(f.logs.String(), "interrupted by shutdown") {
			t.Errorf("%s: the cut-off send was not logged", how)
		}
	}
}

// AfterTick asks for a pass after an ordinary tick, its own failure included, never
// for a press's, and never blocks.
func TestAfterTick(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.s.AfterTick(backup.TickResult{Press: true, PressID: 1, WroteDump: true})
	if len(f.s.wake) != 0 {
		t.Error("a press tick asked for a send pass")
	}
	f.s.AfterTick(backup.TickResult{Err: errors.New("the dump failed")})
	f.s.AfterTick(backup.TickResult{})
	if len(f.s.wake) != 1 {
		t.Errorf("remembered signals = %d, want one", len(f.s.wake))
	}
}

func TestLogsCarryCodesAndNoAddressPassphraseOrRelayWords(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.dump(now.Add(-time.Hour), backup.KindScheduled, 10)
	f.mode(f.userID, modeDaily)
	f.mailer.fail = fmt.Errorf("550 %s rejected: %w", address, &email.SendError{Code: email.CodeRcpt})
	f.pass()
	f.mailer.fail = nil
	f.pass()
	out := f.logs.String()
	if !strings.Contains(out, "code=rcpt") {
		t.Errorf("no code in the log:\n%s", out)
	}
	for _, secret := range []string{address, passphrase, "550", "rejected"} {
		if strings.Contains(out, secret) {
			t.Errorf("the log holds %q:\n%s", secret, out)
		}
	}
}

// What waits on disk while a relay is slow is private and where the boot sweep looks.
func TestTheTempFileIsPrivateAndInTheBackupDirectory(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.dump(now.Add(-time.Hour), backup.KindScheduled, 10)
	checked := false
	f.mailer.during = func(_ context.Context, msg email.Message) error {
		checked = true
		info, err := os.Stat(msg.Attachment.Path)
		if err != nil {
			t.Errorf("Stat() = %v", err)
			return nil
		}
		if got := info.Mode().Perm(); got != 0o600 {
			t.Errorf("mode = %o, want 600", got)
		}
		if got := filepath.Dir(msg.Attachment.Path); got != f.dir {
			t.Errorf("directory = %s, want the backup directory %s", got, f.dir)
		}
		return nil
	}
	if _, err := f.sendNow(); err != nil || !checked {
		t.Fatalf("SendNow() = %v, sent %v", err, checked)
	}
}

// L6 with nothing new to send: she is still told why no backup can come.
func TestNoPassphraseIsRecordedEvenWhenNothingChanged(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.mode(f.userID, modeDaily)
	_, hash, _ := f.dump(now.Add(-48*time.Hour), backup.KindScheduled, 10)
	f.mark(f.userID, hash, now.Add(-48*time.Hour))
	f.savePassphrase("", 2)
	f.pass()
	if got := f.failure(f.userID); got != CodeNoPassphrase {
		t.Errorf("recorded %q, want %q", got, CodeNoPassphrase)
	}
}

// A relay that never finishes is cut off, as a failure of its own and not a shutdown.
func TestASendPastItsLimitIsAFailure(t *testing.T) {
	t.Parallel()
	f := newFixture(t, func(c *Config) { c.SendTimeout = 20 * time.Millisecond })
	f.mode(f.userID, modeDaily)
	f.dump(now.Add(-time.Hour), backup.KindScheduled, 10)
	f.mailer.during = func(ctx context.Context, _ email.Message) error {
		<-ctx.Done()
		return &email.SendError{Code: email.CodeTimeout}
	}
	f.pass()
	if got := f.failure(f.userID); got != string(email.CodeTimeout) {
		t.Errorf("recorded %q, want timeout", got)
	}
}

// What changed while the backup was being encrypted counts: the mail goes to the
// address as it is when it leaves, and a scheduled one only if it is still wanted.
func TestTheRecipientIsReadAgainAfterEncrypting(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		change string
		wantTo string
	}{
		{"the email changed", `UPDATE "user" SET email = 'baru@example.org' WHERE id = ?`, "baru@example.org"},
		{"backups by mail turned off", `UPDATE user_mail_settings SET backups_by_mail = 'off' WHERE user_id = ?`, ""},
	} {
		var f *fixture
		f = newFixture(t, func(cfg *Config) {
			cfg.Encrypt = func(ctx context.Context, dst io.Writer, src io.Reader, p string) error {
				if _, err := f.sqlDB.Exec(c.change, f.userID); err != nil {
					t.Error(err)
				}
				return plainCopy(ctx, dst, src, p)
			}
		})
		f.mode(f.userID, modeDaily)
		_, hash, _ := f.dump(now.Add(-time.Hour), backup.KindScheduled, 10)
		f.pass()
		mails := f.mailer.mails()
		if c.wantTo == "" {
			if len(mails) != 0 || f.failure(f.userID) != "" {
				t.Errorf("%s: %d mails, failure %q; want neither", c.name, len(mails), f.failure(f.userID))
			}
			f.wantNoMarks(f.userID)
		} else if len(mails) != 1 || mails[0].msg.To != c.wantTo {
			t.Errorf("%s: mails = %+v, want one to %s", c.name, mails, c.wantTo)
		} else {
			f.wantMarks(f.userID, hash, now)
		}
		f.noTemps()
	}
}

// Send now is asked for, so the cadence being off does not drop it.
func TestSendNowGoesOutWhateverTheCadence(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.mode(f.userID, "off")
	f.dump(now.Add(-time.Hour), backup.KindScheduled, 10)
	if attached, err := f.sendNow(); err != nil || !attached || len(f.mailer.mails()) != 1 {
		t.Errorf("SendNow() = %v, %v, mails %d", attached, err, len(f.mailer.mails()))
	}
}

// P6: behind a mail that is still going, send now gives up and says so.
func TestSendNowSaysWhenAnotherMailIsStillSending(t *testing.T) {
	t.Parallel()
	f := newFixture(t, func(c *Config) { c.InProgressWait = 20 * time.Millisecond })
	f.dump(now.Add(-time.Hour), backup.KindScheduled, 10)
	f.mode(f.userID, modeDaily)
	h := holdSends(f)
	passed := make(chan struct{})
	go func() { f.pass(); close(passed) }()
	<-h.entered
	if _, err := f.sendNow(); !errors.Is(err, ErrInProgress) {
		t.Errorf("SendNow() = %v, want ErrInProgress", err)
	}
	close(h.release)
	<-passed
	if n := len(f.mailer.mails()); n != 1 || f.failure(f.userID) != "" {
		t.Errorf("mails %d, failure %q; want the pass's one and none", n, f.failure(f.userID))
	}
}

// P8: a change of email or passphrase clears the marks, not the gap. A failed send
// opens none.
func TestTheGapOutlivesClearedMarks(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.mode(f.userID, modeDaily)
	f.dump(now.Add(-time.Hour), backup.KindScheduled, 10)
	f.mailer.fail = &email.SendError{Code: email.CodeDial}
	if _, err := f.sendNow(); codeOf(err) != "dial" {
		t.Fatalf("SendNow() = %v", err)
	}
	f.mailer.fail = nil
	if _, err := f.sendNow(); err != nil {
		t.Fatalf("a retry after a failure = %v", err)
	}
	if err := f.q.ClearAllMailedMarks(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.at(now.Add(4 * time.Minute))
	var soon *TooSoonError
	if _, err := f.sendNow(); !errors.As(err, &soon) || soon.Wait != 6*time.Minute {
		t.Errorf("SendNow() with the marks cleared = %v, want too soon by 6m", err)
	}
	// The next pass is not send now: it mails under the new passphrase at once (M16).
	f.pass()
	if n := len(f.mailer.mails()); n != 2 {
		t.Errorf("mails = %d, want the pass's too", n)
	}
}
