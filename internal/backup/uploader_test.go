package backup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kerti/uruni/internal/offsite"
	"github.com/kerti/uruni/internal/store"
)

// The off-site uploader (ADR-053, "What uploads" and "Catch-up, not fire-once"),
// against a fake behind offsite.Store. Encrypting runs scrypt at the real work
// factor (about half a second, one at a time process-wide), so each test uploads
// as few dumps as it can.

//nolint:gosec // not credentials - fixed fixtures the tests assert never reach a log
const (
	upAccessKey  = "AKIAUPLOADERTEST01"
	upSecretKey  = "uploader-test-secret-key-7c1e"
	upPassphrase = "an uploader test passphrase"
)

// fakeRemote is the bucket. Put keeps what it was given after checking it against
// the size and hash the caller promised.
type fakeRemote struct {
	mu        sync.Mutex
	keys      []string             // what List returns
	modified  map[string]time.Time // LastModified per key; absent is the zero time
	puts      []string             // the keys Put was called with, in order
	objects   map[string][]byte
	listCalls int
	lastPrefx string

	listErr error
	// putFn, when set, replaces Put's work after it is counted: it may block, fail,
	// or look at the backup directory.
	putFn func(ctx context.Context, key string, body io.ReaderAt, size int64) error
	// onList runs inside List, before it answers.
	onList func()
}

func (r *fakeRemote) Put(ctx context.Context, key string, body io.ReaderAt, size int64, sha256Hex string) error {
	r.mu.Lock()
	r.puts = append(r.puts, key)
	fn := r.putFn
	r.mu.Unlock()
	if fn != nil {
		if err := fn(ctx, key, body, size); err != nil {
			return err
		}
	}
	buf := make([]byte, size)
	if _, err := body.ReadAt(buf, 0); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	sum := sha256.Sum256(buf)
	if hex.EncodeToString(sum[:]) != sha256Hex {
		return fmt.Errorf("fake: Put was promised hash %s for %d bytes that hash to %x", sha256Hex, size, sum)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.objects == nil {
		r.objects = map[string][]byte{}
	}
	r.objects[key] = buf
	return nil
}

func (r *fakeRemote) Get(context.Context, string) (*offsite.Object, error) {
	return nil, errors.New("fake: the uploader never reads")
}

func (r *fakeRemote) List(_ context.Context, opts offsite.ListOptions) ([]offsite.ObjectInfo, error) {
	r.mu.Lock()
	r.listCalls++
	r.lastPrefx = opts.Prefix
	hook, err := r.onList, r.listErr
	r.mu.Unlock()
	if hook != nil {
		hook()
	}
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]offsite.ObjectInfo, 0, len(r.keys))
	for _, k := range r.keys {
		out = append(out, offsite.ObjectInfo{Key: k, LastModified: r.modified[k]})
	}
	for k := range r.objects { // a bucket lists what it was sent
		out = append(out, offsite.ObjectInfo{Key: k, LastModified: r.modified[k]})
	}
	return out, nil
}

func (r *fakeRemote) putKeys() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.puts)
}

func (r *fakeRemote) lists() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.listCalls
}

type upFixture struct {
	t      *testing.T
	dir    string
	remote *fakeRemote
	logs   *lockedBuffer
	u      *Uploader

	mu       sync.Mutex
	settings offsite.Settings
	loadErr  error
	built    int
	pressID  int
}

