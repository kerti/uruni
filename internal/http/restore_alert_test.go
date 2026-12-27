package http

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kerti/uruni/internal/alerts"
	"github.com/kerti/uruni/internal/auth"
	"github.com/kerti/uruni/internal/backup"
	"github.com/kerti/uruni/internal/email"
	"github.com/kerti/uruni/internal/ledger"
	"github.com/kerti/uruni/internal/store"
)

// ADR-058 section 3 (#1013): every successful in-app restore and undo sends its alert
// to the treasurer whenever mail is set up, whatever the alerts switch; a send that
// fails or hangs never changes the answer.

type alertMailer struct {
	mu      sync.Mutex
	sent    []email.Message
	err     error
	block   chan struct{} // when set, Send waits on it
	arrived chan struct{} // closed when the first Send began
	once    sync.Once
}

func (m *alertMailer) Send(ctx context.Context, msg email.Message) error {
	if m.arrived != nil {
		m.once.Do(func() { close(m.arrived) })
	}
	if m.block != nil {
		select {
		case <-m.block:
		case <-ctx.Done():
			return &email.SendError{Code: email.CodeCanceled}
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	m.sent = append(m.sent, msg)
	return nil
}

func (m *alertMailer) messages() []email.Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]email.Message(nil), m.sent...)
}

type alertFixture struct {
	t         *testing.T
	raw       http.Handler
	h         http.Handler
	sqlDB     *sql.DB
	backupDir string
	mailer    *alertMailer
	alerts    *alerts.Alerter
}

// newAlertFixture is the stubbed-auth router with the alerter wired as serve wires it.
func newAlertFixture(t *testing.T, mailer *alertMailer, enabled bool) *alertFixture {
	t.Helper()
	sqlDB := testStoreDB(t)
	uploadsDir, backupDir := t.TempDir(), t.TempDir()
	q := store.New(sqlDB)
	al := alerts.New(alerts.Config{Mailer: mailer, Enabled: enabled, Queries: q, BaseURL: "https://uruni.example.org", Logger: testLogger()})
	raw := New(Deps{
		Assets: testAssets(), Build: testBuild, Ledger: ledger.New(sqlDB), Queries: q, DB: sqlDB, Logger: testLogger(),
		Auth: auth.New(sqlDB, auth.WithPasswordFuncs(
			func(p string) (string, error) { return "stub:" + p, nil },
			func(p, encoded string) (bool, error) { return encoded == "stub:"+p, nil },
		)),
		UploadsDir: uploadsDir, BackupDir: backupDir, MailEnabled: enabled, Alerts: al,
	})
	reg := postRegister(t, raw, "treasurer@example.org", fixturePassword)
	if reg.Code != http.StatusCreated {
		t.Fatalf("fixture POST /api/register = %d (body: %s)", reg.Code, reg.Body.String())
	}
	f := &alertFixture{t: t, raw: raw, h: withSessionCookie{Handler: raw, token: sessionCookie(reg)}, sqlDB: sqlDB, backupDir: backupDir, mailer: mailer, alerts: al}
	t.Cleanup(al.Wait)
	return f
}

func (f *alertFixture) signIn() {
	f.t.Helper()
	rec := loginWith(f.t, f.raw, "treasurer@example.org", fixturePassword, "198.51.100.77")
	if rec.Code != http.StatusOK {
		f.t.Fatalf("sign in = %d %s", rec.Code, rec.Body.String())
	}
	f.h = withSessionCookie{Handler: f.raw, token: sessionCookie(rec)}
}

// confirmUpload restores the fixture's own backup as an uploaded file.
func (f *alertFixture) confirmUpload(zipBytes []byte) {
	f.t.Helper()
	token := decodeInspectToken(f.t, postRestoreInspect(f.t, f.h, zipBytes))
	if rec := postRestoreConfirm(f.t, f.h, token, fixturePassword); rec.Code != http.StatusOK {
		f.t.Fatalf("POST /api/restore/confirm = %d %s", rec.Code, rec.Body.String())
	}
}

