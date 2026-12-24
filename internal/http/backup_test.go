package http

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kerti/uruni/internal/auth"
	"github.com/kerti/uruni/internal/backup"
	"github.com/kerti/uruni/internal/ledger"
	"github.com/kerti/uruni/internal/store"
)

// postBackup is POST /api/backup with the fixture's password, the way the SPA asks
// for the full export.
func postBackup(t *testing.T, r http.Handler) *httptest.ResponseRecorder {
	t.Helper()
	return postBackupWith(t, r, fixturePassword)
}

// postBackupWith is postBackup with a chosen password in the body.
func postBackupWith(t *testing.T, r http.Handler, password string) *httptest.ResponseRecorder {
	t.Helper()
	return postPasswordBody(t, r, "/api/backup", password)
}

// postPasswordBody posts {"current_password": password} to path: the body the two
// downloads and the undo route share.
func postPasswordBody(t *testing.T, r http.Handler, path, password string) *httptest.ResponseRecorder {
	t.Helper()
	b, err := json.Marshal(currentPasswordRequest{CurrentPassword: password})
	if err != nil {
		t.Fatalf("marshaling the password body: %v", err)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, bytes.NewReader(b)))
	return rec
}

// TestDownloadBackupRequiresASession is the auth-gate half of the DoD.
// session_gate_test.go's sweep covers "401 with no cookie" for every gated
// route; this is the same fact against a router built here, so the success
// path below needs no second router.
func TestDownloadBackupRequiresASession(t *testing.T) {
	t.Parallel()
	sqlDB := testStoreDB(t)
	r := New(Deps{Assets: testAssets(), Build: testBuild, Ledger: ledger.New(sqlDB), Queries: store.New(sqlDB), DB: sqlDB, Logger: testLogger(), Auth: auth.New(sqlDB), BaseURL: "", UploadsDir: t.TempDir(), BackupDir: t.TempDir()})

	rec := postBackup(t, r)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("POST /api/backup (no session) = %d, want %d (body: %s)", rec.Code, http.StatusUnauthorized, rec.Body.String())
	}
}

// TestDownloadBackupReturnsAZipWithJSONAndReceipt: a session-gated GET answers
// a zip carrying uruni.json (decodable, format_version set) and, once a
// receipt is uploaded through the ordinary route, a receipts/ entry for it.
func TestDownloadBackupReturnsAZipWithJSONAndReceipt(t *testing.T) {
	t.Parallel()
	r := testRouter(t)
	setup := setUpFund(t, r)
	txnID := setUpTransactionForReceipt(t, r, setup)

	fixture := encodeTestJPEG(t, solidBlockImage(64, 64, 16, 16, fixtureBG, fixtureBlock))
	uploadRec := postReceiptFile(t, r, "/api/transactions/"+strconv.FormatInt(txnID, 10)+"/receipts", fixture)
	if uploadRec.Code != http.StatusCreated {
		t.Fatalf("POST .../receipts = %d, want %d (body: %s)", uploadRec.Code, http.StatusCreated, uploadRec.Body.String())
	}

	rec := postBackup(t, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/backup = %d, want %d (body: %s)", rec.Code, http.StatusOK, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/zip" {
		t.Errorf("Content-Type = %q, want %q", ct, "application/zip")
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, `filename="uruni-`) || !strings.HasSuffix(cd, `.zip"`) {
		t.Errorf("Content-Disposition = %q, want a dated uruni-YYYY-MM-DD.zip attachment", cd)
	}

	zipBytes := rec.Body.Bytes()
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatalf("zip.NewReader() = %v, want no error", err)
	}

	jsonFile, err := zr.Open("uruni.json")
	if err != nil {
		t.Fatalf("zip has no uruni.json: %v", err)
	}
	var doc backup.Document
	if err := json.NewDecoder(jsonFile).Decode(&doc); err != nil {
		t.Fatalf("decoding uruni.json: %v", err)
	}
	_ = jsonFile.Close()

	if doc.FormatVersion != backup.FormatVersion {
		t.Errorf("format_version = %d, want %d", doc.FormatVersion, backup.FormatVersion)
	}
	if len(doc.Transactions) == 0 {
		t.Error("uruni.json has no transactions, want at least the ones setup and the fixture posted")
	}
	if len(doc.Receipts) != 1 {
		t.Fatalf("len(uruni.json receipts) = %d, want 1", len(doc.Receipts))
	}

	wantEntry := "receipts/" + doc.Receipts[0].Path
	found := false
	for _, f := range zr.File {
		if f.Name == wantEntry {
			found = true
		}
	}
	if !found {
		t.Errorf("zip has no %s entry for the uploaded receipt", wantEntry)
	}
}

