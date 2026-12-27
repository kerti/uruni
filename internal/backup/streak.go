package backup

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// The off-site failure streak (ADR-058 section 3, M2 to M4): when the run of failed
// off-site runs began, and whether its alert went out. A file beside the off-site
// settings, never in the database (the database is the fund, and a streak is not):
// a restart then neither hides a streak nor alerts twice, and the streak's start is
// the status route's failure.since.
//
// It is state the app writes, 0600 in the settings' directory like the settings
// file, written through WriteFileAtomic. It holds no secret and no destination, so a
// change of destination, key or passphrase leaves it alone (M2): only the first
// fully successful run, or Remove, ends it.

// StreakFileName is the file in the off-site settings directory. It does not match
// the settings file's temp pattern, so offsite.SweepTemps never touches it.
const StreakFileName = "streak.json"

// streakTempPattern is the temp file's name for the atomic write.
const streakTempPattern = StreakFileName + ".*.tmp"

// OffsiteAlertAfter is how old a failure streak must be for its alert: 24h less the
// scheduler's 5-minute tolerance, as every window the scheduler keeps (ADR-057
// section 3).
const OffsiteAlertAfter = 24*time.Hour - PassTolerance

// Streak is the saved streak.
type Streak struct {
	// Since is the first failed run of the streak, or the first one after a recovery that
	// was never announced (RecoveredAt).
	Since time.Time
	// Alerted is whether the failing alert was accepted by at least one recipient.
	Alerted bool
	// RecoveredAt is set once an alerted streak has ended but its recovery mail has not
	// been accepted yet: only the announcement is owed, and every later good run tries it
	// again, as M3 retries the failing alert. A failure before it is accepted continues the
	// streak and clears this (#1033). Zero for a streak still failing.
	RecoveredAt time.Time
}

// streakRecord is the file's shape: Since is UTC, whole seconds, a literal Z (the
// wire's own form for backup times).
type streakRecord struct {
	Since       string `json:"since"`
	Alerted     bool   `json:"alerted"`
	RecoveredAt string `json:"recovered_at,omitempty"`
}

// LoadStreak reads the streak in dir. ok is false for no file, and for one that is not
// a streak (it is then treated as none and the next failure writes a fresh one): a
// streak file is never worth stopping a backup run for.
func LoadStreak(dir string) (s Streak, ok bool, err error) {
	//nolint:gosec // dir is derived from URUNI_DB, the file name is fixed
	raw, err := os.ReadFile(filepath.Join(dir, StreakFileName))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Streak{}, false, nil
		}
		return Streak{}, false, fmt.Errorf("backup: reading the failure streak: %w", err)
	}
	var rec streakRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return Streak{}, false, nil
	}
	since, err := time.Parse(undoTimeLayout, rec.Since)
	if err != nil {
		return Streak{}, false, nil
	}
	s = Streak{Since: since, Alerted: rec.Alerted}
	if rec.RecoveredAt != "" {
		if s.RecoveredAt, err = time.Parse(undoTimeLayout, rec.RecoveredAt); err != nil {
			return Streak{}, false, nil
		}
	}
	return s, true, nil
}

// SaveStreak writes the streak into dir (created 0700 if need be), atomically.
func SaveStreak(dir string, s Streak) error {
	rec := streakRecord{Since: s.Since.UTC().Truncate(time.Second).Format(undoTimeLayout), Alerted: s.Alerted}
	if !s.RecoveredAt.IsZero() {
		rec.RecoveredAt = s.RecoveredAt.UTC().Truncate(time.Second).Format(undoTimeLayout)
	}
	body, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("backup: encoding the failure streak: %w", err)
	}
	body = append(body, '\n')
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("backup: creating %s: %w", dir, err)
	}
	if err := WriteFileAtomic(dir, streakTempPattern, StreakFileName, func(w io.Writer) error {
		_, err := w.Write(body)
		return err
	}); err != nil {
		return fmt.Errorf("backup: writing the failure streak: %w", err)
	}
	return nil
}

// RemoveStreak deletes the streak; none is fine.
func RemoveStreak(dir string) error {
	if err := os.Remove(filepath.Join(dir, StreakFileName)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("backup: removing the failure streak: %w", err)
	}
	return nil
}
