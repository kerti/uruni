package http

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kerti/uruni/internal/auth"
	"github.com/kerti/uruni/internal/backup"
	"github.com/kerti/uruni/internal/ledger"
	"github.com/kerti/uruni/internal/store"
)

// ADR-057 section 7: both downloads ask the current password, in the body of a POST.

// stubbedAuthRouterWithDirs is authedRouterWithDirs with the password hash swapped for a cheap stand-in
// (as the off-site fixture does): these tests are about who is asked and what follows, not about
// argon2id, and a real hash per sign-in is most of their cost.
func stubbedAuthRouterWithDirs(t *testing.T) (h http.Handler, uploadsDir, backupDir string) {
	t.Helper()
	return stubbedAuthRouterAt(t, time.Now)
}

// stubbedAuthRouterAt is stubbedAuthRouterWithDirs on the clock given.
func stubbedAuthRouterAt(t *testing.T, now func() time.Time) (h http.Handler, uploadsDir, backupDir string) {
	t.Helper()
	sqlDB := testStoreDB(t)
	uploadsDir, backupDir = t.TempDir(), t.TempDir()
	r := New(Deps{
		Assets: testAssets(), Build: testBuild, Ledger: ledger.New(sqlDB, ledger.WithClock(now)), Queries: store.New(sqlDB), DB: sqlDB, Logger: testLogger(),
		Auth: auth.New(sqlDB, auth.WithPasswordFuncs(
			func(p string) (string, error) { return "stub:" + p, nil },
			func(p, encoded string) (bool, error) { return encoded == "stub:"+p, nil },
		)),
		UploadsDir: uploadsDir, BackupDir: backupDir,
	})
	reg := postRegister(t, r, "treasurer@example.org", fixturePassword)
	if reg.Code != http.StatusCreated {
		t.Fatalf("fixture POST /api/register = %d, want %d (body: %s)", reg.Code, http.StatusCreated, reg.Body.String())
	}
	return withSessionCookie{Handler: r, token: sessionCookie(reg)}, uploadsDir, backupDir
}

func TestBothDownloadsAskThePassword(t *testing.T) {
	t.Parallel()
	clk := &shiftClock{}
	r, _, backupDir := stubbedAuthRouterAt(t, clk.now)
	setUpFund(t, r)
	name := backup.BuildDumpName(time.Date(2026, 9, 30, 1, 0, 0, 0, time.UTC), backup.KindScheduled, backup.FormatVersion, "cccccccccccccccc")
	writeTestDumpFile(t, backupDir, name, []byte("a stub zip"))

	for _, path := range []string{"/api/backup", "/api/backups/" + name} {
		// No body at all is not a password.
		rec := postRaw(r, path, "")
		assertAPIError(t, rec, http.StatusBadRequest, "invalid_json")
		// A body without the field is an empty password: wrong.
		assertAPIError(t, postRaw(r, path, `{}`), http.StatusForbidden, "wrong_current_password")
		clk.advance(passwordWaitMax)
		// A wrong one.
		wrong := postPasswordBody(t, r, path, "not-the-password")
		assertAPIError(t, wrong, http.StatusForbidden, "wrong_current_password")
		if ct := wrong.Header().Get("Content-Type"); strings.Contains(ct, "zip") || strings.Contains(wrong.Body.String(), "a stub zip") {
			t.Errorf("%s with a wrong password answered %q %q, want no zip", path, ct, wrong.Body.String())
		}
		// The right one, once the wait is over.
		clk.advance(passwordWaitMax)
		if ok := postPasswordBody(t, r, path, fixturePassword); ok.Code != http.StatusOK || ok.Header().Get("Content-Type") != "application/zip" {
			t.Errorf("%s with the right password = %d %q, want 200 application/zip", path, ok.Code, ok.Header().Get("Content-Type"))
		}
		// A GET is gone: the password cannot ride a URL.
		if rec := getPath(r, path); rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("GET %s = %d, want 405", path, rec.Code)
		}
	}
}

