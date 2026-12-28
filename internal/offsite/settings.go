package offsite

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// The settings file (ADR-053, "Settings: one screen, one file, nothing in the
// database"). It is state the app writes, never something an operator edits, and
// config.Load does not read it. It lives in a directory of its own beside the
// database, so its mode does not depend on how the data volume was mounted.

const (
	// SettingsDirName is the directory, inside the directory of URUNI_DB.
	SettingsDirName = "offsite"
	// SettingsFileName is the one file in it.
	SettingsFileName = "settings.json"

	dirMode  fs.FileMode = 0o700
	fileMode fs.FileMode = 0o600

	// maxSettingsBytes bounds what Load reads: the file holds a handful of short
	// strings, so anything larger is not ours.
	maxSettingsBytes = 64 << 10
)

// ErrNotDurable is the cause of a SaveSettings error that came after the rename:
// the new file is in place under its final name and only the directory fsync
// failed, so durability across a power loss is unproven. The save took effect.
var ErrNotDurable = errors.New("offsite: the settings were written but not proven durable")

// tempPattern is os.CreateTemp's pattern for the write; SweepTemps removes what it
// makes.
const tempPattern = SettingsFileName + ".*.tmp"

// ErrInvalidSettings is the cause of a Load that found a file it will not use:
// not JSON of the expected shape, or holding settings that fail Validate. Any
// other error from Load is the file being unreadable.
var ErrInvalidSettings = errors.New("offsite: the settings file is not valid")

// Settings is the whole of the file, flat: the destination (endpoint, bucket,
// region, path style, the two keys), the backup passphrase and its key generation.
// The destination fields are empty while off-site storage is not set up, and the
// file then holds {"passphrase":"...","key_generation":N}, or only
// {"key_generation":N} while no passphrase is set either, which is why the other
// fields are omitempty. A destination never stands without a passphrase (ADR-058,
// M17): Validate refuses that shape. The passphrase belongs to backups as a whole
// (off-site copies and, from ADR-058, those sent by mail), so it outlives the
// destination.
type Settings struct {
	Endpoint   string `json:"endpoint,omitempty"`
	Bucket     string `json:"bucket,omitempty"`
	Region     string `json:"region,omitempty"`
	PathStyle  bool   `json:"path_style,omitempty"`
	AccessKey  string `json:"access_key,omitempty"`
	SecretKey  string `json:"secret_key,omitempty"`
	Passphrase string `json:"passphrase,omitempty"`

	// KeyGeneration is N in a locked backup's name: which passphrase it was
	// locked with. It goes up by one whenever the passphrase changes (and a new
	// destination may lift it, ADR-058 M15) and outlives both removal of the
	// destination and clearing of the passphrase. 0 means "never chosen", which
	// only a file with no passphrase and no destination can hold.
	KeyGeneration int `json:"key_generation"`
}

// DirFor is the settings directory for the database at dbPath.
func DirFor(dbPath string) string {
	return filepath.Join(filepath.Dir(dbPath), SettingsDirName)
}

// HasDestination reports whether off-site storage is set up, as far as the file
// says: any of the six destination fields is there. It is false for a fresh
// instance, for one whose destination was removed, and for one holding only a
// passphrase. PathStyle alone does not count. Validate decides whether what is
// there is whole.
func (s Settings) HasDestination() bool {
	return s.Endpoint != "" || s.Bucket != "" || s.Region != "" ||
		s.AccessKey != "" || s.SecretKey != ""
}

// WithoutDestination is s with the six destination fields cleared: what removing
// off-site storage leaves. The passphrase and the key generation stay.
func (s Settings) WithoutDestination() Settings {
	return Settings{Passphrase: s.Passphrase, KeyGeneration: s.KeyGeneration}
}

// Config is the client configuration these settings describe.
func (s Settings) Config() Config {
	return Config{
		Endpoint:  s.Endpoint,
		Bucket:    s.Bucket,
		Region:    s.Region,
		PathStyle: s.PathStyle,
		AccessKey: s.AccessKey,
		SecretKey: s.SecretKey,
	}
}

// FieldError is a shape refusal that names the field at fault, by its JSON key.
type FieldError struct {
	Field string
	Err   error
}

func (e *FieldError) Error() string { return fmt.Sprintf("offsite: %s: %v", e.Field, e.Err) }
func (e *FieldError) Unwrap() error { return e.Err }

// InvalidField is the field name, for the HTTP layer's field-naming errors.
func (e *FieldError) InvalidField() string { return e.Field }

var (
	errEndpointRequired   = errors.New("offsite: endpoint is required")
	errBucketRequired     = errors.New("offsite: bucket is required")
	errAccessKeyRequired  = errors.New("offsite: access key is required")
	errSecretKeyRequired  = errors.New("offsite: secret key is required")
	errPassphraseRequired = errors.New("offsite: passphrase is required")
	errNoGeneration       = errors.New("offsite: key generation is missing")
)

