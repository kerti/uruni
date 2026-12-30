package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kerti/uruni/internal/backup"
	"github.com/kerti/uruni/internal/offsite"
)

// ADR-058, #1011: the backup passphrase as a setting of its own, at
// /api/backups/passphrase, in the same flat settings file as the destination.

// The two URLs are routes, and the two phrases are fixed test values, not credentials.
//
//nolint:gosec // not credentials: route paths and throwaway test passphrases
const (
	passphraseURL      = "/api/backups/passphrase"
	passphraseClearURL = "/api/backups/passphrase/clear"
	secondPassphrase   = "the second passphrase"
	thirdPassphrase    = "the third passphrase!"
)

func (f *offsiteFixture) putPassphrase(p, password string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.do(http.MethodPut, passphraseURL, map[string]any{"passphrase": p, "current_password": password})
}

func (f *offsiteFixture) clearPassphrase(password string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.do(http.MethodPost, passphraseClearURL, map[string]any{"current_password": password})
}

func (f *offsiteFixture) rawFile() string {
	f.t.Helper()
	b, err := os.ReadFile(filepath.Join(f.dir, offsite.SettingsFileName)) //nolint:gosec // the test's own temp file
	if err != nil {
		f.t.Fatal(err)
	}
	return string(b)
}

func wantPassphrase(t *testing.T, rec *httptest.ResponseRecorder, set bool, generation int) {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if got := decodeInto[passphraseResponse](t, rec); got != (passphraseResponse{Set: set, KeyGeneration: generation}) {
		t.Errorf("body = %+v, want set=%v key_generation=%d", got, set, generation)
	}
	assertNoSecret(t, "passphrase response", rec)
}

func TestBackupPassphraseStartsUnsetAndReadingItWritesNothing(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	rec := f.do(http.MethodGet, passphraseURL, nil)
	wantPassphrase(t, rec, false, 0)
	if got := strings.TrimSpace(rec.Body.String()); got != `{"set":false,"key_generation":0}` {
		t.Errorf("GET = %s", got)
	}
	if _, err := os.Stat(f.dir); err == nil {
		t.Error("reading the passphrase created the settings directory")
	}
}

func TestBackupPassphraseSetStoresItFlatAndNeverReturnsIt(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	rec := f.putPassphrase(ofPassphrase, ofPassword)
	wantPassphrase(t, rec, true, 1)
	if got := strings.TrimSpace(rec.Body.String()); got != `{"set":true,"key_generation":1}` {
		t.Errorf("PUT = %s", got)
	}
	// A passphrase-only entry: {passphrase, key_generation}, no destination keys.
	if got, want := strings.TrimSpace(f.rawFile()), `{"passphrase":"`+ofPassphrase+`","key_generation":1}`; got != want {
		t.Errorf("file = %s, want %s", got, want)
	}
	wantPassphrase(t, f.do(http.MethodGet, passphraseURL, nil), true, 1)

	// Off-site is still off: a passphrase alone is no destination.
	if got := decodeInto[offsiteResponse](t, f.do(http.MethodGet, "/api/offsite", nil)); got.Status != "off" {
		t.Errorf("GET /api/offsite after setting only the passphrase = %+v, want off", got)
	}
	if got := f.do(http.MethodGet, "/api/backups", nil).Body.String(); !strings.Contains(got, `"offsite_state":"not_set"`) {
		t.Errorf("the Cadangan state with only a passphrase = %s, want not_set", got)
	}
	if got := f.do(http.MethodGet, "/api/offsite/status", nil).Body.String(); !strings.Contains(got, `"running":false`) {
		t.Errorf("the off-site status with only a passphrase = %s, want the blank state", got)
	}
	if n := f.bucket.called("list") + f.bucket.called("put"); n != 0 || len(f.built) != 0 {
		t.Errorf("setting a passphrase reached the bucket: %v, clients %d", f.bucket.calls, len(f.built))
	}
	if !strings.Contains(f.logs.String(), "backup_passphrase_changed") {
		t.Errorf("no security event for a passphrase that was set:\n%s", f.logs.String())
	}
}