// Guesses at the downloads spend the one budget every password re-ask shares (the
// login changes and the off-site changes): after the limit the right password is
// refused too, on either download, and an off-site change is refused as well.
func TestDownloadPasswordGuessesShareTheReaskBudget(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	f.holdWait = true
	f.save(nil)
	name := backup.BuildDumpName(time.Date(2026, 9, 30, 1, 0, 0, 0, time.UTC), backup.KindScheduled, backup.FormatVersion, "cccccccccccccccc")
	writeTestDumpFile(t, f.backupDir, name, []byte("a stub zip"))

	for i := 0; i < loginRateLimitMaxAttempts; i++ {
		f.clk.advance(passwordWaitMax)
		path := "/api/backup"
		if i%2 == 1 {
			path = "/api/backups/" + name
		}
		assertAPIError(t, f.do(http.MethodPost, path, map[string]string{"current_password": "guess"}), http.StatusForbidden, "wrong_current_password")
	}
	for _, path := range []string{"/api/backup", "/api/backups/" + name} {
		assertAPIError(t, f.do(http.MethodPost, path, map[string]string{"current_password": ofPassword}), http.StatusTooManyRequests, "too_many_requests")
	}
	// The same budget: an off-site change with the right password is locked out as well.
	assertAPIError(t, f.do(http.MethodPost, "/api/offsite/remove", map[string]any{"current_password": ofPassword}), http.StatusTooManyRequests, "too_many_requests")
}

// One budget for every password re-ask (ADR-057 section 7): guesses at the restore
// confirm and at the downloads and the undo are drawn from the same allowance, in
// any mix, and the right password is then refused on all of them.
func TestRestoreConfirmAndDownloadGuessesShareOneBudget(t *testing.T) {
	t.Parallel()
	clk := &shiftClock{}
	r, _, _ := stubbedAuthRouterAt(t, clk.now)
	setUpFund(t, r)
	token := decodeInspectToken(t, postRestoreInspect(t, r, downloadRealBackupZip(t, r)))

	for i := 0; i < loginRateLimitMaxAttempts; i++ {
		clk.advance(passwordWaitMax)
		var rec *httptest.ResponseRecorder
		switch i % 3 {
		case 0:
			rec = postRestoreConfirm(t, r, token, "guess")
		case 1:
			rec = postBackupWith(t, r, "guess")
		default:
			rec = postPasswordBody(t, r, "/api/restore/undo", "guess")
		}
		assertAPIError(t, rec, http.StatusForbidden, "wrong_current_password")
	}
	assertAPIError(t, postRestoreConfirm(t, r, token, fixturePassword), http.StatusTooManyRequests, "too_many_requests")
	assertAPIError(t, postBackupWith(t, r, fixturePassword), http.StatusTooManyRequests, "too_many_requests")
	assertAPIError(t, postPasswordBody(t, r, "/api/restore/undo", fixturePassword), http.StatusTooManyRequests, "too_many_requests")
}

// undoFixture is a router whose fund was restored from its own earlier backup, so an
// undo offer stands, on the session the restore renewed (ADR-059).
type undoFixture struct {
	t         *testing.T
	h         http.Handler
	raw       http.Handler
	backupDir string
}

func newUndoFixture(t *testing.T) *undoFixture {
	t.Helper()
	signedIn, _, backupDir := stubbedAuthRouterWithDirs(t)
	f := &undoFixture{t: t, raw: signedIn.(withSessionCookie).Handler, backupDir: backupDir}
	setUpFund(t, signedIn)
	zipBytes := downloadRealBackupZip(t, signedIn)
	if rec := patchFund(t, signedIn, `{"name":"Renamed after the backup"}`); rec.Code != http.StatusOK {
		t.Fatalf("PATCH /api/fund = %d %s", rec.Code, rec.Body.String())
	}
	inspected := postRestoreInspect(t, signedIn, zipBytes)
	rec := postRestoreConfirm(t, signedIn, decodeInspectToken(t, inspected), fixturePassword)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/restore/confirm = %d %s", rec.Code, rec.Body.String())
	}
	f.adopt(rec)
	return f
}

// adopt goes on with the session that rec, a restore's or an undo's answer, renewed.
func (f *undoFixture) adopt(rec *httptest.ResponseRecorder) {
	f.t.Helper()
	f.h = withSessionCookie{Handler: f.raw, token: sessionCookie(rec)}
}

func (f *undoFixture) list() backupListResponse {
	f.t.Helper()
	rec := getBackups(f.t, f.h)
	if rec.Code != http.StatusOK {
		f.t.Fatalf("GET /api/backups = %d %s", rec.Code, rec.Body.String())
	}
	return decodeInto[backupListResponse](f.t, rec)
}

