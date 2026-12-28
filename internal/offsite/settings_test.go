package offsite

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const goodPassphrase = "correct horse battery"

func goodSettings() Settings {
	return Settings{
		Endpoint:      "https://s3.example.com",
		Bucket:        "uruni-backups",
		Region:        "auto",
		AccessKey:     "AKIAEXAMPLE",
		SecretKey:     "secret-example-key",
		Passphrase:    goodPassphrase,
		KeyGeneration: 1,
	}
}

func settingsDir(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), SettingsDirName)
}

func mode(t *testing.T, path string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

func TestSaveCreatesTheDirectory0700AndTheFile0600(t *testing.T) {
	// Not parallel: it changes the umask-independent bits only by chmod, but the
	// process umask is shared state other tests in this binary do not touch.
	dir := settingsDir(t)
	if err := SaveSettings(dir, goodSettings()); err != nil {
		t.Fatal(err)
	}
	if got := mode(t, dir); got != 0o700 {
		t.Errorf("directory mode = %o, want 700", got)
	}
	file := filepath.Join(dir, SettingsFileName)
	if got := mode(t, file); got != 0o600 {
		t.Errorf("file mode = %o, want 600", got)
	}
	got, err := LoadSettings(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got != goodSettings() {
		t.Errorf("round trip = %+v, want %+v", got, goodSettings())
	}
}

func TestSaveTightensAnExistingLooseDirectoryAndKeepsTheFile0600OnOverwrite(t *testing.T) {
	dir := settingsDir(t)
	if err := os.Mkdir(dir, 0o755); err != nil { //nolint:gosec // the point: a directory that starts loose
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil { //nolint:gosec // as above, whatever the umask made of it
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		s := goodSettings()
		s.KeyGeneration = i + 1
		if err := SaveSettings(dir, s); err != nil {
			t.Fatal(err)
		}
		if got := mode(t, dir); got != 0o700 {
			t.Errorf("save %d: directory mode = %o, want 700", i, got)
		}
		if got := mode(t, filepath.Join(dir, SettingsFileName)); got != 0o600 {
			t.Errorf("save %d: file mode = %o, want 600", i, got)
		}
	}
}

func TestSaveLeavesNoTempFileBehind(t *testing.T) {
	dir := settingsDir(t)
	for i := 0; i < 3; i++ {
		if err := SaveSettings(dir, goodSettings()); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != SettingsFileName {
		t.Errorf("directory holds %v, want only %s", entries, SettingsFileName)
	}
}

// The order is the point of an atomic write: the temp file's bytes are on disk
// before it takes the final name, and the directory is synced after the rename.
func TestSaveSyncsTheFileThenRenamesThenSyncsTheDirectory(t *testing.T) {
	dir := settingsDir(t)
	var steps []string
	ops := fileOps{
		syncFile: func(f *os.File) error { steps = append(steps, "syncFile"); return f.Sync() },
		rename:   func(a, b string) error { steps = append(steps, "rename"); return os.Rename(a, b) },
		syncDir:  func(d string) error { steps = append(steps, "syncDir"); return syncDirectory(d) },
	}
	if err := saveSettings(ops, dir, goodSettings()); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(steps, ","); got != "syncFile,rename,syncDir" {
		t.Errorf("steps = %s, want syncFile,rename,syncDir", got)
	}
}

func TestAFailedWriteLeavesTheOldFileWholeAndNoTemp(t *testing.T) {
	dir := settingsDir(t)
	old := goodSettings()
	if err := SaveSettings(dir, old); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("disk full")
	for name, ops := range map[string]fileOps{
		"sync fails": {
			syncFile: func(*os.File) error { return boom },
			rename:   os.Rename,
			syncDir:  syncDirectory,
		},
		"rename fails": {
			syncFile: func(f *os.File) error { return f.Sync() },
			rename:   func(string, string) error { return boom },
			syncDir:  syncDirectory,
		},
	} {
		next := goodSettings()
		next.Bucket = "somewhere-else"
		if err := saveSettings(ops, dir, next); !errors.Is(err, boom) {
			t.Errorf("%s: err = %v, want the failure", name, err)
		}
		got, err := LoadSettings(dir)
		if err != nil || got != old {
			t.Errorf("%s: file after = %+v, %v; want the old settings untouched", name, got, err)
		}
		entries, _ := os.ReadDir(dir)
		if len(entries) != 1 {
			t.Errorf("%s: directory holds %d entries, want only the settings file", name, len(entries))
		}
	}
}

func TestSaveWithNoDirectoryIsRefusedNotWrittenToTheWorkingDirectory(t *testing.T) {
	if err := SaveSettings("", goodSettings()); err == nil {
		t.Fatal("SaveSettings(\"\") succeeded")
	}
}

func TestLoadOfAMissingFileIsTheZeroSettings(t *testing.T) {
	got, err := LoadSettings(settingsDir(t))
	if err != nil || got != (Settings{}) {
		t.Errorf("LoadSettings = %+v, %v; want zero, nil", got, err)
	}
}

func TestLoadRefusesAFileItWillNotUse(t *testing.T) {
	good := goodSettings()
	//nolint:gosec // not credentials: settings files the loader must refuse, with throwaway test values
	cases := map[string]string{
		"empty file":                       ``,
		"not json":                         `{"endpoint":`,
		"unknown field":                    `{"endpoint":"https://s3.example.com","extra":1,"key_generation":1}`,
		"two values":                       `{"key_generation":1} {"key_generation":2}`,
		"wrong type":                       `{"key_generation":"1"}`,
		"negative generation":              `{"key_generation":-1}`,
		"partial settings":                 `{"endpoint":"https://s3.example.com","key_generation":1}`,
		"no generation":                    `{"endpoint":"` + good.Endpoint + `","bucket":"` + good.Bucket + `","region":"auto","access_key":"a","secret_key":"b","passphrase":"` + goodPassphrase + `"}`,
		"short passphrase":                 `{"endpoint":"` + good.Endpoint + `","bucket":"` + good.Bucket + `","region":"auto","access_key":"a","secret_key":"b","passphrase":"short","key_generation":1}`,
		"link-local address":               `{"endpoint":"https://169.254.169.254","bucket":"` + good.Bucket + `","region":"auto","path_style":true,"access_key":"a","secret_key":"b","passphrase":"` + goodPassphrase + `","key_generation":1}`,
		"passphrase only, no generation":   `{"passphrase":"` + goodPassphrase + `"}`,
		"passphrase only, short":           `{"passphrase":"short","key_generation":1}`,
		"passphrase only, trailing space":  `{"passphrase":"` + goodPassphrase + ` ","key_generation":1}`,
		"destination without a passphrase": `{"endpoint":"` + good.Endpoint + `","bucket":"` + good.Bucket + `","region":"auto","access_key":"a","secret_key":"b","key_generation":1}`,
		"only a key, no passphrase":        `{"access_key":"a","key_generation":1}`,
		"too large":                        `{"key_generation":1,"endpoint":"` + strings.Repeat("a", maxSettingsBytes) + `"}`,
	}
	for name, content := range cases {
		dir := settingsDir(t)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, SettingsFileName), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := LoadSettings(dir)
		if !errors.Is(err, ErrInvalidSettings) {
			t.Errorf("%s: err = %v, want ErrInvalidSettings", name, err)
		}
		if got != (Settings{}) {
			t.Errorf("%s: settings = %+v, want none from a file that is refused", name, got)
		}
	}
}

func TestLoadOfAnUnreadableFileIsAnErrorButNotInvalid(t *testing.T) {
	dir := settingsDir(t)
	if err := SaveSettings(dir, goodSettings()); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, SettingsFileName)
	if err := os.Chmod(file, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(file, 0o600) })
	if f, err := os.Open(file); err == nil { //nolint:gosec // the test's own temp file; as root, mode 0 stops nobody
		_ = f.Close()
		t.Skip("file mode 0 is still readable here")
	}
	got, err := LoadSettings(dir)
	if err == nil || errors.Is(err, ErrInvalidSettings) {
		t.Errorf("err = %v, want a read error that is not ErrInvalidSettings", err)
	}
	if got != (Settings{}) {
		t.Errorf("settings = %+v, want none", got)
	}
}

func TestLoadOfADirectoryWhereTheFileShouldBeIsAnError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directories open differently")
	}
	dir := settingsDir(t)
	if err := os.MkdirAll(filepath.Join(dir, SettingsFileName), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSettings(dir); err == nil {
		t.Error("LoadSettings succeeded on a directory")
	}
}

