package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kerti/uruni/internal/backup"
	"github.com/kerti/uruni/internal/offsite"
)

// ADR-053, "Cadangkan sekarang" and "Status is a line and two /healthz fields":
// the two routes behind the Cadangan card's off-site line and button, and the two
// /healthz fields, against a fake behind OffsiteRunner.

// fakeRunner is the uploader as the routes see it.
type fakeRunner struct {
	mu      sync.Mutex
	status  backup.OffsiteStatus
	outcome backup.RequestOutcome
	presses int
	changed []offsite.Settings // what SettingsChanged was told, in order
}

func (r *fakeRunner) SettingsChanged(s offsite.Settings) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.changed = append(r.changed, s)
}

func (r *fakeRunner) settingsChanges() []offsite.Settings {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]offsite.Settings(nil), r.changed...)
}

func (r *fakeRunner) RequestBackupNow() backup.RequestOutcome {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.presses++
	if r.outcome == "" {
		return backup.RunRequested
	}
	return r.outcome
}

func (r *fakeRunner) Status() backup.OffsiteStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.status
}

func (r *fakeRunner) pressCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.presses
}

func TestBackupNowAnswersNotSetUpWithoutAskingTheScheduler(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)

	rec := f.do(http.MethodPost, "/api/offsite/backup-now", nil)

	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"state":"not_set_up"}` {
		t.Fatalf("POST before any setup = %d %s, want 200 not_set_up", rec.Code, rec.Body.String())
	}
	if f.runner.pressCount() != 0 {
		t.Error("the scheduler was asked to run with nothing set up")
	}

	// Switched off again (the file keeps only its generation): the same answer.
	f.save(nil)
	if rec := f.do(http.MethodPost, "/api/offsite/remove", map[string]any{"current_password": ofPassword}); rec.Code != http.StatusOK {
		t.Fatalf("remove = %d", rec.Code)
	}
	rec = f.do(http.MethodPost, "/api/offsite/backup-now", nil)
	if strings.TrimSpace(rec.Body.String()) != `{"state":"not_set_up"}` || f.runner.pressCount() != 0 {
		t.Errorf("POST after remove = %s, presses %d", rec.Body.String(), f.runner.pressCount())
	}
}

func TestBackupNowRequestsARunAndAnswersAtOnce(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	f.save(nil)
	before := len(f.bucket.calls)

	rec := f.do(http.MethodPost, "/api/offsite/backup-now", nil)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"state":"requested"}` {
		t.Fatalf("POST = %d %s, want 200 requested", rec.Code, rec.Body.String())
	}
	if f.runner.pressCount() != 1 {
		t.Errorf("presses = %d, want 1", f.runner.pressCount())
	}
	assertNoSecret(t, "backup-now", rec)
	if len(f.bucket.calls) != before {
		t.Errorf("the handler itself reached the bucket: %v", f.bucket.calls[before:])
	}
}

