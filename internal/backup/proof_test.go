package backup

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeSoundDump writes one real scheduled dump of the fixture fund and returns
// its name.
func writeSoundDump(t *testing.T, removeReceipts bool) (backupDir, name string) {
	t.Helper()
	sqlDB := newTestDB(t)
	uploadsDir := t.TempDir()
	buildFixture(t, sqlDB, uploadsDir)
	if removeReceipts {
		entries, err := os.ReadDir(uploadsDir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) == 0 {
			t.Fatal("the fixture has no receipt file to remove")
		}
		for _, e := range entries {
			if err := os.Remove(filepath.Join(uploadsDir, e.Name())); err != nil {
				t.Fatal(err)
			}
		}
	}
	backupDir = t.TempDir()
	name, err := WriteDump(context.Background(), sqlDB, uploadsDir, backupDir, KindScheduled, jakartaTime(2026, 9, 29, 3, 0, 0))
	if err != nil {
		t.Fatalf("WriteDump() = %v", err)
	}
	return backupDir, name
}

// flipMiddleByte damages a file in place without changing its size.
func flipMiddleByte(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // path is a dump in this test's own temp dir
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)/2] ^= 0xff
	if err := os.WriteFile(path, data, 0o600); err != nil { //nolint:gosec // same temp-dir path
		t.Fatal(err)
	}
}

func TestProveDumpAcceptsWhatTheAppWrote(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		removed bool
	}{
		{"with its receipt photos", false},
		{"with a receipt photo gone from disk", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir, name := writeSoundDump(t, tc.removed)
			if err := ProveDump(dir, name, testDiscardLogger()); err != nil {
				t.Fatalf("ProveDump() = %v, want a sound dump", err)
			}
			if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
				t.Errorf("a sound dump was moved: %v", err)
			}
		})
	}
}

func TestProveDumpMovesADamagedDumpAside(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		damage func(t *testing.T, dir, name string) string // returns the name to prove
	}{
		{"cut short", func(t *testing.T, dir, name string) string {
			truncateDump(t, dir, name)
			return name
		}},
		{"a byte changed inside", func(t *testing.T, dir, name string) string {
			flipMiddleByte(t, filepath.Join(dir, name))
			return name
		}},
		{"a sound file under another hash", func(t *testing.T, dir, name string) string {
			info, _ := parseDumpName(name)
			other := strings.Replace(name, info.Hash, "000000000000", 1)
			if err := os.Rename(filepath.Join(dir, name), filepath.Join(dir, other)); err != nil {
				t.Fatal(err)
			}
			return other
		}},
		{"not a zip", func(t *testing.T, dir, name string) string {
			if err := os.WriteFile(filepath.Join(dir, name), []byte("not a zip"), 0o600); err != nil {
				t.Fatal(err)
			}
			return name
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir, written := writeSoundDump(t, false)
			name := tc.damage(t, dir, written)
			err := ProveDump(dir, name, testDiscardLogger())
			if !errors.Is(err, ErrDumpDamaged) {
				t.Fatalf("ProveDump() = %v, want ErrDumpDamaged", err)
			}
			wantMovedAside(t, dir, name)
		})
	}
}

func TestProveDumpOfAGoneDumpIsNotExist(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	name := BuildDumpName(jakartaTime(2026, 9, 29, 3, 0, 0), KindScheduled, FormatVersion, "aaaaaaaaaaaa")
	if err := ProveDump(dir, name, testDiscardLogger()); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("ProveDump() = %v, want fs.ErrNotExist", err)
	}
}

// The record spares the hourly check a full read of a file it already proved
// (ADR-065 section 3), keyed by size and modification time; a full proof reads
// it again whatever the record says.
func TestTheRecordedProofReadsAFileOnlyOnce(t *testing.T) {
	t.Parallel()
	dir, name := writeSoundDump(t, false)
	if err := proveDumpRecorded(dir, name, testDiscardLogger()); err != nil {
		t.Fatalf("first recorded proof = %v", err)
	}

	// Damage that keeps the size and the modification time: the record cannot see it.
	path := filepath.Join(dir, name)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	flipMiddleByte(t, path)
	if err := os.Chtimes(path, time.Now(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := proveDumpRecorded(dir, name, testDiscardLogger()); err != nil {
		t.Errorf("recorded proof after same-size damage = %v, want the record trusted", err)
	}
	if err := ProveDump(dir, name, testDiscardLogger()); !errors.Is(err, ErrDumpDamaged) {
		t.Errorf("full proof = %v, want ErrDumpDamaged", err)
	}
	wantMovedAside(t, dir, name)
}

// A file replaced at the same path (another size or time) is proven again.
func TestTheRecordedProofReadsAReplacedFileAgain(t *testing.T) {
	t.Parallel()
	dir, name := writeSoundDump(t, false)
	if err := proveDumpRecorded(dir, name, testDiscardLogger()); err != nil {
		t.Fatalf("first recorded proof = %v", err)
	}
	truncateDump(t, dir, name)
	if err := proveDumpRecorded(dir, name, testDiscardLogger()); !errors.Is(err, ErrDumpDamaged) {
		t.Errorf("recorded proof of a replaced file = %v, want ErrDumpDamaged", err)
	}
}
