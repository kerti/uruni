package http

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kerti/uruni/internal/backup"
	"github.com/kerti/uruni/internal/offsite"
)

// ADR-053, "Restore from the bucket, inside the app": the bucket's list, the bucket
// restore, and an encrypted file uploaded by hand. A fake offsite.Store stands in
// for the bucket; nothing here touches a network.

const (
	// The passphrase the settings file holds in these tests is ofPassphrase.
	olderPassphrase = "the passphrase of last year"
	typedWrong      = "a typed passphrase that is wrong"
)

// sizedBucket is a bucket whose listed size, announced length and body each can be
// made to disagree with the object, which is what the cap tests need.
type sizedBucket struct {
	mu      sync.Mutex
	objects map[string][]byte
	// listedSize and getSize override what List and Get report for a key.
	listedSize map[string]int64
	getSize    map[string]int64
	// body overrides the bytes Get streams for a key.
	body    map[string]func() io.ReadCloser
	listErr error
	lists   int
	gets    int
	getKeys []string
	// prefixes is every prefix List was asked for.
	prefixes []string
	// listDelay holds each List.
	listDelay time.Duration
}

func newSizedBucket() *sizedBucket {
	return &sizedBucket{
		objects: map[string][]byte{}, listedSize: map[string]int64{}, getSize: map[string]int64{},
		body: map[string]func() io.ReadCloser{},
	}
}

func (b *sizedBucket) Put(context.Context, string, io.ReaderAt, int64, string) error {
	return errors.New("sizedBucket: restore never uploads")
}

func (b *sizedBucket) List(_ context.Context, opts offsite.ListOptions) ([]offsite.ObjectInfo, error) {
	if b.listDelay > 0 {
		time.Sleep(b.listDelay)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lists++
	b.prefixes = append(b.prefixes, opts.Prefix)
	if b.listErr != nil {
		return nil, b.listErr
	}
	var out []offsite.ObjectInfo
	for k, v := range b.objects {
		if !strings.HasPrefix(k, opts.Prefix) {
			continue
		}
		size := int64(len(v))
		if s, ok := b.listedSize[k]; ok {
			size = s
		}
		out = append(out, offsite.ObjectInfo{Key: k, Size: size})
	}
	return out, nil
}

func (b *sizedBucket) Get(_ context.Context, key string) (*offsite.Object, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.gets++
	b.getKeys = append(b.getKeys, key)
	data, ok := b.objects[key]
	if !ok {
		return nil, &offsite.Error{Op: "GetObject", Category: offsite.CategoryNotFound, Status: 404}
	}
	size := int64(len(data))
	if s, ok := b.getSize[key]; ok {
		size = s
	}
	if mk := b.body[key]; mk != nil {
		return &offsite.Object{Body: mk(), Size: size}, nil
	}
	return &offsite.Object{Body: io.NopCloser(bytes.NewReader(data)), Size: size}, nil
}

func (b *sizedBucket) getCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.gets
}

// countingBody counts the bytes taken from it, so a test can see a read stop early.
type countingBody struct {
	r io.Reader
	n *int64
}

func (c countingBody) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	*c.n += int64(n)
	return n, err
}
func (c countingBody) Close() error { return nil }

// restoreFixture is an off-site fixture with a fund, a sized bucket and a way to
// mint objects.
type restoreFixture struct {
	*offsiteFixture
	h      http.Handler // the router, with the treasurer's cookie
	sized  *sizedBucket
	zip    []byte // a real backup of the fund
	nextAt time.Time
}

func newRestoreFixture(t *testing.T, demo bool) *restoreFixture {
	t.Helper()
	return newRestoreFixtureOn(t, newOffsiteFixture(t, demo))
}

func newRestoreFixtureOn(t *testing.T, of *offsiteFixture) *restoreFixture {
	t.Helper()
	f := &restoreFixture{
		offsiteFixture: of, sized: newSizedBucket(),
		h:      withSessionCookie{Handler: of.router, token: of.cookie},
		nextAt: time.Date(2026, 12, 1, 0, 30, 0, 0, time.UTC),
	}
	of.store = f.sized
	setUpFund(t, f.h)
	f.zip = downloadRealBackupZipAs(t, f.h, ofPassword)
	// The live fund now differs from the backup, so a restore that happened is
	// visible in the data and one that did not is too.
	if rec := patchFund(t, f.h, `{"name":"`+changedFundName+`"}`); rec.Code != http.StatusOK {
		t.Fatalf("PATCH /api/fund = %d %s", rec.Code, rec.Body.String())
	}
	return f
}

// The fund's name in the backup every fixture takes (setUpFund's), and the one it
// is renamed to afterwards, so the live fund is not the backup's.
const (
	backupFundName  = "Test Fund"
	changedFundName = "Dana yang sudah berubah"
)

// liveFundName reads the live fund's name with the fixture's own session, or, after
// a restore cleared every session, with a fresh login.
func (f *restoreFixture) liveFundName(h http.Handler) string {
	f.t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/fund", nil))
	if rec.Code != http.StatusOK {
		f.t.Fatalf("GET /api/fund = %d %s", rec.Code, rec.Body.String())
	}
	return decodeInto[fundResponse](f.t, rec).Name
}

// configure writes a settings file holding the usual keys and passphrase at key generation n.
func (f *restoreFixture) configure(n int) {
	f.t.Helper()
	err := offsite.SaveSettings(f.dir, offsite.Settings{
		Endpoint: "https://s3.example.com", Bucket: "uruni-backups", Region: "auto",
		AccessKey: ofAccessKey, SecretKey: ofSecretKey, Passphrase: ofPassphrase, KeyGeneration: n,
	})
	if err != nil {
		f.t.Fatalf("writing the settings: %v", err)
	}
}