// Remove leaves the file holding only key_generation (ADR-053).
func TestAnEmptySettingsFileHoldsOnlyTheKeyGeneration(t *testing.T) {
	dir := settingsDir(t)
	if err := SaveSettings(dir, Settings{KeyGeneration: 3}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, SettingsFileName)) //nolint:gosec // the test's own temp file
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(raw)); got != `{"key_generation":3}` {
		t.Errorf("file = %s, want only the key generation", got)
	}
	got, err := LoadSettings(dir)
	if err != nil || got != (Settings{KeyGeneration: 3}) || got.HasDestination() {
		t.Errorf("LoadSettings = %+v, %v; want an empty Settings at generation 3", got, err)
	}
}

// R1 (#1011): a passphrase-only entry is flat, {passphrase, key_generation}.
func TestAPassphraseOnlyFileHoldsThePassphraseAndTheKeyGeneration(t *testing.T) {
	dir := settingsDir(t)
	want := Settings{Passphrase: goodPassphrase, KeyGeneration: 2}
	if err := SaveSettings(dir, want); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, SettingsFileName)) //nolint:gosec // the test's own temp file
	if err != nil {
		t.Fatal(err)
	}
	if got, w := strings.TrimSpace(string(raw)), `{"passphrase":"`+goodPassphrase+`","key_generation":2}`; got != w {
		t.Errorf("file = %s, want %s", got, w)
	}
	got, err := LoadSettings(dir)
	if err != nil || got != want || got.HasDestination() {
		t.Errorf("LoadSettings = %+v, %v; want %+v, nil, with no destination", got, err, want)
	}
}