// Validate is the shape check that Save runs and Load repeats: a passphrase, when
// there is one, held to ValidatePassphrase; and, when any destination field is
// set, every destination field present, the endpoint and bucket well formed, an
// IP-literal endpoint allowed by the address rules for its scheme, and a
// passphrase there too (never a destination without one). It makes no network
// call, so a name that resolves somewhere forbidden is caught where the client
// dials it, not here. It returns a *FieldError, or nil. A Settings with no
// destination is valid (the feature is off), with or without a passphrase; a
// partial destination is not. It does not look at KeyGeneration: Save chooses
// that after the shape is known good.
func (s Settings) Validate() error {
	if s.Passphrase != "" {
		if err := ValidatePassphrase(s.Passphrase); err != nil {
			return &FieldError{"passphrase", err}
		}
	}
	if !s.HasDestination() {
		return nil
	}
	if s.Endpoint == "" {
		return &FieldError{"endpoint", errEndpointRequired}
	}
	u, err := parseEndpoint(s.Endpoint)
	if err != nil {
		return &FieldError{"endpoint", err}
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil {
		if err := checkAddr(u.Scheme, ip); err != nil {
			return &FieldError{"endpoint", err}
		}
		if !s.PathStyle {
			return &FieldError{"path_style", errIPNeedsPathForm}
		}
	}
	if s.Bucket == "" {
		return &FieldError{"bucket", errBucketRequired}
	}
	if !validBucket(s.Bucket) {
		return &FieldError{"bucket", errBucketShape}
	}
	if s.Region == "" {
		return &FieldError{"region", errRegionRequired}
	}
	if s.AccessKey == "" {
		return &FieldError{"access_key", errAccessKeyRequired}
	}
	if hasSpaceOrControl(s.AccessKey) {
		return &FieldError{"access_key", errKeysShape}
	}
	if s.SecretKey == "" {
		return &FieldError{"secret_key", errSecretKeyRequired}
	}
	if hasSpaceOrControl(s.SecretKey) {
		return &FieldError{"secret_key", errKeysShape}
	}
	if s.Passphrase == "" {
		return &FieldError{"passphrase", errPassphraseRequired}
	}
	return nil
}

// RequireComplete is Validate for an off-site save: the same checks, and a
// Settings with no destination is refused too, since a save sets the feature up
// and Remove is what switches it off.
func (s Settings) RequireComplete() error {
	if !s.HasDestination() {
		return &FieldError{"endpoint", errEndpointRequired}
	}
	return s.Validate()
}

// LoadSettings reads the settings in dir. A missing file is the zero Settings and
// no error: nothing has been set up. A file that cannot be read comes back as that
// error, and one that can be read but is not usable wraps ErrInvalidSettings. Boot
// never fails on either: the caller treats the feature as off and reports that the
// settings need attention.
func LoadSettings(dir string) (Settings, error) {
	f, err := os.Open(filepath.Join(dir, SettingsFileName)) //nolint:gosec // dir is derived from URUNI_DB, the file name is fixed
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Settings{}, nil
		}
		return Settings{}, fmt.Errorf("offsite: reading the settings file: %w", err)
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, maxSettingsBytes+1))
	if err != nil {
		return Settings{}, fmt.Errorf("offsite: reading the settings file: %w", err)
	}
	if len(raw) > maxSettingsBytes {
		return Settings{}, fmt.Errorf("%w: too large", ErrInvalidSettings)
	}

	var s Settings
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return Settings{}, fmt.Errorf("%w: %w", ErrInvalidSettings, err)
	}
	var extra json.RawMessage
	if dec.Decode(&extra) != io.EOF {
		return Settings{}, fmt.Errorf("%w: more than one JSON value", ErrInvalidSettings)
	}
	if s.KeyGeneration < 0 {
		return Settings{}, fmt.Errorf("%w: negative key generation", ErrInvalidSettings)
	}
	if err := s.Validate(); err != nil {
		return Settings{}, fmt.Errorf("%w: %w", ErrInvalidSettings, err)
	}
	if (s.HasDestination() || s.Passphrase != "") && s.KeyGeneration < 1 {
		// Save always chooses N before it writes, so a file with a passphrase or a
		// destination and no N was not written by this app. Saving again starts it
		// afresh (a destination save lists the bucket for it).
		return Settings{}, fmt.Errorf("%w: %w", ErrInvalidSettings, errNoGeneration)
	}
	return s, nil
}

// SaveSettings writes s to dir, creating the directory 0700 and the file 0600,
// with the atomic shape every durable file in this app has: a temp file created
// 0600 in the same directory, fsynced, renamed over the old one, and the directory
// fsynced. There is no moment the file is group-readable and a half-written file
// is never read. It does not validate: the caller does, with Validate.
func SaveSettings(dir string, s Settings) error {
	return saveSettings(osOps, dir, s)
}