func (f *restoreFixture) settingsBytes() []byte {
	f.t.Helper()
	b, err := os.ReadFile(filepath.Join(f.dir, offsite.SettingsFileName))
	if err != nil {
		f.t.Fatalf("reading the settings file: %v", err)
	}
	return b
}

func encryptBytes(t *testing.T, plain []byte, passphrase string) []byte {
	t.Helper()
	var out bytes.Buffer
	if err := offsite.Encrypt(context.Background(), &out, bytes.NewReader(plain), passphrase); err != nil {
		t.Fatalf("encrypting the fixture: %v", err)
	}
	return out.Bytes()
}

// put stores data in the bucket under a fresh dump's object name at generation n
// and returns the object's key (the fake bucket's own handle; inspectOffsite turns it into
// the dump's plain name, which is what a restore from the bucket is asked for).
func (f *restoreFixture) put(n int, data []byte) string {
	f.t.Helper()
	f.nextAt = f.nextAt.Add(24 * time.Hour)
	dump := backup.BuildDumpName(f.nextAt, backup.KindScheduled, backup.FormatVersion, "0123456789abcdef")
	key, ok := backup.BuildRemoteName(dump, n)
	if !ok {
		f.t.Fatalf("BuildRemoteName(%q, %d) refused", dump, n)
	}
	f.sized.objects[key] = data
	return key
}

// inspectOffsite asks for a restore from the bucket. target is a plain dump name, as the
// route takes it; an object key put returned is first reduced to the plain name it holds,
// and anything else is sent as it is.
func (f *restoreFixture) inspectOffsite(target string, body any) *httptest.ResponseRecorder {
	f.t.Helper()
	if dump, _, ok := backup.ParseRemoteName(target); ok {
		target = dump.Name
	}
	return f.inspectOffsiteRaw(target, body)
}

// inspectOffsiteRaw sends target exactly as given.
func (f *restoreFixture) inspectOffsiteRaw(target string, body any) *httptest.ResponseRecorder {
	f.t.Helper()
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			f.t.Fatal(err)
		}
		rd = bytes.NewReader(raw)
	}
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/restore/inspect-offsite/"+target, rd))
	return rec
}

func (f *restoreFixture) confirm(token string) *httptest.ResponseRecorder {
	f.t.Helper()
	return postRestoreConfirm(f.t, f.h, token, ofPassword)
}

// formPart is one part of the upload form, in the order the form sends them.
type formPart struct {
	name string
	data []byte
}

func (f *restoreFixture) uploadForm(parts ...formPart) *httptest.ResponseRecorder {
	f.t.Helper()
	return postForm(f.t, f.h, parts...)
}

