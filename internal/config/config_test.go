package config

import (
	"errors"
	"log/slog"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// The Makefile exports .env into every `make test` run, so a test setting only
// its variable would read the developer's real PORT or base URL. env clears
// the table first, then applies the overrides, which also makes "unset" a
// value a test can assert on.
func env(t *testing.T, overrides map[string]string) {
	t.Helper()
	for _, name := range []string{
		"URUNI_DB", "PORT", "URUNI_BASE_URL", "URUNI_UPLOADS_DIR", "URUNI_BACKUP_DIR",
		"URUNI_LOG_LEVEL", "URUNI_LOG_FORMAT", "URUNI_TRUSTED_PROXIES", "URUNI_DEMO", "URUNI_SCHEDULE_MINUTE",
	} {
		t.Setenv(name, "")
	}
	for name, value := range overrides {
		t.Setenv(name, value)
	}
}

// An origin for every test not about the base URL: anything absolute and not
// the placeholder. `.test` is reserved by RFC 2606, so it never becomes a real
// instance.
const testBaseURL = "https://uruni.test"

func TestLoadDefaultsEverythingItCan(t *testing.T) {
	env(t, map[string]string{"URUNI_BASE_URL": testBaseURL})

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() = %v, want nil", err)
	}
	if cfg.DBPath != DefaultDBPath {
		t.Errorf("DBPath = %q, want %q", cfg.DBPath, DefaultDBPath)
	}
	if cfg.Port != DefaultPort {
		t.Errorf("Port = %d, want %d", cfg.Port, DefaultPort)
	}
	if cfg.UploadsDir != DefaultUploadsDir {
		t.Errorf("UploadsDir = %q, want %q", cfg.UploadsDir, DefaultUploadsDir)
	}
	if cfg.BackupDir != DefaultBackupDir {
		t.Errorf("BackupDir = %q, want %q", cfg.BackupDir, DefaultBackupDir)
	}
	if cfg.LogLevel != slog.LevelInfo {
		t.Errorf("LogLevel = %v, want info", cfg.LogLevel)
	}
	if cfg.LogFormat != LogFormatText {
		t.Errorf("LogFormat = %q, want %q", cfg.LogFormat, LogFormatText)
	}
	if len(cfg.TrustedProxies) != 0 {
		t.Errorf("TrustedProxies = %v, want none - no header is believed by default", cfg.TrustedProxies)
	}
	if cfg.Demo {
		t.Error("Demo = true, want off by default (ADR-045)")
	}
	if cfg.ScheduleMinute != DefaultScheduleMinute || DefaultScheduleMinute != 0 {
		t.Errorf("ScheduleMinute = %d (default %d), want :00 (ADR-057 section 3)", cfg.ScheduleMinute, DefaultScheduleMinute)
	}
}

func TestLoadReadsEveryVariable(t *testing.T) {
	env(t, map[string]string{
		"URUNI_DB":          "/data/uruni.db",
		"PORT":              "16722",
		"URUNI_UPLOADS_DIR": "/uploads",
		"URUNI_BACKUP_DIR":  "/backups",
		"URUNI_BASE_URL":    testBaseURL + "/",
		"URUNI_LOG_LEVEL":   "debug",
		"URUNI_LOG_FORMAT":  "json",
		// Its parsing has its own tests below; here it only has to arrive.
		"URUNI_TRUSTED_PROXIES": "10.0.0.0/8",
		"URUNI_SCHEDULE_MINUTE": "25",
	})

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() = %v, want nil", err)
	}

	want := Config{
		DBPath:     "/data/uruni.db",
		Port:       16722,
		UploadsDir: "/uploads",
		BackupDir:  "/backups",
		// The trailing slash is trimmed so callers can join paths without
		// "https://host//report/xyz".
		BaseURL:        testBaseURL,
		LogLevel:       slog.LevelDebug,
		LogFormat:      LogFormatJSON,
		TrustedProxies: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")},
		ScheduleMinute: 25,
	}
	if !reflect.DeepEqual(cfg, want) {
		t.Errorf("Load() = %+v, want %+v", cfg, want)
	}
}