func newUpFixture(t *testing.T) *upFixture {
	t.Helper()
	f := &upFixture{t: t, dir: t.TempDir(), remote: &fakeRemote{}, logs: &lockedBuffer{}}
	f.settings = offsite.Settings{
		Endpoint: "https://s3.example.com", Bucket: "uruni-backups", Region: "auto",
		AccessKey: upAccessKey, SecretKey: upSecretKey, Passphrase: upPassphrase, KeyGeneration: 1,
	}
	f.u = NewUploader(UploaderConfig{
		BackupDir: f.dir,
		Prove:     acceptAnyDump,
		Logger:    slog.New(slog.NewTextHandler(f.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		LoadSettings: func() (offsite.Settings, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.settings, f.loadErr
		},
		NewStore: func(offsite.Config) (offsite.Store, error) {
			f.mu.Lock()
			f.built++
			f.mu.Unlock()
			return f.remote, nil
		},
	})
	f.u.encrypt = cheapEncrypt
	return f
}

// cheapEncrypt stands in for offsite.Encrypt (age at scrypt work factor 17, half a
// second and 128 MiB a call, one at a time): same shape, no derivation. One test
// per property that needs the real thing uses the real thing.
func cheapEncrypt(ctx context.Context, dst io.Writer, src io.Reader, passphrase string) error {
	if passphrase == "" {
		return errors.New("fake: empty passphrase")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := io.WriteString(dst, "ENC:"); err != nil {
		return err
	}
	_, err := io.Copy(dst, src)
	return err
}

func (f *upFixture) set(edit func(s *offsite.Settings)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	edit(&f.settings)
}

// acceptAnyDump is the Prove of fixtures whose dumps are hand-made bytes, not
// zips: proof has its own tests (proof_test.go).
func acceptAnyDump(string) error { return nil }

// dump writes a local dump of the given kind and returns its file name. The bytes
// are the name, so each dump's plaintext is its own.
func (f *upFixture) dump(when time.Time, kind Kind, hash string) string {
	f.t.Helper()
	name := BuildDumpName(when, kind, FormatVersion, hash)
	if err := os.WriteFile(filepath.Join(f.dir, name), []byte("plain "+name), 0o600); err != nil {
		f.t.Fatal(err)
	}
	return name
}

func (f *upFixture) daily(day int, hash string) string {
	return f.dump(jakartaTime(2026, 10, day, 3, 0, 0), KindScheduled, hash)
}

// inBucket marks name as already uploaded under generation n.
func (f *upFixture) inBucket(name string, n int) {
	f.t.Helper()
	key, ok := BuildRemoteName(name, n)
	if !ok {
		f.t.Fatalf("BuildRemoteName(%q, %d) refused", name, n)
	}
	f.remote.mu.Lock()
	f.remote.keys = append(f.remote.keys, key)
	f.remote.mu.Unlock()
}

// inBucketAt is inBucket with the object's LastModified.
func (f *upFixture) inBucketAt(name string, n int, modified time.Time) {
	f.t.Helper()
	f.inBucket(name, n)
	f.remote.mu.Lock()
	defer f.remote.mu.Unlock()
	if f.remote.modified == nil {
		f.remote.modified = map[string]time.Time{}
	}
	f.remote.modified[f.key(name, n)] = modified
}

// clockAt fixes the uploader's clock, the one the refresh threshold and the
// future-name clamp are read against.
func (f *upFixture) clockAt(now time.Time) { f.u.cfg.Now = func() time.Time { return now } }

// press is a "Cadangkan sekarang" press that armed a tick (Presses.Press's onArm); each
// press gets the next id, as Presses numbers them.
func (f *upFixture) press() {
	f.pressID++
	f.u.PressRequested(f.pressID)
}

// pressTickEnded is the end of the latest armed press's own tick, as the scheduler reports it.
func (f *upFixture) pressTickEnded(r TickResult) {
	r.Press, r.PressID = true, f.pressID
	f.u.AfterTick(r)
}

func (f *upFixture) key(name string, n int) string {
	f.t.Helper()
	key, ok := BuildRemoteName(name, n)
	if !ok {
		f.t.Fatalf("BuildRemoteName(%q, %d) refused", name, n)
	}
	return key
}

func (f *upFixture) run() { f.u.safeRun(context.Background(), false) }

// runListing is the boot's listing: the bucket is listed and nothing is uploaded.
func (f *upFixture) runListing() { f.u.safeRun(context.Background(), true) }

func (f *upFixture) temps() []string {
	f.t.Helper()
	entries, err := os.ReadDir(f.dir)
	if err != nil {
		f.t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), tempPrefix) {
			out = append(out, e.Name())
		}
	}
	return out
}

func (f *upFixture) noTemps() {
	f.t.Helper()
	if got := f.temps(); len(got) != 0 {
		f.t.Errorf("temp files left behind: %v", got)
	}
}

func accessDenied() error {
	return &offsite.Error{Op: "PutObject", Category: offsite.CategoryAccessDenied, Status: 403, Code: "AccessDenied"}
}

// An outage heals: the dumps the bucket lacks go up, newest first, each under the
// current generation; the one it holds is not sent again; and what lands is the
// dump, age-encrypted, byte for byte.
func TestCatchUpUploadsWhatTheBucketLacksNewestFirst(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	oldest := f.daily(1, "aaaaaaaaaaaa")
	middle := f.daily(2, "bbbbbbbbbbbb")
	newest := f.daily(3, "cccccccccccc")
	f.inBucket(middle, 1)

	f.run()

	want := []string{f.key(newest, 1), f.key(oldest, 1)}
	if got := f.remote.putKeys(); !slices.Equal(got, want) {
		t.Fatalf("Put order = %v, want newest first and not the one the bucket holds: %v", got, want)
	}
	if f.remote.lastPrefx != RemoteNamePrefix {
		t.Errorf("listing prefix = %q, want %q", f.remote.lastPrefx, RemoteNamePrefix)
	}
	f.noTemps()

	st := f.u.Status()
	if st.Failure != nil || st.Running || st.Pending {
		t.Errorf("status after a clean run = %+v", st)
	}
	if !st.LastOffsiteAt.Equal(jakartaTime(2026, 10, 3, 3, 0, 0)) {
		t.Errorf("LastOffsiteAt = %v, want the newest dump's instant", st.LastOffsiteAt)
	}

	// Run again: the fake keeps what it was sent only in objects, so tell the
	// listing about it as a bucket would, and nothing is uploaded a second time.
	f.inBucket(newest, 1)
	f.inBucket(oldest, 1)
	f.run()
	if got := f.remote.putKeys(); len(got) != 2 {
		t.Errorf("a run on a complete bucket uploaded again: %v", got)
	}
}

// What lands in the bucket is the real thing: the dump, age-encrypted with the
// settings' passphrase, and Put was promised the size and hash of exactly those
// bytes (the fake checks). Real scrypt, so one dump.
func TestUploadSendsTheDumpAgeEncryptedWithTheSettingsPassphrase(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	f.u.encrypt = offsite.Encrypt
	name := f.daily(1, "aaaaaaaaaaaa")

	f.run()

	obj, ok := f.remote.objects[f.key(name, 1)]
	if !ok {
		t.Fatalf("nothing uploaded: %v", f.remote.putKeys())
	}
	var plain bytes.Buffer
	if err := offsite.Decrypt(context.Background(), &plain, bytes.NewReader(obj), upPassphrase, 1<<20); err != nil {
		t.Fatalf("decrypting what was uploaded: %v", err)
	}
	if plain.String() != "plain "+name {
		t.Errorf("uploaded plaintext = %q, want the dump's own bytes", plain.String())
	}
	if err := offsite.Decrypt(context.Background(), io.Discard, bytes.NewReader(obj), "another passphrase!!", 1<<20); !errors.Is(err, offsite.ErrWrongPassphrase) {
		t.Errorf("decrypting with another passphrase = %v, want ErrWrongPassphrase", err)
	}
	f.noTemps()
}

// After a passphrase change N goes up, and every local daily dump is missing under
// the new one, whatever the bucket holds under the old.
func TestCatchUpLooksOnlyAtTheCurrentGeneration(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	a := f.daily(1, "aaaaaaaaaaaa")
	b := f.daily(2, "bbbbbbbbbbbb")
	f.inBucket(a, 1)
	f.inBucket(b, 1)
	f.inBucket(a, 3) // a newer generation than ours is not ours either
	f.set(func(s *offsite.Settings) { s.KeyGeneration = 2 })

	f.run()

	want := []string{f.key(b, 2), f.key(a, 2)}
	if got := f.remote.putKeys(); !slices.Equal(got, want) {
		t.Fatalf("Put = %v, want both dumps under k2, newest first: %v", got, want)
	}
}

// Only daily dumps travel. A pre-restore safety net, a pre-upgrade .sqlite
// snapshot, a half-written temp, and whatever else sits in the directory stay
// home; names in the bucket that do not parse (the connection test's object, a
// foreign file, a pre-restore name under our N) are ignored, never trusted.
func TestCatchUpSendsOnlyDailyDumpsAndIgnoresForeignNames(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	daily := f.daily(2, "aaaaaaaaaaaa")
	preRestore := f.dump(jakartaTime(2026, 10, 3, 3, 0, 0), KindPreRestore, "bbbbbbbbbbbb")
	for _, stray := range []string{"uruni-pre-upgrade-fv1-to-fv2.sqlite", "notes.txt", tempPrefix + "123", strings.TrimSuffix(daily, ".zip") + ".zip.age"} {
		if err := os.WriteFile(filepath.Join(f.dir, stray), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f.remote.keys = []string{offsite.ProbeKey, "foreign.txt", f.key(preRestore, 1), "uruni-garbage.k1.zip.age"}

	f.run()

	if got, want := f.remote.putKeys(), []string{f.key(daily, 1)}; !slices.Equal(got, want) {
		t.Fatalf("Put = %v, want only the daily dump: %v", got, want)
	}
	// The temp prefix file that was already there is the boot sweep's business, not ours.
	if got := f.temps(); len(got) != 1 || got[0] != tempPrefix+"123" {
		t.Errorf("temp files = %v, want only the stray one the test planted", got)
	}
}

// A dump pruned between the listing and the open is skipped, not a failure.
func TestCatchUpSkipsADumpPrunedBeforeItIsOpened(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	older := f.daily(1, "aaaaaaaaaaaa")
	newer := f.daily(2, "bbbbbbbbbbbb")
	f.remote.onList = func() { // retention runs after the catch-up listed the directory
		if err := os.Remove(filepath.Join(f.dir, newer)); err != nil {
			t.Error(err)
		}
	}

	f.run()

	if got, want := f.remote.putKeys(), []string{f.key(older, 1)}; !slices.Equal(got, want) {
		t.Fatalf("Put = %v, want the dump that was still there: %v", got, want)
	}
	if st := f.u.Status(); st.Failure != nil {
		t.Errorf("a pruned dump was recorded as a failure: %+v", st.Failure)
	}
	f.noTemps()
}

// A failure of the network or the provider ends the run: the dumps after it are
// not tried (that one object failed is almost never about that object), the
// category is recorded, and the next run is the retry. Failing since the first.
func TestCatchUpFailureEndsTheRunAndTheNextOneRetries(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	older := f.daily(1, "aaaaaaaaaaaa")
	newer := f.daily(2, "bbbbbbbbbbbb")
	clock := jakartaTime(2026, 10, 5, 12, 0, 0)
	f.u.cfg.Now = func() time.Time { return clock }
	f.remote.putFn = func(context.Context, string, io.ReaderAt, int64) error { return accessDenied() }

	f.run()
	if got := f.remote.putKeys(); len(got) != 1 || got[0] != f.key(newer, 1) {
		t.Fatalf("Put = %v, want exactly one try, the newest", got)
	}
	st := f.u.Status()
	if st.Failure == nil || st.Failure.Category != string(offsite.CategoryAccessDenied) || !st.Failure.Since.Equal(clock) {
		t.Fatalf("status after a failed run = %+v", st.Failure)
	}
	f.noTemps()

	clock = clock.Add(time.Hour)
	f.run()
	st = f.u.Status()
	if st.Failure == nil || !st.Failure.Since.Equal(clock.Add(-time.Hour)) || !st.Failure.At.Equal(clock) {
		t.Errorf("a second failure must keep Since and move At: %+v", st.Failure)
	}

	f.remote.putFn = nil // the provider is back
	clock = clock.Add(time.Hour)
	f.run()
	if st := f.u.Status(); st.Failure != nil {
		t.Errorf("a clean run left the failure up: %+v", st.Failure)
	}
	if got := f.remote.putKeys(); got[len(got)-2] != f.key(newer, 1) || got[len(got)-1] != f.key(older, 1) {
		t.Errorf("the retry sent %v, want newest then oldest", got)
	}
	f.noTemps()
}

// A failed listing is a failure too, and leaves what was known before alone.
func TestCatchUpListFailureIsRecordedAndKeepsLastKnown(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	name := f.daily(1, "aaaaaaaaaaaa")
	f.inBucket(name, 1)
	f.run()
	if !f.u.Status().LastOffsiteAt.Equal(jakartaTime(2026, 10, 1, 3, 0, 0)) {
		t.Fatalf("setup: LastOffsiteAt = %v", f.u.Status().LastOffsiteAt)
	}

	f.remote.listErr = &offsite.Error{Op: "ListObjectsV2", Category: offsite.CategoryCannotConnect}
	f.run()

	st := f.u.Status()
	if st.Failure == nil || st.Failure.Category != string(offsite.CategoryCannotConnect) {
		t.Errorf("Failure = %+v, want cannot_connect", st.Failure)
	}
	if st.LastOffsiteAt.IsZero() {
		t.Error("a failed listing forgot the last known off-site dump")
	}
}

// A passphrase change moves what "known" means: until the new generation has been
// listed, the old generation's instant must not be shown as the new one's.
func TestStatusForgetsTheOldGenerationsInstantWhenNChanges(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	name := f.daily(1, "aaaaaaaaaaaa")
	f.inBucket(name, 1)
	f.run()
	f.set(func(s *offsite.Settings) { s.KeyGeneration = 2 })
	f.remote.putFn = func(context.Context, string, io.ReaderAt, int64) error { return accessDenied() }

	f.run() // lists k2: nothing there; the upload fails

	if st := f.u.Status(); !st.LastOffsiteAt.IsZero() {
		t.Errorf("LastOffsiteAt = %v under k2, where the bucket holds nothing", st.LastOffsiteAt)
	}
}

// The newest dump the bucket holds counts whether this run uploaded it or found it.
func TestLastOffsiteIsFoundInTheListingToo(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	older := f.daily(1, "aaaaaaaaaaaa")
	newer := f.daily(2, "bbbbbbbbbbbb")
	f.inBucket(newer, 1)
	f.inBucket(older, 1)

	f.run()

	if got := f.remote.putKeys(); len(got) != 0 {
		t.Errorf("uploaded %v with nothing missing", got)
	}
	if got := f.u.Status().LastOffsiteAt; !got.Equal(jakartaTime(2026, 10, 2, 3, 0, 0)) {
		t.Errorf("LastOffsiteAt = %v, want the newest found in the listing", got)
	}
}

// No settings, or settings that cannot be used, is the feature off: no client
// built, no call made, nothing recorded.
func TestUploaderDoesNothingWithoutUsableSettings(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		set  func(f *upFixture)
	}{
		{"absent", func(f *upFixture) { f.settings = offsite.Settings{} }},
		{"only a key generation", func(f *upFixture) { f.settings = offsite.Settings{KeyGeneration: 4} }},
		{"only a passphrase and its generation", func(f *upFixture) {
			f.settings = offsite.Settings{Passphrase: "correct horse battery", KeyGeneration: 4}
		}},
		{"invalid", func(f *upFixture) {
			f.settings, f.loadErr = offsite.Settings{}, fmt.Errorf("x: %w", offsite.ErrInvalidSettings)
		}},
		{"no generation", func(f *upFixture) { f.settings.KeyGeneration = 0 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newUpFixture(t)
			f.daily(1, "aaaaaaaaaaaa")
			tc.set(f)

			f.run()

			if f.built != 0 || f.remote.lists() != 0 || len(f.remote.putKeys()) != 0 {
				t.Errorf("feature off but built=%d lists=%d puts=%v", f.built, f.remote.lists(), f.remote.putKeys())
			}
			st := f.u.Status()
			if st.Failure != nil || !st.LastOffsiteAt.IsZero() || st.Pending || st.Button != nil {
				t.Errorf("status with the feature off = %+v", st)
			}
			// Only a file that cannot be used is worth an operator's attention; an
			// absent or incomplete one is the feature switched off.
			warned := strings.Contains(f.logs.String(), "level=WARN")
			if want := tc.name == "invalid"; warned != want {
				t.Errorf("WARN logged = %v, want %v: %s", warned, want, f.logs.String())
			}
			f.noTemps()
		})
	}
}

// A signal that arrives while a run is in progress is remembered once, and the run
// goes again when it ends: not lost, and not queued once per signal.
func TestSignalDuringARunReRunsOnce(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	f.daily(1, "aaaaaaaaaaaa")
	inPut := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	f.remote.putFn = func(context.Context, string, io.ReaderAt, int64) error {
		once.Do(func() { close(inPut) })
		<-release
		return nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { f.u.Run(ctx); close(done) }()
	f.u.AfterTick(TickResult{WroteDump: true})
	<-inPut
	if !f.u.Status().Running {
		t.Error("Status.Running = false during a run")
	}
	// Three signals during the run, one dump written meanwhile.
	f.daily(2, "bbbbbbbbbbbb")
	f.u.AfterTick(TickResult{WroteDump: true})
	f.u.AfterTick(TickResult{})
	f.u.AfterTick(TickResult{})
	close(release)

	waitFor(t, func() bool { return f.remote.lists() == 2 && !f.u.Status().Running }, "the second run")
	time.Sleep(100 * time.Millisecond)
	if got := f.remote.lists(); got != 2 {
		t.Errorf("runs = %d, want 2: one, and one remembered re-run", got)
	}
	if got := len(f.remote.putKeys()); got != 2 {
		t.Errorf("uploads = %d, want both dumps (the one written during the run included)", got)
	}
	cancel()
	<-done
}

func waitFor(t *testing.T, cond func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// The encrypted temp file is a 0600 file in the backup directory under the dumps'
// temp prefix (so the boot sweep covers a crash), and it is gone on every path:
// success, a failed PUT, and a failed encryption.
func TestUploadTempFileIsPrivatePrefixedAndAlwaysRemoved(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	f.daily(1, "aaaaaaaaaaaa")
	var seen []string
	var mode os.FileMode
	f.remote.putFn = func(context.Context, string, io.ReaderAt, int64) error {
		seen = f.temps()
		if len(seen) == 1 {
			info, err := os.Stat(filepath.Join(f.dir, seen[0]))
			if err != nil {
				t.Error(err)
			} else {
				mode = info.Mode().Perm()
			}
		}
		return nil
	}

	f.run()
	if len(seen) != 1 || mode != 0o600 {
		t.Errorf("during the PUT: temp files %v mode %v, want one 0600 file under %q", seen, mode, tempPrefix)
	}
	f.noTemps()

	f.remote.keys = nil
	f.remote.putFn = func(context.Context, string, io.ReaderAt, int64) error { return accessDenied() }
	f.run()
	f.noTemps()

	// A passphrase age refuses to build a recipient from fails before any byte is
	// written, and the temp file made for it must still go.
	f.u.encrypt = offsite.Encrypt
	f.set(func(s *offsite.Settings) { s.Passphrase = "" })
	f.run()
	f.noTemps()
}

// Shutdown with a PUT in flight: ctx cancels the request, Run returns, the temp
// file is gone, and a cancelled run is not a failure the treasurer is shown.
func TestShutdownCancelsAnInFlightPutAndRemovesItsTemp(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	f.daily(1, "aaaaaaaaaaaa")
	inPut := make(chan struct{})
	f.remote.putFn = func(ctx context.Context, _ string, _ io.ReaderAt, _ int64) error {
		close(inPut)
		<-ctx.Done()
		return fmt.Errorf("offsite: PutObject: %w", ctx.Err()) // as the client reports a cancelled caller
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { f.u.Run(ctx); close(done) }()
	f.u.AfterTick(TickResult{})
	<-inPut
	if len(f.temps()) != 1 {
		t.Fatalf("no temp file while the PUT is in flight: %v", f.temps())
	}

	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after the context was cancelled")
	}
	f.noTemps()
	if st := f.u.Status(); st.Failure != nil || st.Running {
		t.Errorf("status after shutdown = %+v, want no failure and not running", st)
	}
}

// A shutdown during a long encryption (queued behind the scrypt slot or copying)
// stops it too.
func TestShutdownBeforeTheFirstRunReturnsAtOnce(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan struct{})
	go func() { f.u.Run(ctx); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return for a cancelled context")
	}
}

func TestButtonResultNothingNew(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	f.inBucket(f.daily(1, "aaaaaaaaaaaa"), 1)

	f.press()
	if !f.u.Status().Pending {
		t.Error("Pending = false right after the press")
	}
	f.pressTickEnded(TickResult{})
	f.run()

	st := f.u.Status()
	if st.Pending || st.Button == nil || st.Button.Kind != ResultNothingNew {
		t.Fatalf("status = %+v button=%+v, want (a) nothing_new", st, st.Button)
	}
	if len(f.remote.putKeys()) != 0 {
		t.Errorf("uploaded %v on an unchanged, already-sent fund", f.remote.putKeys())
	}
}

func TestButtonResultUploadedExisting(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	f.daily(1, "aaaaaaaaaaaa")

	f.press()
	f.pressTickEnded(TickResult{}) // the tick wrote nothing: the fund has not changed
	f.run()

	st := f.u.Status()
	if st.Pending || st.Button == nil || st.Button.Kind != ResultUploadedExisting {
		t.Fatalf("button = %+v, want (b) uploaded_existing", st.Button)
	}
	if len(f.remote.putKeys()) != 1 {
		t.Errorf("uploads = %v", f.remote.putKeys())
	}
}

func TestButtonResultUploadedFresh(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	f.inBucket(f.daily(1, "aaaaaaaaaaaa"), 1)

	f.press()
	fresh := f.dump(jakartaTime(2026, 10, 1, 15, 0, 0), KindScheduled, "bbbbbbbbbbbb") // the lifted tick wrote it
	f.pressTickEnded(TickResult{WroteDump: true})
	f.run()

	st := f.u.Status()
	if st.Button == nil || st.Button.Kind != ResultUploadedFresh {
		t.Fatalf("button = %+v, want (c) uploaded_fresh", st.Button)
	}
	if got, want := f.remote.putKeys(), []string{f.key(fresh, 1)}; !slices.Equal(got, want) {
		t.Errorf("uploads = %v, want %v", got, want)
	}
}

func TestButtonResultFailed(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	f.daily(1, "aaaaaaaaaaaa")
	f.remote.putFn = func(context.Context, string, io.ReaderAt, int64) error { return accessDenied() }

	f.press()
	f.pressTickEnded(TickResult{})
	f.run()

	st := f.u.Status()
	if st.Pending || st.Button == nil || st.Button.Kind != ResultFailed || st.Button.Category != string(offsite.CategoryAccessDenied) {
		t.Fatalf("button = %+v, want failed access_denied", st.Button)
	}
	if st.Failure == nil {
		t.Error("the failed button run left no failure on the status line")
	}
}

// A press that re-arms (its predecessor's tick has ended, ADR-056) clears the last
// button result before anything answers, and starts its own count: the run in flight
// that was to answer the first press cannot answer the second.
func TestAReArmedPressClearsTheButtonAndIsNotAnsweredByARunThatStartedBeforeIt(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	f.daily(1, "aaaaaaaaaaaa")

	// Press 1 is answered: (b), the dump went up.
	f.press()
	f.pressTickEnded(TickResult{})
	f.run()
	if st := f.u.Status(); st.Button == nil || st.Button.Kind != ResultUploadedExisting {
		t.Fatalf("setup: button = %+v", st.Button)
	}

	// Press 2 arms: the old answer goes at once, before any new one exists.
	f.press()
	if st := f.u.Status(); !st.Pending || st.Button != nil {
		t.Fatalf("after a press: pending=%v button=%+v, want pending and no button", st.Pending, st.Button)
	}

	// Press 3 arrives while a run that began after press 2's tick ended is in flight:
	// that run listed the bucket before press 3's dump existed, so it cannot answer it.
	listing := make(chan struct{})
	release := make(chan struct{})
	f.remote.onList = func() {
		close(listing)
		<-release
	}
	f.pressTickEnded(TickResult{})
	done := make(chan struct{})
	go func() { f.run(); close(done) }()
	<-listing
	f.press() // re-arm mid-run
	f.remote.mu.Lock()
	f.remote.onList = nil
	f.remote.mu.Unlock()
	close(release)
	<-done
	if st := f.u.Status(); !st.Pending || st.Button != nil {
		t.Fatalf("the run in flight answered a press that armed after it started: pending=%v button=%+v", st.Pending, st.Button)
	}

	// The press's own tick ends, and the run that starts after it answers.
	f.dump(jakartaTime(2026, 10, 1, 15, 0, 0), KindManual, "bbbbbbbbbbbb")
	f.pressTickEnded(TickResult{WroteDump: true})
	f.run()
	if st := f.u.Status(); st.Pending || st.Button == nil || st.Button.Kind != ResultUploadedFresh {
		t.Errorf("the run after the tick: pending=%v button=%+v, want (c)", st.Pending, st.Button)
	}
}

// A tick that is not a press's never answers one, however it ends.
func TestAnOrdinaryTicksEndDoesNotAnswerAPressThatIsStillQueued(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	f.inBucket(f.daily(1, "aaaaaaaaaaaa"), 1)

	f.press()                   // the hourly tick is mid-flight; the press waits for its own
	f.u.AfterTick(TickResult{}) // that hourly tick ends
	f.run()
	if st := f.u.Status(); !st.Pending || st.Button != nil {
		t.Fatalf("an ordinary tick answered the press: %+v button=%+v", st, st.Button)
	}

	// Now the press's own tick runs and writes its manual dump.
	f.dump(jakartaTime(2026, 10, 1, 15, 0, 0), KindManual, "bbbbbbbbbbbb")
	f.pressTickEnded(TickResult{WroteDump: true})
	f.run()
	if st := f.u.Status(); st.Pending || st.Button == nil || st.Button.Kind != ResultUploadedFresh {
		t.Fatalf("the press's own tick: %+v button=%+v, want (c)", st, st.Button)
	}
}

// Logs carry the dump's name, the call, the numeric status, the S3 Code and a
// duration, and never a credential, the passphrase, a signed header or what the
// provider wrote. Driven through the real client against a server that refuses the
// PUT and puts a marker in the body of its answers.
func TestLogsCarryNoSecretFromARealClient(t *testing.T) {
	t.Parallel()
	const marker = "PROVIDER-WORDS-MUST-NOT-LEAK"
	var mu sync.Mutex
	var headers []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		headers = append(headers, r.Header.Get("Authorization"))
		mu.Unlock()
		if r.Method == http.MethodPut {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `<Error><Code>AccessDenied</Code><Message>`+marker+`</Message></Error>`)
			return
		}
		_, _ = io.WriteString(w, `<ListBucketResult><IsTruncated>false</IsTruncated></ListBucketResult>`)
	}))
	t.Cleanup(srv.Close)

	f := newUpFixture(t)
	f.u.cfg.NewStore = nil
	f.u = NewUploader(UploaderConfig{BackupDir: f.dir, Logger: f.u.cfg.Logger, LoadSettings: f.u.cfg.LoadSettings, Prove: acceptAnyDump})
	f.u.encrypt = cheapEncrypt
	f.set(func(s *offsite.Settings) { s.Endpoint, s.PathStyle = srv.URL, true })
	name := f.daily(1, "aaaaaaaaaaaa")

	f.run()

	logs := f.logs.String()
	for _, want := range []string{name, "PutObject", "status=403", "code=AccessDenied", "category=access_denied", "duration="} {
		if !strings.Contains(logs, want) {
			t.Errorf("log lacks %q:\n%s", want, logs)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	forbidden := []string{upAccessKey, upSecretKey, upPassphrase, marker, "Signature=", "AWS4-HMAC", "X-Amz-"}
	forbidden = append(forbidden, headers...)
	for _, bad := range forbidden {
		if bad != "" && strings.Contains(logs, bad) {
			t.Errorf("log leaks %q:\n%s", bad, logs)
		}
	}
	if st := f.u.Status(); st.Failure == nil || st.Failure.Category != "access_denied" {
		t.Errorf("status = %+v", st.Failure)
	}
}

// The whole path, scheduler, presses and uploader joined by the hooks, on a real
// database: a boot only lists the bucket, then the first pass writes the day's dump
// and it goes up; "Cadangkan sekarang"
// on an unchanged fund says nothing is new and sends nothing; after the fund changes
// the same press writes a manual dump on the same day and sends it.
func TestSchedulerAndUploaderTogetherServeTheButton(t *testing.T) {
	sqlDB := newTestDB(t)
	uploadsDir := t.TempDir()
	buildFixture(t, sqlDB, uploadsDir)
	f := newUpFixture(t)
	presses := NewPresses()
	clk, sched := quietSchedule()

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		runSchedulerOn(ctx, sched, sqlDB, uploadsDir, f.dir, testDiscardLogger(), SchedulerHooks{Presses: presses, AfterTick: f.u.AfterTick})
	}()
	go func() { defer wg.Done(); f.u.Run(ctx) }()
	t.Cleanup(func() { cancel(); wg.Wait() })

	idle := func() bool { st := f.u.Status(); return !st.Running && !st.Pending }
	// The boot: the bucket is listed and nothing is written or sent before the pass.
	f.u.ListAtBoot()
	waitFor(t, func() bool { return f.remote.lists() == 1 && idle() }, "the boot listing")
	if n := len(f.remote.putKeys()); n != 0 {
		t.Fatalf("uploads at boot = %d, want none: uploads wait for the first pass", n)
	}
	if dumps, err := ListDumps(f.dir); err != nil || len(dumps) != 0 {
		t.Fatalf("dumps at boot = %v, %v, want none", dumps, err)
	}
	clk.pass(t)
	waitFor(t, func() bool { return len(f.remote.putKeys()) == 1 && idle() }, "the first pass's dump to go up")
	if !f.u.Status().LastOffsiteAt.Equal(newestUploadableWhen(t, f.dir)) {
		t.Errorf("LastOffsiteAt = %v, want the dump just sent", f.u.Status().LastOffsiteAt)
	}

	out, err := presses.Press(ctx, f.u.PressRequested)
	if err != nil || out.Wrote || out.Dump.Kind != KindScheduled {
		t.Fatalf("press on an unchanged fund = %+v, %v, want nothing written and the daily dump", out, err)
	}
	waitFor(t, func() bool { st := f.u.Status(); return !st.Pending && st.Button != nil }, "the first answer")
	if st := f.u.Status(); st.Button.Kind != ResultNothingNew || len(f.remote.putKeys()) != 1 {
		t.Fatalf("unchanged fund: button %+v, uploads %v, want nothing new and nothing sent", st.Button, f.remote.putKeys())
	}
	if n := dumpsOfKind(t, f.dir, KindManual); len(n) != 0 {
		t.Fatalf("the press on an unchanged fund wrote a dump: %v", n)
	}

	changeFund(t, sqlDB)
	out, err = presses.Press(ctx, f.u.PressRequested)
	if err != nil || !out.Wrote || out.Dump.Kind != KindManual {
		t.Fatalf("press on a changed fund = %+v, %v, want a manual dump", out, err)
	}
	// The press armed its tick through PressRequested, which set pending and cleared
	// the old answer before the tick ran. By the time Press returns, AfterTick has
	// already handed the new dump to the uploader, and against the in-memory bucket
	// that upload may have finished too: so this run's answer may already be in.
	// What must never be here is the previous press's "nothing new".
	if st := f.u.Status(); st.Pending {
		if st.Button != nil {
			t.Errorf("pending with an answer still showing: %+v (button %+v)", st, *st.Button)
		}
	} else if st.Button == nil || st.Button.Kind != ResultUploadedFresh {
		t.Errorf("the press returned with the old answer, not pending and not this run's: %+v", st)
	}
	waitFor(t, func() bool {
		st := f.u.Status()
		return !st.Pending && st.Button != nil && st.Button.Kind == ResultUploadedFresh
	}, "the second answer")
	if n := dumpsOfKind(t, f.dir, KindManual); len(n) != 1 {
		t.Errorf("manual dumps = %v, want the one the press wrote", n)
	}
	if got := f.remote.putKeys(); len(got) != 2 || got[1] != f.key(out.Dump.Name, 1) {
		t.Errorf("uploads = %v, want the manual dump sent", got)
	}
}