// A second press while one is pending is an answer, not an error.
func TestBackupNowWhilePendingSaysSo(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	f.save(nil)
	f.runner.outcome = backup.RunAlreadyPending

	rec := f.do(http.MethodPost, "/api/offsite/backup-now", nil)

	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"state":"already_pending"}` {
		t.Fatalf("POST while pending = %d %s, want 200 already_pending", rec.Code, rec.Body.String())
	}
}

func TestBackupNowIsRefusedInTheDemoAndNeedsASession(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, true)
	rec := f.do(http.MethodPost, "/api/offsite/backup-now", nil)
	if rec.Code != http.StatusForbidden || decodeError(t, rec).Code != "demo_offsite_locked" {
		t.Errorf("POST in the demo = %d %s, want 403 demo_offsite_locked", rec.Code, rec.Body.String())
	}
	if f.runner.pressCount() != 0 {
		t.Error("the demo asked the scheduler for a run")
	}

	for _, c := range []struct{ method, path string }{
		{http.MethodPost, "/api/offsite/backup-now"}, {http.MethodGet, "/api/offsite/status"},
	} {
		for _, demo := range []bool{false, true} {
			g := newOffsiteFixture(t, demo)
			rec := httptest.NewRecorder()
			g.router.ServeHTTP(rec, httptest.NewRequest(c.method, c.path, strings.NewReader(`{}`)))
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("%s %s with no session (demo=%v) = %d, want 401", c.method, c.path, demo, rec.Code)
			}
		}
	}
}

func TestOffsiteStatusIsBlankWhenNotSetUpWhateverTheUploaderRemembers(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	at := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	f.runner.status = backup.OffsiteStatus{Pending: true, LastOffsiteAt: at, Failure: &backup.OffsiteFailure{Category: "access_denied", Since: at, At: at}}

	rec := f.do(http.MethodGet, "/api/offsite/status", nil)

	want := `{"running":false,"pending":false,"button":null,"last_offsite_at":null,"failure":null}`
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != want {
		t.Errorf("GET = %d %s\nwant %s", rec.Code, rec.Body.String(), want)
	}
}

func TestOffsiteStatusReportsTheRunAndItsResult(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	f.save(nil)
	sent := time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC)
	since := time.Date(2026, 12, 16, 1, 0, 0, 0, time.UTC)
	pressed := time.Date(2026, 12, 16, 2, 30, 0, 0, time.UTC)

	get := func() offsiteStatusResponse {
		rec := f.do(http.MethodGet, "/api/offsite/status", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET = %d %s", rec.Code, rec.Body.String())
		}
		assertNoSecret(t, "status", rec)
		return decodeInto[offsiteStatusResponse](t, rec)
	}

	f.runner.status = backup.OffsiteStatus{}
	if got := get(); got.Running || got.Pending || got.Button != nil || got.LastOffsiteAt != nil || got.Failure != nil {
		t.Errorf("a fresh uploader reads %+v, want nothing sent yet", got)
	}

	f.runner.status = backup.OffsiteStatus{
		Running: true, Pending: true, LastOffsiteAt: sent,
		Button:  &backup.ButtonResult{Kind: backup.ResultUploadedFresh, At: pressed},
		Failure: &backup.OffsiteFailure{Category: "cannot_connect", Since: since, At: pressed},
	}
	got := get()
	if !got.Running || !got.Pending {
		t.Errorf("running/pending = %v/%v", got.Running, got.Pending)
	}
	if got.LastOffsiteAt == nil || !got.LastOffsiteAt.Equal(sent) {
		t.Errorf("last_offsite_at = %v, want %v", got.LastOffsiteAt, sent)
	}
	if got.Button == nil || got.Button.Result != "uploaded_fresh" || got.Button.Category != "" || !got.Button.At.Equal(pressed) {
		t.Errorf("button = %+v", got.Button)
	}
	if got.Failure == nil || got.Failure.Category != "cannot_connect" || !got.Failure.Since.Equal(since) || !got.Failure.At.Equal(pressed) {
		t.Errorf("failure = %+v", got.Failure)
	}

	f.runner.status = backup.OffsiteStatus{Button: &backup.ButtonResult{Kind: backup.ResultFailed, Category: "access_denied", At: pressed}}
	if got := get(); got.Button == nil || got.Button.Result != "failed" || got.Button.Category != "access_denied" {
		t.Errorf("failed button = %+v", got.Button)
	}
	// The wire names, which the UI keys off.
	raw := f.do(http.MethodGet, "/api/offsite/status", nil).Body.String()
	for _, key := range []string{`"running"`, `"pending"`, `"button"`, `"result"`, `"category"`, `"last_offsite_at"`, `"failure"`} {
		if !strings.Contains(raw, key) {
			t.Errorf("status body lacks %s: %s", key, raw)
		}
	}
}

// --- /healthz ---

func healthBody(t *testing.T, h http.Handler) (int, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("decoding %q: %v", rec.Body.String(), err)
	}
	return rec.Code, m
}

func writeDailyDump(t *testing.T, dir string, when time.Time, kind backup.Kind) {
	t.Helper()
	name := backup.BuildDumpName(when, "Asia/Jakarta", kind, 3, "0123456789abcdef")
	if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Present only when set up, and then: last_daily_dump_at is the newest local daily
// dump (a pre-restore dump does not count), last_offsite_at is what the uploader
// knows, and status stays ok.
func TestHealthzOffsiteFieldsAppearOnlyWhenSetUp(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	daily := time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC)
	writeDailyDump(t, f.backupDir, daily.Add(-24*time.Hour), backup.KindDaily)
	writeDailyDump(t, f.backupDir, daily, backup.KindDaily)
	writeDailyDump(t, f.backupDir, daily.Add(6*time.Hour), backup.KindPreRestore)
	sent := daily.Add(-24 * time.Hour)
	f.runner.status = backup.OffsiteStatus{LastOffsiteAt: sent}

	// Not set up: neither field, whatever the uploader remembers.
	code, got := healthBody(t, f.router)
	if code != http.StatusOK || got["status"] != "ok" {
		t.Fatalf("GET /healthz = %d %v", code, got)
	}
	for _, key := range []string{"last_offsite_at", "last_daily_dump_at"} {
		if _, ok := got[key]; ok {
			t.Errorf("%s present with off-site not set up: %v", key, got)
		}
	}
	if _, ok := got["last_dump_at"]; !ok {
		t.Error("last_dump_at lost")
	}

	f.save(nil)
	code, got = healthBody(t, f.router)
	if code != http.StatusOK || got["status"] != "ok" {
		t.Fatalf("GET /healthz = %d %v", code, got)
	}
	at := func(key string) time.Time {
		s, _ := got[key].(string)
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatalf("%s = %v: %v", key, got[key], err)
		}
		return v
	}
	if !at("last_daily_dump_at").Equal(daily) {
		t.Errorf("last_daily_dump_at = %v, want the newest daily dump %v (not the pre-restore one)", got["last_daily_dump_at"], daily)
	}
	if !at("last_offsite_at").Equal(sent) {
		t.Errorf("last_offsite_at = %v, want %v", got["last_offsite_at"], sent)
	}
	if _, ok := got["offsite"]; ok {
		t.Errorf("offsite present with usable settings: %v", got)
	}
	// Nothing about the destination.
	raw, _ := json.Marshal(got)
	for _, secret := range []string{"s3.example.com", "uruni-backups", ofAccessKey, ofSecretKey, ofPassphrase} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("/healthz leaks %q: %s", secret, raw)
		}
	}

	// Set up, and the bucket not listed yet: only the local one.
	f.runner.status = backup.OffsiteStatus{}
	_, got = healthBody(t, f.router)
	if _, ok := got["last_offsite_at"]; ok {
		t.Errorf("last_offsite_at present before any run listed the bucket: %v", got)
	}
	if _, ok := got["last_daily_dump_at"]; !ok {
		t.Errorf("last_daily_dump_at missing once set up: %v", got)
	}

	// Switched off again: gone.
	if rec := f.do(http.MethodPost, "/api/offsite/remove", map[string]any{"current_password": ofPassword}); rec.Code != http.StatusOK {
		t.Fatalf("remove = %d", rec.Code)
	}
	_, got = healthBody(t, f.router)
	for _, key := range []string{"last_offsite_at", "last_daily_dump_at"} {
		if _, ok := got[key]; ok {
			t.Errorf("%s present after the feature was removed: %v", key, got)
		}
	}
}

// A missed upload is no reason to stop serving: the two fields never touch status.
func TestHealthzOffsiteFieldsNeverChangeStatus(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := offsite.SaveSettings(dir, offsite.Settings{
		Endpoint: "https://s3.example.com", Bucket: "uruni-backups", Region: "auto",
		AccessKey: ofAccessKey, SecretKey: ofSecretKey, Passphrase: ofPassphrase, KeyGeneration: 1,
	}); err != nil {
		t.Fatal(err)
	}
	backupDir := t.TempDir()
	writeDailyDump(t, backupDir, time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC), backup.KindDaily)
	failing := func(context.Context) error { return context.DeadlineExceeded }

	// The newest dump is not off-site, the uploader is failing, and the store is down.
	runner := &fakeRunner{status: backup.OffsiteStatus{Failure: &backup.OffsiteFailure{Category: "access_denied"}}}
	code, got, _ := getHealthz(t, healthz(testBuild, nil, failing, nil, testLogger(), offsiteHealth(dir, backupDir, runner)))
	if code != http.StatusServiceUnavailable || got.Status != "error" || got.LastDailyDumpAt == nil || got.LastOffsiteAt != nil {
		t.Errorf("GET /healthz = %d %+v, want 503 from the store alone, with the local instant and no off-site one", code, got)
	}
	code, got, _ = getHealthz(t, healthz(testBuild, nil, nil, nil, testLogger(), offsiteHealth(dir, backupDir, runner)))
	if code != http.StatusOK || got.Status != "ok" {
		t.Errorf("GET /healthz with a failing uploader = %d %+v, want 200 ok", code, got)
	}

	// No uploader at all (a test, or a build without one) is just no off-site instant.
	_, got, _ = getHealthz(t, healthz(testBuild, nil, nil, nil, testLogger(), offsiteHealth(dir, backupDir, nil)))
	if got.LastDailyDumpAt == nil || got.LastOffsiteAt != nil {
		t.Errorf("with no runner: %+v", got)
	}
	// An unreadable or invalid settings file reads as off.
	bad := t.TempDir()
	if err := os.WriteFile(filepath.Join(bad, offsite.SettingsFileName), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, got, _ = getHealthz(t, healthz(testBuild, nil, nil, nil, testLogger(), offsiteHealth(bad, backupDir, runner)))
	if got.LastDailyDumpAt != nil || got.LastOffsiteAt != nil {
		t.Errorf("with an invalid settings file: %+v", got)
	}
}

// A save and a removal tell the uploader what is now stored, inside the request, so
// the status of another destination is dropped before the answer goes out; a
// refused or failed write tells it nothing.
func TestSavingAndRemovingTellTheUploader(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)

	if rec := f.do(http.MethodPut, "/api/offsite", ofBody(func(m map[string]any) { delete(m, "region") })); rec.Code == http.StatusOK {
		t.Fatalf("a bad save was accepted: %s", rec.Body.String())
	}
	if got := f.runner.settingsChanges(); len(got) != 0 {
		t.Fatalf("a refused save told the uploader: %v", got)
	}

	f.save(nil)
	got := f.runner.settingsChanges()
	if len(got) != 1 || got[0].Bucket != "uruni-backups" || got[0].KeyGeneration != f.stored().KeyGeneration || got[0].Passphrase != ofPassphrase {
		t.Fatalf("after a save the uploader was told %+v, want the stored settings", got)
	}

	if rec := f.do(http.MethodPost, "/api/offsite/remove", map[string]any{"current_password": ofPassword}); rec.Code != http.StatusOK {
		t.Fatalf("remove = %d", rec.Code)
	}
	got = f.runner.settingsChanges()
	if len(got) != 2 || !got[1].IsEmpty() {
		t.Errorf("after a removal the uploader was told %+v, want the empty settings", got)
	}

	// A removal that removes nothing writes nothing and says nothing.
	g := newOffsiteFixture(t, false)
	if rec := g.do(http.MethodPost, "/api/offsite/remove", map[string]any{"current_password": ofPassword}); rec.Code != http.StatusOK {
		t.Fatalf("remove on a fresh instance = %d", rec.Code)
	}
	if got := g.runner.settingsChanges(); len(got) != 0 {
		t.Errorf("a no-op removal told the uploader: %v", got)
	}
}

// A settings file that is there and cannot be used says so: without the field it
// would look exactly like off-site never set up. status stays ok.
func TestHealthzOffsiteNeedsAttentionWhenTheFileIsBroken(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	writeDailyDump(t, f.backupDir, time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC), backup.KindDaily)
	if err := os.MkdirAll(f.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.dir, offsite.SettingsFileName), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, got := healthBody(t, f.router)
	if code != http.StatusOK || got["status"] != "ok" {
		t.Fatalf("GET /healthz = %d %v", code, got)
	}
	if got["offsite"] != "needs_attention" {
		t.Errorf("offsite = %v, want needs_attention", got["offsite"])
	}
	for _, key := range []string{"last_offsite_at", "last_daily_dump_at"} {
		if _, ok := got[key]; ok {
			t.Errorf("%s present with a broken settings file: %v", key, got)
		}
	}
}