func TestRestoreFromAnUploadSendsTheAlertAndIgnoresTheAlertsSwitch(t *testing.T) {
	t.Parallel()
	f := newAlertFixture(t, &alertMailer{}, true)
	setUpFund(t, f.h)
	zipBytes := downloadRealBackupZip(t, f.h)
	// The alerts switch is off: the tripwire does not care.
	if _, err := f.sqlDB.Exec(`INSERT INTO user_mail_settings (user_id, backup_alerts) SELECT id, 0 FROM "user"`); err != nil {
		t.Fatalf("switching alerts off: %v", err)
	}

	f.confirmUpload(zipBytes)
	f.alerts.Wait()

	msgs := f.mailer.messages()
	if len(msgs) != 1 {
		t.Fatalf("sent %d mails, want 1", len(msgs))
	}
	m := msgs[0]
	if m.To != "treasurer@example.org" || m.Subject != "Uruni: data dipulihkan dari cadangan" {
		t.Errorf("To, Subject = %q, %q", m.To, m.Subject)
	}
	for _, want := range []string{"Oleh: lewat aplikasi", "Cadangan: file yang diunggah, catatan terakhir ", "Waktu: ", " WIB\n", "periksa datanya: https://uruni.example.org/."} {
		if !strings.Contains(m.Text, want) {
			t.Errorf("text lacks %q:\n%s", want, m.Text)
		}
	}
	// Nothing of the fund's data: no name, no amount.
	if strings.Contains(m.Text, "Kas") || strings.Contains(m.HTML, "Rp") {
		t.Errorf("the mail carries data of the fund:\n%s", m.Text)
	}
}

func TestRestoreFromAStoredDumpNamesItsKindAndDate(t *testing.T) {
	t.Parallel()
	f := newAlertFixture(t, &alertMailer{}, true)
	setUpFund(t, f.h)
	zipBytes := downloadRealBackupZip(t, f.h)
	for kind, want := range map[backup.Kind]string{
		backup.KindScheduled: "Cadangan: 20 Desember 2026, Harian\n",
		backup.KindManual:    "Cadangan: 20 Desember 2026, Manual\n",
	} {
		name := backup.BuildDumpName(time.Date(2026, 12, 20, 12, 0, 0, 0, time.FixedZone("WIB", 7*3600)), kind, backup.FormatVersion, "eeeeeeeeeeeeeeee")
		writeTestDumpFile(t, f.backupDir, name, zipBytes)
		token := decodeInspectToken(t, postRestoreInspectStored(t, f.h, name))
		if rec := postRestoreConfirm(t, f.h, token, fixturePassword); rec.Code != http.StatusOK {
			t.Fatalf("confirm = %d %s", rec.Code, rec.Body.String())
		}
		f.alerts.Wait()
		f.signIn()
		msgs := f.mailer.messages()
		if got := msgs[len(msgs)-1].Text; !strings.Contains(got, want) {
			t.Errorf("a %s dump: text lacks %q:\n%s", kind, want, got)
		}
	}
}

// The two encrypted routes send the alert too, each naming where its backup came from:
// the bucket's by the dump's own name, a hand-carried .age file as an upload.
func TestEncryptedRestoresNameWhereTheBackupCameFrom(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		inspect func(f *restoreFixture, cipher []byte) *httptest.ResponseRecorder
		want    string
	}{
		"bucket": {func(f *restoreFixture, cipher []byte) *httptest.ResponseRecorder {
			return f.inspectOffsite(f.put(1, cipher), nil) // 2 December 2026, 07.30 WIB
		}, "Cadangan: 2 Desember 2026, Harian\n"},
		"age upload": {func(f *restoreFixture, cipher []byte) *httptest.ResponseRecorder {
			return f.uploadForm(formPart{"passphrase", []byte(ofPassphrase)}, formPart{"file", cipher})
		}, "Cadangan: file yang diunggah, catatan terakhir "},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRestoreFixtureOn(t, newMailFixture(t, true))
			f.configure(1)
			f.wantRestoredThrough(c.inspect(f, encryptBytes(t, f.zip, ofPassphrase)))
			f.alerts.Wait()
			msgs := f.mailer.messages()
			if len(msgs) != 1 {
				t.Fatalf("sent %d mails, want 1", len(msgs))
			}
			if !strings.Contains(msgs[0].Text, c.want) {
				t.Errorf("text lacks %q:\n%s", c.want, msgs[0].Text)
			}
		})
	}
}

func TestFromDumpReadsAnUnknownNameAsAnUpload(t *testing.T) {
	t.Parallel()
	if got := fromDump("not a dump name"); got.Kind != alerts.KindUpload || !got.At.IsZero() {
		t.Errorf("fromDump(garbage) = %+v, want an upload", got)
	}
}

