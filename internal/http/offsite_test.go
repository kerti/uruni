package http

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kerti/uruni/internal/alerts"
	"github.com/kerti/uruni/internal/auth"
	"github.com/kerti/uruni/internal/backup"
	"github.com/kerti/uruni/internal/backupmail"
	"github.com/kerti/uruni/internal/ledger"
	"github.com/kerti/uruni/internal/offsite"
	"github.com/kerti/uruni/internal/store"
)

// ADR-053, "Settings: one screen, one file, nothing in the database": the four
// /api/offsite routes, against a settings file in a temp directory and a fake
// bucket behind offsite.Store.

const (
	ofLogin = "bendahara@uruni.test"
	//nolint:gosec // not a credential - the fixed login of the test treasurer
	ofPassword = "kata-sandi-bendahara"

	// The values no response may ever contain.
	ofAccessKey  = "AKIATESTACCESSKEY1"
	ofSecretKey  = "test-secret-key-value-9f8e7d"
	ofPassphrase = "a passphrase of the treasurer"
)

// fakeBucket is the offsite.Store the routes talk to. List returns the keys in
// `keys`; Put and Get keep objects in memory so the connection test can read back
// what it wrote.
type fakeBucket struct {
	mu      sync.Mutex
	keys    []string
	listErr error
	putErr  error
	objects map[string][]byte
	calls   []string
	// prefixes is every prefix List was asked for. keys are listed whatever it is.
	prefixes []string
	// listGate, when set, holds every List until it is closed or the request ends.
	listGate chan struct{}
	// listWithin is how long the last List was given; 0 when it had no deadline.
	listWithin time.Duration
}

// logBuffer is a slog destination the tests can read back while handlers write.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func (b *fakeBucket) record(call string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, call)
}

// listedPrefixes joins every prefix List was asked for, for a one-line comparison.
func (b *fakeBucket) listedPrefixes() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.Join(b.prefixes, ",")
}

func (b *fakeBucket) called(call string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for _, c := range b.calls {
		if c == call {
			n++
		}
	}
	return n
}

func (b *fakeBucket) Put(_ context.Context, key string, body io.ReaderAt, size int64, _ string) error {
	b.record("put")
	if b.putErr != nil {
		return b.putErr
	}
	buf := make([]byte, size)
	if _, err := body.ReadAt(buf, 0); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.objects == nil {
		b.objects = map[string][]byte{}
	}
	b.objects[key] = buf
	return nil
}

func (b *fakeBucket) Get(_ context.Context, key string) (*offsite.Object, error) {
	b.record("get")
	b.mu.Lock()
	defer b.mu.Unlock()
	data, ok := b.objects[key]
	if !ok {
		return nil, &offsite.Error{Op: "GetObject", Category: offsite.CategoryNotFound, Status: 404}
	}
	return &offsite.Object{Body: io.NopCloser(bytes.NewReader(data)), Size: int64(len(data))}, nil
}

