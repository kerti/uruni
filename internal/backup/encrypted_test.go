package backup

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/kerti/uruni/internal/offsite"
)

const encPassphrase = "a perfectly fine passphrase"

func encrypted(t *testing.T, plain []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := offsite.Encrypt(context.Background(), &buf, bytes.NewReader(plain), encPassphrase); err != nil {
		t.Fatalf("offsite.Encrypt() = %v, want no error", err)
	}
	return buf.Bytes()
}

func stagedFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("reading %s: %v", dir, err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// A real dump, encrypted and decrypted, is the dump byte for byte, and
// ParseUpload sees the same document it sees in the original.
func TestParseEncryptedUploadRoundTripsARealDump(t *testing.T) {
	t.Parallel()
	sqlDB := newTestDB(t)
	buildFixture(t, sqlDB, t.TempDir())

	var dump bytes.Buffer
	if _, err := Export(context.Background(), sqlDB, t.TempDir(), &dump); err != nil {
		t.Fatalf("Export() = %v, want no error", err)
	}
	plainPath := filepath.Join(t.TempDir(), "plain.zip")
	if err := os.WriteFile(plainPath, dump.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	want, err := ParseUpload(plainPath)
	if err != nil {
		t.Fatalf("ParseUpload(plain dump) = %v, want no error", err)
	}

	backupDir := t.TempDir()
	got, err := ParseEncryptedUpload(context.Background(), bytes.NewReader(encrypted(t, dump.Bytes())), encPassphrase, backupDir)
	if err != nil {
		t.Fatalf("ParseEncryptedUpload() = %v, want no error", err)
	}
	staged, err := os.ReadFile(got.StagingPath)
	if err != nil {
		t.Fatalf("reading the staged file: %v", err)
	}
	if !bytes.Equal(staged, dump.Bytes()) {
		t.Errorf("staged file = %d bytes, want the dump's %d bytes, identical", len(staged), dump.Len())
	}
	if !reflect.DeepEqual(got.Document, want.Document) {
		t.Errorf("ParseEncryptedUpload().Document differs from ParseUpload's on the plain dump")
	}
	if filepath.Dir(got.StagingPath) != backupDir {
		t.Errorf("StagingPath = %q, want it inside the backup dir %q", got.StagingPath, backupDir)
	}
	if names := stagedFiles(t, backupDir); len(names) != 1 || filepath.Join(backupDir, names[0]) != got.StagingPath {
		t.Errorf("backup dir holds %v, want only the returned staging file", names)
	}
}

// Every way in leaves nothing behind in the backup dir, and nothing reaches
// ParseUpload before the stream has ended cleanly (the not-a-zip case is the only
// one ParseUpload itself sees).
func TestParseEncryptedUploadRemovesTheStagingFileOnEveryFailure(t *testing.T) {
	t.Parallel()
	zipBytes := zipOf(t, minimalDocJSON(t, FormatVersion), nil)
	good := encrypted(t, zipBytes)

	flipped := bytes.Clone(good)
	flipped[len(flipped)-3] ^= 0x01

	cli18, err := os.ReadFile("../offsite/testdata/cli-default-wf18.age")
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		src  func() []byte
		pass string
		want error
	}{
		{"wrong passphrase", func() []byte { return good }, "not the passphrase", offsite.ErrWrongPassphrase},
		{"tampered", func() []byte { return flipped }, encPassphrase, offsite.ErrDamaged},
		{"truncated", func() []byte { return good[:len(good)-5] }, encPassphrase, offsite.ErrDamaged},
		{"not age at all", func() []byte { return zipBytes }, encPassphrase, offsite.ErrDamaged},
		{"work factor 18, as age -p makes", func() []byte { return cli18 }, "golden vector passphrase", offsite.ErrWorkFactor},
		{"decrypts, but is not a zip", func() []byte { return encrypted(t, []byte("not a zip")) }, encPassphrase, ErrMalformedBackup},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			got, err := ParseEncryptedUpload(context.Background(), bytes.NewReader(tc.src()), tc.pass, dir)
			if !errors.Is(err, tc.want) {
				t.Fatalf("ParseEncryptedUpload() = %v, want %v", err, tc.want)
			}
			if got.StagingPath != "" {
				t.Errorf("StagingPath = %q on a failure, want empty", got.StagingPath)
			}
			if names := stagedFiles(t, dir); len(names) != 0 {
				t.Errorf("backup dir holds %v after a failure, want nothing", names)
			}
		})
	}

	t.Run("the source fails halfway", func(t *testing.T) {
		dir := t.TempDir()
		boom := errors.New("connection reset")
		src := &failingReader{data: good[:len(good)/2], err: boom}
		if _, err := ParseEncryptedUpload(context.Background(), src, encPassphrase, dir); !errors.Is(err, boom) {
			t.Fatalf("ParseEncryptedUpload(source fails) = %v, want the source's error", err)
		}
		if names := stagedFiles(t, dir); len(names) != 0 {
			t.Errorf("backup dir holds %v after a failure, want nothing", names)
		}
	})

	t.Run("cancelled before it starts", func(t *testing.T) {
		dir := t.TempDir()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := ParseEncryptedUpload(ctx, bytes.NewReader(good), encPassphrase, dir); !errors.Is(err, context.Canceled) {
			t.Fatalf("ParseEncryptedUpload(cancelled) = %v, want context.Canceled", err)
		}
		if names := stagedFiles(t, dir); len(names) != 0 {
			t.Errorf("backup dir holds %v after a failure, want nothing", names)
		}
	})
}