func TestARestoreIsNotFailedByASendError(t *testing.T) {
	t.Parallel()
	f := newAlertFixture(t, &alertMailer{err: &email.SendError{Code: email.CodeDial}}, true)
	setUpFund(t, f.h)
	zipBytes := downloadRealBackupZip(t, f.h)
	f.confirmUpload(zipBytes) // fatal unless 200
	f.alerts.Wait()
	if n := len(f.mailer.messages()); n != 0 {
		t.Errorf("sent %d mails through a failing relay", n)
	}
}

// A hung relay holds the send, not the answer: the confirm returns while the mail is
// still waiting, and the restore has already renewed the session.
func TestARestoreIsNotHeldByASlowRelay(t *testing.T) {
	t.Parallel()
	m := &alertMailer{block: make(chan struct{}), arrived: make(chan struct{})}
	f := newAlertFixture(t, m, true)
	setUpFund(t, f.h)
	zipBytes := downloadRealBackupZip(t, f.h)

	f.confirmUpload(zipBytes) // returns with the relay still blocked
	select {
	case <-m.arrived:
	case <-time.After(10 * time.Second):
		t.Fatal("the alert was never handed to the mailer")
	}
	if rec := getPath(f.h, "/api/fund"); rec.Code != http.StatusUnauthorized {
		t.Errorf("GET /api/fund after the restore = %d, want the old token refused", rec.Code)
	}
	if n := len(m.messages()); n != 0 {
		t.Fatalf("a mail was delivered before the relay answered: %d", n)
	}
	close(m.block)
	f.alerts.Wait()
	if n := len(m.messages()); n != 1 {
		t.Errorf("sent %d mails once the relay answered, want 1", n)
	}
}

func TestARefusedRestoreSendsNoAlert(t *testing.T) {
	t.Parallel()
	f := newAlertFixture(t, &alertMailer{}, true)
	setUpFund(t, f.h)
	zipBytes := downloadRealBackupZip(t, f.h)
	token := decodeInspectToken(t, postRestoreInspect(t, f.h, zipBytes))
	if rec := postRestoreConfirm(t, f.h, token, "wrong password"); rec.Code == http.StatusOK {
		t.Fatal("a wrong password restored")
	}
	f.alerts.Wait()
	if n := len(f.mailer.messages()); n != 0 {
		t.Errorf("sent %d mails for a refused restore", n)
	}
}

func TestMailOffSendsNoRestoreAlert(t *testing.T) {
	t.Parallel()
	f := newAlertFixture(t, &alertMailer{}, false)
	setUpFund(t, f.h)
	zipBytes := downloadRealBackupZip(t, f.h)
	f.confirmUpload(zipBytes)
	f.alerts.Wait()
	if n := len(f.mailer.messages()); n != 0 {
		t.Errorf("sent %d mails with mail off", n)
	}
}

func TestUndoSendsItsOwnAlertNamingTheRestoreItUndid(t *testing.T) {
	t.Parallel()
	f := newAlertFixture(t, &alertMailer{}, true)
	setUpFund(t, f.h)
	zipBytes := downloadRealBackupZip(t, f.h)
	if rec := patchFund(t, f.h, `{"name":"Renamed after the backup"}`); rec.Code != http.StatusOK {
		t.Fatalf("PATCH /api/fund = %d %s", rec.Code, rec.Body.String())
	}
	f.confirmUpload(zipBytes)
	f.alerts.Wait()
	f.signIn()
	if _, err := f.sqlDB.Exec(`INSERT INTO user_mail_settings (user_id, backup_alerts) SELECT id, 0 FROM "user"`); err != nil {
		t.Fatalf("switching alerts off: %v", err)
	}

	if rec := postUndo(t, f.h, currentOffer(t, f.h), fixturePassword); rec.Code != http.StatusOK {
		t.Fatalf("POST /api/restore/undo = %d %s", rec.Code, rec.Body.String())
	}
	f.alerts.Wait()

	msgs := f.mailer.messages()
	if len(msgs) != 2 {
		t.Fatalf("sent %d mails, want the restore's and the undo's", len(msgs))
	}
	undone := msgs[1]
	if undone.Subject != "Uruni: data dikembalikan ke sebelum pemulihan" {
		t.Errorf("Subject = %q", undone.Subject)
	}
	if !strings.Contains(undone.Text, "sesaat sebelum pemulihan tanggal ") || !strings.Contains(undone.Text, "Waktu: ") {
		t.Errorf("text:\n%s", undone.Text)
	}
}