func (b *fakeBucket) List(ctx context.Context, opts offsite.ListOptions) ([]offsite.ObjectInfo, error) {
	b.record("list")
	b.mu.Lock()
	b.prefixes = append(b.prefixes, opts.Prefix)
	b.listWithin = 0
	if d, ok := ctx.Deadline(); ok {
		b.listWithin = time.Until(d)
	}
	b.mu.Unlock()
	if b.listGate != nil {
		select {
		case <-b.listGate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if b.listErr != nil {
		return nil, b.listErr
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []offsite.ObjectInfo
	for _, k := range b.keys {
		out = append(out, offsite.ObjectInfo{Key: k})
	}
	for k := range b.objects {
		if opts.Prefix != "" && strings.HasPrefix(k, opts.Prefix) {
			out = append(out, offsite.ObjectInfo{Key: k})
		}
	}
	return out, nil
}

type offsiteFixture struct {
	t   *testing.T
	clk *shiftClock
	// holdWait leaves the wait after a wrong password running, for a test about it.
	// Otherwise do waits it out, so that a test can go on to the right password.
	holdWait bool
	router   http.Handler
	cookie   string
	dir      string // the settings directory (not yet created)
	bucket   *fakeBucket
	// store, when set, is the offsite.Store the client factory hands out instead of bucket.
	store offsite.Store
	built []offsite.Config // every config the client factory was asked for
	logs  *logBuffer
	// runner is the uploader the routes talk to; backupDir is URUNI_BACKUP_DIR.
	runner    *fakeRunner
	presser   *fakePresser
	backupDir string
	// saveFile, when set, is the settings writer the router uses.
	saveFile func(dir string, s offsite.Settings) error
	// db is the database the router runs on, for tests that read or seed a table directly.
	db *sql.DB
	// mailer and alerts are the restore alerts' (ADR-058), set only on a mail fixture.
	mailer *alertMailer
	alerts *alerts.Alerter
	// sender is "Send a backup now"'s, over senderCfg; set only on a mail fixture.
	sender    *backupmail.Sender
	senderCfg backupmail.Config
}

func newOffsiteFixture(t *testing.T, demo bool) *offsiteFixture {
	return newOffsiteFixtureWith(t, demo, nil)
}

func newOffsiteFixtureWith(t *testing.T, demo bool, saveFile func(dir string, s offsite.Settings) error) *offsiteFixture {
	return newOffsiteFixtureOpts(t, demo, false, saveFile)
}

// newMailFixture is the off-site fixture on an instance that sends mail (or not): the
// mail settings share its settings file, its session and its password.
func newMailFixture(t *testing.T, mail bool) *offsiteFixture {
	return newOffsiteFixtureOpts(t, false, mail, nil)
}

func newOffsiteFixtureOpts(t *testing.T, demo, mail bool, saveFile func(dir string, s offsite.Settings) error) *offsiteFixture {
	t.Helper()
	f := &offsiteFixture{
		t: t, clk: &shiftClock{}, dir: filepath.Join(t.TempDir(), offsite.SettingsDirName), bucket: &fakeBucket{},
		logs: &logBuffer{}, saveFile: saveFile, runner: &fakeRunner{}, presser: &fakePresser{}, backupDir: t.TempDir(),
	}
	sqlDB := testStoreDB(t)
	f.db = sqlDB
	deps := Deps{
		Assets: testAssets(), Build: testBuild, Ledger: ledger.New(sqlDB, ledger.WithClock(f.clk.now)), Queries: store.New(sqlDB), DB: sqlDB,
		Logger: slog.New(slog.NewTextHandler(f.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Auth: auth.New(sqlDB, auth.WithPasswordFuncs(
			func(p string) (string, error) { return "stub:" + p, nil },
			func(p, encoded string) (bool, error) { return encoded == "stub:"+p, nil },
		)),
		UploadsDir: t.TempDir(), BackupDir: f.backupDir, MailEnabled: mail,
		OffsiteDir: f.dir, OffsiteSave: saveFile, Offsite: f.runner, Backups: f.presser,
		OffsiteStore: func(c offsite.Config) (offsite.Store, error) {
			f.built = append(f.built, c)
			if f.store != nil {
				return f.store, nil
			}
			return f.bucket, nil
		},
	}
	if demo {
		deps.Demo = &DemoLogin{Email: ofLogin, Password: ofPassword}
	}
	if mail {
		f.mailer = &alertMailer{}
		f.alerts = alerts.New(alerts.Config{Mailer: f.mailer, Enabled: true, Queries: store.New(sqlDB), Logger: testLogger()})
		t.Cleanup(f.alerts.Wait)
		deps.Alerts = f.alerts
		lock := offsite.NewSettingsLock()
		deps.SettingsLock = lock
		f.senderCfg = backupmail.Config{
			Mailer: f.mailer, Enabled: true, Catalog: f.alerts, Queries: store.New(sqlDB), Logger: testLogger(),
			BackupDir: f.backupDir, SettingsDir: f.dir, SettingsLock: lock,
			MaxAttachmentBytes: 1 << 20, SendNowGap: 10 * time.Minute, Encrypt: cheapEncrypt,
			Prove: func(string) error { return nil }, // the dumps here are hand-made bytes
		}
		f.sender = backupmail.New(f.senderCfg)
		deps.BackupMail = fixtureSender{f}
	}
	f.router = New(deps)
	reg := postRegister(t, f.router, ofLogin, ofPassword)
	if reg.Code != http.StatusCreated {
		t.Fatalf("POST /api/register = %d (body: %s)", reg.Code, reg.Body.String())
	}
	f.cookie = sessionCookie(reg)
	return f
}

func (f *offsiteFixture) do(method, path string, body any) *httptest.ResponseRecorder {
	f.t.Helper()
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			f.t.Fatal(err)
		}
		rd = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, rd)
	req.AddCookie(requestCookie("session", f.cookie))
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	if !f.holdWait && rec.Code == http.StatusForbidden {
		f.clk.advance(passwordWaitMax)
	}
	return rec
}

// settings is a PUT body: the full set of first-time fields, edited by the test.
func ofBody(edit func(m map[string]any)) map[string]any {
	m := map[string]any{
		"endpoint":         "https://s3.example.com",
		"bucket":           "uruni-backups",
		"region":           "auto",
		"path_style":       false,
		"access_key":       ofAccessKey,
		"secret_key":       ofSecretKey,
		"current_password": ofPassword,
	}
	if edit != nil {
		edit(m)
	}
	return m
}

// setPassphrase PUTs the backup passphrase and fails the test unless it answers 200.
func (f *offsiteFixture) setPassphrase(p string) {
	f.t.Helper()
	rec := f.do(http.MethodPut, "/api/backups/passphrase", map[string]any{"passphrase": p, "current_password": ofPassword})
	if rec.Code != http.StatusOK {
		f.t.Fatalf("PUT /api/backups/passphrase = %d %s", rec.Code, rec.Body.String())
	}
}

// ensurePassphrase sets ofPassphrase when the file holds none: an off-site save is
// refused without one (ADR-058 M17), so the tests that save a destination set it first.
func (f *offsiteFixture) ensurePassphrase() {
	f.t.Helper()
	if s, err := offsite.LoadSettings(f.dir); err != nil || s.Passphrase == "" {
		f.setPassphrase(ofPassphrase)
	}
}

// save PUTs a body and fails the test unless it answers 200. It sets the
// passphrase first when none is set.
func (f *offsiteFixture) save(edit func(m map[string]any)) {
	f.t.Helper()
	f.ensurePassphrase()
	rec := f.do(http.MethodPut, "/api/offsite", ofBody(edit))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"ready"`) {
		f.t.Fatalf("PUT /api/offsite = %d %s", rec.Code, rec.Body.String())
	}
}

func (f *offsiteFixture) stored() offsite.Settings {
	f.t.Helper()
	s, err := offsite.LoadSettings(f.dir)
	if err != nil {
		f.t.Fatalf("the settings file on disk: %v", err)
	}
	return s
}

func (f *offsiteFixture) fileExists() bool {
	_, err := os.Stat(filepath.Join(f.dir, offsite.SettingsFileName))
	return err == nil
}

func decodeInto[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decoding %s: %v", rec.Body.String(), err)
	}
	return v
}

func assertNoSecret(t *testing.T, where string, rec *httptest.ResponseRecorder) {
	t.Helper()
	body := rec.Body.String()
	for name, secret := range map[string]string{"access key": ofAccessKey, "secret key": ofSecretKey, "passphrase": ofPassphrase, "password": ofPassword} {
		if strings.Contains(body, secret) {
			t.Errorf("%s: the %s is in the response body: %s", where, name, body)
		}
	}
}

func TestOffsiteRoutesNeedASession(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/api/offsite"},
		{http.MethodPut, "/api/offsite"},
		{http.MethodPost, "/api/offsite/remove"},
		{http.MethodPost, "/api/offsite/test"},
	} {
		req := httptest.NewRequest(c.method, c.path, strings.NewReader(`{}`))
		rec := httptest.NewRecorder()
		f.router.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s with no session = %d, want 401", c.method, c.path, rec.Code)
		}
	}
}

func TestOffsiteStartsOffAndNothingIsWrittenByReadingIt(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	rec := f.do(http.MethodGet, "/api/offsite", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET = %d %s", rec.Code, rec.Body.String())
	}
	want := `{"status":"off","endpoint":"","bucket":"","region":"","path_style":false,"access_key_set":false,"secret_key_set":false}`
	if got := strings.TrimSpace(rec.Body.String()); got != want {
		t.Errorf("GET = %s\nwant %s", got, want)
	}
	if _, err := os.Stat(f.dir); err == nil {
		t.Error("reading the settings created the directory")
	}
}

func TestOffsiteNeverReturnsASecret(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	f.ensurePassphrase()

	put := f.do(http.MethodPut, "/api/offsite", ofBody(nil))
	if put.Code != http.StatusOK {
		t.Fatalf("PUT = %d %s", put.Code, put.Body.String())
	}
	assertNoSecret(t, "PUT", put)

	get := f.do(http.MethodGet, "/api/offsite", nil)
	assertNoSecret(t, "GET", get)
	// The shape, asserted on the raw JSON: two booleans, no secret field at all, and
	// no word of the passphrase, which has its own route.
	var raw map[string]any
	if err := json.Unmarshal(get.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"status": "ready", "endpoint": "https://s3.example.com", "bucket": "uruni-backups", "region": "auto", "path_style": false,
		"access_key_set": true, "secret_key_set": true,
	}
	if len(raw) != len(want) {
		t.Errorf("GET has keys %v, want exactly %v", raw, want)
	}
	for k, v := range want {
		if raw[k] != v {
			t.Errorf("GET[%q] = %v, want %v", k, raw[k], v)
		}
	}
	for _, banned := range []string{"access_key\"", "secret_key\"", "passphrase\"", "key_generation"} {
		if strings.Contains(get.Body.String(), banned) {
			t.Errorf("GET holds %s: %s", banned, get.Body.String())
		}
	}

	// A refused save does not echo what was sent, whatever refused it.
	for name, edit := range map[string]func(m map[string]any){
		"bad shape":       func(m map[string]any) { m["bucket"] = "NOT A BUCKET" },
		"passphrase sent": func(m map[string]any) { m["passphrase"] = ofPassphrase },
		"wrong password":  func(m map[string]any) { m["secret_key"] = ofSecretKey + "-new"; m["current_password"] = "nope" },
		"unknown field":   func(m map[string]any) { m["extra"] = ofPassphrase },
	} {
		rec := f.do(http.MethodPut, "/api/offsite", ofBody(edit))
		if rec.Code == http.StatusOK {
			t.Errorf("%s: PUT = 200", name)
		}
		assertNoSecret(t, name, rec)
	}

	// A test and a remove answer without them too.
	assertNoSecret(t, "test", f.do(http.MethodPost, "/api/offsite/test", nil))
	assertNoSecret(t, "remove", f.do(http.MethodPost, "/api/offsite/remove", map[string]any{"current_password": ofPassword}))
}

func TestOffsiteSaveChecksShapeAndNamesTheField(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	f.ensurePassphrase()
	cases := []struct {
		name  string
		edit  func(m map[string]any)
		field string
	}{
		{"no endpoint", func(m map[string]any) { m["endpoint"] = "" }, "endpoint"},
		{"endpoint without a scheme", func(m map[string]any) { m["endpoint"] = "s3.example.com" }, "endpoint"},
		{"endpoint with a path", func(m map[string]any) { m["endpoint"] = "https://s3.example.com/x" }, "endpoint"},
		{"metadata address", func(m map[string]any) { m["endpoint"] = "https://169.254.169.254"; m["path_style"] = true }, "endpoint"},
		{"plain http to a public address", func(m map[string]any) { m["endpoint"] = "http://203.0.113.9"; m["path_style"] = true }, "endpoint"},
		{"address without path style", func(m map[string]any) { m["endpoint"] = "https://203.0.113.9" }, "path_style"},
		{"no bucket", func(m map[string]any) { m["bucket"] = "" }, "bucket"},
		{"implausible bucket", func(m map[string]any) { m["bucket"] = "Has Spaces" }, "bucket"},
		{"no region", func(m map[string]any) { m["region"] = "  " }, "region"},
		{"no access key", func(m map[string]any) { m["access_key"] = "" }, "access_key"},
		{"no secret key", func(m map[string]any) { m["secret_key"] = "" }, "secret_key"},
		// The passphrase is no longer this route's: sending one is refused as any unknown key.
		{"a passphrase is not taken here", func(m map[string]any) { m["passphrase"] = ofPassphrase }, "passphrase"},
		// The shape is refused before the password is looked at, as for the login.
		{"bad shape beats wrong password", func(m map[string]any) { m["bucket"] = "!"; m["current_password"] = "nope" }, "bucket"},
	}
	for _, c := range cases {
		rec := f.do(http.MethodPut, "/api/offsite", ofBody(c.edit))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: PUT = %d %s, want 400", c.name, rec.Code, rec.Body.String())
			continue
		}
		got := decodeError(t, rec)
		if got.Code != "invalid_argument" || got.Field != c.field {
			t.Errorf("%s: error = %+v, want invalid_argument on %s", c.name, got, c.field)
		}
	}
	if f.stored().HasDestination() {
		t.Error("a refused save wrote a destination")
	}
	if len(f.bucket.calls) != 0 {
		t.Errorf("a refused save reached the bucket: %v", f.bucket.calls)
	}
}

func TestOffsiteSaveTrimsTheTypedNonSecretFields(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	f.save(func(m map[string]any) {
		m["endpoint"] = "  https://s3.example.com "
		m["bucket"] = " uruni-backups "
		m["region"] = " auto "
	})
	if got := f.stored(); got.Endpoint != "https://s3.example.com" || got.Bucket != "uruni-backups" || got.Region != "auto" {
		t.Errorf("stored = %+v", got)
	}
}

// ADR-057 section 7: any change (the first set included) asks the current password; a
// save that changes nothing does not. The
// passphrase has its own route and asks there. One field at a time, from a
// configured instance.
func TestOffsitePasswordIsAskedFieldByField(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		edit  func(m map[string]any)
		asked bool
	}{
		{"endpoint", func(m map[string]any) { m["endpoint"] = "https://s3.other.example.com" }, true},
		{"access key", func(m map[string]any) { m["access_key"] = "AKIAANOTHERKEY" }, true},
		{"secret key", func(m map[string]any) { m["secret_key"] = "another-secret-key" }, true},

		{"bucket", func(m map[string]any) { m["bucket"] = "another-bucket" }, true},
		{"region", func(m map[string]any) { m["region"] = "eu-central-1" }, true},
		{"path style", func(m map[string]any) { m["path_style"] = true }, true},
		{"nothing at all", func(_ map[string]any) {}, false},
		{"secrets blank, they stay", func(m map[string]any) { m["access_key"], m["secret_key"] = "", "" }, false},
		{"secrets re-sent unchanged", func(_ map[string]any) {}, false},
		{"bucket, region and path style together", func(m map[string]any) {
			m["bucket"], m["region"], m["path_style"] = "another-bucket", "eu-central-1", true
		}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := newOffsiteFixture(t, false)
			f.bucket.keys = nil
			f.save(nil)
			before := f.stored()

			// Without the password, then with a wrong one, then with the right one.
			for _, pw := range []string{"", "not-the-password"} {
				rec := f.do(http.MethodPut, "/api/offsite", ofBody(func(m map[string]any) {
					c.edit(m)
					m["current_password"] = pw
				}))
				if c.asked {
					if rec.Code != http.StatusForbidden || decodeError(t, rec).Code != "wrong_current_password" {
						t.Errorf("password %q: PUT = %d %s, want 403 wrong_current_password", pw, rec.Code, rec.Body.String())
					}
					if f.stored() != before {
						t.Errorf("password %q: a refused change reached the file", pw)
					}
				} else if rec.Code != http.StatusOK {
					t.Errorf("password %q: PUT = %d %s, want 200 without it", pw, rec.Code, rec.Body.String())
				}
			}
			if c.asked {
				rec := f.do(http.MethodPut, "/api/offsite", ofBody(c.edit))
				if rec.Code != http.StatusOK {
					t.Fatalf("with the password: PUT = %d %s", rec.Code, rec.Body.String())
				}
				if f.stored() == before {
					t.Error("with the password the change did not reach the file")
				}
			}
		})
	}
}

func TestOffsiteFirstSetAsksForThePasswordAndRefusesBeforeTheBucketIsListed(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	f.ensurePassphrase()
	rec := f.do(http.MethodPut, "/api/offsite", ofBody(func(m map[string]any) { delete(m, "current_password") }))
	if rec.Code != http.StatusForbidden || decodeError(t, rec).Code != "wrong_current_password" {
		t.Fatalf("PUT without a password = %d %s, want 403 wrong_current_password", rec.Code, rec.Body.String())
	}
	if f.stored().HasDestination() || len(f.bucket.calls) != 0 {
		t.Errorf("a refused first save left a destination (%v) or reached the bucket (%v)", f.stored().HasDestination(), f.bucket.calls)
	}
}

func TestOffsiteKeyGenerationFirstSave(t *testing.T) {
	t.Parallel()
	const dump = "uruni-20261002-003000-utc8-daily-fv2-0123456789ab"
	cases := []struct {
		name string
		keys []string
		want int
	}{
		{"empty bucket", nil, 1},
		{"k1 and k3 present", []string{dump + ".k1.zip.age", dump + ".k3.zip.age", "uruni-20261003-003000-utc8-daily-fv2-aaaaaaaaaaaa.k1.zip.age"}, 4},
		{"only k1", []string{dump + ".k1.zip.age"}, 2},
		{"highest is not the last listed", []string{dump + ".k7.zip.age", dump + ".k2.zip.age"}, 8},
		{"foreign and unparsable names are ignored", []string{
			offsite.ProbeKey, "notes.txt", "photos/holiday.jpg", dump + ".zip", dump + ".zip.age",
			dump + ".k0.zip.age", dump + ".k99999999999.zip.age", dump + ".kx.zip.age", "k9.zip.age",
		}, 1},
		{"foreign names beside a real one", []string{offsite.ProbeKey, "notes.txt", dump + ".k2.zip.age"}, 3},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := newOffsiteFixture(t, false)
			f.bucket.keys = c.keys
			f.save(nil)
			if got := f.stored().KeyGeneration; got != c.want {
				t.Errorf("key_generation = %d, want %d", got, c.want)
			}
			if n := f.bucket.called("list"); n != 1 {
				t.Errorf("the bucket was listed %d times, want once", n)
			}
			// Only this app's names: another app's files cost no pages (#976).
			if f.bucket.listedPrefixes() != backup.RemoteNamePrefix {
				t.Errorf("listed with prefixes %q, want only %q", f.bucket.listedPrefixes(), backup.RemoteNamePrefix)
			}
			// It lists the bucket the new settings name, with the new keys.
			if len(f.built) != 1 || f.built[0].Bucket != "uruni-backups" || f.built[0].AccessKey != ofAccessKey || f.built[0].SecretKey != ofSecretKey {
				t.Errorf("the client was built from %+v", f.built)
			}
		})
	}
}

func TestOffsiteFirstSaveIsRefusedWithTheCategoryWhenTheListingFails(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		err  error
		want string
	}{
		"access denied": {&offsite.Error{Op: "ListObjectsV2", Category: offsite.CategoryAccessDenied, Status: 403, Code: "AccessDenied"}, "access_denied"},
		"no bucket":     {&offsite.Error{Op: "ListObjectsV2", Category: offsite.CategoryBucketMissing, Status: 404}, "bucket_missing"},
		"cannot reach":  {&offsite.Error{Op: "ListObjectsV2", Category: offsite.CategoryCannotConnect}, "cannot_connect"},
		"address":       {&offsite.Error{Op: "ListObjectsV2", Category: offsite.CategoryAddressRefused}, "address_refused"},
		"something odd": {errors.New("kaboom"), "other"},
		"deadline":      {context.DeadlineExceeded, "cannot_connect"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newOffsiteFixture(t, false)
			f.ensurePassphrase()
			f.bucket.listErr = c.err
			rec := f.do(http.MethodPut, "/api/offsite", ofBody(nil))
			if rec.Code != http.StatusBadGateway {
				t.Fatalf("PUT = %d %s, want 502", rec.Code, rec.Body.String())
			}
			if got := decodeError(t, rec); got.Code != "offsite_unreachable" || got.Category != c.want || got.Field != "" {
				t.Errorf("error = %+v, want offsite_unreachable with category %s", got, c.want)
			}
			assertNoSecret(t, "refused save", rec)
			if f.stored().HasDestination() || f.stored().KeyGeneration != 1 {
				t.Errorf("a save refused for want of a generation still wrote the file: %+v", f.stored())
			}
			if g := f.do(http.MethodGet, "/api/offsite", nil).Body.String(); !strings.Contains(g, `"status":"off"`) {
				t.Errorf("GET after the refusal = %s, want off", g)
			}
		})
	}
}

// ADR-058 M15: a save that keeps the passphrase keeps N. The first destination
// lists the bucket once and takes the larger of the stored N and one past the
// highest found; nothing after that moves it unless the destination does.
func TestOffsiteSaveThatKeepsThePassphraseKeepsTheGeneration(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	f.bucket.keys = []string{"uruni-20261002-003000-utc8-daily-fv2-0123456789ab.k4.zip.age"}
	f.save(nil)
	if got := f.stored().KeyGeneration; got != 5 {
		t.Fatalf("first generation = %d, want 5 (one past the k4 object)", got)
	}
	if f.bucket.called("list") != 1 {
		t.Fatalf("list calls = %d, want 1", f.bucket.called("list"))
	}

	// Not bumped, not listed: the same save again, a new region, the path-style flag.
	f.save(nil)
	f.save(func(m map[string]any) { m["region"] = "eu-central-1" })
	f.save(func(m map[string]any) { m["region"] = "eu-central-1"; m["path_style"] = true })
	if got := f.stored().KeyGeneration; got != 5 {
		t.Errorf("generation after saves that kept the passphrase and destination = %d, want 5", got)
	}
	if n := f.bucket.called("list"); n != 1 {
		t.Errorf("a save that moved nothing listed the bucket (%d listings in all)", n)
	}
}

// ADR-058 M15: a new destination (endpoint or bucket) may already hold .k<N>.
// objects from another instance or passphrase, so the save lists it and takes the
// larger of "what is stored" and "one past the highest there". The passphrase is
// unchanged by this route, so N never rises just because the destination moved.
func TestOffsiteChangingTheDestinationListsTheNewOneAndBumps(t *testing.T) {
	t.Parallel()
	const dump = "uruni-20261002-003000-utc8-daily-fv2-0123456789ab"
	bucketChange := func(m map[string]any) { m["bucket"] = "another-bucket" }
	endpointChange := func(m map[string]any) { m["endpoint"] = "https://s3.other.example.com" }
	cases := []struct {
		name     string
		stored   int      // generation after the first save
		newKeys  []string // what the new destination holds
		edit     func(m map[string]any)
		wantN    int
		wantList int // listings after the first save's
	}{
		{"bucket, empty listing keeps N", 2, nil, bucketChange, 2, 1},
		{"bucket, .k5. present and N=2", 2, []string{dump + ".k5.zip.age"}, bucketChange, 6, 1},
		{"bucket, only older generations there keep N", 4, []string{dump + ".k1.zip.age"}, bucketChange, 4, 1},
		{"bucket, the highest there is N-1 keeps N", 4, []string{dump + ".k3.zip.age"}, bucketChange, 4, 1},
		{"bucket, the highest there is N itself goes one past", 4, []string{dump + ".k4.zip.age"}, bucketChange, 5, 1},
		{"bucket, foreign names only keep N", 2, []string{"notes.txt", offsite.ProbeKey}, bucketChange, 2, 1},
		{"endpoint, .k7. present", 2, []string{dump + ".k7.zip.age"}, endpointChange, 8, 1},
		{"region only: no listing, no change", 2, []string{dump + ".k9.zip.age"}, func(m map[string]any) {
			m["region"] = "eu-central-1"
		}, 2, 0},
		{"path style only: no listing, no change", 2, []string{dump + ".k9.zip.age"}, func(m map[string]any) {
			m["path_style"] = true
		}, 2, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := newOffsiteFixture(t, false)
			f.bucket.keys = []string{dump + ".k" + strconv.Itoa(c.stored-1) + ".zip.age"} // first save: highest is stored-1
			f.save(nil)
			if got := f.stored().KeyGeneration; got != c.stored {
				t.Fatalf("setup: generation = %d, want %d", got, c.stored)
			}
			f.bucket.keys = c.newKeys
			f.built = nil
			listed := f.bucket.called("list")

			f.save(c.edit)
			if got := f.stored().KeyGeneration; got != c.wantN {
				t.Errorf("generation = %d, want %d", got, c.wantN)
			}
			if got := f.bucket.called("list") - listed; got != c.wantList {
				t.Errorf("listings = %d, want %d", got, c.wantList)
			}
			if c.wantList == 1 {
				// It listed the NEW destination, built from the merged settings.
				last := f.built[len(f.built)-1]
				want := f.stored()
				if last.Bucket != want.Bucket || last.Endpoint != want.Endpoint {
					t.Errorf("listed %s %s, want the new destination %s %s", last.Endpoint, last.Bucket, want.Endpoint, want.Bucket)
				}
			}
		})
	}
}

// Ruling K1 (#1018): a destination that would push N past the ceiling is refused with
// its own code and nothing is stored.
func TestOffsiteSaveRefusesABucketThatPushesTheGenerationPastTheCeiling(t *testing.T) {
	t.Parallel()
	const dump = "uruni-20261002-003000-utc8-daily-fv2-0123456789ab"
	for _, c := range []struct {
		name    string
		stored  int
		highest int
		wantN   int // 0: refused
	}{
		{"lands on the ceiling", 1, maxKeyGeneration - 1, maxKeyGeneration},
		{"one past the ceiling", 1, maxKeyGeneration, 0},
		{"the largest number a name can hold", 1, 999999999, 0},
		{"a stored N already past it is not pushed", maxKeyGeneration + 5, maxKeyGeneration + 4, maxKeyGeneration + 5},
		{"a stored N already past it is pushed", maxKeyGeneration + 5, maxKeyGeneration + 5, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := newOffsiteFixture(t, false)
			if err := offsite.SaveSettings(f.dir, offsite.Settings{Passphrase: ofPassphrase, KeyGeneration: c.stored}); err != nil {
				t.Fatal(err)
			}
			before, told := f.rawFile(), len(f.runner.settingsChanges())
			f.bucket.keys = []string{dump + ".k" + strconv.Itoa(c.highest) + ".zip.age"}

			rec := f.do(http.MethodPut, "/api/offsite", ofBody(nil))
			if c.wantN != 0 {
				if rec.Code != http.StatusOK || f.stored().KeyGeneration != c.wantN {
					t.Fatalf("PUT = %d %s, N = %d; want 200 and N = %d", rec.Code, rec.Body.String(), f.stored().KeyGeneration, c.wantN)
				}
				return
			}
			if rec.Code != http.StatusConflict || decodeError(t, rec).Code != "offsite_generation_too_high" {
				t.Errorf("PUT = %d %s, want 409 offsite_generation_too_high", rec.Code, rec.Body.String())
			}
			if f.rawFile() != before {
				t.Error("the refused save changed the file")
			}
			if len(f.runner.settingsChanges()) != told {
				t.Error("the refused save told the uploader")
			}
		})
	}
}

func TestOffsiteDestinationListingFailureRefusesAndLeavesTheFileUntouched(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	f.save(nil)
	raw := func() []byte {
		b, err := os.ReadFile(filepath.Join(f.dir, offsite.SettingsFileName)) //nolint:gosec // the test's own temp file
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	before := raw()

	f.bucket.listErr = &offsite.Error{Op: "ListObjectsV2", Category: offsite.CategoryBucketMissing, Status: 404, Code: "NoSuchBucket"}
	for name, edit := range map[string]func(m map[string]any){
		"bucket":   func(m map[string]any) { m["bucket"] = "another-bucket" },
		"endpoint": func(m map[string]any) { m["endpoint"] = "https://s3.other.example.com" },
	} {
		rec := f.do(http.MethodPut, "/api/offsite", ofBody(edit))
		if rec.Code != http.StatusBadGateway {
			t.Errorf("%s: PUT = %d %s, want 502", name, rec.Code, rec.Body.String())
			continue
		}
		if got := decodeError(t, rec); got.Code != "offsite_unreachable" || got.Category != "bucket_missing" {
			t.Errorf("%s: error = %+v", name, got)
		}
		if !bytes.Equal(raw(), before) {
			t.Errorf("%s: the refused save changed the file", name)
		}
	}
	// A save that moves no destination is not stopped by a bucket that cannot be listed.
	f.save(func(m map[string]any) { m["region"] = "eu-central-1" })
}

func TestOffsiteRemoveClearsTheDestinationButKeepsThePassphraseAndTheGeneration(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	f.bucket.keys = []string{"uruni-20261002-003000-utc8-daily-fv2-0123456789ab.k2.zip.age"}
	f.save(nil) // generation 3

	rec := f.do(http.MethodPost, "/api/offsite/remove", map[string]any{"current_password": ofPassword})
	if rec.Code != http.StatusOK {
		t.Fatalf("remove = %d %s", rec.Code, rec.Body.String())
	}
	want := `{"status":"off","endpoint":"","bucket":"","region":"","path_style":false,"access_key_set":false,"secret_key_set":false}`
	if got := strings.TrimSpace(rec.Body.String()); got != want {
		t.Errorf("remove = %s, want %s", got, want)
	}
	raw, err := os.ReadFile(filepath.Join(f.dir, offsite.SettingsFileName))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(raw)); got != `{"passphrase":"`+ofPassphrase+`","key_generation":3}` {
		t.Errorf("the file after remove = %s, want only the passphrase and the key generation", got)
	}
	for _, secret := range []string{ofAccessKey, ofSecretKey, "s3.example.com", "uruni-backups"} {
		if bytes.Contains(raw, []byte(secret)) {
			t.Errorf("the file after remove still holds %q", secret)
		}
	}

	// Setting up again under the same passphrase lists the bucket and goes on from
	// the kept generation or past what is there (.k2. -> 3), whichever is larger:
	// here the same, 3.
	listed := f.bucket.called("list")
	f.save(nil)
	if got := f.stored(); got.KeyGeneration != 3 || got.Passphrase != ofPassphrase {
		t.Errorf("after set-up again: generation %d, passphrase kept %v; want 3 and kept", got.KeyGeneration, got.Passphrase == ofPassphrase)
	}
	if f.bucket.called("list") != listed+1 {
		t.Error("setting up again did not list the bucket once")
	}
}

func TestOffsiteRemoveAsksThePasswordAlways(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	f.save(nil)
	before := f.stored()
	for _, body := range []map[string]any{{}, {"current_password": ""}, {"current_password": "nope"}} {
		rec := f.do(http.MethodPost, "/api/offsite/remove", body)
		if rec.Code != http.StatusForbidden || decodeError(t, rec).Code != "wrong_current_password" {
			t.Errorf("remove with %v = %d %s, want 403 wrong_current_password", body, rec.Code, rec.Body.String())
		}
	}
	if f.stored() != before {
		t.Error("a refused remove changed the file")
	}

	// Even with nothing to remove it asks, and then writes nothing.
	g := newOffsiteFixture(t, false)
	if rec := g.do(http.MethodPost, "/api/offsite/remove", map[string]any{}); rec.Code != http.StatusForbidden {
		t.Errorf("remove on a pristine instance without a password = %d, want 403", rec.Code)
	}
	if rec := g.do(http.MethodPost, "/api/offsite/remove", map[string]any{"current_password": ofPassword}); rec.Code != http.StatusOK {
		t.Errorf("remove on a pristine instance = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(g.dir); err == nil {
		t.Error("remove on a pristine instance created the settings directory")
	}
}

func TestOffsitePasswordGuessesShareTheLoginChangeBudget(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	f.holdWait = true
	f.save(nil)
	for i := 0; i < loginRateLimitMaxAttempts; i++ {
		f.clk.advance(passwordWaitMax)
		if rec := f.do(http.MethodPost, "/api/offsite/remove", map[string]any{"current_password": "guess"}); rec.Code != http.StatusForbidden {
			t.Fatalf("guess %d = %d, want 403", i+1, rec.Code)
		}
	}
	// The right password is refused too until the wait is over.
	if rec := f.do(http.MethodPost, "/api/offsite/remove", map[string]any{"current_password": ofPassword}); rec.Code != http.StatusTooManyRequests {
		t.Errorf("right password during the wait = %d, want 429", rec.Code)
	}
	f.clk.advance(passwordWaitMax)
	if rec := f.do(http.MethodPost, "/api/offsite/remove", map[string]any{"current_password": ofPassword}); rec.Code != http.StatusOK {
		t.Errorf("right password after the wait = %d, want 200", rec.Code)
	}
}

func TestOffsiteAnUnusableFileIsNeedsAttentionNeverABootFailure(t *testing.T) {
	t.Parallel()
	for name, content := range map[string]string{
		"garbage":       `not json at all`,
		"empty":         ``,
		"partial":       `{"endpoint":"https://s3.example.com","key_generation":1}`,
		"short phrase":  `{"endpoint":"https://s3.example.com","bucket":"uruni-backups","region":"auto","access_key":"a","secret_key":"b","passphrase":"x","key_generation":1}`,
		"unknown field": `{"key_generation":1,"colour":"blue"}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newOffsiteFixture(t, false) // New() above is the boot: it did not fail
			if err := os.MkdirAll(f.dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(f.dir, offsite.SettingsFileName), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}

			get := f.do(http.MethodGet, "/api/offsite", nil)
			if get.Code != http.StatusOK || decodeInto[offsiteResponse](t, get).Status != "needs_attention" {
				t.Errorf("GET = %d %s, want status needs_attention", get.Code, get.Body.String())
			}
			// The feature is off: a test has nothing to test and the bucket is not touched.
			test := f.do(http.MethodPost, "/api/offsite/test", nil)
			if got := strings.TrimSpace(test.Body.String()); got != `{"ok":false,"category":"not_configured"}` {
				t.Errorf("test = %s, want not_configured", got)
			}
			if len(f.bucket.calls) != 0 {
				t.Errorf("the bucket was touched: %v", f.bucket.calls)
			}

			// A refused save moves nothing (ADR-065 section 5: the move is at the write).
			if rec := f.do(http.MethodPost, "/api/offsite/remove", map[string]any{"current_password": "wrong password"}); rec.Code == http.StatusOK {
				t.Fatalf("remove with a wrong password = %d, want a refusal", rec.Code)
			}
			if _, err := os.Stat(filepath.Join(f.dir, offsite.SetAsideName)); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("a refused write moved the file aside: %v", err)
			}

			// Saving is the way out: it asks the password and chooses a generation afresh.
			f.save(nil)
			wantSetAside(t, f.dir, content)
			if got := f.do(http.MethodGet, "/api/offsite", nil); decodeInto[offsiteResponse](t, got).Status != "ready" {
				t.Errorf("GET after saving over it = %s, want ready", got.Body.String())
			}
			if f.stored().KeyGeneration != 1 || f.bucket.called("list") != 1 {
				t.Errorf("generation = %d with %d listings, want 1 chosen by one listing", f.stored().KeyGeneration, f.bucket.called("list"))
			}
		})
	}
}