func newestUploadableWhen(t *testing.T, dir string) time.Time {
	t.Helper()
	// The real clock, since the scheduler names its dumps by it: one dated after a fixed
	// "now" counts as future-dated and is skipped.
	at, ok := NewestUploadableDump(dir, time.Now())
	if !ok {
		t.Fatal("no uploadable dump")
	}
	return at
}

// changeFund posts one more transaction through the queries, so the next change
// hash differs (the pattern dumps_test.go uses).
func changeFund(t *testing.T, sqlDB *sql.DB) {
	t.Helper()
	ctx := context.Background()
	q := store.New(sqlDB)
	funds, err := q.ListFunds(ctx)
	if err != nil || len(funds) != 1 {
		t.Fatalf("ListFunds = %v, %v", funds, err)
	}
	accounts, _ := q.ListAccountsByFund(ctx, funds[0].ID)
	purposes, _ := q.ListPurposesByFund(ctx, funds[0].ID)
	if _, err := q.CreateTransaction(ctx, store.CreateTransactionParams{
		FundID: funds[0].ID, AccountID: accounts[0].ID, PurposeID: purposes[0].ID, Direction: "in", Amount: 4321,
		OccurredOn: "2026-09-30", Kind: "normal", CreatedAt: 1700000950,
	}); err != nil {
		t.Fatalf("CreateTransaction: %v", err)
	}
}

