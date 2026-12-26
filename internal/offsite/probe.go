package offsite

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
)

// ProbeKey is the object the connection test writes. It is overwritten every
// time, since nothing is ever deleted, and it never parses as a backup's name.
const ProbeKey = "uruni-connection-test.age"

// probeMaxPlain bounds what the test reads back: the probe is a few dozen bytes.
const probeMaxPlain = 4096

// StepResult is how one step of the connection test ended. A step that was not tried
// has Tried false and no Err.
type StepResult struct {
	Tried bool
	Err   error
}

// ConnectionReport is the connection test's answer, one result per permission the
// credentials need (ADR-053, ADR-057 section 5).
type ConnectionReport struct {
	Put, List, Get StepResult
}

// OK reports whether every step was tried and worked.
func (r ConnectionReport) OK() bool {
	for _, s := range []StepResult{r.Put, r.List, r.Get} {
		if !s.Tried || s.Err != nil {
			return false
		}
	}
	return true
}

// CheckConnection tries the three permissions the credentials need, each on its own:
// it writes a small age-encrypted probe at ProbeKey, lists with a one-key page, and
// reads the probe back and decrypts it with passphrase, checking that what came back
// is what went in. The list is tried even when the write failed; the read is not, since
// an object left by an earlier test would answer for one this test never wrote. It uses
// the shared scrypt slot twice.
//
// A step's Err is one CategoryOf maps to what the treasurer is told; it never carries
// a provider's message or body. The error returned is for the test as a whole: the
// caller cancelled it, or the probe could not be made.
func CheckConnection(ctx context.Context, store Store, passphrase string) (ConnectionReport, error) {
	var report ConnectionReport
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return report, fmt.Errorf("offsite: reading randomness: %w", err)
	}
	plain := []byte("uruni connection test " + hex.EncodeToString(nonce[:]))

	var sealed bytes.Buffer
	if err := Encrypt(ctx, &sealed, bytes.NewReader(plain), passphrase); err != nil {
		return report, err
	}
	sum := sha256.Sum256(sealed.Bytes())

	report.Put = StepResult{Tried: true, Err: store.Put(ctx, ProbeKey, bytes.NewReader(sealed.Bytes()), int64(sealed.Len()), hex.EncodeToString(sum[:]))}
	if errors.Is(ctx.Err(), context.Canceled) {
		return report, ctx.Err()
	}

	_, err := store.List(ctx, ListOptions{Prefix: ProbeKey, MaxKeys: 1})
	report.List = StepResult{Tried: true, Err: err}
	if errors.Is(ctx.Err(), context.Canceled) {
		return report, ctx.Err()
	}

	if report.Put.Err == nil {
		report.Get = StepResult{Tried: true, Err: readProbe(ctx, store, passphrase, plain)}
		if errors.Is(ctx.Err(), context.Canceled) {
			return report, ctx.Err()
		}
	}
	return report, nil
}

// readProbe reads the probe back and checks that it opens to want.
func readProbe(ctx context.Context, store Store, passphrase string, want []byte) error {
	obj, err := store.Get(ctx, ProbeKey)
	if err != nil {
		return err
	}
	defer func() { _ = obj.Body.Close() }()
	var back bytes.Buffer
	if err := Decrypt(ctx, &back, obj.Body, passphrase, probeMaxPlain); err != nil {
		return err
	}
	if !bytes.Equal(back.Bytes(), want) {
		return errors.New("offsite: the probe came back different from what was written")
	}
	return nil
}