// A different value raises N by one; the same value changes nothing at all.
func TestBackupPassphraseChangeRaisesTheGenerationAndTheSameValueDoesNot(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	wantPassphrase(t, f.putPassphrase(ofPassphrase, ofPassword), true, 1)
	wantPassphrase(t, f.putPassphrase(secondPassphrase, ofPassword), true, 2)
	wantPassphrase(t, f.putPassphrase(thirdPassphrase, ofPassword), true, 3)
	if got := f.stored(); got.Passphrase != thirdPassphrase || got.KeyGeneration != 3 {
		t.Fatalf("stored = %+v, want the third passphrase at generation 3", got)
	}

	before, told := f.rawFile(), len(f.runner.settingsChanges())
	logged := strings.Count(f.logs.String(), "backup_passphrase_changed")
	wantPassphrase(t, f.putPassphrase(thirdPassphrase, ofPassword), true, 3)
	if f.rawFile() != before {
		t.Error("the same passphrase rewrote the file")
	}
	if got := len(f.runner.settingsChanges()); got != told {
		t.Errorf("the same passphrase told the uploader (%d changes, was %d)", got, told)
	}
	if got := strings.Count(f.logs.String(), "backup_passphrase_changed"); got != logged {
		t.Error("the same passphrase emitted a change event")
	}
	// Going back to an earlier value is a change like any other: N only goes up.
	wantPassphrase(t, f.putPassphrase(ofPassphrase, ofPassword), true, 4)
}

// A change with a destination set keeps the destination, raises N, tells the uploader
// (which uploads every local dump again under the new N) and lists the bucket once,
// briefly. The same value lists nothing.
func TestBackupPassphraseChangeWithADestinationKeepsItAndTellsTheUploader(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	f.save(nil)
	listed := f.bucket.called("list")
	told := len(f.runner.settingsChanges())

	wantPassphrase(t, f.putPassphrase(secondPassphrase, ofPassword), true, 2)
	got := f.stored()
	if got.Passphrase != secondPassphrase || got.KeyGeneration != 2 || got.Bucket != "uruni-backups" || got.AccessKey != ofAccessKey || got.SecretKey != ofSecretKey {
		t.Errorf("stored = %+v, want the new passphrase at N=2 with the destination intact", got)
	}
	changes := f.runner.settingsChanges()
	if len(changes) != told+1 || changes[len(changes)-1] != got {
		t.Errorf("the uploader was told %+v, want the stored settings", changes)
	}
	if n := f.bucket.called("list"); n != listed+1 {
		t.Errorf("changing the passphrase made %d listings, want 1", n-listed)
	}
	if d := f.bucket.listWithin; d <= 0 || d > passphraseListTimeout {
		t.Errorf("the listing was given %v, want at most %v", d, passphraseListTimeout)
	}
	wantPassphrase(t, f.putPassphrase(secondPassphrase, ofPassword), true, 2)
	if n := f.bucket.called("list"); n != listed+1 {
		t.Error("the same passphrase listed the bucket")
	}
	if st := decodeInto[offsiteResponse](t, f.do(http.MethodGet, "/api/offsite", nil)); st.Status != "ready" {
		t.Errorf("GET /api/offsite = %+v, want ready", st)
	}
}