// A file written before the passphrase had a place of its own (ADR-053 as shipped)
// has this shape, key order and all, and must read as it always did: no migration.
func TestAFileInTodaysShapeReadsUnchanged(t *testing.T) {
	dir := settingsDir(t)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	today := `{"endpoint":"https://s3.example.com","bucket":"uruni-backups","region":"auto","path_style":true,` +
		`"access_key":"AKIAEXAMPLE","secret_key":"secret-example-key","passphrase":"` + goodPassphrase + `","key_generation":4}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, SettingsFileName), []byte(today), 0o600); err != nil {
		t.Fatal(err)
	}
	want := Settings{
		Endpoint: "https://s3.example.com", Bucket: "uruni-backups", Region: "auto", PathStyle: true,
		AccessKey: "AKIAEXAMPLE", SecretKey: "secret-example-key", Passphrase: goodPassphrase, KeyGeneration: 4,
	}
	got, err := LoadSettings(dir)
	if err != nil || got != want || !got.HasDestination() {
		t.Fatalf("LoadSettings = %+v, %v; want %+v, nil", got, err, want)
	}
	// Saving it back writes the same bytes: the shape did not change.
	if err := SaveSettings(dir, got); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, SettingsFileName)) //nolint:gosec // the test's own temp file
	if err != nil || string(raw) != today {
		t.Errorf("file after a round trip = %q, %v; want %q", raw, err, today)
	}
}

// Removing off-site storage drops the destination and keeps the passphrase and N.
func TestWithoutDestinationKeepsThePassphraseAndTheKeyGeneration(t *testing.T) {
	s := goodSettings()
	s.PathStyle = true
	s.KeyGeneration = 5
	got := s.WithoutDestination()
	if got != (Settings{Passphrase: goodPassphrase, KeyGeneration: 5}) || got.HasDestination() {
		t.Errorf("WithoutDestination = %+v, want only the passphrase and generation 5", got)
	}
	if err := got.Validate(); err != nil {
		t.Errorf("Validate on a passphrase-only entry = %v, want nil", err)
	}
}

func TestHasDestinationCountsEachDestinationFieldButNotPathStyle(t *testing.T) {
	for name, s := range map[string]Settings{
		"endpoint":   {Endpoint: "x"},
		"bucket":     {Bucket: "x"},
		"region":     {Region: "x"},
		"access key": {AccessKey: "x"},
		"secret key": {SecretKey: "x"},
	} {
		if !s.HasDestination() {
			t.Errorf("%s alone: HasDestination = false, want true", name)
		}
	}
	for name, s := range map[string]Settings{
		"nothing":         {},
		"path style only": {PathStyle: true},
		"passphrase only": {Passphrase: goodPassphrase, KeyGeneration: 1},
		"generation only": {KeyGeneration: 3},
	} {
		if s.HasDestination() {
			t.Errorf("%s: HasDestination = true, want false", name)
		}
	}
}

func TestValidateNamesTheFieldAtFault(t *testing.T) {
	cases := []struct {
		name  string
		edit  func(*Settings)
		field string
	}{
		{"valid", func(*Settings) {}, ""},
		{"endpoint missing", func(s *Settings) { s.Endpoint = "" }, "endpoint"},
		{"endpoint is not a url", func(s *Settings) { s.Endpoint = "s3.example.com" }, "endpoint"},
		{"endpoint ftp", func(s *Settings) { s.Endpoint = "ftp://s3.example.com" }, "endpoint"},
		{"endpoint with a path", func(s *Settings) { s.Endpoint = "https://s3.example.com/bucket" }, "endpoint"},
		{"endpoint with credentials", func(s *Settings) { s.Endpoint = "https://a:b@s3.example.com" }, "endpoint"},
		{"endpoint link-local", func(s *Settings) { s.Endpoint = "https://169.254.169.254"; s.PathStyle = true }, "endpoint"},
		{"endpoint plain http to a public address", func(s *Settings) { s.Endpoint = "http://8.8.8.8"; s.PathStyle = true }, "endpoint"},
		{"endpoint plain http to a private address", func(s *Settings) { s.Endpoint = "http://10.0.0.5:9000"; s.PathStyle = true }, ""},
		{"endpoint ip without path style", func(s *Settings) { s.Endpoint = "http://10.0.0.5:9000" }, "path_style"},
		{"endpoint plain http hostname is judged at dial time", func(s *Settings) { s.Endpoint = "http://minio.lan:9000" }, ""},
		{"bucket missing", func(s *Settings) { s.Bucket = "" }, "bucket"},
		{"bucket upper case", func(s *Settings) { s.Bucket = "Uruni" }, "bucket"},
		{"bucket too short", func(s *Settings) { s.Bucket = "ab" }, "bucket"},
		{"bucket with dots dots", func(s *Settings) { s.Bucket = "my..bucket" }, "bucket"},
		{"region missing", func(s *Settings) { s.Region = "" }, "region"},
		{"access key missing", func(s *Settings) { s.AccessKey = "" }, "access_key"},
		{"access key with a space", func(s *Settings) { s.AccessKey = "AK IA" }, "access_key"},
		{"secret key missing", func(s *Settings) { s.SecretKey = "" }, "secret_key"},
		{"secret key with a newline", func(s *Settings) { s.SecretKey = "abc\n" }, "secret_key"},
		{"passphrase missing", func(s *Settings) { s.Passphrase = "" }, "passphrase"},
		{"passphrase too short", func(s *Settings) { s.Passphrase = "eleven char" }, "passphrase"},
		{"passphrase twelve characters", func(s *Settings) { s.Passphrase = "twelve chars" }, ""},
		{"passphrase with a trailing space", func(s *Settings) { s.Passphrase = goodPassphrase + " " }, "passphrase"},
	}
	for _, c := range cases {
		s := goodSettings()
		c.edit(&s)
		err := s.Validate()
		var fe *FieldError
		switch {
		case c.field == "" && err != nil:
			t.Errorf("%s: err = %v, want valid", c.name, err)
		case c.field != "" && !errors.As(err, &fe):
			t.Errorf("%s: err = %v, want a FieldError for %s", c.name, err, c.field)
		case c.field != "" && fe.Field != c.field:
			t.Errorf("%s: field = %s, want %s", c.name, fe.Field, c.field)
		}
	}
}

func TestEmptySettingsAreValidToLoadButNotToSave(t *testing.T) {
	if err := (Settings{KeyGeneration: 2}).Validate(); err != nil {
		t.Errorf("Validate on empty settings = %v, want nil", err)
	}
	var fe *FieldError
	if err := (Settings{}).RequireComplete(); !errors.As(err, &fe) || fe.Field != "endpoint" {
		t.Errorf("RequireComplete on empty settings = %v, want a FieldError for endpoint", err)
	}
	// A passphrase alone is valid to hold and still not a destination to save.
	if err := (Settings{Passphrase: goodPassphrase, KeyGeneration: 1}).RequireComplete(); !errors.As(err, &fe) || fe.Field != "endpoint" {
		t.Errorf("RequireComplete on a passphrase-only entry = %v, want a FieldError for endpoint", err)
	}
}

// The shape rules New enforces and Validate repeats must agree: a Settings that
// validates must always build a client.
func TestAValidSettingsAlwaysBuildsAClient(t *testing.T) {
	for _, s := range []Settings{
		goodSettings(),
		{Endpoint: "http://10.0.0.5:9000", Bucket: "bk1", Region: "us-east-1", PathStyle: true, AccessKey: "a", SecretKey: "b", Passphrase: goodPassphrase, KeyGeneration: 1},
		{Endpoint: "http://[fd12::1]:9000", Bucket: "bk1", Region: "us-east-1", PathStyle: true, AccessKey: "a", SecretKey: "b", Passphrase: goodPassphrase, KeyGeneration: 1},
	} {
		if err := s.Validate(); err != nil {
			t.Fatalf("%s: Validate = %v", s.Endpoint, err)
		}
		if _, err := New(s.Config()); err != nil {
			t.Errorf("%s: Validate passed but New refused: %v", s.Endpoint, err)
		}
	}
}

// A crash between CreateTemp and rename leaves a 0600 file with the secrets in it.
func TestSaveSweepsTempFilesAnInterruptedWriteLeft(t *testing.T) {
	dir := settingsDir(t)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	stale := []string{SettingsFileName + ".123456.tmp", SettingsFileName + ".abc.tmp"}
	for _, n := range stale {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(`{"secret_key":"left behind"}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Not ours: it stays.
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SaveSettings(dir, goodSettings()); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if got := strings.Join(names, ","); got != "notes.txt,"+SettingsFileName {
		t.Errorf("directory holds %s, want only notes.txt and the settings file", got)
	}
}