// A local failure of the press's own tick (the integrity check refused, the write
// failed) is the button's failure, category other, and never the off-site failure
// line: the run itself went fine, and "nothing new" would be a lie.
func TestAFailedDumpWriteAnswersTheButtonFailedAndLeavesTheOffsiteLineAlone(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	f.inBucket(f.daily(1, "aaaaaaaaaaaa"), 1)

	f.press()
	f.pressTickEnded(TickResult{Err: errors.New("integrity check failed")})
	f.run()

	st := f.u.Status()
	if st.Pending || st.Button == nil || st.Button.Kind != ResultFailed || st.Button.Category != string(offsite.CategoryOther) {
		t.Fatalf("button = %+v, want failed other", st.Button)
	}
	if st.Failure != nil {
		t.Errorf("a local dump failure reached the off-site failure line: %+v", st.Failure)
	}
	if st.LastOffsiteAt.IsZero() {
		t.Error("the run's own findings were thrown away")
	}

	// The error belongs to that press alone: the next press starts clean.
	f.press()
	f.pressTickEnded(TickResult{})
	f.run()
	if st := f.u.Status(); st.Button == nil || st.Button.Kind != ResultNothingNew {
		t.Errorf("the next press = %+v, want nothing_new (the old error was carried over)", st.Button)
	}
}