func (f *undoFixture) fundName() string {
	f.t.Helper()
	rec := getPath(f.h, "/api/fund")
	if rec.Code != http.StatusOK {
		f.t.Fatalf("GET /api/fund = %d %s", rec.Code, rec.Body.String())
	}
	var fund struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &fund); err != nil {
		f.t.Fatalf("decoding the fund: %v", err)
	}
	return fund.Name
}

// The offer is there on the restorer's next read, with no new sign-in: it names the pre_restore dump the
// restore wrote, and carries the restore's time in the wire's UTC whole-second form.
func TestBackupsListCarriesTheUndoOfferAfterARestore(t *testing.T) {
	t.Parallel()
	f := newUndoFixture(t)
	list := f.list()
	if list.Undo == nil {
		t.Fatalf("GET /api/backups after a restore = %+v, want an undo offer", list)
	}
	var found bool
	for _, it := range list.Items {
		if it.Name == list.Undo.Name {
			found = it.Kind == string(backup.KindPreRestore)
		}
	}
	if !found {
		t.Errorf("undo names %q, want one of the listed pre_restore dumps %+v", list.Undo.Name, list.Items)
	}
	if _, err := time.Parse(wireTimeLayout, list.Undo.RestoredAt); err != nil {
		t.Errorf("restored_at = %q, want the wire's UTC whole-second form: %v", list.Undo.RestoredAt, err)
	}
	if !strings.Contains(getBackups(t, f.h).Body.String(), `"undo":{"name":`) {
		t.Error("the offer is not under the key undo")
	}
}

// Before any restore the key is absent, not null.
func TestBackupsListHasNoUndoKeyWithoutARestore(t *testing.T) {
	t.Parallel()
	r, _, _ := stubbedAuthRouterWithDirs(t)
	if body := getBackups(t, r).Body.String(); strings.Contains(body, "undo") {
		t.Errorf("GET /api/backups = %s, want no undo key", body)
	}
}

// The happy path: the password, then the data is the pre-restore data again, this
// session goes on under a new token, and the way back from the undo is offered.
func TestUndoRestoreBringsTheDataBackAndOffersTheWayBack(t *testing.T) {
	t.Parallel()
	f := newUndoFixture(t)
	if got := f.fundName(); got == "Renamed after the backup" {
		t.Fatalf("fund is %q after the restore, want the backup's name", got)
	}
	first := f.list().Undo
	if first == nil {
		t.Fatal("no undo offer after the restore")
	}

	rec := postUndo(t, f.h, first.Name, fixturePassword)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/restore/undo = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if rec := getBackups(t, f.h); rec.Code != http.StatusUnauthorized {
		t.Errorf("GET /api/backups after the undo with the old cookie = %d, want 401: the token was renewed", rec.Code)
	}
	f.adopt(rec)
	if got := f.fundName(); got != "Renamed after the backup" {
		t.Errorf("fund after the undo = %q, want the name it had just before the restore", got)
	}
	second := f.list().Undo
	if second == nil || second.Name == first.Name {
		t.Fatalf("offer after the undo = %+v (first %+v), want a fresh one: undoing an undo is just another restore", second, first)
	}
	// And that one works: round trip back to the restored data.
	rec = postUndo(t, f.h, second.Name, fixturePassword)
	if rec.Code != http.StatusOK {
		t.Fatalf("second undo = %d %s", rec.Code, rec.Body.String())
	}
	f.adopt(rec)
	if got := f.fundName(); got == "Renamed after the backup" {
		t.Errorf("fund after undoing the undo = %q, want the restored name", got)
	}
}

