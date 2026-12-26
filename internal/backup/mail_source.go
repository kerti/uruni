package backup

import (
	"fmt"
	"os"
	"time"
)

// What a backup by mail (internal/backupmail, ADR-058 section 4) needs of the
// backup directory. It reads dumps and never writes one (M19).

// NewestSendableDump is the newest scheduled or manual dump in dir that is not
// dated later than now, the clamp the off-site status uses; ok is false when
// there is none.
func NewestSendableDump(dir string, now time.Time) (dump DumpInfo, ok bool, err error) {
	local, err := localUploadableDumps(dir)
	if err != nil {
		return DumpInfo{}, false, err
	}
	for _, d := range local { // newest first
		if !d.When.After(now) {
			return d, true, nil
		}
	}
	return DumpInfo{}, false, nil
}

// CreateTemp opens a new 0600 file in dir under the dumps' temp prefix, so the
// boot sweep removes one a crash left behind. The caller removes it.
func CreateTemp(dir string) (*os.File, error) {
	f, err := os.CreateTemp(dir, tempPrefix+"*")
	if err != nil {
		return nil, fmt.Errorf("backup: creating a temp file: %w", err)
	}
	return f, nil
}
