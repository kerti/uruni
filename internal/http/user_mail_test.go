package http

import (
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kerti/uruni/internal/offsite"
)

// ADR-058, #1012 (rulings L1 to L5, M16, M17): the signed-in user's own mail
// settings at /api/user/mail, and what a change of email or of the backup passphrase
// does to the marks beside them. The fixture is the off-site one, on an instance
// that sends mail, so the passphrase lives in the same settings file the routes read.

const mailURL = "/api/user/mail"

// markedHash is a last-mailed mark the tests plant: the 12 hex digits of a backup's
// change hash, as its file name carries them.
const markedHash = "0123456789ab"

func (f *offsiteFixture) putMail(alerts bool, mode, password string) *httptest.ResponseRecorder {
	f.t.Helper()
	body := map[string]any{"backup_alerts": alerts, "backups_by_mail": mode}
	if password != "" {
		body["current_password"] = password
	}
	return f.do(http.MethodPut, mailURL, body)
}

// mailRow is what the table holds, for the user with this id.
type mailMarks struct {
	alerts   int64
	mode     string
	hash     sql.NullString
	mailedAt sql.NullInt64
	failCode sql.NullString
	failAt   sql.NullInt64
}

func (f *offsiteFixture) mailMarks(userID int64) (m mailMarks, found bool) {
	f.t.Helper()
	err := f.db.QueryRow(`SELECT backup_alerts, backups_by_mail, last_mailed_hash12, last_mailed_at, last_failure_code, last_failure_at FROM user_mail_settings WHERE user_id = ?`, userID).
		Scan(&m.alerts, &m.mode, &m.hash, &m.mailedAt, &m.failCode, &m.failAt)
	if errors.Is(err, sql.ErrNoRows) {
		return mailMarks{}, false
	}
	if err != nil {
		f.t.Fatal(err)
	}
	return m, true
}