func TestLoadRejectsBadValues(t *testing.T) {
	cases := []struct {
		name      string
		overrides map[string]string
		// mentions is the variable name the message must name: the operator's job on
		// a boot failure is knowing which .env line to fix.
		mentions string
	}{
		{"port not a number", map[string]string{"PORT": "eight thousand"}, "PORT"},
		{"port zero", map[string]string{"PORT": "0"}, "PORT"},
		{"port above range", map[string]string{"PORT": "70000"}, "PORT"},
		{"base url relative", map[string]string{"URUNI_BASE_URL": "/report"}, "URUNI_BASE_URL"},
		{"base url no scheme", map[string]string{"URUNI_BASE_URL": "uruni.example.com"}, "URUNI_BASE_URL"},
		{"log level unknown", map[string]string{"URUNI_LOG_LEVEL": "chatty"}, "URUNI_LOG_LEVEL"},
		{"log format unknown", map[string]string{"URUNI_LOG_FORMAT": "xml"}, "URUNI_LOG_FORMAT"},
		{"demo not a boolean", map[string]string{"URUNI_DEMO": "maybe"}, "URUNI_DEMO"},
		{"schedule minute not a number", map[string]string{"URUNI_SCHEDULE_MINUTE": "quarter past"}, "URUNI_SCHEDULE_MINUTE"},
		{"schedule minute a fraction", map[string]string{"URUNI_SCHEDULE_MINUTE": "7.5"}, "URUNI_SCHEDULE_MINUTE"},
		{"schedule minute negative", map[string]string{"URUNI_SCHEDULE_MINUTE": "-1"}, "URUNI_SCHEDULE_MINUTE"},
		{"schedule minute sixty", map[string]string{"URUNI_SCHEDULE_MINUTE": "60"}, "URUNI_SCHEDULE_MINUTE"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			overrides := map[string]string{"URUNI_BASE_URL": testBaseURL}
			maps.Copy(overrides, tc.overrides)
			env(t, overrides)

			_, err := Load()
			if !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("Load() = %v, want ErrInvalidConfig", err)
			}
			if !strings.Contains(err.Error(), tc.mentions) {
				t.Errorf("Load() = %q, want it to name %s", err, tc.mentions)
			}
		})
	}
}

// URUNI_BASE_URL is the one variable an operator must set, so it carries the
// "is this configured at all?" check: unset and the .env.example placeholder
// both refuse, naming the variable (#119, ADR-019).
func TestLoadRefusesAnUnconfiguredBaseURL(t *testing.T) {
	for _, base := range []string{"", placeholderBaseURL, placeholderBaseURL + "/"} {
		env(t, map[string]string{"URUNI_BASE_URL": base})

		_, err := Load()
		if !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("Load() with URUNI_BASE_URL=%q = %v, want ErrInvalidConfig", base, err)
		}
		if !strings.Contains(err.Error(), "URUNI_BASE_URL") {
			t.Errorf("Load() = %q, want it to name URUNI_BASE_URL", err)
		}
	}
}

// #327: emailed backups were cut (ADR-012), so SMTP_URL is not a variable. An
// operator still setting one, even malformed, boots normally.
func TestLoadIgnoresSMTPURL(t *testing.T) {
	env(t, map[string]string{"URUNI_BASE_URL": testBaseURL})
	t.Setenv("SMTP_URL", "not a url %zz")

	if _, err := Load(); err != nil {
		t.Fatalf("Load() = %v, want nil", err)
	}
}

// ADR-004: SQLite is the only engine through 0.x, so DATABASE_URL must not be
// reacted to at all: not honoured, not warned about.
func TestLoadIgnoresDatabaseURL(t *testing.T) {
	env(t, map[string]string{"URUNI_BASE_URL": testBaseURL})
	t.Setenv("DATABASE_URL", "postgres://user:pass@localhost:5432/uruni")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() = %v, want nil", err)
	}
	if cfg.DBPath != DefaultDBPath {
		t.Errorf("DBPath = %q, want the SQLite default %q", cfg.DBPath, DefaultDBPath)
	}
}

// #153: the compose stack overrides URUNI_UPLOADS_DIR to the volume-mounted
// /uploads, as it does URUNI_DB; this reads the override on its own, since the
// relative dev default has its own test above.
func TestLoadReadsUploadsDirOverride(t *testing.T) {
	env(t, map[string]string{"URUNI_BASE_URL": testBaseURL, "URUNI_UPLOADS_DIR": "/uploads"})

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() = %v, want nil", err)
	}
	if cfg.UploadsDir != "/uploads" {
		t.Errorf("UploadsDir = %q, want %q", cfg.UploadsDir, "/uploads")
	}
}