type failingReader struct {
	data []byte
	err  error
}

func (f *failingReader) Read(p []byte) (int, error) {
	if len(f.data) == 0 {
		return 0, f.err
	}
	n := copy(p, f.data)
	f.data = f.data[n:]
	return n, nil
}

// endlessHeader is a valid age first line and scrypt stanza followed by body
// lines that never stop.
type endlessHeader struct {
	prefix *strings.Reader
	body   int64
}

func (e *endlessHeader) Read(p []byte) (int, error) {
	var n int
	if e.prefix.Len() > 0 {
		n, _ = e.prefix.Read(p)
	}
	for ; n < len(p); n++ {
		if e.body%65 == 64 {
			p[n] = '\n'
		} else {
			p[n] = 'A'
		}
		e.body++
	}
	return len(p), nil
}

// Serial on purpose, no t.Parallel: it shrinks a package-level upload cap.
func TestParseEncryptedUploadHonoursTheUploadCapOnBothSides(t *testing.T) {
	zipBytes := zipOf(t, minimalDocJSON(t, FormatVersion), nil)
	good := encrypted(t, zipBytes)

	orig := MaxUploadBytes
	t.Cleanup(func() { MaxUploadBytes = orig })

	t.Run("plaintext one byte over", func(t *testing.T) {
		dir := t.TempDir()
		MaxUploadBytes = int64(len(zipBytes)) - 1
		if _, err := ParseEncryptedUpload(context.Background(), bytes.NewReader(good), encPassphrase, dir); !errors.Is(err, offsite.ErrPlaintextTooLarge) {
			t.Fatalf("ParseEncryptedUpload(plaintext over the cap) = %v, want ErrPlaintextTooLarge", err)
		}
		if names := stagedFiles(t, dir); len(names) != 0 {
			t.Errorf("backup dir holds %v after a failure, want nothing", names)
		}
	})

	t.Run("plaintext exactly at the cap", func(t *testing.T) {
		MaxUploadBytes = int64(len(zipBytes))
		got, err := ParseEncryptedUpload(context.Background(), bytes.NewReader(good), encPassphrase, t.TempDir())
		if err != nil {
			t.Fatalf("ParseEncryptedUpload(plaintext at the cap) = %v, want no error", err)
		}
		if got.StagingPath == "" {
			t.Errorf("StagingPath is empty on success")
		}
	})

	t.Run("ciphertext past the limit", func(t *testing.T) {
		dir := t.TempDir()
		MaxUploadBytes = 10
		src := &endlessHeader{prefix: strings.NewReader("age-encryption.org/v1\n-> scrypt " + strings.Repeat("A", 22) + " 17\n")}
		done := make(chan error, 1)
		go func() {
			_, err := ParseEncryptedUpload(context.Background(), src, encPassphrase, dir)
			done <- err
		}()
		select {
		case err := <-done:
			if !errors.Is(err, offsite.ErrCiphertextTooLarge) {
				t.Fatalf("ParseEncryptedUpload(endless stream) = %v, want ErrCiphertextTooLarge", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("ParseEncryptedUpload(endless stream) did not stop")
		}
		if names := stagedFiles(t, dir); len(names) != 0 {
			t.Errorf("backup dir holds %v after a failure, want nothing", names)
		}
	})
}

func TestParseEncryptedUploadFailsCleanlyWhenTheBackupDirIsMissing(t *testing.T) {
	t.Parallel()
	missing := filepath.Join(t.TempDir(), "nope")
	if _, err := ParseEncryptedUpload(context.Background(), bytes.NewReader(nil), encPassphrase, missing); err == nil {
		t.Fatalf("ParseEncryptedUpload(missing dir) = nil, want an error")
	}
}