func TestSweepTempsLeavesTheSettingsFileAndToleratesNoDirectory(t *testing.T) {
	dir := settingsDir(t)
	SweepTemps(dir) // missing directory: nothing to do
	SweepTemps("")
	if err := SaveSettings(dir, goodSettings()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, SettingsFileName+".9.tmp"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	SweepTemps(dir)
	if _, err := LoadSettings(dir); err != nil {
		t.Errorf("the settings file did not survive the sweep: %v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("directory holds %d entries after the sweep, want 1", len(entries))
	}
}

// A directory fsync that fails after the rename: the new file is in place, and the
// error says so, so a caller can treat the save as having happened.
func TestAFailedDirectorySyncAfterTheRenameLeavesTheNewFileAndSaysSo(t *testing.T) {
	dir := settingsDir(t)
	if err := SaveSettings(dir, goodSettings()); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("EIO")
	ops := fileOps{
		syncFile: func(f *os.File) error { return f.Sync() },
		rename:   os.Rename,
		syncDir:  func(string) error { return boom },
	}
	next := goodSettings()
	next.Bucket = "another-bucket"
	err := saveSettings(ops, dir, next)
	if !errors.Is(err, ErrNotDurable) || !errors.Is(err, boom) {
		t.Fatalf("err = %v, want ErrNotDurable wrapping the sync failure", err)
	}
	got, lerr := LoadSettings(dir)
	if lerr != nil || got != next {
		t.Errorf("file after = %+v, %v; want the new settings in place", got, lerr)
	}
	// A failure BEFORE the rename is not "not durable": the old file stands.
	pre := fileOps{syncFile: func(*os.File) error { return boom }, rename: os.Rename, syncDir: syncDirectory}
	if err := saveSettings(pre, dir, goodSettings()); errors.Is(err, ErrNotDurable) {
		t.Errorf("a failure before the rename was reported as not durable: %v", err)
	}
}

// ADR-065 section 5: one kept copy. A second invalid file replaces the first copy,
// SweepTemps leaves it, and the copy is 0600.
func TestSetAsideKeepsOneCopy(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, SettingsFileName), []byte(content), 0o644); err != nil { //nolint:gosec // looser on purpose: SetAside must tighten it to 0600
			t.Fatal(err)
		}
	}
	write("first")
	if _, err := SetAside(dir); err != nil {
		t.Fatalf("SetAside() = %v", err)
	}
	write("second")
	to, err := SetAside(dir)
	if err != nil {
		t.Fatalf("SetAside() again = %v", err)
	}
	SweepTemps(dir)
	got, err := os.ReadFile(to) //nolint:gosec // the test's own temp dir
	if err != nil || string(got) != "second" {
		t.Errorf("kept copy = %q, %v; want the latest invalid file", got, err)
	}
	if info, err := os.Stat(to); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("kept copy mode = %v, %v; want 600", info, err)
	}
	if _, err := os.Stat(filepath.Join(dir, SettingsFileName)); err == nil {
		t.Error("the settings file is still in place after SetAside")
	}
}

func TestSetAsideWithNoFileMovesNothing(t *testing.T) {
	t.Parallel()
	if to, err := SetAside(t.TempDir()); err == nil || to != "" {
		t.Errorf("SetAside() of nothing = %q, %v; want an error and no path", to, err)
	}
}
