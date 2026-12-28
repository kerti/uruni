package backup

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// ErrDumpDamaged is a dump whose contents do not prove the hash in its name
// (ADR-065): a zip that does not open, an entry that fails its own checksum, no
// uruni.json, or a recomputed hash that differs. The file has been moved aside
// as <name>.damaged by the time a caller sees this error.
var ErrDumpDamaged = errors.New("backup: dump is damaged")

// damagedSuffix is what a damaged dump is renamed with (ADR-065 section 4). The
// name no longer matches dumpNamePattern, so ListDumps, retention, uploads and
// mail never see the file again, across restarts too. The app never deletes it.
const damagedSuffix = ".damaged"

// proveDumpFile reads the whole dump at path and checks it against the hash in
// its name (ADR-065 section 1). Every entry is read to its end, so archive/zip
// checks each entry's CRC-32. The hash is recomputed exactly as changeHash does
// at write time: uruni.json's bytes, plus the receipts the document names that
// the zip does not hold (planDump's missing set, which writeTo leaves out).
//
// A file that cannot be opened is returned as is (fs.ErrNotExist for one pruned
// meanwhile); every other failure wraps ErrDumpDamaged.
func proveDumpFile(path string, want DumpInfo) error {
	//nolint:gosec // path is backupDir joined with a name ListDumps returned
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	damaged := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s", ErrDumpDamaged, fmt.Sprintf(format, args...))
	}

	zr, err := zip.NewReader(f, info.Size())
	if err != nil {
		return damaged("not a zip: %v", err)
	}
	if len(zr.File) > MaxZipEntries {
		return damaged("%d entries", len(zr.File))
	}
	remaining := MaxUnzippedBytes
	held := make(map[string]bool, len(zr.File))
	var docBytes []byte
	for _, zf := range zr.File {
		if held[zf.Name] {
			return damaged("entry %s twice", zf.Name)
		}
		held[zf.Name] = true
		limit := remaining
		if zf.Name == jsonFilename && MaxDocumentBytes < limit {
			limit = MaxDocumentBytes
		}
		data, n, err := readWholeEntry(zf, limit, zf.Name == jsonFilename)
		if err != nil {
			return damaged("%s: %v", zf.Name, err)
		}
		remaining -= n
		if zf.Name == jsonFilename {
			docBytes = data
		}
	}
	if docBytes == nil {
		return damaged("no %s", jsonFilename)
	}

	// Only the receipt paths are needed, and their shape is the same in every
	// format version (backup.go and upgrade.go both tag them "receipts"/"path").
	var refs struct {
		Receipts []struct {
			Path string `json:"path"`
		} `json:"receipts"`
	}
	if err := json.Unmarshal(docBytes, &refs); err != nil {
		return damaged("%s does not decode: %v", jsonFilename, err)
	}
	var missing []string
	for _, r := range refs.Receipts {
		if !held[receiptsDir+r.Path] {
			missing = append(missing, r.Path)
		}
	}
	if got := shortHash(changeHash(docBytes, missing)); got != want.Hash {
		return damaged("contents hash to %s, the name says %s", got, want.Hash)
	}
	return nil
}

// readWholeEntry reads one entry to its end, so archive/zip's CRC-32 check runs,
// refusing to read past limit whatever the header claims. keep returns the bytes
// (uruni.json); otherwise they are discarded as they are read.
func readWholeEntry(zf *zip.File, limit int64, keep bool) ([]byte, int64, error) {
	rc, err := zf.Open()
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rc.Close() }()
	src := io.LimitReader(rc, limit+1)
	if keep {
		data, err := io.ReadAll(src)
		if err != nil {
			return nil, 0, err
		}
		if int64(len(data)) > limit {
			return nil, 0, errors.New("larger than a backup ever holds")
		}
		return data, int64(len(data)), nil
	}
	n, err := io.Copy(io.Discard, src)
	if err != nil {
		return nil, 0, err
	}
	if n > limit {
		return nil, 0, errors.New("larger than a backup ever holds")
	}
	return nil, n, nil
}

// soundDump is what the proof record holds for a file proven sound: its size
// and modification time when it was read (ADR-065 section 3). Not the time in
// its name, so a future-dated name changes nothing here.
type soundDump struct {
	size int64
	mod  time.Time
}

// proofRecord is the process-wide record of dumps proven sound, keyed by path. A
// dump is written once by temp-and-rename and never rewritten, so a path whose
// size and modification time still match has not been replaced. Bounded by
// retention: an entry for a path that is gone is never looked at again, and
// forget drops it when the file is moved aside.
type proofRecord struct {
	mu    sync.Mutex
	sound map[string]soundDump
}

var proofs = &proofRecord{sound: map[string]soundDump{}}

func (p *proofRecord) matches(path string, info fs.FileInfo) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	s, ok := p.sound[path]
	return ok && s.size == info.Size() && s.mod.Equal(info.ModTime())
}

func (p *proofRecord) remember(path string, info fs.FileInfo) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sound[path] = soundDump{size: info.Size(), mod: info.ModTime()}
}

func (p *proofRecord) forget(path string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.sound, path)
}

// ProveDump proves the dump name in backupDir in full, every time (ADR-065
// section 2: before an upload, a refresh, a mail or reusing a safety copy). A
// damaged dump is moved aside as <name>.damaged, logged as a warning on logger,
// and answered with ErrDumpDamaged; one that is gone answers fs.ErrNotExist.
// logger must not be nil.
func ProveDump(backupDir, name string, logger *slog.Logger) error {
	return proveDump(backupDir, name, false, logger)
}

// proveDumpRecorded is ProveDump for the hourly "nothing new" check and the
// scheduled window (ADR-065 section 3): a dump already proven sound by this
// process, with the same size and modification time, is not read again.
func proveDumpRecorded(backupDir, name string, logger *slog.Logger) error {
	return proveDump(backupDir, name, true, logger)
}

func proveDump(backupDir, name string, recorded bool, logger *slog.Logger) error {
	want, ok := parseDumpName(name)
	if !ok {
		return fmt.Errorf("backup: %q is not a dump name", name)
	}
	path := filepath.Join(backupDir, name)
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if recorded && proofs.matches(path, info) {
		return nil
	}
	err = proveDumpFile(path, want)
	switch {
	case err == nil:
		proofs.remember(path, info)
		return nil
	case !errors.Is(err, ErrDumpDamaged):
		return err
	}
	proofs.forget(path)
	aside := path + damagedSuffix
	if mvErr := os.Rename(path, aside); mvErr != nil {
		logger.Warn("a backup is damaged and could not be moved aside", "name", name, "reason", err.Error(), "error", mvErr)
		return err
	}
	_ = os.Chmod(aside, 0o600)
	logger.Warn("a backup is damaged; moved aside, a fresh one will be written", "name", name, "moved_to", filepath.Base(aside), "reason", err.Error())
	return err
}