// A tick error on an ordinary tick, before the press, never reaches it either.
func TestAnOrdinaryTicksErrorIsNotTheButtons(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	f.inBucket(f.daily(1, "aaaaaaaaaaaa"), 1)
	f.u.AfterTick(TickResult{Err: errors.New("boom")}) // an hourly tick, no press yet

	f.press()
	f.pressTickEnded(TickResult{})
	f.run()

	if st := f.u.Status(); st.Button == nil || st.Button.Kind != ResultNothingNew {
		t.Errorf("button = %+v, want nothing_new", st.Button)
	}
}

// An hourly run that was already in flight when the button was pressed and sent the
// backlog still makes the answer "sent": uploads are counted from the press, by
// whichever run makes them, so the answering run's own empty queue is not "nothing new".
func TestUploadsByARunInFlightAtThePressCountForTheAnswer(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	f.daily(1, "aaaaaaaaaaaa")
	inPut := make(chan struct{})
	release := make(chan struct{})
	f.remote.putFn = func(context.Context, string, io.ReaderAt, int64) error {
		close(inPut)
		<-release
		return nil
	}
	done := make(chan struct{})
	go func() { f.run(); close(done) }() // the hourly run
	<-inPut

	f.press() // pressed while it uploads
	close(release)
	<-done
	if st := f.u.Status(); !st.Pending || st.Button != nil {
		t.Fatalf("the hourly run answered the press: %+v", st)
	}

	f.pressTickEnded(TickResult{})
	f.run()

	if st := f.u.Status(); st.Button == nil || st.Button.Kind != ResultUploadedExisting {
		t.Errorf("button = %+v, want (b) uploaded_existing", st.Button)
	}
}

// ...but a backlog sent before the press does not.
func TestUploadsBeforeThePressDoNotCountForTheAnswer(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	f.daily(1, "aaaaaaaaaaaa")
	f.run() // uploads it

	f.press()
	f.pressTickEnded(TickResult{})
	f.run()

	if st := f.u.Status(); st.Button == nil || st.Button.Kind != ResultNothingNew {
		t.Errorf("button = %+v, want (a) nothing_new", st.Button)
	}
}

// A press the tick wrote a dump for, answered by a run that failed, is a failure,
// not "sent": the fresh dump is local and the next tick retries.
func TestAFreshDumpThatDidNotLandAnswersFailed(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	f.inBucket(f.daily(1, "aaaaaaaaaaaa"), 1)
	f.remote.putFn = func(context.Context, string, io.ReaderAt, int64) error { return accessDenied() }

	f.press()
	f.dump(jakartaTime(2026, 10, 1, 15, 0, 0), KindScheduled, "bbbbbbbbbbbb")
	f.pressTickEnded(TickResult{WroteDump: true})
	f.run()

	if st := f.u.Status(); st.Button == nil || st.Button.Kind != ResultFailed || st.Button.Category != "access_denied" {
		t.Errorf("button = %+v", st.Button)
	}
}

// A panic in the run that was answering a press answers it failed/other and frees
// the button; the next run goes on as normal.
func TestAPanicInTheAnsweringRunAnswersTheButtonFailed(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	f.daily(1, "aaaaaaaaaaaa")
	good := f.u.cfg.NewStore
	f.u.cfg.NewStore = func(offsite.Config) (offsite.Store, error) { panic("boom") }

	f.press()
	f.pressTickEnded(TickResult{})
	f.run()

	st := f.u.Status()
	if st.Running || st.Pending || st.Button == nil || st.Button.Kind != ResultFailed || st.Button.Category != "other" {
		t.Fatalf("after a panicking run: %+v button=%+v", st, st.Button)
	}
	if !strings.Contains(f.logs.String(), "off-site upload run panicked") {
		t.Errorf("the panic was not logged: %s", f.logs.String())
	}

	f.u.cfg.NewStore = good
	f.run()
	if got := f.remote.putKeys(); len(got) != 1 {
		t.Errorf("the run after the panic uploaded %v", got)
	}
}

// A panic in a run that was not answering leaves the press waiting for its own.
func TestAPanicInAnotherRunLeavesThePressPending(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	f.daily(1, "aaaaaaaaaaaa")
	good := f.u.cfg.NewStore
	f.u.cfg.NewStore = func(offsite.Config) (offsite.Store, error) { panic("boom") }

	f.press() // its tick has not ended
	f.run()
	if st := f.u.Status(); !st.Pending || st.Button != nil {
		t.Fatalf("an unrelated run's panic touched the press: %+v", st)
	}

	f.u.cfg.NewStore = good
	f.pressTickEnded(TickResult{})
	f.run()
	if st := f.u.Status(); st.Pending || st.Button == nil || st.Button.Kind != ResultUploadedExisting {
		t.Errorf("the press's own run: %+v button=%+v", st, st.Button)
	}
}

// A bucket-only change drops what was learned about the old bucket at once, and a
// failing listing of the new one cannot bring the old one's instant back.
func TestSettingsChangedDropsTheOldDestinationsStatusAtOnce(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	f.inBucket(f.daily(1, "aaaaaaaaaaaa"), 1)
	f.run()
	if f.u.Status().LastOffsiteAt.IsZero() {
		t.Fatal("setup: nothing known")
	}
	f.remote.listErr = &offsite.Error{Op: "ListObjectsV2", Category: offsite.CategoryCannotConnect}
	f.run()
	if f.u.Status().Failure == nil {
		t.Fatal("setup: no failure")
	}

	f.set(func(s *offsite.Settings) { s.Bucket = "another-bucket" })
	f.mu.Lock()
	changed := f.settings
	f.mu.Unlock()
	f.u.SettingsChanged(changed)

	st := f.u.Status()
	if !st.LastOffsiteAt.IsZero() || st.Failure != nil || st.Button != nil || st.Pending {
		t.Fatalf("status right after the change = %+v, want blank", st)
	}
	if len(f.u.wake) != 1 {
		t.Error("a run was not signalled")
	}
	<-f.u.wake

	f.run() // the new bucket's listing fails
	if st := f.u.Status(); !st.LastOffsiteAt.IsZero() {
		t.Errorf("LastOffsiteAt = %v after a failing listing of the new bucket, want absent", st.LastOffsiteAt)
	}
}