// #324: compose overrides URUNI_BACKUP_DIR to /backups, as URUNI_UPLOADS_DIR.
func TestLoadReadsBackupDirOverride(t *testing.T) {
	env(t, map[string]string{"URUNI_BASE_URL": testBaseURL, "URUNI_BACKUP_DIR": "/backups"})

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() = %v, want nil", err)
	}
	if cfg.BackupDir != "/backups" {
		t.Errorf("BackupDir = %q, want %q", cfg.BackupDir, "/backups")
	}
}

func TestEnsureUploadsDirWritableAcceptsAWritableDir(t *testing.T) {
	if err := EnsureUploadsDirWritable(t.TempDir()); err != nil {
		t.Errorf("EnsureUploadsDirWritable(writable temp dir) = %v, want nil", err)
	}
}

func TestEnsureUploadsDirWritableRefusesAMissingDir(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "does-not-exist")

	err := EnsureUploadsDirWritable(missing)
	if !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("EnsureUploadsDirWritable(missing) = %v, want ErrInvalidConfig", err)
	}
	if !strings.Contains(err.Error(), "URUNI_UPLOADS_DIR") {
		t.Errorf("EnsureUploadsDirWritable(missing) = %q, want it to name URUNI_UPLOADS_DIR", err)
	}
}

func TestEnsureUploadsDirWritableRefusesAFileNotADir(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a-file")
	if err := os.WriteFile(file, []byte("not a directory"), 0o600); err != nil {
		t.Fatalf("writing fixture file: %v", err)
	}

	err := EnsureUploadsDirWritable(file)
	if !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("EnsureUploadsDirWritable(a file) = %v, want ErrInvalidConfig", err)
	}
	if !strings.Contains(err.Error(), "URUNI_UPLOADS_DIR") {
		t.Errorf("EnsureUploadsDirWritable(a file) = %q, want it to name URUNI_UPLOADS_DIR", err)
	}
}

// A directory without write permission is the "seeded root:root" failure of
// ADR-019's Dockerfile comment; skipped as root, which ignores the permission
// bits this test relies on.
func TestEnsureUploadsDirWritableRefusesAReadOnlyDir(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root - permission bits do not apply")
	}

	dir := t.TempDir()
	if err := os.Chmod(dir, 0o500); err != nil { //nolint:gosec // a directory needs its execute bit to be traversable at all; 0600 (gosec's default ceiling) would not be a directory mode
		t.Fatalf("chmod fixture dir read-only: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) //nolint:gosec // restoring t.TempDir()'s own directory mode so it can clean up after itself

	err := EnsureUploadsDirWritable(dir)
	if !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("EnsureUploadsDirWritable(read-only dir) = %v, want ErrInvalidConfig", err)
	}
	if !strings.Contains(err.Error(), "URUNI_UPLOADS_DIR") {
		t.Errorf("EnsureUploadsDirWritable(read-only dir) = %q, want it to name URUNI_UPLOADS_DIR", err)
	}
}

// EnsureBackupDirWritable (#324) mirrors EnsureUploadsDirWritable: the four
// cases below mirror its four tests, one per branch.

func TestEnsureBackupDirWritableAcceptsAWritableDir(t *testing.T) {
	if err := EnsureBackupDirWritable(t.TempDir()); err != nil {
		t.Errorf("EnsureBackupDirWritable(writable temp dir) = %v, want nil", err)
	}
}

func TestEnsureBackupDirWritableRefusesAMissingDir(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "does-not-exist")

	err := EnsureBackupDirWritable(missing)
	if !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("EnsureBackupDirWritable(missing) = %v, want ErrInvalidConfig", err)
	}
	if !strings.Contains(err.Error(), "URUNI_BACKUP_DIR") {
		t.Errorf("EnsureBackupDirWritable(missing) = %q, want it to name URUNI_BACKUP_DIR", err)
	}
}

func TestEnsureBackupDirWritableRefusesAFileNotADir(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a-file")
	if err := os.WriteFile(file, []byte("not a directory"), 0o600); err != nil {
		t.Fatalf("writing fixture file: %v", err)
	}

	err := EnsureBackupDirWritable(file)
	if !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("EnsureBackupDirWritable(a file) = %v, want ErrInvalidConfig", err)
	}
	if !strings.Contains(err.Error(), "URUNI_BACKUP_DIR") {
		t.Errorf("EnsureBackupDirWritable(a file) = %q, want it to name URUNI_BACKUP_DIR", err)
	}
}