// Ruling K2 (#1018): with a destination set, N goes one past the highest found there,
// and nothing about the bucket ever stops the change.
func TestBackupPassphraseChangeTakesTheGenerationFromTheBucketBestEffort(t *testing.T) {
	t.Parallel()
	const dump = "uruni-20261002-003000-utc8-daily-fv2-0123456789ab"
	key := func(n int) []string { return []string{dump + ".k" + strconv.Itoa(n) + ".zip.age"} }
	for _, c := range []struct {
		name    string
		keys    []string
		listErr error
		wantN   int
		warns   bool
	}{
		{"nothing higher there", key(1), nil, 2, false},
		{"a higher N there", key(7), nil, 8, false},
		{"lands on the ceiling", key(maxKeyGeneration - 1), nil, maxKeyGeneration, false},
		{"past the ceiling", key(maxKeyGeneration), nil, 2, true},
		{"the bucket refuses", key(7), &offsite.Error{Op: "ListObjectsV2", Category: offsite.CategoryAccessDenied, Status: 403}, 2, true},
		{"the bucket is too slow", key(7), context.DeadlineExceeded, 2, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := newOffsiteFixture(t, false)
			f.save(nil) // N = 1
			f.bucket.keys, f.bucket.listErr = c.keys, c.listErr

			wantPassphrase(t, f.putPassphrase(secondPassphrase, ofPassword), true, c.wantN)
			if got := f.stored(); got.Passphrase != secondPassphrase || got.KeyGeneration != c.wantN {
				t.Errorf("stored N = %d, new passphrase stored: %v; want N = %d", got.KeyGeneration, got.Passphrase == secondPassphrase, c.wantN)
			}
			if got := strings.Contains(f.logs.String(), "passphrase change"); got != c.warns {
				t.Errorf("warned = %v, want %v:\n%s", got, c.warns, f.logs.String())
			}
		})
	}
}

func TestBackupPassphraseShapeIsRefusedBeforeThePasswordAndWritesNothing(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	for name, p := range map[string]string{
		"empty":                "",
		"eleven characters":    "eleven char",
		"leading space":        " " + ofPassphrase,
		"trailing space":       ofPassphrase + " ",
		"trailing newline":     ofPassphrase + "\n",
		"only spaces, long":    strings.Repeat(" ", 20),
		"and a wrong password": "short",
	} {
		pw := ofPassword
		if strings.HasPrefix(name, "and a wrong") {
			pw = "nope"
		}
		rec := f.putPassphrase(p, pw)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: PUT = %d %s, want 400", name, rec.Code, rec.Body.String())
			continue
		}
		if got := decodeError(t, rec); got.Code != "invalid_argument" || got.Field != "passphrase" {
			t.Errorf("%s: error = %+v, want invalid_argument on passphrase", name, got)
		}
		assertNoSecret(t, name, rec)
	}
	// Twelve characters is the floor.
	wantPassphrase(t, f.putPassphrase("twelve chars", ofPassword), true, 1)

	// Unknown keys are refused as everywhere.
	rec := f.do(http.MethodPut, passphraseURL, map[string]any{"passphrase": ofPassphrase, "current_password": ofPassword, "extra": 1})
	if rec.Code != http.StatusBadRequest || decodeError(t, rec).Field != "extra" {
		t.Errorf("an unknown key = %d %s, want 400 naming it", rec.Code, rec.Body.String())
	}
	if got := f.stored(); got.Passphrase != "twelve chars" || got.KeyGeneration != 1 {
		t.Errorf("a refused request changed the file: %+v", got)
	}
}

func TestBackupPassphraseWritesAskThePassword(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	wantPassphrase(t, f.putPassphrase(ofPassphrase, ofPassword), true, 1)
	before := f.rawFile()

	for _, pw := range []string{"", "not-the-password"} {
		// A different value, the same value, and a clear: none is told anything but "wrong password".
		for name, rec := range map[string]*httptest.ResponseRecorder{
			"change":      f.putPassphrase(secondPassphrase, pw),
			"same value":  f.putPassphrase(ofPassphrase, pw),
			"clear":       f.clearPassphrase(pw),
			"no body key": f.do(http.MethodPost, passphraseClearURL, map[string]any{}),
		} {
			if rec.Code != http.StatusForbidden || decodeError(t, rec).Code != "wrong_current_password" {
				t.Errorf("password %q, %s = %d %s, want 403 wrong_current_password", pw, name, rec.Code, rec.Body.String())
			}
		}
	}
	if f.rawFile() != before {
		t.Error("a refused request reached the file")
	}
	if !strings.Contains(f.logs.String(), "backup_passphrase_change_refused") {
		t.Errorf("a wrong password left no security event:\n%s", f.logs.String())
	}
}

