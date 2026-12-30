package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kerti/uruni/internal/auth"
	"github.com/kerti/uruni/internal/ledger"
	"github.com/kerti/uruni/internal/store"
)

// leavingWorld is a router on which a test can run a hook the moment a restore's or an
// undo's password check is over: the instant after which it must no longer depend on
// its client.
type leavingWorld struct {
	t     *testing.T
	raw   http.Handler
	mine  string
	other string
}

// passedCtx runs passed once, the first time the handler looks up the server's life:
// what a restore and an undo do first once the password is accepted (outliveClient).
// The check itself is over by then, so passed may make another with the same user.
type passedCtx struct {
	context.Context
	passed func()
}

func (c *passedCtx) Value(key any) any {
	if _, ok := key.(serverLifeKey); ok && c.passed != nil {
		passed := c.passed
		c.passed = nil
		passed()
	}
	return c.Context.Value(key)
}

func newLeavingWorld(t *testing.T) *leavingWorld {
	t.Helper()
	w := &leavingWorld{t: t}
	sqlDB := testStoreDB(t)
	w.raw = New(Deps{
		Assets: testAssets(), Build: testBuild, Ledger: ledger.New(sqlDB), Queries: store.New(sqlDB), DB: sqlDB, Logger: testLogger(),
		Auth: auth.New(sqlDB, auth.WithPasswordFuncs(
			func(p string) (string, error) { return "stub:" + p, nil },
			func(p, encoded string) (bool, error) {
				return encoded == "stub:"+p, nil
			},
		)),
		UploadsDir: t.TempDir(), BackupDir: t.TempDir(),
	})
	reg := postRegister(t, w.raw, "treasurer@example.org", fixturePassword)
	if reg.Code != http.StatusCreated {
		t.Fatalf("POST /api/register = %d %s", reg.Code, reg.Body.String())
	}
	w.mine = sessionCookie(reg)
	setUpFund(t, w.as(w.mine))
	w.signInOther()
	return w
}

func (w *leavingWorld) as(token string) http.Handler {
	return withSessionCookie{Handler: w.raw, token: token}
}

func (w *leavingWorld) signInOther() {
	w.t.Helper()
	rec := loginWith(w.t, w.raw, "treasurer@example.org", fixturePassword, "198.51.100.7")
	if rec.Code != http.StatusOK {
		w.t.Fatalf("login on the other device = %d %s", rec.Code, rec.Body.String())
	}
	w.other = sessionCookie(rec)
}

func (w *leavingWorld) rename(name string) {
	w.t.Helper()
	if rec := patchFund(w.t, w.as(w.mine), `{"name":"`+name+`"}`); rec.Code != http.StatusOK {
		w.t.Fatalf("PATCH /api/fund = %d %s", rec.Code, rec.Body.String())
	}
}

func (w *leavingWorld) fundName() string {
	w.t.Helper()
	rec := getPath(w.as(w.mine), "/api/fund")
	if rec.Code != http.StatusOK {
		w.t.Fatalf("GET /api/fund on the restorer's own token = %d, want 200", rec.Code)
	}
	return decodeInto[fundResponse](w.t, rec).Name
}

// post sends body to path and calls leave when the password is accepted, with the
// request on ctx. It returns what the client would have been told.
func (w *leavingWorld) post(ctx context.Context, path string, body any, leave func()) *httptest.ResponseRecorder {
	w.t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		w.t.Fatal(err)
	}
	left := false
	ctx = &passedCtx{Context: ctx, passed: func() { left = true; leave() }}
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(b))).WithContext(ctx)
	rec := httptest.NewRecorder()
	w.as(w.mine).ServeHTTP(rec, req)
	if !left {
		w.t.Fatalf("POST %s never accepted the password", path)
	}
	return rec
}

func TestAConfirmedRestoreRunsToItsEndWhenTheClientLeaves(t *testing.T) {
	t.Parallel()
	w := newLeavingWorld(t)
	original := w.fundName()
	zipBytes := downloadRealBackupZip(t, w.as(w.mine))
	w.rename("Renamed after the backup")
	upload := decodeInspectToken(t, postRestoreInspect(t, w.as(w.mine), zipBytes))

	ctx, leave := context.WithCancel(context.Background())
	w.post(ctx, "/api/restore/confirm", restoreConfirmRequest{Token: upload, CurrentPassword: fixturePassword}, leave)
	if got := w.fundName(); got != original {
		t.Fatalf("fund = %q, want the backup's %q: the restore stopped with its client", got, original)
	}
	if code := getPath(w.as(w.other), "/api/fund").Code; code != http.StatusUnauthorized {
		t.Errorf("the other device = %d, want 401", code)
	}

	offer := currentOffer(t, w.as(w.mine))
	ctx, leave = context.WithCancel(context.Background())
	w.post(ctx, "/api/restore/undo", undoRestoreRequest{Name: offer, CurrentPassword: fixturePassword}, leave)
	if got := w.fundName(); got != "Renamed after the backup" {
		t.Errorf("fund = %q, want the undo to have finished", got)
	}
	if next := currentOffer(t, w.as(w.mine)); next == offer {
		t.Error("the undo left no offer of its own")
	}
}

func TestAServerShutdownStillStopsAConfirmedRestore(t *testing.T) {
	t.Parallel()
	w := newLeavingWorld(t)
	zipBytes := downloadRealBackupZip(t, w.as(w.mine))
	w.rename("Renamed after the backup")
	upload := decodeInspectToken(t, postRestoreInspect(t, w.as(w.mine), zipBytes))

	life, shutdown := context.WithCancel(context.Background())
	w.post(WithServerLife(context.Background(), life), "/api/restore/confirm",
		restoreConfirmRequest{Token: upload, CurrentPassword: fixturePassword}, shutdown)
	if got := w.fundName(); got != "Renamed after the backup" {
		t.Errorf("fund = %q, want nothing restored once the server is stopping", got)
	}
	if code := getPath(w.as(w.other), "/api/fund").Code; code != http.StatusOK {
		t.Errorf("the other device = %d, want still signed in: nothing was restored", code)
	}
}
