package offsite

import "context"

// SettingsLock is the one lock over the settings file: it serialises the
// read-modify-write of a save, a remove or a passphrase change, and whoever
// writes something that holds only while the file still says what they read (a
// backup mail's marks). `serve` builds one and hands it to both sides.
//
// It is a one-slot lock that can be abandoned: a request queued behind a slow
// save (a bucket listing can take a minute) gives up when its context ends
// instead of holding a connection for as long as the one in front.
type SettingsLock chan struct{}

// NewSettingsLock is a free lock.
func NewSettingsLock() SettingsLock { return make(SettingsLock, 1) }

// Lock takes the lock, or returns ctx's error.
func (l SettingsLock) Lock(ctx context.Context) error {
	// A cancelled context never wins a free slot: select picks at random between
	// ready cases.
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case l <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Unlock frees a lock taken with Lock.
func (l SettingsLock) Unlock() { <-l }