// authedRouterWithBackupDir is authedRouterFor's recipe (router_test.go) built
// here so the file keeps the backupDir passed to New: tests seed dump files
// into it directly, as these routes only read URUNI_BACKUP_DIR and nothing
// writes it through the HTTP surface.
func authedRouterWithBackupDir(t *testing.T) (http.Handler, string) {
	t.Helper()
	r, _, backupDir := authedRouterWithDirs(t)
	return r, backupDir
}

// authedRouterWithDirs is authedRouterWithBackupDir handing back the uploads
// directory too, for a test that reaches a receipt's file.
func authedRouterWithDirs(t *testing.T) (h http.Handler, uploadsDir, backupDir string) {
	t.Helper()
	sqlDB := testStoreDB(t)
	uploadsDir, backupDir = t.TempDir(), t.TempDir()
	r := New(Deps{Assets: testAssets(), Build: testBuild, Ledger: ledger.New(sqlDB), Queries: store.New(sqlDB), DB: sqlDB, Logger: testLogger(), Auth: auth.New(sqlDB), BaseURL: "", UploadsDir: uploadsDir, BackupDir: backupDir})

	reg := postRegister(t, r, "treasurer@example.org", "correct-horse-battery")
	if reg.Code != http.StatusCreated {
		t.Fatalf("fixture POST /api/register = %d, want %d (body: %s)", reg.Code, http.StatusCreated, reg.Body.String())
	}
	token := sessionCookie(reg)
	if token == "" {
		t.Fatal("fixture register set no session cookie")
	}
	return withSessionCookie{Handler: r, token: token}, uploadsDir, backupDir
}

func getBackups(t *testing.T, r http.Handler) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/backups", nil))
	return rec
}

func postStoredBackup(t *testing.T, r http.Handler, name string) *httptest.ResponseRecorder {
	t.Helper()
	return postPasswordBody(t, r, "/api/backups/"+name, fixturePassword)
}

func writeTestDumpFile(t *testing.T, dir, name string, data []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
		t.Fatalf("writing fixture dump %s: %v", name, err)
	}
}

// TestListBackupsIsEmptyWithNoDumpsYet: a fresh instance answers an empty
// array, never null or an error.
func TestListBackupsIsEmptyWithNoDumpsYet(t *testing.T) {
	t.Parallel()
	r, _ := authedRouterWithBackupDir(t)

	rec := getBackups(t, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/backups = %d, want %d (body: %s)", rec.Code, http.StatusOK, rec.Body.String())
	}
	// The wrapper (ADR-057 section 6): an empty array, never null; off-site is not set up; and
	// no last_backup_at at all, not even a null.
	if body := strings.TrimSpace(rec.Body.String()); body != `{"items":[],"offsite_state":"not_set"}` {
		t.Errorf("GET /api/backups body = %q, want the empty wrapper", body)
	}
}

