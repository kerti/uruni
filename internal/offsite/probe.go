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

// CheckConnection proves the three permissions the credentials need, not one
// (ADR-053): it writes a small age-encrypted probe at ProbeKey, lists with a
// one-key page, reads the probe back and decrypts it with passphrase, checking
// that what came back is what went in. It uses the shared scrypt slot twice.
//
// A failure is an error CategoryOf maps to what the treasurer is told; it never
// carries a provider's message or body.
func CheckConnection(ctx context.Context, store Store, passphrase string) error {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return fmt.Errorf("offsite: reading randomness: %w", err)
	}
	plain := []byte("uruni connection test " + hex.EncodeToString(nonce[:]))

	var sealed bytes.Buffer
	if err := Encrypt(ctx, &sealed, bytes.NewReader(plain), passphrase); err != nil {
		return err
	}
	sum := sha256.Sum256(sealed.Bytes())
	if err := store.Put(ctx, ProbeKey, bytes.NewReader(sealed.Bytes()), int64(sealed.Len()), hex.EncodeToString(sum[:])); err != nil {
		return err
	}

	if _, err := store.List(ctx, ListOptions{Prefix: ProbeKey, MaxKeys: 1}); err != nil {
		return err
	}

	obj, err := store.Get(ctx, ProbeKey)
	if err != nil {
		return err
	}
	defer func() { _ = obj.Body.Close() }()
	var back bytes.Buffer
	if err := Decrypt(ctx, &back, obj.Body, passphrase, probeMaxPlain); err != nil {
		return err
	}
	if !bytes.Equal(back.Bytes(), plain) {
		return errors.New("offsite: the probe came back different from what was written")
	}
	return nil
}