func saveSettings(ops fileOps, dir string, s Settings) error {
	if dir == "" {
		return errors.New("offsite: no settings directory")
	}
	data, err := json.Marshal(s) //nolint:gosec // the file is where the keys and passphrase belong: 0600, in a 0700 directory
	if err != nil {
		return fmt.Errorf("offsite: encoding the settings: %w", err)
	}
	data = append(data, '\n')

	if err := os.MkdirAll(dir, dirMode); err != nil {
		return fmt.Errorf("offsite: creating %s: %w", dir, err)
	}
	// MkdirAll applies the umask and leaves an existing directory as it is.
	if err := os.Chmod(dir, dirMode); err != nil {
		return fmt.Errorf("offsite: securing %s: %w", dir, err)
	}

	// A crash between CreateTemp and rename leaves the plaintext secrets behind in a
	// file nothing reads again, so every write clears the old ones first.
	SweepTemps(dir)

	tmp, err := os.CreateTemp(dir, tempPattern) // created 0600
	if err != nil {
		return fmt.Errorf("offsite: creating a temp file in %s: %w", dir, err)
	}
	tmpPath := tmp.Name()
	renamed := false
	defer func() {
		if !renamed {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(fileMode); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("offsite: securing the temp file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("offsite: writing the temp file: %w", err)
	}
	if err := ops.syncFile(tmp); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("offsite: syncing the temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("offsite: closing the temp file: %w", err)
	}
	if err := ops.rename(tmpPath, filepath.Join(dir, SettingsFileName)); err != nil {
		return fmt.Errorf("offsite: replacing the settings file: %w", err)
	}
	renamed = true
	if err := ops.syncDir(dir); err != nil {
		// The new file is in place; only its durability is unproven.
		return fmt.Errorf("offsite: syncing %s: %w: %w", dir, ErrNotDurable, err)
	}
	return nil
}

// SweepTemps removes the temp files an interrupted SaveSettings left in dir. They
// hold the same secrets as the settings file, so Remove clears them too. Best
// effort: a file that cannot be removed is left for the next write, and a missing
// directory is nothing to sweep. The write that follows a sweep is serialised by the
// caller, so a live temp file is never removed from under it.
func SweepTemps(dir string) {
	if dir == "" {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() && strings.HasPrefix(name, SettingsFileName+".") && strings.HasSuffix(name, ".tmp") {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

// SetAsideName is where SetAside keeps an invalid settings file (ADR-065
// section 5). One name, so there is only ever one copy: a later invalid file
// replaces the earlier copy. It does not end in .tmp, so SweepTemps leaves it.
const SetAsideName = SettingsFileName + ".invalid"

// SetAside moves an invalid settings file out of the way before a save replaces
// it (ADR-065 section 5): renamed to SetAsideName in the same directory, 0600,
// the directory fsynced. The old file may hold the only copy of the passphrase
// that opens the backups already in the bucket, so it is kept, not overwritten.
// It returns the path it moved the file to. A failure means nothing moved, and
// the caller must not save over the file.
func SetAside(dir string) (string, error) {
	from := filepath.Join(dir, SettingsFileName)
	to := filepath.Join(dir, SetAsideName)
	if err := os.Rename(from, to); err != nil {
		return "", fmt.Errorf("offsite: moving the invalid settings file aside: %w", err)
	}
	if err := os.Chmod(to, fileMode); err != nil {
		return to, fmt.Errorf("offsite: securing %s: %w", to, err)
	}
	if err := syncDirectory(dir); err != nil {
		return to, fmt.Errorf("%w: after moving the invalid settings file aside: %w", ErrNotDurable, err)
	}
	return to, nil
}

// fileOps are the three steps of the atomic write whose order is the point;
// a test swaps in a recorder.
type fileOps struct {
	syncFile func(*os.File) error
	rename   func(oldPath, newPath string) error
	syncDir  func(dir string) error
}

var osOps = fileOps{
	syncFile: func(f *os.File) error { return f.Sync() },
	rename:   os.Rename,
	syncDir:  syncDirectory,
}

// syncDirectory fsyncs dir so a rename into it survives a power loss. A volume
// that cannot fsync a directory (EINVAL, ENOTSUP, ENOSYS) gives no such guarantee
// and that is not a failed write.
func syncDirectory(dir string) error {
	d, err := os.Open(dir) //nolint:gosec // dir is derived from URUNI_DB
	if err != nil {
		return err
	}
	syncErr := d.Sync()
	closeErr := d.Close()
	if syncErr != nil && !errors.Is(syncErr, errors.ErrUnsupported) &&
		!errors.Is(syncErr, syscall.EINVAL) && !errors.Is(syncErr, syscall.ENOTSUP) && !errors.Is(syncErr, syscall.ENOSYS) {
		return syncErr
	}
	return closeErr
}