// The same when the file changed without the handler telling anyone (a restore of
// the settings, a second process): the run re-checks at its start.
func TestARunNoticesAChangedDestinationAtItsStart(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	f.inBucket(f.daily(1, "aaaaaaaaaaaa"), 1)
	f.run()
	f.set(func(s *offsite.Settings) { s.Region = "eu-central-1" })
	f.remote.listErr = &offsite.Error{Op: "ListObjectsV2", Category: offsite.CategoryCannotConnect}

	f.run()

	st := f.u.Status()
	if !st.LastOffsiteAt.IsZero() || st.Failure == nil || !st.Failure.Since.Equal(st.Failure.At) {
		t.Errorf("status = %+v, want the old region's instant gone and a fresh failure streak", st)
	}
}

// A removal blanks the status on the spot and signals a run (which finds the feature
// off). A press that was pending is not left waiting: it is told it failed, category
// other (ADR-056's finaliser), and the press tick that ends afterwards answers nothing.
func TestSettingsChangedByARemovalBlanksTheStatusAndFreesAPendingPress(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	f.inBucket(f.daily(1, "aaaaaaaaaaaa"), 1)
	f.run()
	f.press()
	f.mu.Lock()
	saved := f.settings
	f.mu.Unlock()
	f.set(func(s *offsite.Settings) { *s = offsite.Settings{KeyGeneration: 1} })

	f.u.SettingsChanged(offsite.Settings{KeyGeneration: 1})

	// With nothing set any more the press is dropped, not answered (ADR-056, settled
	// with Afloat): the status is blank, the button included.
	if st := f.u.Status(); !st.LastOffsiteAt.IsZero() || st.Pending || st.Failure != nil || st.Button != nil {
		t.Errorf("status after a removal = %+v, want blank", st)
	}
	// A removal signals no run (ADR-057 section 5): there is nothing to try.
	if len(f.u.wake) != 0 {
		t.Error("a removal signalled a run")
	}
	f.pressTickEnded(TickResult{})
	f.run()
	if st := f.u.Status(); st.Pending || st.Button != nil {
		t.Errorf("a stale press answered after the removal: %+v", st)
	}

	// Setting off-site up again starts clean: no answer left over from before.
	f.set(func(s *offsite.Settings) { *s = saved })
	f.u.SettingsChanged(saved)
	if st := f.u.Status(); st.Pending || st.Button != nil {
		t.Errorf("status right after setting up again = %+v, want no button", st)
	}
}

// A save that changes nothing about the destination keeps the status, and still
// signals a run (a corrected key is tried now).
func TestSettingsChangedWithTheSameDestinationKeepsTheStatus(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	f.inBucket(f.daily(1, "aaaaaaaaaaaa"), 1)
	f.run()
	f.mu.Lock()
	same := f.settings
	f.mu.Unlock()
	same.SecretKey = "a-corrected-secret"
	same.Passphrase = upPassphrase

	f.u.SettingsChanged(same)

	if f.u.Status().LastOffsiteAt.IsZero() {
		t.Error("an unchanged destination lost its status")
	}
	if len(f.u.wake) != 1 {
		t.Error("a run was not signalled")
	}
}

// A run whose settings are replaced while it runs must not write what it learned
// about the old destination into the new state.
func TestARunStraddlingASettingsChangeDiscardsItsFindings(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	f.daily(1, "aaaaaaaaaaaa")
	inPut := make(chan struct{})
	release := make(chan struct{})
	f.remote.putFn = func(context.Context, string, io.ReaderAt, int64) error {
		close(inPut)
		<-release
		return nil
	}
	done := make(chan struct{})
	go func() { f.run(); close(done) }()
	<-inPut

	f.set(func(s *offsite.Settings) { s.Bucket = "another-bucket" })
	f.mu.Lock()
	changed := f.settings
	f.mu.Unlock()
	f.u.SettingsChanged(changed)
	close(release)
	<-done

	if st := f.u.Status(); !st.LastOffsiteAt.IsZero() || st.Failure != nil {
		t.Errorf("the old destination's run wrote into the new status: %+v", st)
	}
}

// The refresh (ADR-056, "Keep the bucket's newest copy fresh"): when the newest local
// dump's object is more than 7 days old by LastModified, against the server's clock,
// the run uploads it again under the same name. Nothing is refreshed before that.
func TestCatchUpRefreshesTheNewestCopyOnlyPastSevenDays(t *testing.T) {
	t.Parallel()
	now := jakartaTime(2026, 10, 20, 12, 0, 0)
	for _, tc := range []struct {
		name    string
		age     time.Duration
		refresh bool
	}{
		{"six days", 6 * 24 * time.Hour, false},
		{"exactly seven days", 7 * 24 * time.Hour, false},
		{"eight days", 8 * 24 * time.Hour, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newUpFixture(t)
			f.clockAt(now)
			newest := f.daily(3, "cccccccccccc")
			f.inBucketAt(newest, 1, now.Add(-tc.age))

			f.run()

			want := []string(nil)
			if tc.refresh {
				want = []string{f.key(newest, 1)}
			}
			if got := f.remote.putKeys(); !slices.Equal(got, want) {
				t.Errorf("Put = %v, want %v", got, want)
			}
			f.noTemps()
			if st := f.u.Status(); st.Failure != nil || !st.LastOffsiteAt.Equal(jakartaTime(2026, 10, 3, 3, 0, 0)) {
				t.Errorf("status = %+v, want no failure and last_offsite_at from the name", st)
			}
		})
	}
}

// Only the newest local dump is refreshed, whatever its kind; an older stale object is
// left to the lifecycle rule, and a manual dump is the newest when it is.
func TestTheRefreshIsOfTheNewestLocalDumpOnly(t *testing.T) {
	t.Parallel()
	now := jakartaTime(2026, 10, 20, 12, 0, 0)
	f := newUpFixture(t)
	f.clockAt(now)
	old := f.daily(1, "aaaaaaaaaaaa")
	manual := f.dump(jakartaTime(2026, 10, 2, 15, 0, 0), KindManual, "bbbbbbbbbbbb")
	stale := now.Add(-30 * 24 * time.Hour)
	f.inBucketAt(old, 1, stale)
	f.inBucketAt(manual, 1, stale)

	f.run()

	if got, want := f.remote.putKeys(), []string{f.key(manual, 1)}; !slices.Equal(got, want) {
		t.Errorf("Put = %v, want only the newest (the manual dump) refreshed: %v", got, want)
	}
}

// A refresh is not an upload for the button: a press answered by a run that only
// refreshed is still (a), nothing new.
func TestARefreshOnlyRunAnswersNothingNew(t *testing.T) {
	t.Parallel()
	now := jakartaTime(2026, 10, 20, 12, 0, 0)
	f := newUpFixture(t)
	f.clockAt(now)
	newest := f.daily(3, "cccccccccccc")
	f.inBucketAt(newest, 1, now.Add(-9*24*time.Hour))

	f.press()
	f.pressTickEnded(TickResult{})
	f.run()

	if got := f.remote.putKeys(); len(got) != 1 {
		t.Fatalf("Put = %v, want the refresh", got)
	}
	if st := f.u.Status(); st.Pending || st.Button == nil || st.Button.Kind != ResultNothingNew {
		t.Errorf("button = %+v, want (a) nothing_new", st.Button)
	}
}

// A failed refresh is a failed run, with the normal categories and failure line.
func TestAFailedRefreshIsAFailedRun(t *testing.T) {
	t.Parallel()
	now := jakartaTime(2026, 10, 20, 12, 0, 0)
	f := newUpFixture(t)
	f.clockAt(now)
	newest := f.daily(3, "cccccccccccc")
	f.inBucketAt(newest, 1, now.Add(-9*24*time.Hour))
	f.remote.putFn = func(context.Context, string, io.ReaderAt, int64) error { return accessDenied() }

	f.press()
	f.pressTickEnded(TickResult{})
	f.run()

	st := f.u.Status()
	if st.Failure == nil || st.Failure.Category != string(offsite.CategoryAccessDenied) {
		t.Errorf("failure = %+v, want access_denied", st.Failure)
	}
	if st.Button == nil || st.Button.Kind != ResultFailed || st.Button.Category != string(offsite.CategoryAccessDenied) {
		t.Errorf("button = %+v, want failed access_denied", st.Button)
	}
	f.noTemps()
}

// An object with no LastModified (a provider that omits it) is left alone, not
// refreshed on every run; and a dump that was just uploaded is not refreshed on top.
func TestNoRefreshWithoutALastModifiedOrRightAfterAnUpload(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	f.clockAt(jakartaTime(2026, 10, 20, 12, 0, 0))
	f.inBucket(f.daily(3, "cccccccccccc"), 1) // listed, LastModified zero
	f.run()
	if got := f.remote.putKeys(); len(got) != 0 {
		t.Errorf("Put = %v for an object with no LastModified", got)
	}

	g := newUpFixture(t)
	g.clockAt(jakartaTime(2026, 10, 20, 12, 0, 0))
	g.daily(3, "cccccccccccc")
	g.run()
	if got := g.remote.putKeys(); len(got) != 1 {
		t.Errorf("Put = %v, want the one upload and no refresh on top of it", got)
	}
}