// #1025: an undo leaves an offer of its own, so a second press with the first one's
// name (a stale tab, a lost answer) must not undo the undo.
func TestUndoRestoreRefusesANameThatIsNotTheCurrentOffer(t *testing.T) {
	t.Parallel()
	f := newUndoFixture(t)
	first := f.list().Undo
	restored := f.fundName()
	for _, name := range []string{"", "uruni-20200101-000000-utc-pre-restore-fv1-bbbbbbbbbbbb.zip"} {
		assertAPIError(t, postUndo(t, f.h, name, fixturePassword), http.StatusGone, "restore_undo_unavailable")
		if got := f.fundName(); got != restored {
			t.Fatalf("a refused undo (name %q) changed the fund to %q", name, got)
		}
	}
	if after := f.list().Undo; after == nil || *after != *first {
		t.Fatalf("offer after refused names = %+v, want it untouched (%+v)", after, first)
	}

	rec := postUndo(t, f.h, first.Name, fixturePassword)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/restore/undo = %d %s, want 200", rec.Code, rec.Body.String())
	}
	f.adopt(rec)
	undone, second := f.fundName(), f.list().Undo
	assertAPIError(t, postUndo(t, f.h, first.Name, fixturePassword), http.StatusGone, "restore_undo_unavailable")
	if got := f.fundName(); got != undone || got == restored {
		t.Errorf("fund after pressing the same undo twice = %q, want it to stay undone (%q)", got, undone)
	}
	if after := f.list().Undo; after == nil || second == nil || *after != *second {
		t.Errorf("offer after the refused press = %+v, want the undo's own (%+v)", after, second)
	}
}

// No restore, no undo: its own code, after the password.
func TestUndoRestoreWithNoOfferIsItsOwnError(t *testing.T) {
	t.Parallel()
	r, _, _ := stubbedAuthRouterWithDirs(t)
	setUpFund(t, r)
	assertAPIError(t, postUndo(t, r, "uruni-20261224-010203-utc-pre-restore-fv1-bbbbbbbbbbbb.zip", fixturePassword), http.StatusGone, "restore_undo_unavailable")
}

func TestUndoRestoreAsksThePasswordFirst(t *testing.T) {
	t.Parallel()
	f := newUndoFixture(t)
	before := f.list().Undo
	assertAPIError(t, postUndo(t, f.h, before.Name, "not-the-password"), http.StatusForbidden, "wrong_current_password")
	assertAPIError(t, postRaw(f.h, "/api/restore/undo", ""), http.StatusBadRequest, "invalid_json")
	if after := f.list().Undo; after == nil || *after != *before {
		t.Errorf("offer after refused attempts = %+v, want it untouched (%+v)", after, before)
	}
	if got := f.fundName(); got == "Renamed after the backup" {
		t.Error("a refused undo changed the data")
	}
}

// A change after the restore ends the offer: the list drops it, the route refuses, and
// the pre_restore row in the list is the way back.
func TestUndoOfferEndsWhenTheFundChangesAfterTheRestore(t *testing.T) {
	t.Parallel()
	f := newUndoFixture(t)
	offered := f.list().Undo
	if rec := patchFund(t, f.h, `{"name":"Work after the restore"}`); rec.Code != http.StatusOK {
		t.Fatalf("PATCH /api/fund = %d %s", rec.Code, rec.Body.String())
	}
	if list := f.list(); list.Undo != nil {
		t.Errorf("GET /api/backups after new work = %+v, want no undo offer", list.Undo)
	}
	assertAPIError(t, postUndo(t, f.h, offered.Name, fixturePassword), http.StatusGone, "restore_undo_unavailable")
	if got := f.fundName(); got != "Work after the restore" {
		t.Errorf("fund = %q, want the new work untouched", got)
	}
	if _, err := os.Stat(filepath.Join(f.backupDir, backup.UndoFileName)); err == nil {
		t.Error("the stale record was not cleared")
	}
}

// currentOffer is the name GET /api/backups gives the undo offer that holds now.
func currentOffer(t *testing.T, r http.Handler) string {
	t.Helper()
	list := decodeInto[backupListResponse](t, getBackups(t, r))
	if list.Undo == nil {
		t.Fatal("no undo offer")
	}
	return list.Undo.Name
}

// postUndo posts the undo of the offer called name.
func postUndo(t *testing.T, r http.Handler, name, password string) *httptest.ResponseRecorder {
	t.Helper()
	b, err := json.Marshal(undoRestoreRequest{Name: name, CurrentPassword: password})
	if err != nil {
		t.Fatal(err)
	}
	return postRaw(r, "/api/restore/undo", string(b))
}

// postRaw posts body as it is (possibly empty) to path.
func postRaw(r http.Handler, path, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
	return rec
}

func getPath(r http.Handler, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}