func TestOffsiteRemoveClearsAnUnusableFile(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	if err := os.MkdirAll(f.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.dir, offsite.SettingsFileName), []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	if rec := f.do(http.MethodPost, "/api/offsite/remove", map[string]any{"current_password": ofPassword}); rec.Code != http.StatusOK {
		t.Fatalf("remove = %d %s", rec.Code, rec.Body.String())
	}
	if got := decodeInto[offsiteResponse](t, f.do(http.MethodGet, "/api/offsite", nil)).Status; got != "off" {
		t.Errorf("status after remove = %s, want off", got)
	}
	wantSetAside(t, f.dir, "garbage")
}

// wantSetAside checks the invalid file a write replaced was kept beside it
// (ADR-065 section 5): its content as it was, readable by the owner only.
func wantSetAside(t *testing.T, dir, content string) {
	t.Helper()
	path := filepath.Join(dir, offsite.SetAsideName)
	got, err := os.ReadFile(path) //nolint:gosec // the fixture's own temp dir
	if err != nil {
		t.Fatalf("the invalid file was not kept: %v", err)
	}
	if string(got) != content {
		t.Errorf("kept copy = %q, want the invalid file as it was, %q", got, content)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("kept copy mode = %v, %v; want 600", info, err)
	}
}

func TestOffsiteConnectionTest(t *testing.T) {
	t.Parallel()

	t.Run("nothing saved", func(t *testing.T) {
		t.Parallel()
		f := newOffsiteFixture(t, false)
		rec := f.do(http.MethodPost, "/api/offsite/test", nil)
		if got := strings.TrimSpace(rec.Body.String()); rec.Code != http.StatusOK || got != `{"ok":false,"category":"not_configured"}` {
			t.Errorf("test = %d %s", rec.Code, got)
		}
	})

	t.Run("succeeds against the saved settings", func(t *testing.T) {
		t.Parallel()
		f := newOffsiteFixture(t, false)
		f.save(nil)
		f.built = nil
		rec := f.do(http.MethodPost, "/api/offsite/test", nil)
		if got := strings.TrimSpace(rec.Body.String()); rec.Code != http.StatusOK || got != `{"ok":true}` {
			t.Fatalf("test = %d %s", rec.Code, got)
		}
		if len(f.built) != 1 || f.built[0].Endpoint != "https://s3.example.com" || f.built[0].SecretKey != ofSecretKey {
			t.Errorf("the test used %+v, want the saved settings", f.built)
		}
		if _, ok := f.bucket.objects[offsite.ProbeKey]; !ok {
			t.Errorf("the probe is not at %s: %v", offsite.ProbeKey, f.bucket.objects)
		}
	})

	t.Run("a failure answers each step, by category only", func(t *testing.T) {
		t.Parallel()
		f := newOffsiteFixture(t, false)
		f.save(nil)
		f.bucket.putErr = &offsite.Error{
			Op: "PutObject", Category: offsite.CategoryAccessDenied, Status: 403, Code: "AccessDenied",
			Err: errors.New("provider said: <Message>Invalid key " + ofAccessKey + "</Message>"),
		}
		rec := f.do(http.MethodPost, "/api/offsite/test", nil)
		if got := strings.TrimSpace(rec.Body.String()); rec.Code != http.StatusOK || got != `{"ok":false,"steps":{"put":{"status":"failed","category":"access_denied"},"list":{"status":"ok"},"get":{"status":"not_tried"}}}` {
			t.Errorf("test = %d %s", rec.Code, got)
		}
	})

	t.Run("it tests the saved settings, not what is being typed", func(t *testing.T) {
		t.Parallel()
		f := newOffsiteFixture(t, false)
		f.save(nil)
		// A refused change leaves the saved ones in force.
		rec := f.do(http.MethodPut, "/api/offsite", ofBody(func(m map[string]any) { m["bucket"] = "!!!" }))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("PUT = %d", rec.Code)
		}
		f.built = nil
		f.do(http.MethodPost, "/api/offsite/test", map[string]any{"bucket": "typed-not-saved"})
		if len(f.built) != 1 || f.built[0].Bucket != "uruni-backups" {
			t.Errorf("the test used %+v, want the saved bucket", f.built)
		}
	})

	t.Run("after a passphrase change it tests under the new passphrase", func(t *testing.T) {
		t.Parallel()
		f := newOffsiteFixture(t, false)
		f.save(nil)
		if rec := f.putPassphrase(secondPassphrase, ofPassword); rec.Code != http.StatusOK {
			t.Fatalf("PUT passphrase = %d %s", rec.Code, rec.Body.String())
		}
		f.built = nil
		rec := f.do(http.MethodPost, "/api/offsite/test", nil)
		if got := strings.TrimSpace(rec.Body.String()); rec.Code != http.StatusOK || got != `{"ok":true}` {
			t.Fatalf("test = %d %s", rec.Code, got)
		}
		// The probe left in the bucket opens under the new passphrase, so the test
		// sealed it with that one, not the passphrase the destination was saved under.
		var plain bytes.Buffer
		if err := offsite.Decrypt(t.Context(), &plain, bytes.NewReader(f.bucket.objects[offsite.ProbeKey]), secondPassphrase, 1<<20); err != nil {
			t.Errorf("the probe does not open under the changed passphrase: %v", err)
		}
	})

	t.Run("a test takes no body", func(t *testing.T) {
		t.Parallel()
		f := newOffsiteFixture(t, false)
		f.save(nil)
		if rec := f.do(http.MethodPost, "/api/offsite/test", nil); rec.Code != http.StatusOK {
			t.Errorf("test with no body = %d", rec.Code)
		}
	})
}