func postForm(t *testing.T, h http.Handler, parts ...formPart) *httptest.ResponseRecorder {
	t.Helper()
	body, contentType := formBody(t, parts...)
	req := httptest.NewRequest(http.MethodPost, "/api/restore/inspect", bytes.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// formBody encodes parts in order, as a browser's FormData would.
func formBody(t *testing.T, parts ...formPart) (body []byte, contentType string) {
	t.Helper()
	buf := &bytes.Buffer{}
	mw := multipart.NewWriter(buf)
	for _, p := range parts {
		var w io.Writer
		var err error
		if p.name == "file" {
			w, err = mw.CreateFormFile("file", "backup.zip.age")
		} else {
			w, err = mw.CreateFormField(p.name)
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(p.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes(), mw.FormDataContentType()
}

// nothingRestored is the proof a refused restore did nothing: no staging file is
// left, no safety-net dump was written, and the session is still valid (a restore
// clears every session).
func (f *restoreFixture) nothingRestored() {
	f.t.Helper()
	if left := restoreStagingFilesIn(f.t, f.backupDir); len(left) != 0 {
		f.t.Errorf("staging files left behind: %v", left)
	}
	dumps, err := backup.ListDumps(f.backupDir)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, d := range dumps {
		if d.Kind == backup.KindPreRestore {
			f.t.Errorf("a safety-net dump %s was written, so a restore began", d.Name)
		}
	}
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/fund", nil))
	if rec.Code != http.StatusOK {
		f.t.Errorf("GET /api/fund = %d, want 200: a restore must have cleared the session", rec.Code)
		return
	}
	if name := decodeInto[fundResponse](f.t, rec).Name; name != changedFundName {
		f.t.Errorf("the live fund is %q, want it untouched as %q", name, changedFundName)
	}
}

func (f *restoreFixture) wantRestoredThrough(rec *httptest.ResponseRecorder) {
	f.t.Helper()
	if rec.Code != http.StatusOK {
		f.t.Fatalf("inspect = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	token := decodeInspectToken(f.t, rec)
	if confirm := f.confirm(token); confirm.Code != http.StatusOK {
		f.t.Fatalf("confirm = %d, want 200 (body: %s)", confirm.Code, confirm.Body.String())
	}
	if left := restoreStagingFilesIn(f.t, f.backupDir); len(left) != 0 {
		f.t.Errorf("staging files left after the confirm: %v", left)
	}
	// The data is the backup's: every session is gone, so sign in again to look.
	login := postLogin(f.t, f.router, ofLogin, ofPassword)
	if login.Code != http.StatusOK {
		f.t.Fatalf("login after the restore = %d %s", login.Code, login.Body.String())
	}
	fresh := withSessionCookie{Handler: f.router, token: sessionCookie(login)}
	if name := f.liveFundName(fresh); name != backupFundName {
		f.t.Errorf("the live fund after the restore is %q, want the backup's %q", name, backupFundName)
	}
	dumps, err := backup.ListDumps(f.backupDir)
	if err != nil {
		f.t.Fatal(err)
	}
	safetyNet := false
	for _, d := range dumps {
		safetyNet = safetyNet || d.Kind == backup.KindPreRestore
	}
	if !safetyNet {
		f.t.Error("no safety-net dump was written before the restore")
	}
}

// --- the list ---------------------------------------------------------------

func TestOffsiteBackupsListNeedsASession(t *testing.T) {
	t.Parallel()
	f := newRestoreFixture(t, false)
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/api/offsite/backups"},
		{http.MethodPost, "/api/restore/inspect-offsite/uruni-20261002-003000-daily-fv2-0123456789ab.zip"},
	} {
		rec := httptest.NewRecorder()
		f.router.ServeHTTP(rec, httptest.NewRequest(c.method, c.path, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s signed out = %d, want 401", c.method, c.path, rec.Code)
		}
	}
}

func TestOffsiteBackupsListIsEmptyWhenNothingIsSetUp(t *testing.T) {
	t.Parallel()
	f := newRestoreFixture(t, false)
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/offsite/backups", nil))
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"items":[]}` {
		t.Fatalf("GET = %d %s, want 200 with an empty array", rec.Code, rec.Body.String())
	}
	if f.sized.lists != 0 || len(f.built) != 0 {
		t.Error("an unconfigured list reached for the bucket")
	}
}

// An unusable settings file lists nothing and reaches for no bucket; that the setup
// needs attention is GET /api/backups's offsite_state now (ADR-057 section 6).
func TestOffsiteBackupsListIsEmptyForAnUnusableFile(t *testing.T) {
	t.Parallel()
	f := newRestoreFixture(t, false)
	if err := os.MkdirAll(f.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.dir, offsite.SettingsFileName), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/offsite/backups", nil))
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"items":[]}` {
		t.Fatalf("GET = %d %s, want 200 with an empty array", rec.Code, rec.Body.String())
	}
	if f.sized.lists != 0 || len(f.built) != 0 {
		t.Error("an unusable file's list reached for the bucket")
	}
}

// Mixed generations and foreign names: one row per dump, from the highest N present
// (not the current one), newest by the name's instant, and what does not parse is
// not there.
func TestOffsiteBackupsListKeepsTheHighestGenerationAndIgnoresForeignNames(t *testing.T) {
	t.Parallel()
	f := newRestoreFixture(t, false)
	f.configure(2) // the current generation is 2: the list keeps the highest N per dump, and flags which one is current
	const (
		oldest = "uruni-20261001-003000-daily-fv2-aaaaaaaaaaaa"
		mid    = "uruni-20261002-003000-utc8-daily-fv2-bbbbbbbbbbbb"
		newest = "uruni-20261003-003000-daily-fv1-cccccccccccc"
		future = "uruni-20261004-003000-daily-fv99-dddddddddddd"
		utc    = "uruni-20261005-010203-utc-scheduled-fv3-eeeeeeeeeeee" // a name written since ADR-057
	)
	for key, size := range map[string]int{
		oldest + ".k1.zip.age": 10, oldest + ".k3.zip.age": 30, oldest + ".k2.zip.age": 20,
		mid + ".k2.zip.age":         22,
		newest + ".k1.zip.age":      11,
		future + ".k1.zip.age":      12,
		utc + ".k2.zip.age":         13,
		"uruni-connection-test.age": 5, "notes.txt": 5, oldest + ".zip": 5, oldest + ".k0.zip.age": 5,
		"folder/" + mid + ".k9.zip.age": 5,
	} {
		f.sized.objects[key] = make([]byte, size)
	}

	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/offsite/backups", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET = %d %s", rec.Code, rec.Body.String())
	}
	// Only this app's names are listed: another app's files cost no pages (#976).
	if len(f.sized.prefixes) != 1 || f.sized.prefixes[0] != backup.RemoteNamePrefix {
		t.Errorf("listed with prefixes %q, want one listing of %q", f.sized.prefixes, backup.RemoteNamePrefix)
	}
	got := decodeInto[offsiteBackupsResponse](t, rec)
	if strings.Contains(rec.Body.String(), `"status"`) {
		t.Errorf("body carries a status: %s, want items only (ADR-057)", rec.Body.String())
	}
	// name is the plain dump name, taken_at the name's instant in UTC, and current_passphrase
	// says whether the row's generation is the current one (2): only the k2 rows.
	want := []offsiteBackupItem{
		{Name: utc + ".zip", Kind: "scheduled", TakenAt: "2026-10-05T01:02:03Z", SizeBytes: 13, CurrentPassphrase: true, IsCurrentFormat: backup.FormatVersion == 3, CanRestore: backup.CanUpgradeFormat(3)},
		{Name: future + ".zip", Kind: "scheduled", TakenAt: "2026-10-03T17:30:00Z", SizeBytes: 12, CurrentPassphrase: false, IsCurrentFormat: false, CanRestore: false},
		{Name: newest + ".zip", Kind: "scheduled", TakenAt: "2026-10-02T17:30:00Z", SizeBytes: 11, CurrentPassphrase: false, IsCurrentFormat: false, CanRestore: backup.CanUpgradeFormat(1)},
		{Name: mid + ".zip", Kind: "scheduled", TakenAt: "2026-10-01T16:30:00Z", SizeBytes: 22, CurrentPassphrase: true, IsCurrentFormat: backup.FormatVersion == 2, CanRestore: backup.CanUpgradeFormat(2)},
		{Name: oldest + ".zip", Kind: "scheduled", TakenAt: "2026-09-30T17:30:00Z", SizeBytes: 30, CurrentPassphrase: false, IsCurrentFormat: backup.FormatVersion == 2, CanRestore: backup.CanUpgradeFormat(2)},
	}
	if len(got.Items) != len(want) {
		t.Fatalf("items = %+v, want %d rows", got.Items, len(want))
	}
	for i := range want {
		if got.Items[i] != want[i] {
			t.Errorf("row %d = %+v, want %+v", i, got.Items[i], want[i])
		}
	}
	// The secrets are not in the answer.
	assertNoSecret(t, "GET /api/offsite/backups", rec)
}

func TestOffsiteBackupsListFailureIsACategoryNeverTheProvidersMessage(t *testing.T) {
	t.Parallel()
	f := newRestoreFixture(t, false)
	f.configure(1)
	f.sized.listErr = &offsite.Error{Op: "ListObjectsV2", Category: offsite.CategoryAccessDenied, Status: 403, Code: "AccessDenied"}
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/offsite/backups", nil))
	wantRestoreError(t, rec, http.StatusBadGateway, "offsite_bucket_unreachable", "access_denied")
}

// wantRestoreError checks the status, the code and the category of an error answer.
func wantRestoreError(t *testing.T, rec *httptest.ResponseRecorder, status int, code, category string) {
	t.Helper()
	got := decodeErrorEnvelope(t, rec)
	if rec.Code != status || got.Code != code || got.Category != category {
		t.Errorf("answer = %d %q (category %q), want %d %q (category %q)", rec.Code, got.Code, got.Category, status, code, category)
	}
}

func decodeErrorEnvelope(t *testing.T, rec *httptest.ResponseRecorder) errorBody {
	t.Helper()
	var env errorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decoding the envelope: %v (%s)", err, rec.Body.String())
	}
	return env.Error
}

// --- restore from the bucket ------------------------------------------------

// The whole path: stored passphrase, decrypt into staging, preview, the treasurer's
// password, safety net, one transaction. The settings file is not touched.
func TestRestoreFromTheBucketHappyPathLeavesTheSettingsFileAlone(t *testing.T) {
	t.Parallel()
	f := newRestoreFixture(t, false)
	f.configure(1)
	key := f.put(1, encryptBytes(t, f.zip, ofPassphrase))
	before := f.settingsBytes()
	statBefore, err := os.Stat(filepath.Join(f.dir, offsite.SettingsFileName))
	if err != nil {
		t.Fatal(err)
	}

	rec := f.inspectOffsite(key, nil)
	f.wantRestoredThrough(rec)

	if after := f.settingsBytes(); !bytes.Equal(before, after) {
		t.Errorf("settings.json changed by a restore:\nbefore %s\nafter  %s", before, after)
	}
	statAfter, err := os.Stat(filepath.Join(f.dir, offsite.SettingsFileName))
	if err != nil {
		t.Fatal(err)
	}
	if !statAfter.ModTime().Equal(statBefore.ModTime()) {
		t.Error("settings.json was rewritten by a restore (modification time moved)")
	}
	// Only that dump's own generations were listed for its size.
	wantPrefix := strings.TrimSuffix(strings.SplitN(key, ".k", 2)[0], ".zip") + ".k"
	if len(f.sized.prefixes) != 1 || f.sized.prefixes[0] != wantPrefix {
		t.Errorf("listing prefixes = %q, want one listing of %q", f.sized.prefixes, wantPrefix)
	}
	if strings.Contains(f.logs.String(), ofPassphrase) {
		t.Error("the stored passphrase reached a log line")
	}
}

func TestRestoreFromTheBucketRefusesWhatItCannotUse(t *testing.T) {
	t.Parallel()
	f := newRestoreFixture(t, false)
	const known = "uruni-20261002-003000-daily-fv2-0123456789ab.zip"

	// Nothing set up: there is no bucket to ask.
	assertAPIError(t, f.inspectOffsite(known, nil), http.StatusConflict, "offsite_not_configured")
	f.configure(1)

	// A name that is not a dump's plain name (an object key included) is never put into a listing or a GET.
	for _, bad := range []string{"uruni-connection-test.age", "notes.txt", "uruni-20261002-003000-daily-fv2-0123456789ab.k1.zip.age", "x" + known + "x"} {
		assertAPIError(t, f.inspectOffsiteRaw(bad, nil), http.StatusBadRequest, "invalid_argument")
	}
	// Valid and not there (pruned since the list was fetched).
	assertAPIError(t, f.inspectOffsite(known, nil), http.StatusNotFound, "not_found")
	// A body that is not the one shape.
	assertAPIError(t, f.inspectOffsite(known, map[string]any{"pass": "x"}), http.StatusBadRequest, "invalid_json")

	if f.sized.getCount() != 0 {
		t.Errorf("a refused request fetched an object %d times", f.sized.getCount())
	}
}

func TestRestoreFromTheBucketReportsAnUnreachableBucketAsACategory(t *testing.T) {
	t.Parallel()
	f := newRestoreFixture(t, false)
	f.configure(1)
	key := f.put(1, encryptBytes(t, f.zip, ofPassphrase))

	f.sized.listErr = &offsite.Error{Op: "ListObjectsV2", Category: offsite.CategoryCannotConnect}
	rec := f.inspectOffsite(key, nil)
	wantRestoreError(t, rec, http.StatusBadGateway, "offsite_bucket_unreachable", "cannot_connect")
	f.nothingRestored()
}

// The size comes from the listing and is checked before the GET: an object listed
// over the ciphertext cap is never fetched.
func TestRestoreFromTheBucketRefusesAnOversizedListingBeforeAnyGet(t *testing.T) {
	t.Parallel()
	f := newRestoreFixture(t, false)
	f.configure(1)
	key := f.put(1, []byte("small"))
	f.sized.listedSize[key] = offsite.CiphertextLimit(backup.MaxUploadBytes) + 1

	assertAPIError(t, f.inspectOffsite(key, nil), http.StatusRequestEntityTooLarge, "restore_file_too_large")
	if n := f.sized.getCount(); n != 0 {
		t.Fatalf("the oversized object was fetched %d times, want it refused before any GET", n)
	}
	f.nothingRestored()

	// Exactly at the cap is allowed through to the GET (and then fails as what it is).
	f.sized.listedSize[key] = offsite.CiphertextLimit(backup.MaxUploadBytes)
	if rec := f.inspectOffsite(key, nil); rec.Code == http.StatusRequestEntityTooLarge {
		t.Errorf("an object exactly at the cap was refused as too large")
	}
}

// A GET that announces more than the cap is cut off without reading its body.
func TestRestoreFromTheBucketRefusesAnAnnouncedOversizeWithoutReading(t *testing.T) {
	t.Parallel()
	f := newRestoreFixture(t, false)
	f.configure(1)
	key := f.put(1, []byte("small"))
	f.sized.getSize[key] = offsite.CiphertextLimit(backup.MaxUploadBytes) + 1
	var read int64
	f.sized.body[key] = func() io.ReadCloser { return countingBody{r: strings.NewReader("never read"), n: &read} }

	assertAPIError(t, f.inspectOffsite(key, nil), http.StatusRequestEntityTooLarge, "restore_file_too_large")
	if read != 0 {
		t.Errorf("read %d bytes of an object that announced itself oversized", read)
	}
	f.nothingRestored()
}

// The caps are enforced while reading: a stream that turns out larger than it
// listed is aborted partway, not read to the end. Serial: it lowers the package's
// upload cap, which the parallel tests (paused until the serial ones finish) read.
func TestRestoreFromTheBucketAbortsAnOverCapStreamMidRead(t *testing.T) {
	f := newRestoreFixture(t, false)
	f.configure(1)

	orig := backup.MaxUploadBytes
	backup.MaxUploadBytes = 64 << 10
	t.Cleanup(func() { backup.MaxUploadBytes = orig })

	// A valid age file whose plaintext is 16 times the cap, behind a listing that
	// says it is small.
	cipher := encryptBytes(t, bytes.Repeat([]byte{'x'}, 1<<20), ofPassphrase)
	key := f.put(1, cipher)
	f.sized.listedSize[key] = 1000
	var read int64
	f.sized.body[key] = func() io.ReadCloser { return countingBody{r: bytes.NewReader(cipher), n: &read} }

	assertAPIError(t, f.inspectOffsite(key, nil), http.StatusRequestEntityTooLarge, "restore_file_too_large")
	if read >= int64(len(cipher))/2 {
		t.Errorf("read %d of %d bytes: the stream was not aborted when the cap was crossed", read, len(cipher))
	}
	f.nothingRestored()
}

// Truncated or altered ciphertext is damaged, and nothing reaches ParseUpload.
func TestRestoreFromTheBucketRefusesATruncatedOrTamperedObjectAsDamaged(t *testing.T) {
	t.Parallel()
	f := newRestoreFixture(t, false)
	f.configure(1)
	good := encryptBytes(t, f.zip, ofPassphrase)

	tampered := bytes.Clone(good)
	tampered[len(tampered)-5] ^= 0x01
	headerMAC := bytes.Clone(good)
	// The last line of the header is its MAC; change a byte of it.
	headerMAC[bytes.Index(headerMAC, []byte("\n--- "))+8] ^= 0x01

	for name, data := range map[string][]byte{
		"truncated":         good[:len(good)-40],
		"cut to the header": good[:bytes.Index(good, []byte("\n--- "))+60],
		"tampered payload":  tampered,
		"tampered header":   headerMAC,
		"not age at all":    []byte("PK\x03\x04 a zip would be restored by the upload route, never this one"),
		"empty":             {},
	} {
		key := f.put(1, data)
		rec := f.inspectOffsite(key, nil)
		if rec.Code != http.StatusUnprocessableEntity || decodeErrorEnvelope(t, rec).Code != "restore_file_damaged" {
			t.Errorf("%s: = %d %s, want 422 restore_file_damaged", name, rec.Code, rec.Body.String())
		}
	}
	f.nothingRestored()
}

// The route is asked for the dump's plain name and picks the generation itself: the highest
// the bucket holds, here k2 (the stored passphrase opens it) and not k1 (written under an
// older one, which would have asked for a passphrase). It does so for a name written before
// ADR-057 too, whose objects keep their old key.
func TestRestoreFromTheBucketTakesAPlainNameAndPicksTheHighestGeneration(t *testing.T) {
	t.Parallel()
	for _, dump := range []string{
		"uruni-20261002-003000-utc8-daily-fv2-0123456789ab.zip",
		"uruni-20261224-012345-utc-scheduled-fv3-0123456789ab.zip",
	} {
		f := newRestoreFixture(t, false)
		f.configure(2)
		k1, _ := backup.BuildRemoteName(dump, 1)
		k2, _ := backup.BuildRemoteName(dump, 2)
		f.sized.objects[k1] = encryptBytes(t, f.zip, olderPassphrase)
		f.sized.objects[k2] = encryptBytes(t, f.zip, ofPassphrase)

		f.wantRestoredThrough(f.inspectOffsiteRaw(dump, nil))
		if len(f.sized.getKeys) != 1 || f.sized.getKeys[0] != k2 {
			t.Errorf("%s: fetched %v, want only %s", dump, f.sized.getKeys, k2)
		}
	}
}

// The stored passphrase is tried first; when it does not open the object the answer
// says to ask for that object's passphrase, and the typed one is used once.
func TestRestoreFromTheBucketAsksForTheObjectsPassphraseWhenTheStoredOneFails(t *testing.T) {
	t.Parallel()
	f := newRestoreFixture(t, false)
	f.configure(2)
	key := f.put(1, encryptBytes(t, f.zip, olderPassphrase)) // written under generation 1's passphrase
	before := f.settingsBytes()

	assertAPIError(t, f.inspectOffsite(key, nil), http.StatusUnprocessableEntity, "restore_passphrase_required")
	f.nothingRestored()

	assertAPIError(t, f.inspectOffsite(key, map[string]string{"passphrase": typedWrong}), http.StatusUnprocessableEntity, "restore_wrong_passphrase")
	f.nothingRestored()

	f.wantRestoredThrough(f.inspectOffsite(key, map[string]string{"passphrase": olderPassphrase}))

	if !bytes.Equal(before, f.settingsBytes()) {
		t.Error("typing an object's passphrase changed the settings file: it must be used once and never stored")
	}
	for _, secret := range []string{olderPassphrase, typedWrong, ofPassphrase} {
		if strings.Contains(f.logs.String(), secret) {
			t.Errorf("a passphrase reached a log line: %q", secret)
		}
	}
	// Each attempt fetched the object afresh: nothing of a failed one was kept.
	if f.sized.getCount() != 3 {
		t.Errorf("GETs = %d, want 3 (one per attempt)", f.sized.getCount())
	}
}

func TestRestoreFromTheBucketTokenIsTheStoredDumpsTokenAndConfirmNeedsThePassword(t *testing.T) {
	t.Parallel()
	f := newRestoreFixture(t, false)
	f.configure(1)
	key := f.put(1, encryptBytes(t, f.zip, ofPassphrase))
	rec := f.inspectOffsite(key, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("inspect = %d %s", rec.Code, rec.Body.String())
	}
	token := decodeInspectToken(t, rec)

	// The passphrase is not the password.
	if bad := postRestoreConfirm(t, f.h, token, ofPassphrase); bad.Code == http.StatusOK {
		t.Fatal("confirm accepted the off-site passphrase as the treasurer's password")
	}
	assertRestoreStagingFileExists(t, f.backupDir, true)
	if ok := postRestoreConfirm(t, f.h, token, ofPassword); ok.Code != http.StatusOK {
		t.Fatalf("confirm = %d %s", ok.Code, ok.Body.String())
	}
	// One shot, like any token: signed back in, the same token finds nothing.
	login := postLogin(t, f.router, ofLogin, ofPassword)
	if login.Code != http.StatusOK {
		t.Fatalf("login after the restore = %d %s", login.Code, login.Body.String())
	}
	again := postRestoreConfirm(t, withSessionCookie{Handler: f.router, token: sessionCookie(login)}, token, ofPassword)
	assertAPIError(t, again, http.StatusGone, "restore_upload_expired")
}

// --- an encrypted file uploaded by hand ---------------------------------------

func TestRestoreUploadOfAnAgeFileWithItsPassphrase(t *testing.T) {
	t.Parallel()
	f := newRestoreFixture(t, false)
	f.configure(1)
	before := f.settingsBytes()
	cipher := encryptBytes(t, f.zip, olderPassphrase)

	// No passphrase: the dialog is told to ask for one, and nothing is kept.
	assertAPIError(t, f.uploadForm(formPart{"file", cipher}), http.StatusUnprocessableEntity, "restore_passphrase_required")
	// An empty one is no passphrase.
	assertAPIError(t, f.uploadForm(formPart{"passphrase", nil}, formPart{"file", cipher}), http.StatusUnprocessableEntity, "restore_passphrase_required")
	f.nothingRestored()

	// A wrong one is its own answer.
	assertAPIError(t, f.uploadForm(formPart{"passphrase", []byte(typedWrong)}, formPart{"file", cipher}), http.StatusUnprocessableEntity, "restore_wrong_passphrase")
	f.nothingRestored()

	// Passphrase and file in one form body; the passphrase part first.
	f.wantRestoredThrough(f.uploadForm(formPart{"passphrase", []byte(olderPassphrase)}, formPart{"file", cipher}))

	if !bytes.Equal(before, f.settingsBytes()) {
		t.Error("an encrypted upload changed the settings file")
	}
	for _, secret := range []string{olderPassphrase, typedWrong} {
		if strings.Contains(f.logs.String(), secret) {
			t.Errorf("a passphrase reached a log line: %q", secret)
		}
	}
}

// The passphrase part has to come first: the file is streamed, not held. A form
// that sends it after the file is answered as one with no passphrase.
func TestRestoreUploadOfAnAgeFileNeedsThePassphrasePartFirst(t *testing.T) {
	t.Parallel()
	f := newRestoreFixture(t, false)
	cipher := encryptBytes(t, f.zip, olderPassphrase)
	assertAPIError(t, f.uploadForm(formPart{"file", cipher}, formPart{"passphrase", []byte(olderPassphrase)}),
		http.StatusUnprocessableEntity, "restore_passphrase_required")
	f.nothingRestored()
}

// A file made with `age -p` asks for work factor 18, which Uruni will not spend
// memory on; the answer is its own code so the dialog can point at `age -d`.
func TestRestoreUploadOfAFactor18FileIsRefusedPointingAtAgeD(t *testing.T) {
	t.Parallel()
	f := newRestoreFixture(t, false)
	wf18, err := os.ReadFile(filepath.Join("..", "offsite", "testdata", "cli-default-wf18.age"))
	if err != nil {
		t.Fatal(err)
	}
	rec := f.uploadForm(formPart{"passphrase", []byte("golden vector passphrase")}, formPart{"file", wf18})
	assertAPIError(t, rec, http.StatusUnprocessableEntity, "restore_age_work_factor")
	f.nothingRestored()
}

func TestRestoreUploadOfADamagedAgeFileIsDamaged(t *testing.T) {
	t.Parallel()
	f := newRestoreFixture(t, false)
	cipher := encryptBytes(t, f.zip, olderPassphrase)
	rec := f.uploadForm(formPart{"passphrase", []byte(olderPassphrase)}, formPart{"file", cipher[:len(cipher)-40]})
	assertAPIError(t, rec, http.StatusUnprocessableEntity, "restore_file_damaged")
	f.nothingRestored()
}

// A plain zip still goes through the unchanged path, whatever else the form carries.
func TestRestoreUploadOfAPlainZipIsUnchangedByAPassphrasePart(t *testing.T) {
	t.Parallel()
	f := newRestoreFixture(t, false)
	f.wantRestoredThrough(f.uploadForm(formPart{"passphrase", []byte("ignored for a zip")}, formPart{"file", f.zip}))
}

// The demo refuses an encrypted upload before any scrypt runs, with or without a passphrase.
func TestRestoreUploadOfAnAgeFileIsRefusedInTheDemo(t *testing.T) {
	t.Parallel()
	f := newRestoreFixture(t, true)
	cipher := encryptBytes(t, f.zip, olderPassphrase)
	for name, parts := range map[string][]formPart{
		"with a passphrase":    {{"passphrase", []byte(olderPassphrase)}, {"file", cipher}},
		"without a passphrase": {{"file", cipher}},
	} {
		rec := f.uploadForm(parts...)
		if rec.Code != http.StatusForbidden || decodeErrorEnvelope(t, rec).Code != "demo_offsite_locked" {
			t.Errorf("%s: = %d %s, want 403 demo_offsite_locked", name, rec.Code, rec.Body.String())
		}
	}
	f.nothingRestored()
	// A plain zip is not an off-site feature: the demo restores it as before.
	if rec := f.uploadForm(formPart{"file", f.zip}); rec.Code != http.StatusOK {
		t.Errorf("a plain zip in the demo = %d %s, want 200", rec.Code, rec.Body.String())
	}
}

// --- deadlines --------------------------------------------------------------

// Both new restore routes sit behind extendDeadlines, as the others do: a body or
// a bucket slower than the server's base timeouts still gets the handler's answer.
func TestEncryptedRestoreRoutesOutliveTheServersBaseTimeouts(t *testing.T) {
	t.Parallel()
	f := newRestoreFixture(t, false)
	f.configure(1)
	slow := newSizedBucket()
	slow.listDelay = delay
	f.store = slow
	srv := newTimeoutServer(t, f.h)

	// The upload: an age header, then a pause, then junk. The handler answers
	// damaged, which only happens if it read the whole body after both base
	// deadlines had passed.
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	pw, _ := mw.CreateFormField("passphrase")
	_, _ = pw.Write([]byte(olderPassphrase))
	fw, _ := mw.CreateFormFile("file", "backup.zip.age")
	_, _ = fw.Write([]byte("age-encryption.org/v1\nnot a real header"))
	_ = mw.Close()
	whole := buf.String()
	split := strings.Index(whole, "not a real") + len("not a")
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/api/restore/inspect", trickle(whole[:split], whole[split:]))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := noKeepAliveClient().Do(req)
	if err != nil {
		t.Fatalf("POST /api/restore/inspect (age) slower than the base ReadTimeout = %v, want the handler's answer", err)
	}
	var env errorEnvelope
	_ = json.NewDecoder(resp.Body).Decode(&env)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnprocessableEntity || env.Error.Code != "restore_file_damaged" {
		t.Errorf("POST /api/restore/inspect (age) = %d %q, want 422 restore_file_damaged", resp.StatusCode, env.Error.Code)
	}

	// The bucket restore: its listing outlasts the base WriteTimeout, and the
	// handler still answers (the object is not there).
	const dumpName = "uruni-20261002-003000-daily-fv2-0123456789ab.zip"
	req, err = http.NewRequest(http.MethodPost, srv.URL+"/api/restore/inspect-offsite/"+dumpName, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err = noKeepAliveClient().Do(req)
	if err != nil {
		t.Fatalf("POST /api/restore/inspect-offsite slower than the base WriteTimeout = %v, want the handler's answer", err)
	}
	env = errorEnvelope{}
	_ = json.NewDecoder(resp.Body).Decode(&env)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound || env.Error.Code != "not_found" {
		t.Errorf("POST /api/restore/inspect-offsite = %d %q, want 404 not_found", resp.StatusCode, env.Error.Code)
	}
}

// --- the ceilings --------------------------------------------------------------

// The upload ceiling was raised to carry an age file's framing; a plain zip is
// still held to MaxUploadBytes exactly: at the cap it is read, one byte over it is
// 413. Serial for the same reason as the mid-read test: it lowers the cap.
func TestRestoreUploadHoldsAPlainZipToTheCapExactly(t *testing.T) {
	f := newRestoreFixture(t, false)
	orig := backup.MaxUploadBytes
	t.Cleanup(func() { backup.MaxUploadBytes = orig })

	backup.MaxUploadBytes = int64(len(f.zip))
	rec := f.uploadForm(formPart{"file", f.zip})
	if rec.Code != http.StatusOK {
		t.Fatalf("a plain zip of exactly the cap = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if name := f.liveFundName(f.h); name != changedFundName { // inspected, never confirmed
		t.Errorf("the live fund is %q after an inspect, want it untouched", name)
	}

	backup.MaxUploadBytes = int64(len(f.zip)) - 1
	assertAPIError(t, f.uploadForm(formPart{"file", f.zip}), http.StatusRequestEntityTooLarge, "restore_file_too_large")
}

// A hand-uploaded age file whose plaintext outgrows the cap is cut off while the
// body is still arriving, not read to its end.
func TestRestoreUploadAbortsAnOverCapAgeFileMidRead(t *testing.T) {
	f := newRestoreFixture(t, false)
	orig := backup.MaxUploadBytes
	backup.MaxUploadBytes = 64 << 10
	t.Cleanup(func() { backup.MaxUploadBytes = orig })

	cipher := encryptBytes(t, bytes.Repeat([]byte{'x'}, 1<<20), olderPassphrase)
	body, contentType := formBody(t, formPart{"passphrase", []byte(olderPassphrase)}, formPart{"file", cipher})
	var read int64
	req := httptest.NewRequest(http.MethodPost, "/api/restore/inspect", countingBody{r: bytes.NewReader(body), n: &read})
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)

	assertAPIError(t, rec, http.StatusRequestEntityTooLarge, "restore_file_too_large")
	if read >= int64(len(body))/2 {
		t.Errorf("read %d of %d bytes: the upload was not cut off when the cap was crossed", read, len(body))
	}
	f.nothingRestored()
}

// An age header followed by more bytes than any backup could carry is stopped
// within the ciphertext limit and the body ceiling, never read through.
func TestRestoreUploadStopsAnEndlessAgeStreamWithinTheCeiling(t *testing.T) {
	f := newRestoreFixture(t, false)
	orig := backup.MaxUploadBytes
	backup.MaxUploadBytes = 64 << 10
	t.Cleanup(func() { backup.MaxUploadBytes = orig })

	junk := bytes.Repeat([]byte("A"), 8<<20)
	body, contentType := formBody(t, formPart{"passphrase", []byte(olderPassphrase)},
		formPart{"file", append([]byte("age-encryption.org/v1\n"), junk...)})
	var read int64
	req := httptest.NewRequest(http.MethodPost, "/api/restore/inspect", countingBody{r: bytes.NewReader(body), n: &read})
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)

	if rec.Code != http.StatusRequestEntityTooLarge && rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("an endless age stream = %d %s, want 413 or 422", rec.Code, rec.Body.String())
	}
	if ceiling := offsite.CiphertextLimit(backup.MaxUploadBytes) + restoreFormAllowance; read > ceiling+(1<<20) {
		t.Errorf("read %d bytes of an endless stream, want it stopped near the ceiling %d", read, ceiling)
	}
	f.nothingRestored()
}

// A bucket object that listed small and announced small but streams more than the
// ciphertext limit is aborted within the limit.
func TestRestoreFromTheBucketStopsAnEndlessStreamWithinTheCiphertextLimit(t *testing.T) {
	f := newRestoreFixture(t, false)
	f.configure(1)
	orig := backup.MaxUploadBytes
	backup.MaxUploadBytes = 64 << 10
	t.Cleanup(func() { backup.MaxUploadBytes = orig })

	key := f.put(1, []byte("small"))
	var read int64
	f.sized.body[key] = func() io.ReadCloser {
		return countingBody{r: io.MultiReader(strings.NewReader("age-encryption.org/v1\n"), endlessA{}), n: &read}
	}
	rec := f.inspectOffsite(key, nil)
	if rec.Code != http.StatusRequestEntityTooLarge && rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("an endless object = %d %s, want 413 or 422", rec.Code, rec.Body.String())
	}
	if limit := offsite.CiphertextLimit(backup.MaxUploadBytes); read > limit+(1<<20) {
		t.Errorf("read %d bytes of an endless object, want it stopped near the limit %d", read, limit)
	}
	f.nothingRestored()
}

type endlessA struct{}

func (endlessA) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'A'
	}
	return len(p), nil
}