// TestListBackupsReturnsEveryDumpNewestFirstWithFormatFlag lists current- and
// older-format dumps and checks every field the Cadangan card reads: taken_at,
// kind, format_version, is_current_format, can_restore and size, newest first.
func TestListBackupsReturnsEveryDumpNewestFirstWithFormatFlag(t *testing.T) {
	t.Parallel()
	r, backupDir := authedRouterWithBackupDir(t)

	oldName := backup.BuildDumpName(time.Date(2026, 9, 28, 1, 0, 0, 0, time.UTC), backup.KindScheduled, backup.FormatVersion-1, "aaaaaaaaaaaaaaaa")
	newName := backup.BuildDumpName(time.Date(2026, 9, 30, 1, 0, 0, 0, time.UTC), backup.KindPreRestore, backup.FormatVersion, "bbbbbbbbbbbbbbbb")
	writeTestDumpFile(t, backupDir, oldName, []byte("older format stub"))
	writeTestDumpFile(t, backupDir, newName, []byte("current format stub, a bit longer"))
	// A format no step reads (older than the oldest the importer upgrades): listed
	// and downloadable, never offered for restore.
	unreadable := backup.BuildDumpName(time.Date(2026, 9, 27, 1, 0, 0, 0, time.UTC), backup.KindScheduled, 0, "cccccccccccccccc")
	writeTestDumpFile(t, backupDir, unreadable, []byte("a format nobody reads"))

	rec := getBackups(t, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/backups = %d, want %d (body: %s)", rec.Code, http.StatusOK, rec.Body.String())
	}

	var list backupListResponse
	if err := json.NewDecoder(rec.Body).Decode(&list); err != nil {
		t.Fatalf("decoding response: %v", err)
	}
	items := list.Items
	if len(items) != 3 {
		t.Fatalf("len(items) = %d, want 3", len(items))
	}

	newest := items[0]
	if newest.Name != newName {
		t.Errorf("items[0].Name = %q, want the newest dump %q", newest.Name, newName)
	}
	if newest.Kind != string(backup.KindPreRestore) {
		t.Errorf("items[0].Kind = %q, want %q", newest.Kind, backup.KindPreRestore)
	}
	if newest.TakenAt != "2026-09-30T01:00:00Z" {
		t.Errorf("items[0].TakenAt = %q, want 2026-09-30T01:00:00Z", newest.TakenAt)
	}
	// The newest scheduled or manual dump, never the (newer) pre-restore one.
	if list.LastBackupAt != "2026-09-28T01:00:00Z" {
		t.Errorf("last_backup_at = %q, want the scheduled dump's taken_at, not the pre-restore one's", list.LastBackupAt)
	}
	if !newest.IsCurrentFormat || !newest.CanRestore {
		t.Errorf("items[0] IsCurrentFormat, CanRestore = %v, %v, want true, true", newest.IsCurrentFormat, newest.CanRestore)
	}
	if newest.SizeBytes != int64(len("current format stub, a bit longer")) {
		t.Errorf("items[0].SizeBytes = %d, want the file's real size", newest.SizeBytes)
	}

	previous := items[1]
	if previous.Name != oldName {
		t.Errorf("items[1].Name = %q, want the older dump %q", previous.Name, oldName)
	}
	if previous.IsCurrentFormat {
		t.Error("items[1].IsCurrentFormat = true, want false - it was written by an older FormatVersion")
	}
	if !previous.CanRestore {
		t.Error("items[1].CanRestore = false, want true - the importer upgrades the previous format (ADR-040)")
	}
	if previous.Kind != string(backup.KindScheduled) {
		t.Errorf("items[1].Kind = %q, want %q", previous.Kind, backup.KindScheduled)
	}

	if last := items[2]; last.Name != unreadable || last.IsCurrentFormat || last.CanRestore {
		t.Errorf("items[2] = %+v, want the format-0 dump, not current and not restorable", last)
	}
}

// TestDownloadStoredBackupServesExactBytesUnderItsOwnName: a listed dump
// downloads byte for byte, with a Content-Disposition naming it exactly.
func TestDownloadStoredBackupServesExactBytesUnderItsOwnName(t *testing.T) {
	t.Parallel()
	r, backupDir := authedRouterWithBackupDir(t)
	name := backup.BuildDumpName(time.Date(2026, 9, 30, 1, 0, 0, 0, time.UTC), backup.KindScheduled, backup.FormatVersion, "cccccccccccccccc")
	want := []byte("a fixture zip's stub bytes")
	writeTestDumpFile(t, backupDir, name, want)

	rec := postStoredBackup(t, r, name)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/backups/%s = %d, want %d (body: %s)", name, rec.Code, http.StatusOK, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/zip" {
		t.Errorf("Content-Type = %q, want application/zip", ct)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, `filename="`+name+`"`) {
		t.Errorf("Content-Disposition = %q, want it to name %q", cd, name)
	}
	if !bytes.Equal(rec.Body.Bytes(), want) {
		t.Errorf("body = %q, want %q", rec.Body.Bytes(), want)
	}
}

// TestDownloadStoredBackupRejectsUnknownName: a valid name that does not exist
// (never written, or pruned by retention) is a 404, not a 500 from a failed
// read.
func TestDownloadStoredBackupRejectsUnknownName(t *testing.T) {
	t.Parallel()
	r, _ := authedRouterWithBackupDir(t)
	name := backup.BuildDumpName(time.Date(2026, 9, 30, 1, 0, 0, 0, time.UTC), backup.KindScheduled, backup.FormatVersion, "dddddddddddddddd")

	rec := postStoredBackup(t, r, name)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("POST /api/backups/%s = %d, want %d (body: %s)", name, rec.Code, http.StatusNotFound, rec.Body.String())
	}
}

