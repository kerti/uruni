package backup

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/kerti/uruni/internal/offsite"
)

// ParseEncryptedUpload is ParseUpload for an age file (ADR-053): it decrypts src
// with passphrase into a staging file in backupDir and hands ParseUpload nothing
// until the stream has ended cleanly, because age only knows a file is cut short
// or altered when it reaches the end. The ciphertext is read through
// offsite.CiphertextLimit(MaxUploadBytes) and the plaintext through
// MaxUploadBytes, each failing as soon as it is crossed. ParseUpload stays the one
// gate: what decrypts is still a zip that must pass every check it makes.
//
// The staging file is removed on every failure. On success it is the returned
// ParsedUpload.StagingPath, owned by the caller exactly as for a plain upload.
// Errors are offsite's (ErrWrongPassphrase, ErrDamaged, ErrWorkFactor, the two
// too-large errors) or ParseUpload's.
func ParseEncryptedUpload(ctx context.Context, src io.Reader, passphrase, backupDir string) (ParsedUpload, error) {
	f, err := CreateRestoreStagingTemp(backupDir)
	if err != nil {
		return ParsedUpload{}, err
	}
	path := f.Name()
	fail := func(err error) (ParsedUpload, error) {
		_ = f.Close()
		_ = os.Remove(path)
		return ParsedUpload{}, err
	}

	if err := offsite.Decrypt(ctx, f, src, passphrase, MaxUploadBytes); err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		return fail(fmt.Errorf("backup: closing the decrypted staging file: %w", err))
	}
	parsed, err := ParseUpload(path)
	if err != nil {
		return fail(err)
	}
	return parsed, nil
}