// A form that ends before its closing boundary, on a real connection (the
// Content-Length matches what was sent, so the HTTP body is whole and the form is
// not): a failure of the upload, answered 400 as the plain upload answers it, not
// a server fault and not a verdict on the backup.
func TestRestoreUploadOfACutOffAgeFormIsABadRequestNotAServerFault(t *testing.T) {
	t.Parallel()
	f := newRestoreFixture(t, false)
	srv := httptest.NewServer(f.h)
	t.Cleanup(srv.Close)

	cipher := encryptBytes(t, f.zip, olderPassphrase)
	full, contentType := formBody(t, formPart{"passphrase", []byte(olderPassphrase)}, formPart{"file", cipher})
	cut := full[:len(full)/2] // the form's own closing boundary never arrives

	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	head := "POST /api/restore/inspect HTTP/1.1\r\nHost: uruni.test\r\nCookie: session=" + f.cookie +
		"\r\nContent-Type: " + contentType + "\r\nContent-Length: " + strconv.Itoa(len(cut)) + "\r\nConnection: close\r\n\r\n"
	if _, err := conn.Write(append([]byte(head), cut...)); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("reading the answer to a cut-off upload: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var env errorEnvelope
	_ = json.NewDecoder(resp.Body).Decode(&env)
	if resp.StatusCode != http.StatusBadRequest || env.Error.Code != "invalid_argument" {
		t.Errorf("a cut-off age upload = %d %q, want 400 invalid_argument", resp.StatusCode, env.Error.Code)
	}
	f.nothingRestored()
}