// Manual dumps upload like daily ones; pre-restore dumps never do.
func TestManualDumpsUploadAndPreRestoreDumpsDoNot(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	manual := f.dump(jakartaTime(2026, 10, 2, 15, 0, 0), KindManual, "bbbbbbbbbbbb")
	f.dump(jakartaTime(2026, 10, 3, 15, 0, 0), KindPreRestore, "cccccccccccc")

	f.run()

	if got, want := f.remote.putKeys(), []string{f.key(manual, 1)}; !slices.Equal(got, want) {
		t.Errorf("Put = %v, want only the manual dump: %v", got, want)
	}
	if got := f.u.Status().LastOffsiteAt; !got.Equal(jakartaTime(2026, 10, 2, 15, 0, 0)) {
		t.Errorf("LastOffsiteAt = %v, want the manual dump's instant", got)
	}
}

// A name dated later than the app's clock cannot make the status claim a backup newer
// than now, whether the object is in the bucket already or is uploaded by the run. The
// dump itself still goes up.
func TestAFutureDatedNameNeverMovesLastOffsiteAtPastNow(t *testing.T) {
	t.Parallel()
	now := jakartaTime(2026, 10, 2, 12, 0, 0)
	f := newUpFixture(t)
	f.clockAt(now)
	sane := f.daily(1, "aaaaaaaaaaaa")
	f.inBucket(sane, 1)
	futureLocal := f.dump(jakartaTime(2026, 10, 20, 3, 0, 0), KindScheduled, "bbbbbbbbbbbb")
	futureRemote := f.dump(jakartaTime(2026, 11, 1, 3, 0, 0), KindManual, "cccccccccccc")
	f.inBucket(futureRemote, 1)

	f.run()

	if got, want := f.remote.putKeys(), []string{f.key(futureLocal, 1)}; !slices.Equal(got, want) {
		t.Errorf("Put = %v, want the future-dated local dump still uploaded: %v", got, want)
	}
	if got := f.u.Status().LastOffsiteAt; !got.Equal(jakartaTime(2026, 10, 1, 3, 0, 0)) {
		t.Errorf("LastOffsiteAt = %v, want the newest name that is not later than now", got)
	}
	// ...and the listing still shows it for restore.
	if rows := LatestRemoteDumps([]offsite.ObjectInfo{{Key: f.key(futureRemote, 1)}}); len(rows) != 1 {
		t.Errorf("the future-dated dump is not listed for restore: %v", rows)
	}
}

// The finaliser (ADR-056): a run that was to answer a press and could not read the
// settings, found them unusable, or lost its destination mid-run answers it failed,
// category other. pending never sticks.
func TestARunThatCannotAnswerAPressAnswersItFailedOther(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		set  func(f *upFixture)
	}{
		{"unreadable settings", func(f *upFixture) { f.loadErr = errors.New("disk on fire") }},
		{"an unusable settings file", func(f *upFixture) {
			f.settings, f.loadErr = offsite.Settings{}, fmt.Errorf("x: %w", offsite.ErrInvalidSettings)
		}},
		{"settings removed", func(f *upFixture) { f.settings = offsite.Settings{KeyGeneration: 1} }},
		{"destination removed, passphrase kept", func(f *upFixture) {
			f.settings = offsite.Settings{Passphrase: "correct horse battery", KeyGeneration: 1}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newUpFixture(t)
			f.daily(1, "aaaaaaaaaaaa")
			f.press()
			f.pressTickEnded(TickResult{})
			tc.set(f)

			f.run()

			st := f.u.Status()
			if st.Pending || st.Running || st.Button == nil || st.Button.Kind != ResultFailed || st.Button.Category != string(offsite.CategoryOther) {
				t.Errorf("status = %+v button = %+v, want not pending and failed other", st, st.Button)
			}
		})
	}
}

// A Save that moves the destination while the answering run is in flight answers the
// press failed/other on the spot; the run, finding itself stale, writes nothing over it.
func TestASaveMidRunAnswersThePressAndTheStaleRunWritesNothing(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	f.daily(1, "aaaaaaaaaaaa")
	inPut := make(chan struct{})
	release := make(chan struct{})
	f.remote.putFn = func(context.Context, string, io.ReaderAt, int64) error {
		close(inPut)
		<-release
		return nil
	}
	f.press()
	f.pressTickEnded(TickResult{})
	done := make(chan struct{})
	go func() { f.run(); close(done) }()
	<-inPut

	f.set(func(s *offsite.Settings) { s.Bucket = "another-bucket" })
	f.mu.Lock()
	changed := f.settings
	f.mu.Unlock()
	f.u.SettingsChanged(changed)
	close(release)
	<-done

	st := f.u.Status()
	if st.Pending || st.Running || st.Button == nil || st.Button.Kind != ResultFailed || st.Button.Category != string(offsite.CategoryOther) {
		t.Errorf("status = %+v button = %+v, want the press answered failed other", st, st.Button)
	}
	if !st.LastOffsiteAt.IsZero() || st.Failure != nil {
		t.Errorf("the stale run wrote into the new destination's status: %+v", st)
	}
}

// Press 2 armed while press 1's tick was still running (ADR-056): that tick's end is
// not press 2's. The uploader ignores it, so press 2 is answered from its own tick, by a
// run that starts after it.
func TestTheUploaderIgnoresAStaleTicksAfterTickAndAnswersTheSecondPressFromItsOwn(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	f.inBucket(f.daily(1, "aaaaaaaaaaaa"), 1)

	f.press() // press 1 arms, and its tick begins
	f.press() // press 2 arms while that tick runs
	if f.pressID != 2 {
		t.Fatalf("setup: pressID = %d", f.pressID)
	}

	// Press 1's tick ends, having seen the fund as it was: nothing written.
	f.u.AfterTick(TickResult{Press: true, PressID: 1})
	f.run()
	if st := f.u.Status(); !st.Pending || st.Button != nil {
		t.Fatalf("press 1's tick answered press 2: pending=%v button=%+v, want still pending", st.Pending, st.Button)
	}
	if len(f.remote.putKeys()) != 0 {
		t.Fatalf("uploads = %v", f.remote.putKeys())
	}

	// Press 2's own tick writes the entry made meanwhile, and the next run answers (c).
	f.dump(jakartaTime(2026, 10, 1, 15, 0, 0), KindManual, "bbbbbbbbbbbb")
	f.pressTickEnded(TickResult{WroteDump: true})
	f.run()
	if st := f.u.Status(); st.Pending || st.Button == nil || st.Button.Kind != ResultUploadedFresh {
		t.Errorf("press 2 from its own tick: pending=%v button=%+v, want (c) uploaded_fresh", st.Pending, st.Button)
	}
}

// The same when the stale tick's end arrives after the second press's own tick has been
// answered for: it changes nothing.
func TestAStaleTicksAfterTickArrivingLateChangesNothing(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	f.inBucket(f.daily(1, "aaaaaaaaaaaa"), 1)
	f.press()
	f.press()
	f.pressTickEnded(TickResult{})
	f.run()
	answered := *f.u.Status().Button

	f.u.AfterTick(TickResult{Press: true, PressID: 1, WroteDump: true})
	f.run()
	if st := f.u.Status(); st.Pending || st.Button == nil || *st.Button != answered {
		t.Errorf("a stale tick end moved the answer: %+v", st.Button)
	}
}

// A re-arm keeps what the earlier presses did (ADR-056, settled with Afloat): press 1's
// tick wrote a dump, press 2 re-armed before any run answered, and press 2's own tick
// found nothing new. The answer is still (c), whichever order press 1's tick ended in.
func TestARearmKeepsTheDumpAnEarlierPressWrote(t *testing.T) {
	t.Parallel()
	for _, endsAfterRearm := range []bool{false, true} {
		f := newUpFixture(t)
		f.inBucket(f.daily(1, "aaaaaaaaaaaa"), 1)
		f.press()
		f.dump(jakartaTime(2026, 10, 1, 15, 0, 0), KindManual, "bbbbbbbbbbbb")
		if !endsAfterRearm {
			f.pressTickEnded(TickResult{WroteDump: true})
		}
		f.press()
		if endsAfterRearm {
			f.u.AfterTick(TickResult{Press: true, PressID: 1, WroteDump: true})
		}
		f.pressTickEnded(TickResult{})
		f.run()
		if st := f.u.Status(); st.Pending || st.Button == nil || st.Button.Kind != ResultUploadedFresh {
			t.Errorf("endsAfterRearm=%v: pending=%v button=%+v, want (c) uploaded_fresh", endsAfterRearm, st.Pending, st.Button)
		}
	}
}