func (f *offsiteFixture) mailRowCount() int {
	f.t.Helper()
	var n int
	if err := f.db.QueryRow(`SELECT count(*) FROM user_mail_settings`).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

// theUserID is the one login's id.
func (f *offsiteFixture) theUserID() int64 {
	f.t.Helper()
	var id int64
	if err := f.db.QueryRow(`SELECT id FROM "user" ORDER BY id LIMIT 1`).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	return id
}

// plantMarks gives the user a row with every mark set, as a send (#1014) will leave it.
func (f *offsiteFixture) plantMarks(userID int64, mode string, alerts int) {
	f.t.Helper()
	if _, err := f.db.Exec(`INSERT INTO user_mail_settings (user_id, backup_alerts, backups_by_mail, last_mailed_hash12, last_mailed_at, last_failure_code, last_failure_at)
		VALUES (?, ?, ?, ?, 1790000000, 'dial', 1790000100)
		ON CONFLICT (user_id) DO UPDATE SET backup_alerts = excluded.backup_alerts, backups_by_mail = excluded.backups_by_mail,
		  last_mailed_hash12 = excluded.last_mailed_hash12, last_mailed_at = excluded.last_mailed_at,
		  last_failure_code = excluded.last_failure_code, last_failure_at = excluded.last_failure_at`,
		userID, alerts, mode, markedHash); err != nil {
		f.t.Fatal(err)
	}
}

func wantMarksCleared(t *testing.T, m mailMarks, what string) {
	t.Helper()
	if m.hash.Valid || m.mailedAt.Valid {
		t.Errorf("%s: the last-mailed marks = (%v, %v), want both cleared", what, m.hash, m.mailedAt)
	}
}

func wantMarksKept(t *testing.T, m mailMarks, what string) {
	t.Helper()
	if m.hash.String != markedHash || m.mailedAt.Int64 != 1790000000 {
		t.Errorf("%s: the last-mailed marks = (%v, %v), want them kept", what, m.hash, m.mailedAt)
	}
}

func TestMailSettingsDefaultForAUserWithNoRow(t *testing.T) {
	t.Parallel()
	f := newMailFixture(t, true)
	rec := f.do(http.MethodGet, mailURL, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if got := strings.TrimSpace(rec.Body.String()); got != `{"backup_alerts":true,"backups_by_mail":"off"}` {
		t.Errorf("GET = %s, want the defaults and no marks", got)
	}
	if n := f.mailRowCount(); n != 0 {
		t.Errorf("reading made %d row(s), want none: a row is made by the first write", n)
	}
}

func TestMailRoutesAreRefusedWhileMailIsOff(t *testing.T) {
	t.Parallel()
	f := newMailFixture(t, false)
	f.setPassphrase(ofPassphrase)
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"GET":            f.do(http.MethodGet, mailURL, nil),
		"PUT":            f.putMail(false, "off", ""),
		"PUT turning on": f.putMail(true, "daily", ofPassword),
		"PUT, no pw":     f.putMail(true, "weekly", ""),
		"PUT, wrong pw":  f.putMail(true, "weekly", "not-the-password"),
	} {
		if rec.Code != http.StatusConflict || decodeError(t, rec).Code != "mail_not_enabled" {
			t.Errorf("%s = %d %s, want 409 mail_not_enabled", name, rec.Code, rec.Body.String())
		}
	}
	if n := f.mailRowCount(); n != 0 {
		t.Errorf("a refused PUT stored %d row(s)", n)
	}
	// mail_not_enabled is a fact about the instance: it never spent an attempt at the password.
	if strings.Contains(f.logs.String(), "backups_by_mail_change_refused") {
		t.Error("a request refused for mail being off was counted as a password guess")
	}
}

func TestMailPutValidatesItsBody(t *testing.T) {
	t.Parallel()
	f := newMailFixture(t, true)
	f.setPassphrase(ofPassphrase)
	for _, c := range []struct {
		name  string
		body  map[string]any
		field string
	}{
		{"no backup_alerts", map[string]any{"backups_by_mail": "off"}, "backup_alerts"},
		{"no backups_by_mail", map[string]any{"backup_alerts": true}, "backups_by_mail"},
		{"a word that is no mode", map[string]any{"backup_alerts": true, "backups_by_mail": "hourly"}, "backups_by_mail"},
		{"an upper-case mode", map[string]any{"backup_alerts": true, "backups_by_mail": "Daily"}, "backups_by_mail"},
		{"an empty mode", map[string]any{"backup_alerts": true, "backups_by_mail": ""}, "backups_by_mail"},
		{"null alerts", map[string]any{"backup_alerts": nil, "backups_by_mail": "off"}, "backup_alerts"},
	} {
		rec := f.do(http.MethodPut, mailURL, c.body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s, want 400", c.name, rec.Code, rec.Body.String())
			continue
		}
		if e := decodeError(t, rec); e.Code != "invalid_argument" || e.Field != c.field {
			t.Errorf("%s = %+v, want invalid_argument on %s", c.name, e, c.field)
		}
	}
	// No user id in the body or the path: it is the caller's, and nothing else is read.
	if rec := f.do(http.MethodPut, mailURL, map[string]any{"backup_alerts": true, "backups_by_mail": "off", "user_id": 2}); rec.Code != http.StatusBadRequest {
		t.Errorf("a body naming a user id = %d, want 400 (unknown field)", rec.Code)
	}
	if n := f.mailRowCount(); n != 0 {
		t.Errorf("refused PUTs stored %d row(s)", n)
	}
}

// L2: the password only when backups by mail goes from off to daily or weekly.
func TestMailPasswordIsAskedOnlyWhenBackupsByMailTurnsOn(t *testing.T) {
	t.Parallel()
	f := newMailFixture(t, true)
	f.setPassphrase(ofPassphrase)
	id := f.theUserID()

	// The alerts switch, with backups by mail off: no password.
	if rec := f.putMail(false, "off", ""); rec.Code != http.StatusOK {
		t.Fatalf("alerts off = %d %s, want 200 with no password", rec.Code, rec.Body.String())
	}
	if got := strings.TrimSpace(f.do(http.MethodGet, mailURL, nil).Body.String()); got != `{"backup_alerts":false,"backups_by_mail":"off"}` {
		t.Errorf("GET after the alerts switch = %s", got)
	}

	// Off to a cadence: the password, wrong or missing is 403 and writes nothing.
	for _, pw := range []string{"", "not-the-password"} {
		for _, mode := range []string{"daily", "weekly"} {
			rec := f.putMail(false, mode, pw)
			if rec.Code != http.StatusForbidden || decodeError(t, rec).Code != "wrong_current_password" {
				t.Errorf("off to %s with password %q = %d %s, want 403 wrong_current_password", mode, pw, rec.Code, rec.Body.String())
			}
		}
	}
	if m, _ := f.mailMarks(id); m.mode != "off" {
		t.Errorf("a refused turn-on stored mode %q", m.mode)
	}
	if !strings.Contains(f.logs.String(), "backups_by_mail_change_refused") {
		t.Error("a wrong password left no security event")
	}

	rec := f.putMail(true, "daily", ofPassword)
	if rec.Code != http.StatusOK {
		t.Fatalf("off to daily with the password = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if got := strings.TrimSpace(rec.Body.String()); got != `{"backup_alerts":true,"backups_by_mail":"daily"}` {
		t.Errorf("PUT answered %s, want the GET's shape", got)
	}
	assertNoSecret(t, "PUT", rec)
	if !strings.Contains(f.logs.String(), "backups_by_mail_turned_on") {
		t.Error("turning backups by mail on left no security event")
	}

	// Between cadences, the alerts switch and turning it off: none.
	for _, c := range []struct {
		name   string
		alerts bool
		mode   string
	}{
		{"daily to weekly", true, "weekly"},
		{"weekly to daily", true, "daily"},
		{"alerts off while on", false, "daily"},
		{"the same again", false, "daily"},
		{"daily to off", false, "off"},
	} {
		if rec := f.putMail(c.alerts, c.mode, ""); rec.Code != http.StatusOK {
			t.Errorf("%s with no password = %d %s, want 200", c.name, rec.Code, rec.Body.String())
		}
	}
	if m, _ := f.mailMarks(id); m.mode != "off" || m.alerts != 0 {
		t.Errorf("row = %+v, want alerts off and mode off", m)
	}

	// Off again: asked again.
	if rec := f.putMail(true, "weekly", ""); rec.Code != http.StatusForbidden {
		t.Errorf("off to weekly with no password after turning it off = %d, want 403", rec.Code)
	}
}

// The password check is the downloads' throttle: one budget with every other password gate.
func TestMailTurnOnSharesTheLoginChangeBudget(t *testing.T) {
	t.Parallel()
	f := newMailFixture(t, true)
	f.holdWait = true
	f.setPassphrase(ofPassphrase)
	// A user already on daily, so the budget is spent on a turn-on after turning it off.
	if rec := f.putMail(true, "daily", ofPassword); rec.Code != http.StatusOK {
		t.Fatalf("setup: %d %s", rec.Code, rec.Body.String())
	}
	if rec := f.putMail(true, "off", ""); rec.Code != http.StatusOK {
		t.Fatalf("setup: %d %s", rec.Code, rec.Body.String())
	}
	for i := 0; i < loginRateLimitMaxAttempts; i++ {
		f.clk.advance(passwordWaitMax)
		if rec := f.putMail(true, "daily", "guess"); rec.Code != http.StatusForbidden {
			t.Fatalf("guess %d = %d, want 403", i+1, rec.Code)
		}
	}
	rec := f.putMail(true, "daily", ofPassword)
	if rec.Code != http.StatusTooManyRequests || decodeError(t, rec).Code != "too_many_requests" {
		t.Errorf("turn-on after the budget is spent = %d %s, want 429 too_many_requests", rec.Code, rec.Body.String())
	}
	if m, _ := f.mailMarks(f.theUserID()); m.mode != "off" {
		t.Errorf("a throttled turn-on stored mode %q", m.mode)
	}
	// The same budget refuses the passphrase routes too, and a PUT that asks no password is untouched by it.
	if rec := f.putPassphrase(ofPassphrase, ofPassword); rec.Code != http.StatusTooManyRequests {
		t.Errorf("passphrase set after the mail guesses = %d, want 429", rec.Code)
	}
	if rec := f.putMail(false, "off", ""); rec.Code != http.StatusOK {
		t.Errorf("an alerts switch with the budget spent = %d %s, want 200: it asks no password", rec.Code, rec.Body.String())
	}
}

// L3: two codes, each naming what was refused. Turning backups by mail on needs a passphrase.
func TestMailTurnOnNeedsAPassphrase(t *testing.T) {
	t.Parallel()
	f := newMailFixture(t, true)
	id := f.theUserID()

	// The password comes first: someone who does not hold it is told nothing of the passphrase.
	if rec := f.putMail(true, "daily", "not-the-password"); rec.Code != http.StatusForbidden {
		t.Errorf("wrong password with no passphrase = %d, want 403", rec.Code)
	}
	for _, mode := range []string{"daily", "weekly"} {
		rec := f.putMail(true, mode, ofPassword)
		if rec.Code != http.StatusConflict || decodeError(t, rec).Code != "backups_by_mail_needs_passphrase" {
			t.Errorf("turning on %s with no passphrase = %d %s, want 409 backups_by_mail_needs_passphrase", mode, rec.Code, rec.Body.String())
		}
	}
	if n := f.mailRowCount(); n != 0 {
		t.Errorf("a refused turn-on stored %d row(s), want nothing", n)
	}
	// Not the off-site save's code.
	if strings.Contains(f.putMail(true, "daily", ofPassword).Body.String(), "backup_passphrase_not_set") {
		t.Error("the answer carries the off-site save's code")
	}

	// What needs no passphrase still works: the alerts switch and staying off.
	if rec := f.putMail(false, "off", ""); rec.Code != http.StatusOK {
		t.Errorf("alerts off with no passphrase = %d, want 200", rec.Code)
	}

	// A settings file that cannot be used reads as no passphrase, as GET /api/backups/passphrase does.
	if err := os.MkdirAll(f.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.dir, offsite.SettingsFileName), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if rec := f.putMail(true, "daily", ofPassword); rec.Code != http.StatusConflict || decodeError(t, rec).Code != "backups_by_mail_needs_passphrase" {
		t.Errorf("turning on with an invalid settings file = %d %s, want 409 backups_by_mail_needs_passphrase", rec.Code, rec.Body.String())
	}
	if m, _ := f.mailMarks(id); m.mode != "off" {
		t.Errorf("stored mode %q, want off", m.mode)
	}

	// One that cannot be read at all is not a missing passphrase: setting one would be refused too.
	path := filepath.Join(f.dir, offsite.SettingsFileName)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if rec := f.putMail(true, "daily", ofPassword); rec.Code != http.StatusConflict || decodeError(t, rec).Code != "offsite_settings_unreadable" {
		t.Errorf("turning on with an unreadable settings file = %d %s, want 409 offsite_settings_unreadable", rec.Code, rec.Body.String())
	}
	if m, _ := f.mailMarks(id); m.mode != "off" {
		t.Errorf("stored mode %q after an unreadable file, want off", m.mode)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	f.setPassphrase(ofPassphrase)
	if rec := f.putMail(true, "daily", ofPassword); rec.Code != http.StatusOK {
		t.Errorf("turning on once a passphrase is set = %d %s, want 200", rec.Code, rec.Body.String())
	}
}

// The marks go on the wire as whole seconds UTC; the hash that names the backup never does.
func TestMailGetCarriesTheMarksAndPutKeepsThem(t *testing.T) {
	t.Parallel()
	f := newMailFixture(t, true)
	f.setPassphrase(ofPassphrase)
	id := f.theUserID()
	f.plantMarks(id, "daily", 1)

	rec := f.do(http.MethodGet, mailURL, nil)
	want := `{"backup_alerts":true,"backups_by_mail":"daily","last_mailed_at":"2026-09-21T14:13:20Z","last_failure":{"code":"dial","at":"2026-09-21T14:15:00Z"}}`
	if got := strings.TrimSpace(rec.Body.String()); got != want {
		t.Errorf("GET = %s\nwant %s", got, want)
	}
	if strings.Contains(rec.Body.String(), markedHash) {
		t.Error("the backup's hash is on the wire")
	}

	// A write of the two settings leaves every mark alone.
	if rec := f.putMail(false, "weekly", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"last_mailed_at":"2026-09-21T14:13:20Z"`) {
		t.Fatalf("PUT = %d %s, want 200 with the marks", rec.Code, rec.Body.String())
	}
	m, _ := f.mailMarks(id)
	wantMarksKept(t, m, "after a PUT")
	if m.failCode.String != "dial" || m.failAt.Int64 != 1790000100 {
		t.Errorf("the failure after a PUT = (%v, %v), want it kept", m.failCode, m.failAt)
	}
}

// ADR-058 section 2: writing the mail table touches no other table.
func TestMailPutLeavesTheUserRowAlone(t *testing.T) {
	t.Parallel()
	f := newMailFixture(t, true)
	f.setPassphrase(ofPassphrase)
	row := func() string {
		var s string
		if err := f.db.QueryRow(`SELECT id || '|' || email || '|' || password_hash || '|' || created_at FROM "user"`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	before := row()
	for _, c := range []struct {
		alerts bool
		mode   string
		pw     string
	}{{true, "daily", ofPassword}, {false, "weekly", ""}, {false, "off", ""}} {
		if rec := f.putMail(c.alerts, c.mode, c.pw); rec.Code != http.StatusOK {
			t.Fatalf("PUT %+v = %d %s", c, rec.Code, rec.Body.String())
		}
	}
	if after := row(); after != before {
		t.Errorf("the user row moved: %s -> %s", before, after)
	}
}

// L5: an email change forgets what was mailed to the old address, in the mail table only.
func TestEmailChangeClearsTheMailMarks(t *testing.T) {
	t.Parallel()
	f := newMailFixture(t, true)
	f.setPassphrase(ofPassphrase)
	id := f.theUserID()
	f.plantMarks(id, "weekly", 0)

	// A refused change (wrong password) clears nothing.
	if rec := f.do(http.MethodPost, "/api/user/email", map[string]any{"email": "new@uruni.test", "current_password": "nope"}); rec.Code != http.StatusForbidden {
		t.Fatalf("email change with a wrong password = %d, want 403", rec.Code)
	}
	m, _ := f.mailMarks(id)
	wantMarksKept(t, m, "after a refused email change")

	// A password change is not an email change.
	rec := f.do(http.MethodPost, "/api/user/password", map[string]any{"new_password": "a-new-long-password-1", "current_password": ofPassword})
	if rec.Code != http.StatusNoContent {
		t.Fatalf("password change = %d %s", rec.Code, rec.Body.String())
	}
	f.cookie = sessionCookie(rec)
	m, _ = f.mailMarks(id)
	wantMarksKept(t, m, "after a password change")

	var userBefore string
	if err := f.db.QueryRow(`SELECT password_hash FROM "user"`).Scan(&userBefore); err != nil {
		t.Fatal(err)
	}
	rec = f.do(http.MethodPost, "/api/user/email", map[string]any{"email": "new@uruni.test", "current_password": "a-new-long-password-1"})
	if rec.Code != http.StatusOK {
		t.Fatalf("email change = %d %s, want 200", rec.Code, rec.Body.String())
	}
	f.cookie = sessionCookie(rec)

	m, found := f.mailMarks(id)
	if !found {
		t.Fatal("the email change deleted the user's settings row")
	}
	wantMarksCleared(t, m, "after an email change")
	if m.failCode.Valid || m.failAt.Valid {
		t.Errorf("the last failure after an email change = (%v, %v), want it cleared", m.failCode, m.failAt)
	}
	if m.mode != "weekly" || m.alerts != 0 {
		t.Errorf("settings after an email change = %+v, want them untouched (weekly, alerts off)", m)
	}
	got := decodeInto[mailSettingsResponse](t, f.do(http.MethodGet, mailURL, nil))
	if got.LastMailedAt != nil || got.LastFailure != nil || got.BackupsByMail != "weekly" {
		t.Errorf("GET after an email change = %+v", got)
	}
}

// M16: a different passphrase clears every user's hash and instant, and only those.
func TestPassphraseChangeClearsEveryUsersLastMailedMarks(t *testing.T) {
	t.Parallel()
	f := newMailFixture(t, true)
	f.setPassphrase(ofPassphrase)
	first := f.theUserID()
	if _, err := f.db.Exec(`INSERT INTO "user" (email, password_hash, created_at) VALUES ('second@uruni.test', 'x', 1)`); err != nil {
		t.Fatal(err)
	}
	var second int64
	if err := f.db.QueryRow(`SELECT id FROM "user" WHERE email = 'second@uruni.test'`).Scan(&second); err != nil {
		t.Fatal(err)
	}
	f.plantMarks(first, "daily", 1)
	f.plantMarks(second, "weekly", 0)

	// The same value changes nothing, marks included.
	if rec := f.putPassphrase(ofPassphrase, ofPassword); rec.Code != http.StatusOK {
		t.Fatalf("same passphrase = %d", rec.Code)
	}
	for _, id := range []int64{first, second} {
		m, _ := f.mailMarks(id)
		wantMarksKept(t, m, "after the same passphrase")
	}

	if rec := f.putPassphrase(secondPassphrase, ofPassword); rec.Code != http.StatusOK {
		t.Fatalf("changed passphrase = %d %s", rec.Code, rec.Body.String())
	}
	for _, c := range []struct {
		id     int64
		mode   string
		alerts int64
	}{{first, "daily", 1}, {second, "weekly", 0}} {
		m, found := f.mailMarks(c.id)
		if !found {
			t.Fatalf("user %d lost its row", c.id)
		}
		wantMarksCleared(t, m, "after a passphrase change")
		if m.mode != c.mode || m.alerts != c.alerts {
			t.Errorf("user %d settings = %+v, want mode %s alerts %d untouched", c.id, m, c.mode, c.alerts)
		}
		// The failure says why the last send failed; a passphrase does not change that.
		if m.failCode.String != "dial" || m.failAt.Int64 != 1790000100 {
			t.Errorf("user %d failure = (%v, %v), want it kept", c.id, m.failCode, m.failAt)
		}
	}
}

// The marks go first: a settings file that cannot be written leaves the old passphrase and
// cleared marks, which costs one more mail under the old passphrase; the other order would
// leave a new passphrase and the old marks.
func TestPassphraseChangeClearsTheMarksBeforeTheFileIsWritten(t *testing.T) {
	t.Parallel()
	fail := false
	f := newOffsiteFixtureOpts(t, false, true, func(dir string, s offsite.Settings) error {
		if fail {
			return errors.New("disk full")
		}
		return offsite.SaveSettings(dir, s)
	})
	f.setPassphrase(ofPassphrase)
	id := f.theUserID()
	f.plantMarks(id, "daily", 1)

	fail = true
	if rec := f.putPassphrase(secondPassphrase, ofPassword); rec.Code != http.StatusInternalServerError {
		t.Fatalf("change with an unwritable file = %d, want 500", rec.Code)
	}
	fail = false
	if got := f.stored(); got.Passphrase != ofPassphrase {
		t.Errorf("the passphrase after a failed write = %q, want the old one", got.Passphrase)
	}
	m, _ := f.mailMarks(id)
	wantMarksCleared(t, m, "after a failed passphrase write")
	// The retry is still a change.
	if rec := f.putPassphrase(secondPassphrase, ofPassword); rec.Code != http.StatusOK {
		t.Fatalf("retry = %d", rec.Code)
	}
	if got := f.stored(); got.Passphrase != secondPassphrase {
		t.Errorf("passphrase after the retry = %q", got.Passphrase)
	}
}

// M17: Clear is refused while anyone has backups by mail on, after the off-site check.
func TestClearingThePassphraseIsRefusedWhileBackupsByMailAreOn(t *testing.T) {
	t.Parallel()
	f := newMailFixture(t, true)
	f.setPassphrase(ofPassphrase)
	if rec := f.putMail(true, "weekly", ofPassword); rec.Code != http.StatusOK {
		t.Fatalf("setup: %d %s", rec.Code, rec.Body.String())
	}

	// The password is asked first: a wrong one learns nothing of who uses the passphrase.
	if rec := f.clearPassphrase("nope"); rec.Code != http.StatusForbidden {
		t.Errorf("clear with a wrong password = %d, want 403", rec.Code)
	}
	rec := f.clearPassphrase(ofPassword)
	if rec.Code != http.StatusConflict || decodeError(t, rec).Code != "backup_passphrase_used_by_mail" {
		t.Fatalf("clear while a user has backups by mail on = %d %s, want 409 backup_passphrase_used_by_mail", rec.Code, rec.Body.String())
	}
	if got := f.stored(); got.Passphrase != ofPassphrase {
		t.Errorf("a refused clear changed the passphrase to %q", got.Passphrase)
	}

	// Off-site comes first: with a destination set, that is the answer.
	f.save(nil)
	rec = f.clearPassphrase(ofPassword)
	if rec.Code != http.StatusConflict || decodeError(t, rec).Code != "backup_passphrase_used_by_offsite" {
		t.Errorf("clear with a destination and mail on = %d %s, want 409 backup_passphrase_used_by_offsite", rec.Code, rec.Body.String())
	}
	if rec := f.do(http.MethodPost, "/api/offsite/remove", map[string]any{"current_password": ofPassword}); rec.Code != http.StatusOK {
		t.Fatalf("remove = %d %s", rec.Code, rec.Body.String())
	}
	rec = f.clearPassphrase(ofPassword)
	if rec.Code != http.StatusConflict || decodeError(t, rec).Code != "backup_passphrase_used_by_mail" {
		t.Errorf("clear after removing the destination, mail still on = %d %s, want used_by_mail", rec.Code, rec.Body.String())
	}

	// Turning mail off frees it; the alerts switch alone never held it.
	if rec := f.putMail(true, "off", ""); rec.Code != http.StatusOK {
		t.Fatalf("turn off: %d", rec.Code)
	}
	if rec := f.clearPassphrase(ofPassword); rec.Code != http.StatusNoContent {
		t.Errorf("clear once mail is off = %d %s, want 204", rec.Code, rec.Body.String())
	}
	if got := f.stored(); got.Passphrase != "" {
		t.Errorf("passphrase after a clear = %q, want none", got.Passphrase)
	}
	// And with none set, turning it back on is refused with its own code.
	rec = f.putMail(true, "daily", ofPassword)
	if rec.Code != http.StatusConflict || decodeError(t, rec).Code != "backups_by_mail_needs_passphrase" {
		t.Errorf("turn-on after the clear = %d %s, want 409 backups_by_mail_needs_passphrase", rec.Code, rec.Body.String())
	}
}

// TestClearingThePassphraseIgnoresMailChoicesWhileMailIsOff is L6 on #1012: with
// SMTP off the mail settings answer mail_not_enabled and cannot be turned off, so a
// daily or weekly choice left from when mail was on must not hold the passphrase.
func TestClearingThePassphraseIgnoresMailChoicesWhileMailIsOff(t *testing.T) {
	t.Parallel()
	f := newMailFixture(t, false)
	f.setPassphrase(ofPassphrase)
	if _, err := f.db.Exec(`INSERT INTO user_mail_settings (user_id, backup_alerts, backups_by_mail) SELECT id, 1, 'weekly' FROM "user"`); err != nil {
		t.Fatal(err)
	}
	if rec := f.putMail(true, "off", ""); rec.Code != http.StatusConflict || decodeError(t, rec).Code != "mail_not_enabled" {
		t.Fatalf("turning it off with mail off = %d %s, want 409 mail_not_enabled (the dead end L6 is about)", rec.Code, rec.Body.String())
	}
	if rec := f.clearPassphrase(ofPassword); rec.Code != http.StatusNoContent {
		t.Fatalf("clear with mail off and a stale weekly choice = %d %s, want 204", rec.Code, rec.Body.String())
	}
	if got := f.stored(); got.Passphrase != "" {
		t.Errorf("passphrase after the clear = %q, want none", got.Passphrase)
	}
}

// TestWireSampleMailSettings pins GET /api/user/mail's body, marks and all, as the
// web app's sample (web/src/test/wire/mail-settings.json). It sits beside
// TestWireSamples: that fund is built on an instance with mail off.
func TestWireSampleMailSettings(t *testing.T) {
	t.Parallel()
	f := newMailFixture(t, true)
	f.plantMarks(f.theUserID(), "daily", 1)
	rec := f.do(http.MethodGet, mailURL, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET = %d %s", rec.Code, rec.Body.String())
	}
	wireFixture{t: t}.write("mail-settings", rec.Body.Bytes())
}