// scryptQueueLimit is how long a test waits for something behind a key derivation before
// calling it hung. Derivations run one at a time in the whole process, so under -race a
// test can queue behind every parallel one for tens of seconds.
const scryptQueueLimit = 2 * time.Minute

// heldBucket parks every probe write until the test lets it go or the request ends.
type heldBucket struct {
	*fakeBucket
	entered chan struct{}
	release chan error
}

func (b *heldBucket) Put(ctx context.Context, key string, body io.ReaderAt, size int64, sum string) error {
	b.entered <- struct{}{}
	select {
	case err := <-b.release:
		if err != nil {
			return err
		}
		return b.fakeBucket.Put(ctx, key, body, size, sum)
	case <-ctx.Done():
		return ctx.Err()
	}
}

// #1086: a second connection test is refused while one runs, without reaching the
// bucket, and the next is accepted however the running one ended.
func TestOffsiteConnectionTestRunsOneAtATime(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		end  func(b *heldBucket, cancel context.CancelFunc)
	}{
		{"succeeds", func(b *heldBucket, _ context.CancelFunc) { b.release <- nil }},
		{"fails", func(b *heldBucket, _ context.CancelFunc) { b.release <- errors.New("refused") }},
		{"is cancelled", func(_ *heldBucket, cancel context.CancelFunc) { cancel() }},
	} {
		t.Run("the running one "+c.name, func(t *testing.T) {
			t.Parallel()
			f := newOffsiteFixture(t, false)
			f.save(nil)
			held := &heldBucket{fakeBucket: f.bucket, entered: make(chan struct{}, 1), release: make(chan error, 1)}
			f.store = held
			f.built = nil

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan struct{})
			go func() {
				defer close(done)
				req := httptest.NewRequest(http.MethodPost, "/api/offsite/test", nil).WithContext(ctx)
				req.AddCookie(requestCookie("session", f.cookie))
				f.router.ServeHTTP(httptest.NewRecorder(), req)
			}()
			select {
			case <-held.entered:
			case <-time.After(scryptQueueLimit):
				t.Fatal("the first test never reached the bucket")
			}

			// Were the second let through it would park in Put for good, so it gets a
			// deadline of its own.
			second, stop := context.WithTimeout(t.Context(), 10*time.Second)
			defer stop()
			req := httptest.NewRequest(http.MethodPost, "/api/offsite/test", nil).WithContext(second)
			req.AddCookie(requestCookie("session", f.cookie))
			rec := httptest.NewRecorder()
			f.router.ServeHTTP(rec, req)
			assertAPIError(t, rec, http.StatusConflict, "offsite_test_in_progress")
			if len(f.built) != 1 {
				t.Errorf("%d clients were built, want the running test's alone", len(f.built))
			}

			c.end(held, cancel)
			<-done
			f.store = nil
			if rec := f.do(http.MethodPost, "/api/offsite/test", nil); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"ok":true}` {
				t.Errorf("the next test = %d %s, want it accepted", rec.Code, rec.Body.String())
			}
		})
	}
}

// ADR-053: the demo refuses save, test and remove with its own code, and nothing
// reaches the file or the bucket.
func TestOffsiteIsRefusedInTheDemo(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, true)
	for _, c := range []struct {
		name, method, path string
		body               any
	}{
		{"save", http.MethodPut, "/api/offsite", ofBody(nil)},
		{"save with nothing to change", http.MethodPut, "/api/offsite", ofBody(func(m map[string]any) { delete(m, "current_password") })},
		{"test", http.MethodPost, "/api/offsite/test", nil},
		{"remove", http.MethodPost, "/api/offsite/remove", map[string]any{"current_password": ofPassword}},
	} {
		rec := f.do(c.method, c.path, c.body)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s: %s %s = %d, want 403 (body: %s)", c.name, c.method, c.path, rec.Code, rec.Body.String())
			continue
		}
		if got := decodeError(t, rec); got.Code != "demo_offsite_locked" {
			t.Errorf("%s: code = %q, want demo_offsite_locked", c.name, got.Code)
		}
	}
	if f.fileExists() {
		t.Error("a refused demo save wrote the file")
	}
	if _, err := os.Stat(f.dir); err == nil {
		t.Error("the demo created the settings directory")
	}
	if len(f.bucket.calls) != 0 || len(f.built) != 0 {
		t.Errorf("the demo reached the bucket: calls %v, clients %d", f.bucket.calls, len(f.built))
	}
	// Reading is not refused: the screen shows it as off.
	get := f.do(http.MethodGet, "/api/offsite", nil)
	if get.Code != http.StatusOK || decodeInto[offsiteResponse](t, get).Status != "off" {
		t.Errorf("GET in the demo = %d %s, want 200 off", get.Code, get.Body.String())
	}
}

func TestOffsiteDemoRefusalDoesNotTellASignedOutCallerTheMode(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, true)
	for _, c := range []struct{ method, path string }{
		{http.MethodPut, "/api/offsite"}, {http.MethodPost, "/api/offsite/test"}, {http.MethodPost, "/api/offsite/remove"},
	} {
		rec := httptest.NewRecorder()
		f.router.ServeHTTP(rec, httptest.NewRequest(c.method, c.path, strings.NewReader(`{}`)))
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s signed out = %d, want 401", c.method, c.path, rec.Code)
		}
	}
}

func TestOffsiteOutsideTheDemoTheGuardIsAPassThrough(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	f.ensurePassphrase()
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPut, "/api/offsite", ofBody(nil)},
		{http.MethodPost, "/api/offsite/test", nil},
		{http.MethodPost, "/api/offsite/remove", map[string]any{"current_password": ofPassword}},
	} {
		if rec := f.do(c.method, c.path, c.body); rec.Code != http.StatusOK {
			t.Errorf("%s %s = %d %s, want 200", c.method, c.path, rec.Code, rec.Body.String())
		}
	}
}

func TestOffsiteWithNoDirectoryConfiguredNeverWritesToTheWorkingDirectory(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	// A router built without OffsiteDir (as every other test's is).
	sqlDB := testStoreDB(t)
	r := New(Deps{
		Assets: testAssets(), Build: testBuild, Ledger: ledger.New(sqlDB), Queries: store.New(sqlDB), DB: sqlDB, Logger: testLogger(),
		Auth: auth.New(sqlDB, auth.WithPasswordFuncs(
			func(p string) (string, error) { return "stub:" + p, nil },
			func(p, encoded string) (bool, error) { return encoded == "stub:"+p, nil },
		)),
		UploadsDir: t.TempDir(), BackupDir: t.TempDir(),
		OffsiteStore: func(offsite.Config) (offsite.Store, error) { return f.bucket, nil },
	})
	reg := postRegister(t, r, ofLogin, ofPassword)
	cookie := sessionCookie(reg)
	raw, _ := json.Marshal(ofBody(nil))
	req := httptest.NewRequest(http.MethodPut, "/api/offsite", bytes.NewReader(raw))
	req.AddCookie(requestCookie("session", cookie))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Errorf("PUT with no directory = %d %s, want 409", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(offsite.SettingsDirName); err == nil {
		t.Error("a settings directory appeared in the working directory")
	}
	get := httptest.NewRequest(http.MethodGet, "/api/offsite", nil)
	get.AddCookie(requestCookie("session", cookie))
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, get)
	if !strings.Contains(rec.Body.String(), "needs_attention") {
		t.Errorf("GET with no directory = %s, want needs_attention", rec.Body.String())
	}
}

// A file that cannot be READ is not a file that is bad. Overwriting it would reset
// key_generation and lose keys that may be perfectly good, so save and remove refuse
// and touch nothing; GET still says the settings need attention. A directory where
// the file should be reads as EISDIR on any user, root included.
func TestOffsiteUnreadableFileIsNeverOverwrittenOrReset(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	block := filepath.Join(f.dir, offsite.SettingsFileName)
	if err := os.MkdirAll(block, 0o700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(block, "keep")
	if err := os.WriteFile(marker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	if got := decodeInto[offsiteResponse](t, f.do(http.MethodGet, "/api/offsite", nil)).Status; got != "needs_attention" {
		t.Errorf("GET status = %s, want needs_attention", got)
	}
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"save":   f.do(http.MethodPut, "/api/offsite", ofBody(nil)),
		"remove": f.do(http.MethodPost, "/api/offsite/remove", map[string]any{"current_password": ofPassword}),
	} {
		if rec.Code != http.StatusConflict || decodeError(t, rec).Code != "offsite_settings_unreadable" {
			t.Errorf("%s = %d %s, want 409 offsite_settings_unreadable", name, rec.Code, rec.Body.String())
		}
	}
	if st, err := os.Stat(block); err != nil || !st.IsDir() {
		t.Errorf("the unreadable path was replaced: %v", err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("what was in the way was removed: %v", err)
	}
	if len(f.bucket.calls) != 0 {
		t.Errorf("a refused save reached the bucket: %v", f.bucket.calls)
	}
	if got := strings.TrimSpace(f.do(http.MethodPost, "/api/offsite/test", nil).Body.String()); got != `{"ok":false,"category":"not_configured"}` {
		t.Errorf("test = %s, want not_configured", got)
	}
}

// Reading the status is not a warning per read.
func TestOffsiteReadingAnUnusableFileDoesNotWarnEveryTime(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	if err := os.MkdirAll(f.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.dir, offsite.SettingsFileName), []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		f.do(http.MethodGet, "/api/offsite", nil)
	}
	for _, line := range strings.Split(f.logs.String(), "\n") {
		if strings.Contains(line, "off-site settings") && (strings.Contains(line, "level=WARN") || strings.Contains(line, "level=ERROR")) {
			t.Errorf("a status read logged at warning level: %s", line)
		}
	}
}

func staleTemps(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			out = append(out, e.Name())
		}
	}
	return out
}

func plantStaleTemp(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, offsite.SettingsFileName+".424242.tmp"), []byte(`{"secret_key":"`+ofSecretKey+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestOffsiteSaveAndRemoveSweepTempFilesAnInterruptedWriteLeft(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	plantStaleTemp(t, f.dir)
	f.save(nil)
	if got := staleTemps(t, f.dir); len(got) != 0 {
		t.Errorf("after a save the directory still holds %v", got)
	}

	plantStaleTemp(t, f.dir)
	if rec := f.do(http.MethodPost, "/api/offsite/remove", map[string]any{"current_password": ofPassword}); rec.Code != http.StatusOK {
		t.Fatalf("remove = %d", rec.Code)
	}
	if got := staleTemps(t, f.dir); len(got) != 0 {
		t.Errorf("after a remove the directory still holds %v", got)
	}

	// Remove with nothing set up writes no file, but still clears what a crash left.
	g := newOffsiteFixture(t, false)
	plantStaleTemp(t, g.dir)
	if rec := g.do(http.MethodPost, "/api/offsite/remove", map[string]any{"current_password": ofPassword}); rec.Code != http.StatusOK {
		t.Fatalf("remove on a pristine instance = %d", rec.Code)
	}
	if got := staleTemps(t, g.dir); len(got) != 0 {
		t.Errorf("a remove with nothing set up left %v", got)
	}
	if g.fileExists() {
		t.Error("a remove with nothing set up wrote a settings file")
	}
}

// A directory fsync that fails after the rename: the file is in place, so the save
// succeeded and says so.
func TestOffsiteSaveAndRemoveSucceedWhenOnlyTheDirectorySyncFailsAfterTheRename(t *testing.T) {
	t.Parallel()
	notDurable := func(dir string, s offsite.Settings) error {
		if err := offsite.SaveSettings(dir, s); err != nil {
			return err
		}
		return fmt.Errorf("offsite: syncing %s: %w: %w", dir, offsite.ErrNotDurable, errors.New("EIO"))
	}
	f := newOffsiteFixtureWith(t, false, notDurable)
	f.ensurePassphrase()
	rec := f.do(http.MethodPut, "/api/offsite", ofBody(nil))
	if rec.Code != http.StatusOK || decodeInto[offsiteResponse](t, rec).Status != "ready" {
		t.Fatalf("save = %d %s, want 200 ready", rec.Code, rec.Body.String())
	}
	if f.stored().Bucket != "uruni-backups" {
		t.Error("the new settings are not in the file")
	}
	logs := f.logs.String()
	if !strings.Contains(logs, "offsite_changed") {
		t.Errorf("no offsite_changed event for a save that took effect:\n%s", logs)
	}
	if !strings.Contains(logs, "level=WARN") || !strings.Contains(logs, "could not be synced") {
		t.Errorf("the failed directory sync was not logged as a warning:\n%s", logs)
	}

	rec = f.do(http.MethodPost, "/api/offsite/remove", map[string]any{"current_password": ofPassword})
	if rec.Code != http.StatusOK {
		t.Fatalf("remove = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if f.stored().HasDestination() || !strings.Contains(f.logs.String(), "offsite_removed") {
		t.Error("the remove did not take effect or emit its event")
	}
}

func TestOffsiteRemoveWithNothingToRemoveEmitsNoEvent(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	if rec := f.do(http.MethodPost, "/api/offsite/remove", map[string]any{"current_password": ofPassword}); rec.Code != http.StatusOK {
		t.Fatalf("remove = %d", rec.Code)
	}
	if strings.Contains(f.logs.String(), "offsite_removed") {
		t.Error("offsite_removed was logged though nothing existed and nothing was written")
	}
	f.save(nil)
	f.do(http.MethodPost, "/api/offsite/remove", map[string]any{"current_password": ofPassword})
	if !strings.Contains(f.logs.String(), "offsite_removed") {
		t.Error("a real remove logged no offsite_removed")
	}
}

func TestCtxLockGivesUpWhenItsContextEnds(t *testing.T) {
	t.Parallel()
	l := offsite.NewSettingsLock()
	if err := l.Lock(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- l.Lock(ctx) }()
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("a queued lock returned %v, want context.Canceled", err)
	}
	// A cancelled context never wins a free slot.
	l.Unlock()
	if err := l.Lock(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("lock with a cancelled context on a free lock = %v, want context.Canceled", err)
	}
	if err := l.Lock(context.Background()); err != nil {
		t.Errorf("the lock was left taken: %v", err)
	}
}

// A save queued behind a slow one (a bucket listing can take a minute) gives up when
// its request is cancelled or runs out of time, and the first one is unharmed.
func TestOffsiteQueuedSaveGivesUpWhenCancelledOrOutOfTime(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	f.ensurePassphrase()
	f.bucket.listGate = make(chan struct{})

	raw, _ := json.Marshal(ofBody(nil))
	put := func(ctx context.Context) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut, "/api/offsite", bytes.NewReader(raw)).WithContext(ctx)
		req.AddCookie(requestCookie("session", f.cookie))
		rec := httptest.NewRecorder()
		f.router.ServeHTTP(rec, req)
		return rec
	}

	first := make(chan *httptest.ResponseRecorder, 1)
	go func() { first <- put(context.Background()) }()
	// Wait until it is inside the listing, holding the lock.
	for i := 0; f.bucket.called("list") == 0; i++ {
		if i > 2000 {
			t.Fatal("the first save never reached the listing")
		}
		time.Sleep(time.Millisecond)
	}

	ctx, cancel := context.WithCancel(context.Background())
	queued := make(chan *httptest.ResponseRecorder, 1)
	go func() { queued <- put(ctx) }()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case rec := <-queued:
		if rec.Code != statusClientClosedRequest {
			t.Errorf("a cancelled queued save = %d %s, want %d", rec.Code, rec.Body.String(), statusClientClosedRequest)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a cancelled queued save is still waiting for the lock")
	}

	dctx, dcancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer dcancel()
	select {
	case rec := <-func() chan *httptest.ResponseRecorder {
		c := make(chan *httptest.ResponseRecorder, 1)
		go func() { c <- put(dctx) }()
		return c
	}():
		if rec.Code != http.StatusServiceUnavailable || decodeError(t, rec).Code != "server_busy" {
			t.Errorf("a queued save past its deadline = %d %s, want 503 server_busy", rec.Code, rec.Body.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a queued save past its deadline is still waiting for the lock")
	}

	close(f.bucket.listGate)
	select {
	case rec := <-first:
		if rec.Code != http.StatusOK {
			t.Errorf("the first save = %d %s, want 200", rec.Code, rec.Body.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the first save never finished")
	}
	if got := f.stored().KeyGeneration; got != 1 {
		t.Errorf("generation = %d, want 1", got)
	}
}

// No log line may carry a secret: not the keys, not the passphrase, not a password
// typed right or wrong.
func TestOffsiteNoSecretReachesALogLine(t *testing.T) {
	t.Parallel()
	const wrongPassword = "the-wrong-password-typed"
	f := newOffsiteFixture(t, false)
	denied := &offsite.Error{Op: "ListObjectsV2", Category: offsite.CategoryAccessDenied, Status: 403, Code: "AccessDenied"}
	// The passphrase routes log nothing of what they were sent either.
	f.do(http.MethodPut, "/api/backups/passphrase", map[string]any{"passphrase": ofPassphrase, "current_password": wrongPassword})
	f.do(http.MethodPut, "/api/backups/passphrase", map[string]any{"passphrase": "short", "current_password": ofPassword})
	f.ensurePassphrase()

	f.bucket.listErr = denied
	f.do(http.MethodPut, "/api/offsite", ofBody(nil)) // refused: 502
	f.bucket.listErr = nil
	f.do(http.MethodPut, "/api/offsite", ofBody(func(m map[string]any) { m["current_password"] = wrongPassword }))
	f.do(http.MethodPut, "/api/offsite", ofBody(func(m map[string]any) { m["passphrase"] = "a sneaked-in passphrase" }))
	f.save(nil)
	f.do(http.MethodPut, "/api/backups/passphrase", map[string]any{"passphrase": "a brand new passphrase", "current_password": ofPassword})
	f.do(http.MethodPost, "/api/backups/passphrase/clear", map[string]any{"current_password": wrongPassword})
	f.do(http.MethodPost, "/api/backups/passphrase/clear", map[string]any{"current_password": ofPassword})
	f.do(http.MethodGet, "/api/offsite", nil)
	f.do(http.MethodPost, "/api/offsite/test", nil)
	f.bucket.putErr = denied
	f.do(http.MethodPost, "/api/offsite/test", nil)
	f.do(http.MethodPost, "/api/offsite/remove", map[string]any{"current_password": wrongPassword})
	f.do(http.MethodPost, "/api/offsite/remove", map[string]any{"current_password": ofPassword})

	// A bad file and an unreadable one log their errors too.
	if err := os.WriteFile(filepath.Join(f.dir, offsite.SettingsFileName), []byte(`{"secret_key":"`+ofSecretKey+`","passphrase":"`+ofPassphrase+`","bogus":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	f.do(http.MethodGet, "/api/offsite", nil)
	f.do(http.MethodPut, "/api/offsite", ofBody(func(m map[string]any) { m["secret_key"] = ofSecretKey + "-2" }))

	logs := f.logs.String()
	if logs == "" {
		t.Fatal("nothing was logged at all; the capture is not wired")
	}
	//nolint:gosec // not credentials: the fixed test values no log line may carry
	for name, secret := range map[string]string{
		"access key": ofAccessKey, "secret key": ofSecretKey, "passphrase": ofPassphrase,
		"new passphrase": "a brand new passphrase", "sneaked-in passphrase": "a sneaked-in passphrase", "password": ofPassword, "wrong password": wrongPassword,
	} {
		if strings.Contains(logs, secret) {
			t.Errorf("the %s is in the log:\n%s", name, logs)
		}
	}
}

// The guesses at the current password that off-site changes spend are the login
// changes' guesses: one budget (user.go), whichever route takes them.
func TestOffsiteWrongPasswordBudgetIsSharedWithTheLoginChanges(t *testing.T) {
	t.Parallel()
	changePassword := func(f *offsiteFixture, current string) *httptest.ResponseRecorder {
		return f.do(http.MethodPost, "/api/user/password", map[string]any{"new_password": "a-new-long-password-1", "current_password": current})
	}

	t.Run("exhausted by off-site, then a password change is refused", func(t *testing.T) {
		t.Parallel()
		f := newOffsiteFixture(t, false)
		f.holdWait = true
		for i := 0; i < loginRateLimitMaxAttempts; i++ {
			f.clk.advance(passwordWaitMax)
			rec := f.do(http.MethodPost, "/api/offsite/remove", map[string]any{"current_password": "guess"})
			if rec.Code != http.StatusForbidden {
				t.Fatalf("guess %d = %d, want 403", i+1, rec.Code)
			}
		}
		if rec := changePassword(f, ofPassword); rec.Code != http.StatusTooManyRequests {
			t.Errorf("password change after the off-site guesses = %d %s, want 429", rec.Code, rec.Body.String())
		}
	})

	t.Run("exhausted by the password change, then off-site is refused", func(t *testing.T) {
		t.Parallel()
		f := newOffsiteFixture(t, false)
		f.holdWait = true
		f.ensurePassphrase()
		for i := 0; i < loginRateLimitMaxAttempts; i++ {
			f.clk.advance(passwordWaitMax)
			rec := changePassword(f, "guess")
			if rec.Code != http.StatusForbidden {
				t.Fatalf("guess %d = %d, want 403", i+1, rec.Code)
			}
		}
		if rec := f.do(http.MethodPost, "/api/offsite/remove", map[string]any{"current_password": ofPassword}); rec.Code != http.StatusTooManyRequests {
			t.Errorf("off-site remove after the password-change guesses = %d %s, want 429", rec.Code, rec.Body.String())
		}
		if rec := f.do(http.MethodPut, "/api/offsite", ofBody(nil)); rec.Code != http.StatusTooManyRequests {
			t.Errorf("off-site save after the password-change guesses = %d, want 429", rec.Code)
		}
	})
}