// The password guesses these routes take are the login changes' guesses: one budget.
func TestBackupPassphraseGuessesShareTheLoginChangeBudget(t *testing.T) {
	t.Parallel()
	changePassword := func(f *offsiteFixture, current string) *httptest.ResponseRecorder {
		return f.do(http.MethodPost, "/api/user/password", map[string]any{"new_password": "a-new-long-password-1", "current_password": current})
	}

	t.Run("exhausted here, then a password change is refused", func(t *testing.T) {
		t.Parallel()
		f := newOffsiteFixture(t, false)
		f.holdWait = true
		for i := 0; i < loginRateLimitMaxAttempts; i++ {
			f.clk.advance(passwordWaitMax)
			if rec := f.putPassphrase(ofPassphrase, "guess"); rec.Code != http.StatusForbidden {
				t.Fatalf("guess %d = %d, want 403", i+1, rec.Code)
			}
		}
		if rec := changePassword(f, ofPassword); rec.Code != http.StatusTooManyRequests {
			t.Errorf("password change after the guesses = %d %s, want 429", rec.Code, rec.Body.String())
		}
		for name, rec := range map[string]*httptest.ResponseRecorder{
			"set":   f.putPassphrase(ofPassphrase, ofPassword),
			"clear": f.clearPassphrase(ofPassword),
		} {
			if rec.Code != http.StatusTooManyRequests || decodeError(t, rec).Code != "too_many_requests" {
				t.Errorf("%s after the budget is spent = %d %s, want 429 too_many_requests", name, rec.Code, rec.Body.String())
			}
		}
	})

	t.Run("exhausted by guesses at the clear route", func(t *testing.T) {
		t.Parallel()
		f := newOffsiteFixture(t, false)
		f.holdWait = true
		for i := 0; i < loginRateLimitMaxAttempts; i++ {
			f.clk.advance(passwordWaitMax)
			if rec := f.clearPassphrase("guess"); rec.Code != http.StatusForbidden {
				t.Fatalf("guess %d = %d, want 403", i+1, rec.Code)
			}
		}
		if rec := f.do(http.MethodPost, "/api/offsite/remove", map[string]any{"current_password": ofPassword}); rec.Code != http.StatusTooManyRequests {
			t.Errorf("off-site remove after the guesses = %d, want 429", rec.Code)
		}
	})

	t.Run("exhausted by the password change, then these are refused", func(t *testing.T) {
		t.Parallel()
		f := newOffsiteFixture(t, false)
		f.holdWait = true
		for i := 0; i < loginRateLimitMaxAttempts; i++ {
			f.clk.advance(passwordWaitMax)
			if rec := changePassword(f, "guess"); rec.Code != http.StatusForbidden {
				t.Fatalf("guess %d = %d, want 403", i+1, rec.Code)
			}
		}
		if rec := f.putPassphrase(ofPassphrase, ofPassword); rec.Code != http.StatusTooManyRequests {
			t.Errorf("set after the password-change guesses = %d %s, want 429", rec.Code, rec.Body.String())
		}
		if rec := f.clearPassphrase(ofPassword); rec.Code != http.StatusTooManyRequests {
			t.Errorf("clear after the password-change guesses = %d %s, want 429", rec.Code, rec.Body.String())
		}
	})
}