// The refresh skips a dump dated later than now (ADR-056, the same clamp as
// last_offsite_at): the newest dump not in the future is the one kept fresh.
func TestTheRefreshSkipsAFutureDatedDump(t *testing.T) {
	t.Parallel()
	now := jakartaTime(2026, 10, 20, 12, 0, 0)
	f := newUpFixture(t)
	f.clockAt(now)
	current := f.daily(2, "aaaaaaaaaaaa")
	future := f.dump(jakartaTime(2026, 11, 30, 12, 0, 0), KindManual, "cccccccccccc")
	stale := now.Add(-30 * 24 * time.Hour)
	f.inBucketAt(current, 1, stale)
	f.inBucketAt(future, 1, stale)

	f.run()

	if got, want := f.remote.putKeys(), []string{f.key(current, 1)}; !slices.Equal(got, want) {
		t.Errorf("Put = %v, want the newest dump not in the future refreshed: %v", got, want)
	}
}

// Held (the Cadangan list's "di server ini dan di luar"): the listing's names under the
// current generation, plus the run's own uploads.
func TestHeldFollowsTheListingAndTheOwnUploads(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	listed := f.daily(1, "aaaaaaaaaaaa")
	old := f.daily(2, "bbbbbbbbbbbb")
	fresh := f.daily(3, "cccccccccccc")
	f.inBucket(listed, 1)
	f.inBucket(old, 2) // held only under another generation: this run uploads it under k1

	if f.u.Held(listed) {
		t.Fatal("Held before the first listing = true, want false (a restart)")
	}
	f.run()
	if !f.u.Held(listed) {
		t.Errorf("Held(%s) = false after a listing that has it under the current generation", listed)
	}
	if !f.u.Held(fresh) || !f.u.Held(old) {
		t.Errorf("Held for the dumps this run uploaded = %v, %v, want true (uploaded under k1)", f.u.Held(fresh), f.u.Held(old))
	}
	if f.u.Held("uruni-never-listed.zip") {
		t.Error("Held of an unknown name = true")
	}
}

func TestHeldIsFalseForADumpHeldOnlyUnderAnOlderGeneration(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	name := f.daily(1, "aaaaaaaaaaaa")
	f.inBucket(name, 1)
	f.set(func(s *offsite.Settings) { s.KeyGeneration = 2 })
	f.remote.putFn = func(context.Context, string, io.ReaderAt, int64) error { return accessDenied() }

	f.run() // lists under k2 (nothing there); the upload fails

	if f.u.Held(name) {
		t.Error("Held = true for a dump the bucket holds only under k1, with the settings at k2")
	}
}

func TestHeldIsKeptWhenALaterListingFailsAndDroppedOnADestinationChange(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	name := f.daily(1, "aaaaaaaaaaaa")
	f.inBucket(name, 1)
	f.run()
	f.remote.mu.Lock()
	f.remote.listErr = accessDenied()
	f.remote.mu.Unlock()
	f.run()
	if !f.u.Held(name) {
		t.Error("a failed listing dropped what the last good one knew")
	}

	other := f.settings
	other.Bucket = "another-bucket"
	f.u.SettingsChanged(other)
	if f.u.Held(name) {
		t.Error("Held = true after the destination changed")
	}
}

func TestHeldIsFalseWithOffsiteOff(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	name := f.daily(1, "aaaaaaaaaaaa")
	f.inBucket(name, 1)
	f.run()
	f.set(func(s *offsite.Settings) { *s = offsite.Settings{} })
	f.run()
	if f.u.Held(name) {
		t.Error("Held = true with off-site backups switched off")
	}
}

// ADR-057 renamed the scheduled kind's file word and moved new names to UTC. What a live
// bucket holds, and what a live server's backup directory holds, still carries the old
// words and zone tokens, and nothing may be uploaded again because of the rename: a local
// dump matches its remote object by its own file name, whichever form that name has.
func TestAnOldNamedRemoteObjectIsHeldAndNotUploadedAgain(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	// The literal names an earlier version wrote: a WIB "daily" (no token), a WITA one, a
	// pre-restore (which never uploads) and a manual one.
	wib := writeLegacy(t, f, "uruni-20260930-233000-daily-fv2-aaaaaaaaaaaa.zip")
	wita := writeLegacy(t, f, "uruni-20261001-233000-utc8-daily-fv2-bbbbbbbbbbbb.zip")
	manual := writeLegacy(t, f, "uruni-20261002-003000-utc9-manual-fv2-cccccccccccc.zip")
	pre := writeLegacy(t, f, "uruni-20261002-010000-pre-restore-fv2-dddddddddddd.zip")
	fresh := f.dump(time.Date(2026, 10, 3, 5, 0, 0, 0, time.UTC), KindScheduled, "eeeeeeeeeeee") // a new UTC "scheduled" name

	// The bucket holds the first two under their old keys, spelled out in full.
	f.remote.mu.Lock()
	f.remote.keys = append(f.remote.keys,
		"uruni-20260930-233000-daily-fv2-aaaaaaaaaaaa.k1.zip.age",
		"uruni-20261001-233000-utc8-daily-fv2-bbbbbbbbbbbb.k1.zip.age",
	)
	f.remote.mu.Unlock()

	if f.u.Held(wib) {
		t.Fatal("Held before the first listing = true, want false")
	}
	f.run()

	// Only what the bucket lacks goes: the manual dump and the new name, newest first, each
	// under the key its own name builds.
	want := []string{f.key(fresh, 1), f.key(manual, 1)}
	if got := f.remote.putKeys(); !slices.Equal(got, want) {
		t.Errorf("Put = %v, want %v (nothing re-uploaded for the rename)", got, want)
	}
	for _, name := range []string{wib, wita, manual, fresh} {
		if !f.u.Held(name) {
			t.Errorf("Held(%s) = false, want true", name)
		}
	}
	if f.u.Held(pre) {
		t.Errorf("Held(%s) = true for a pre-restore dump, which never uploads", pre)
	}

	// A second run, the bucket now listing everything, uploads nothing.
	f.run()
	if got := f.remote.putKeys(); len(got) != 2 {
		t.Errorf("a second run uploaded again: %v", got)
	}
}

// An old-named dump the bucket lacks is uploaded under the key its own old name builds, so
// the uploader's remote key and what a later listing parses back agree.
func TestAnOldNamedLocalDumpUploadsUnderItsOwnNameAndIsHeldAfter(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	old := writeLegacy(t, f, "uruni-20260930-233000-utc8-daily-fv2-aaaaaaaaaaaa.zip")
	f.run()
	want := []string{"uruni-20260930-233000-utc8-daily-fv2-aaaaaaaaaaaa.k1.zip.age"}
	if got := f.remote.putKeys(); !slices.Equal(got, want) {
		t.Fatalf("Put = %v, want %v", got, want)
	}
	if !f.u.Held(old) {
		t.Errorf("Held(%s) = false after its upload", old)
	}
}

// The 7-day refresh is of the newest local dump, an old name included.
func TestTheRefreshReadsAnOldNamedNewestDump(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	now := time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)
	f.clockAt(now)
	old := writeLegacy(t, f, "uruni-20261003-100000-daily-fv2-aaaaaaaaaaaa.zip")
	f.inBucketAt(old, 1, now.Add(-8*24*time.Hour))
	f.run()
	if got, want := f.remote.putKeys(), []string{f.key(old, 1)}; !slices.Equal(got, want) {
		t.Errorf("Put = %v, want the refresh of %v", got, want)
	}
}

// writeLegacy writes a local dump under a literal name an earlier version wrote.
func writeLegacy(t *testing.T, f *upFixture, name string) string {
	t.Helper()
	if _, ok := parseDumpName(name); !ok {
		t.Fatalf("%q does not parse as a dump name", name)
	}
	if err := os.WriteFile(filepath.Join(f.dir, name), []byte("plain "+name), 0o600); err != nil {
		t.Fatal(err)
	}
	return name
}

// ADR-065: a dump that fails its proof is neither uploaded nor refreshed, and the
// run goes on with the others.
func TestADamagedDumpIsNeitherUploadedNorRefreshed(t *testing.T) {
	t.Parallel()
	now := jakartaTime(2026, 10, 20, 12, 0, 0)

	t.Run("upload", func(t *testing.T) {
		t.Parallel()
		f := newUpFixture(t)
		f.clockAt(now)
		older := f.daily(2, "aaaaaaaaaaaa")
		damaged := f.daily(3, "bbbbbbbbbbbb")
		f.u.cfg.Prove = func(name string) error {
			if name == damaged {
				return ErrDumpDamaged
			}
			return nil
		}
		f.run()
		if got, want := f.remote.putKeys(), []string{f.key(older, 1)}; !slices.Equal(got, want) {
			t.Errorf("Put = %v, want only the sound dump %v", got, want)
		}
		if st := f.u.Status(); st.Failure != nil {
			t.Errorf("status failure = %+v, want none: a skipped damaged dump is not a failed run", st.Failure)
		}
		f.noTemps()
	})

	t.Run("refresh", func(t *testing.T) {
		t.Parallel()
		f := newUpFixture(t)
		f.clockAt(now)
		newest := f.daily(3, "cccccccccccc")
		f.inBucketAt(newest, 1, now.Add(-8*24*time.Hour))
		f.u.cfg.Prove = func(string) error { return ErrDumpDamaged }
		f.run()
		if got := f.remote.putKeys(); len(got) != 0 {
			t.Errorf("Put = %v, want nothing put over the bucket's copy", got)
		}
		f.noTemps()
	})
}