// TestDownloadStoredBackupRefusesPathTraversal is the download route's
// security property: nothing that is not exactly a dump name reaches
// os.ReadFile, whatever chi lets through as {name}.
func TestDownloadStoredBackupRefusesPathTraversal(t *testing.T) {
	t.Parallel()
	r, backupDir := authedRouterWithBackupDir(t)

	// A real secret beside the backups this instance wrote: proof a traversal
	// cannot reach it.
	secretPath := filepath.Join(filepath.Dir(backupDir), "secret.txt")
	if err := os.WriteFile(secretPath, []byte("should never be servable"), 0o600); err != nil {
		t.Fatalf("writing sibling secret file: %v", err)
	}

	cases := []string{
		"..%2Fsecret.txt",
		"....%2F%2F....%2F%2Fsecret.txt",
		"uruni-20260930-140501-daily-fv1-3f9a2c8e10b4.zip%00.txt",
		"not-a-dump-at-all.zip",
	}
	for _, name := range cases {
		rec := postStoredBackup(t, r, name)
		if rec.Code == http.StatusOK {
			t.Errorf("POST /api/backups/%s = 200, want it refused (body: %s)", name, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "should never be servable") {
			t.Errorf("POST /api/backups/%s leaked the sibling file's contents", name)
		}
	}
}

// The fresh download is built in a temp file in backupDir and served from it
// (#533): the response carries its length, and the temp file is gone after.
func TestDownloadBackupSendsItsLengthAndLeavesNoTempFile(t *testing.T) {
	t.Parallel()
	r, _, backupDir := authedRouterWithDirs(t)
	setup := setUpFund(t, r)
	txnID := setUpTransactionForReceipt(t, r, setup)
	fixture := encodeTestJPEG(t, solidBlockImage(64, 64, 16, 16, fixtureBG, fixtureBlock))
	if rec := postReceiptFile(t, r, "/api/transactions/"+strconv.FormatInt(txnID, 10)+"/receipts", fixture); rec.Code != http.StatusCreated {
		t.Fatalf("POST .../receipts = %d, want %d (body: %s)", rec.Code, http.StatusCreated, rec.Body.String())
	}

	rec := postBackup(t, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/backup = %d, want %d (body: %s)", rec.Code, http.StatusOK, rec.Body.String())
	}
	if got, want := rec.Header().Get("Content-Length"), strconv.Itoa(rec.Body.Len()); got != want {
		t.Errorf("Content-Length = %q, want %q (the body's length)", got, want)
	}
	assertNoFilesIn(t, backupDir)
}

// A receipt that cannot be read (here a directory where the file should be)
// fails the export after the zip is begun. Because it is built before the
// response, that is still an honest 500, not a 200 with a cut-off zip, and
// the half-built temp file is removed.
func TestDownloadBackupThatFailsWhileBuildingIsA500AndLeavesNothing(t *testing.T) {
	t.Parallel()
	r, uploadsDir, backupDir := authedRouterWithDirs(t)
	setup := setUpFund(t, r)
	txnID := setUpTransactionForReceipt(t, r, setup)
	fixture := encodeTestJPEG(t, solidBlockImage(64, 64, 16, 16, fixtureBG, fixtureBlock))
	if rec := postReceiptFile(t, r, "/api/transactions/"+strconv.FormatInt(txnID, 10)+"/receipts", fixture); rec.Code != http.StatusCreated {
		t.Fatalf("POST .../receipts = %d, want %d (body: %s)", rec.Code, http.StatusCreated, rec.Body.String())
	}
	entries, err := os.ReadDir(uploadsDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("uploads dir = %v, %v, want the one receipt", entries, err)
	}
	receipt := filepath.Join(uploadsDir, entries[0].Name())
	if err := os.Remove(receipt); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(receipt, 0o750); err != nil {
		t.Fatal(err)
	}

	rec := postBackup(t, r)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("POST /api/backup = %d, want %d (body: %s)", rec.Code, http.StatusInternalServerError, rec.Body.String())
	}
	assertNoFilesIn(t, backupDir)
}

func assertNoFilesIn(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		t.Errorf("%s holds %s, want nothing left behind", dir, e.Name())
	}
}