func TestBackupPassphraseClearKeepsTheGenerationAndIsIdempotent(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)

	// Nothing was ever set: 204, and no directory is made by asking.
	if rec := f.clearPassphrase(ofPassword); rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
		t.Fatalf("clear with nothing set = %d %q, want an empty 204", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(f.dir); err == nil {
		t.Error("clearing a passphrase that was never set created the settings directory")
	}

	f.setPassphrase(ofPassphrase)
	f.setPassphrase(secondPassphrase) // N = 2
	logged := strings.Count(f.logs.String(), "backup_passphrase_cleared")
	if rec := f.clearPassphrase(ofPassword); rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
		t.Fatalf("clear = %d %q, want an empty 204", rec.Code, rec.Body.String())
	}
	if got := strings.TrimSpace(f.rawFile()); got != `{"key_generation":2}` {
		t.Errorf("file after clear = %s, want only the key generation", got)
	}
	if strings.Count(f.logs.String(), "backup_passphrase_cleared") != logged+1 {
		t.Error("clearing did not emit its event once")
	}
	wantPassphrase(t, f.do(http.MethodGet, passphraseURL, nil), false, 2)

	// Again: 204, nothing written, no second event.
	before := f.rawFile()
	if rec := f.clearPassphrase(ofPassword); rec.Code != http.StatusNoContent {
		t.Fatalf("second clear = %d %s, want 204", rec.Code, rec.Body.String())
	}
	if f.rawFile() != before || strings.Count(f.logs.String(), "backup_passphrase_cleared") != logged+1 {
		t.Error("a repeated clear wrote or emitted again")
	}

	// Setting one again goes on from the kept N, even to the passphrase it was.
	wantPassphrase(t, f.putPassphrase(secondPassphrase, ofPassword), true, 3)
}

// R3: while a destination stands the passphrase cannot be cleared; the password
// is asked before the refusal says anything about the state.
func TestBackupPassphraseClearIsRefusedWhileOffsiteIsSetUp(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	f.save(nil)
	before := f.rawFile()

	if rec := f.clearPassphrase("nope"); rec.Code != http.StatusForbidden {
		t.Errorf("clear with a wrong password and a destination set = %d, want 403 (no word about the state)", rec.Code)
	}
	rec := f.clearPassphrase(ofPassword)
	if rec.Code != http.StatusConflict || decodeError(t, rec).Code != "backup_passphrase_used_by_offsite" {
		t.Fatalf("clear with a destination set = %d %s, want 409 backup_passphrase_used_by_offsite", rec.Code, rec.Body.String())
	}
	if f.rawFile() != before {
		t.Error("a refused clear changed the file")
	}
	if got := f.stored(); got.Passphrase != ofPassphrase || !got.HasDestination() {
		t.Errorf("stored = %+v, want passphrase and destination intact", got)
	}

	// Remove the destination first, as the message says, and then it clears.
	if rec := f.do(http.MethodPost, "/api/offsite/remove", map[string]any{"current_password": ofPassword}); rec.Code != http.StatusOK {
		t.Fatalf("remove = %d %s", rec.Code, rec.Body.String())
	}
	wantPassphrase(t, f.do(http.MethodGet, passphraseURL, nil), true, 1) // kept by the remove
	if rec := f.clearPassphrase(ofPassword); rec.Code != http.StatusNoContent {
		t.Fatalf("clear after removing off-site = %d %s, want 204", rec.Code, rec.Body.String())
	}
	wantPassphrase(t, f.do(http.MethodGet, passphraseURL, nil), false, 1)
}

// R4: a destination is never stored without a passphrase.
func TestOffsiteSaveWithNoPassphraseIsRefusedAndStoresNothing(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)

	check := func(when string) {
		t.Helper()
		rec := f.do(http.MethodPut, "/api/offsite", ofBody(nil))
		if rec.Code != http.StatusConflict || decodeError(t, rec).Code != "backup_passphrase_not_set" {
			t.Fatalf("%s: PUT = %d %s, want 409 backup_passphrase_not_set", when, rec.Code, rec.Body.String())
		}
		if f.stored().HasDestination() {
			t.Errorf("%s: a refused save stored a destination", when)
		}
		if len(f.bucket.calls) != 0 || len(f.built) != 0 {
			t.Errorf("%s: a refused save reached the bucket: %v", when, f.bucket.calls)
		}
	}
	check("fresh instance")
	if f.fileExists() {
		t.Error("a refused save on a fresh instance created the file")
	}

	f.setPassphrase(ofPassphrase)
	if rec := f.clearPassphrase(ofPassword); rec.Code != http.StatusNoContent {
		t.Fatalf("clear = %d", rec.Code)
	}
	check("after the passphrase was cleared")
	if got := strings.TrimSpace(f.rawFile()); got != `{"key_generation":1}` {
		t.Errorf("file = %s, want only the key generation", got)
	}

	// The same body is accepted once a passphrase exists, and N goes on from the kept one.
	f.setPassphrase(ofPassphrase) // N = 2
	f.save(nil)
	if got := f.stored(); got.KeyGeneration != 2 || got.Passphrase != ofPassphrase || !got.HasDestination() {
		t.Errorf("stored after a save under a set passphrase = %+v, want N=2 with the destination", got)
	}
}