func TestEnsureBackupDirWritableRefusesAReadOnlyDir(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root - permission bits do not apply")
	}

	dir := t.TempDir()
	if err := os.Chmod(dir, 0o500); err != nil { //nolint:gosec // a directory needs its execute bit to be traversable at all; 0600 (gosec's default ceiling) would not be a directory mode
		t.Fatalf("chmod fixture dir read-only: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) //nolint:gosec // restoring t.TempDir()'s own directory mode so it can clean up after itself

	err := EnsureBackupDirWritable(dir)
	if !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("EnsureBackupDirWritable(read-only dir) = %v, want ErrInvalidConfig", err)
	}
	if !strings.Contains(err.Error(), "URUNI_BACKUP_DIR") {
		t.Errorf("EnsureBackupDirWritable(read-only dir) = %q, want it to name URUNI_BACKUP_DIR", err)
	}
}

func TestLoadReadsTrustedProxies(t *testing.T) {
	env(t, map[string]string{"URUNI_BASE_URL": testBaseURL, "URUNI_TRUSTED_PROXIES": " 172.16.0.0/12, 10.1.2.3 ,fd00::/8,"})

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() = %v, want nil", err)
	}
	want := []string{"172.16.0.0/12", "10.1.2.3/32", "fd00::/8"}
	if len(cfg.TrustedProxies) != len(want) {
		t.Fatalf("TrustedProxies = %v, want %v", cfg.TrustedProxies, want)
	}
	for i, p := range cfg.TrustedProxies {
		if p.String() != want[i] {
			t.Errorf("TrustedProxies[%d] = %s, want %s", i, p, want[i])
		}
	}
}

func TestLoadRefusesABadTrustedProxy(t *testing.T) {
	env(t, map[string]string{"URUNI_BASE_URL": testBaseURL, "URUNI_TRUSTED_PROXIES": "172.16.0.0/12,caddy"})

	_, err := Load()
	if !errors.Is(err, ErrInvalidConfig) || !strings.Contains(err.Error(), "URUNI_TRUSTED_PROXIES") {
		t.Fatalf("Load() = %v, want ErrInvalidConfig naming URUNI_TRUSTED_PROXIES", err)
	}
}

func TestPlaintextPublicBaseURL(t *testing.T) {
	for url, want := range map[string]bool{
		"http://uruni.example.com":  true,
		"http://192.168.1.20:16720": true,
		"https://uruni.example.com": false,
		"https://localhost":         false,
		"http://localhost:16720":    false,
		"http://127.0.0.1:16720":    false,
		"http://127.1.2.3":          false,
		"http://[::1]":              false,
		"http://[::1]:16720":        false,
	} {
		if got := PlaintextPublicBaseURL(url); got != want {
			t.Errorf("PlaintextPublicBaseURL(%q) = %v, want %v", url, got, want)
		}
	}
}

// ADR-045: URUNI_DEMO is a boolean, off unless it reads as true. A value that
// is neither is refused (see TestLoadRejectsBadValues), not read as off.
func TestLoadReadsDemo(t *testing.T) {
	cases := map[string]bool{
		"": false, "false": false, "FALSE": false, "0": false,
		"true": true, "TRUE": true, "1": true, " true ": true,
	}
	for raw, want := range cases {
		env(t, map[string]string{"URUNI_BASE_URL": testBaseURL, "URUNI_DEMO": raw})

		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load() with URUNI_DEMO=%q = %v, want nil", raw, err)
		}
		if cfg.Demo != want {
			t.Errorf("Demo with URUNI_DEMO=%q = %v, want %v", raw, cfg.Demo, want)
		}
	}
}

// ADR-057 section 3: the minute of every hour the passes run at, 0 to 59, :00
// when unset, and a value out of range or unparseable refuses the boot (see
// TestLoadRejectsBadValues) rather than falling back to a minute the operator
// did not choose.
func TestLoadReadsScheduleMinute(t *testing.T) {
	cases := map[string]int{"": 0, "0": 0, "00": 0, "1": 1, "20": 20, " 40 ": 40, "59": 59}
	for raw, want := range cases {
		env(t, map[string]string{"URUNI_BASE_URL": testBaseURL, "URUNI_SCHEDULE_MINUTE": raw})

		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load() with URUNI_SCHEDULE_MINUTE=%q = %v, want nil", raw, err)
		}
		if cfg.ScheduleMinute != want {
			t.Errorf("ScheduleMinute with URUNI_SCHEDULE_MINUTE=%q = %d, want %d", raw, cfg.ScheduleMinute, want)
		}
	}
}