// An invalid file reads as no passphrase; a passphrase write replaces it, as a
// save always has, starting N afresh. An unreadable one is never touched.
func TestBackupPassphraseOnAnUnusableFile(t *testing.T) {
	t.Parallel()
	t.Run("invalid", func(t *testing.T) {
		t.Parallel()
		f := newOffsiteFixture(t, false)
		if err := os.MkdirAll(f.dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(f.dir, offsite.SettingsFileName), []byte("{not json"), 0o600); err != nil {
			t.Fatal(err)
		}
		wantPassphrase(t, f.do(http.MethodGet, passphraseURL, nil), false, 0)
		if rec := f.do(http.MethodPut, "/api/offsite", ofBody(nil)); rec.Code != http.StatusConflict {
			t.Errorf("a save over an invalid file = %d %s, want 409 (no passphrase)", rec.Code, rec.Body.String())
		}
		wantPassphrase(t, f.putPassphrase(ofPassphrase, ofPassword), true, 1)
		if got := f.stored(); got.Passphrase != ofPassphrase || got.KeyGeneration != 1 {
			t.Errorf("stored = %+v", got)
		}
		if !strings.Contains(f.logs.String(), "is not valid, so this write moves it aside and replaces it") {
			t.Errorf("replacing an invalid file was not logged:\n%s", f.logs.String())
		}
		wantSetAside(t, f.dir, "{not json")
	})

	t.Run("unreadable", func(t *testing.T) {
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
		wantPassphrase(t, f.do(http.MethodGet, passphraseURL, nil), false, 0)
		for name, rec := range map[string]*httptest.ResponseRecorder{
			"set":   f.putPassphrase(ofPassphrase, ofPassword),
			"clear": f.clearPassphrase(ofPassword),
		} {
			if rec.Code != http.StatusConflict || decodeError(t, rec).Code != "offsite_settings_unreadable" {
				t.Errorf("%s = %d %s, want 409 offsite_settings_unreadable", name, rec.Code, rec.Body.String())
			}
		}
		if _, err := os.Stat(marker); err != nil {
			t.Errorf("an unreadable settings file was touched: %v", err)
		}
	})
}

// R1: a file written before the passphrase had its own place reads unchanged.
func TestBackupPassphraseReadsAFileInTodaysShape(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	today := `{"endpoint":"https://s3.example.com","bucket":"uruni-backups","region":"auto","path_style":false,` +
		`"access_key":"` + ofAccessKey + `","secret_key":"` + ofSecretKey + `","passphrase":"` + ofPassphrase + `","key_generation":4}` + "\n"
	if err := os.MkdirAll(f.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.dir, offsite.SettingsFileName), []byte(today), 0o600); err != nil {
		t.Fatal(err)
	}
	wantPassphrase(t, f.do(http.MethodGet, passphraseURL, nil), true, 4)
	if got := decodeInto[offsiteResponse](t, f.do(http.MethodGet, "/api/offsite", nil)); got.Status != "ready" || got.Bucket != "uruni-backups" {
		t.Errorf("GET /api/offsite = %+v, want the saved destination, ready", got)
	}
	// Typing the same passphrase is a no-op: the file is byte-for-byte as it was.
	wantPassphrase(t, f.putPassphrase(ofPassphrase, ofPassword), true, 4)
	if f.rawFile() != today {
		t.Errorf("a no-op write changed the file:\n%s", f.rawFile())
	}
	// It is in use, so it cannot be cleared; removing the destination keeps it and N.
	if rec := f.clearPassphrase(ofPassword); rec.Code != http.StatusConflict {
		t.Errorf("clear = %d, want 409", rec.Code)
	}
	if rec := f.do(http.MethodPost, "/api/offsite/remove", map[string]any{"current_password": ofPassword}); rec.Code != http.StatusOK {
		t.Fatalf("remove = %d", rec.Code)
	}
	if got := strings.TrimSpace(f.rawFile()); got != `{"passphrase":"`+ofPassphrase+`","key_generation":4}` {
		t.Errorf("file after remove = %s", got)
	}
}

// Removing a destination that is not there changes nothing, a lone passphrase included.
func TestOffsiteRemoveWithOnlyAPassphraseLeavesItAlone(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	f.setPassphrase(ofPassphrase)
	before, told := f.rawFile(), len(f.runner.settingsChanges())
	if rec := f.do(http.MethodPost, "/api/offsite/remove", map[string]any{"current_password": ofPassword}); rec.Code != http.StatusOK {
		t.Fatalf("remove = %d %s", rec.Code, rec.Body.String())
	}
	if f.rawFile() != before || len(f.runner.settingsChanges()) != told || strings.Contains(f.logs.String(), "offsite_removed") {
		t.Error("removing nothing wrote, told the uploader or emitted an event")
	}
	wantPassphrase(t, f.do(http.MethodGet, passphraseURL, nil), true, 1)
}

func TestBackupPassphraseIsRefusedInTheDemo(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, true)
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"set":   f.putPassphrase(ofPassphrase, ofPassword),
		"clear": f.clearPassphrase(ofPassword),
	} {
		if rec.Code != http.StatusForbidden || decodeError(t, rec).Code != "demo_offsite_locked" {
			t.Errorf("%s in the demo = %d %s, want 403 demo_offsite_locked", name, rec.Code, rec.Body.String())
		}
	}
	if _, err := os.Stat(f.dir); err == nil {
		t.Error("the demo created the settings directory")
	}
	// Reading is not refused.
	wantPassphrase(t, f.do(http.MethodGet, passphraseURL, nil), false, 0)
}

func TestBackupPassphraseRoutesNeedASessionAndTheDemoDoesNotTellASignedOutCaller(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, true)
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, passphraseURL}, {http.MethodPut, passphraseURL}, {http.MethodPost, passphraseClearURL},
	} {
		rec := httptest.NewRecorder()
		f.router.ServeHTTP(rec, httptest.NewRequest(c.method, c.path, strings.NewReader(`{}`)))
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s signed out = %d, want 401", c.method, c.path, rec.Code)
		}
	}
}

// The new paths do not swallow, and are not swallowed by, POST /api/backups/{name}.
func TestBackupPassphraseRoutesDoNotCollideWithTheStoredBackupDownload(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	f.setPassphrase(ofPassphrase)
	// "passphrase" alone, as a POST, is a stored-backup name and not a dump name.
	rec := f.do(http.MethodPost, passphraseURL, map[string]any{"current_password": ofPassword})
	if rec.Code == http.StatusOK || rec.Code == http.StatusNoContent {
		t.Errorf("POST %s = %d, want it refused as an unknown backup", passphraseURL, rec.Code)
	}
	if got := f.stored().Passphrase; got != ofPassphrase {
		t.Errorf("the passphrase changed to %q", got)
	}
}

// A passphrase alone is not off-site storage: /healthz stays as it is with none set up.
func TestHealthzIgnoresAPassphraseWithNoDestination(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	writeDailyDump(t, f.backupDir, time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC), backup.KindScheduled)
	f.setPassphrase(ofPassphrase)
	code, got := healthBody(t, f.router)
	if code != http.StatusOK || got["status"] != "ok" {
		t.Fatalf("GET /healthz = %d %v", code, got)
	}
	for _, key := range []string{"offsite", "last_offsite_at", "last_daily_dump_at"} {
		if _, ok := got[key]; ok {
			t.Errorf("%s present with only a passphrase: %v", key, got)
		}
	}
}
