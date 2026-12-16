package offsite

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
)

// memStore is an in-memory Store: what the connection test is run against, and the
// shape of the fake the HTTP tests use.
type memStore struct {
	mu      sync.Mutex
	objects map[string][]byte
	putErr  error
	listErr error
	getErr  error
	// afterPut, when set, replaces what a later Get returns.
	afterPut func(key string, body []byte) []byte
	calls    []string
}

func newMemStore() *memStore { return &memStore{objects: map[string][]byte{}} }

func (m *memStore) Put(_ context.Context, key string, body io.ReaderAt, size int64, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, "put "+key)
	if m.putErr != nil {
		return m.putErr
	}
	buf := make([]byte, size)
	if _, err := body.ReadAt(buf, 0); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if m.afterPut != nil {
		buf = m.afterPut(key, buf)
	}
	m.objects[key] = buf
	return nil
}

func (m *memStore) Get(_ context.Context, key string) (*Object, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, "get "+key)
	if m.getErr != nil {
		return nil, m.getErr
	}
	b, ok := m.objects[key]
	if !ok {
		return nil, &Error{Op: opGet, Category: CategoryNotFound, Status: 404, Code: "NoSuchKey"}
	}
	return &Object{Body: io.NopCloser(bytes.NewReader(b)), Size: int64(len(b))}, nil
}

func (m *memStore) List(_ context.Context, opts ListOptions) ([]ObjectInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, "list")
	if m.listErr != nil {
		return nil, m.listErr
	}
	var out []ObjectInfo
	for k, v := range m.objects {
		if strings.HasPrefix(k, opts.Prefix) {
			out = append(out, ObjectInfo{Key: k, Size: int64(len(v))})
		}
	}
	if opts.MaxKeys > 0 && len(out) > opts.MaxKeys {
		out = out[:opts.MaxKeys]
	}
	return out, nil
}

func TestCheckConnectionWritesListsReadsAndDecryptsTheProbe(t *testing.T) {
	m := newMemStore()
	if err := CheckConnection(context.Background(), m, goodPassphrase); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(m.calls, ","); got != "put "+ProbeKey+",list,get "+ProbeKey {
		t.Errorf("calls = %s, want put, list, get of %s", got, ProbeKey)
	}
	// What sits in the bucket is age, openable with the passphrase, and it is the
	// same object every time: the second run overwrites.
	var plain bytes.Buffer
	if err := Decrypt(context.Background(), &plain, bytes.NewReader(m.objects[ProbeKey]), goodPassphrase, probeMaxPlain); err != nil {
		t.Fatalf("the probe does not open with the passphrase: %v", err)
	}
	if err := CheckConnection(context.Background(), m, goodPassphrase); err != nil {
		t.Fatal(err)
	}
	if len(m.objects) != 1 {
		t.Errorf("bucket holds %d objects after two runs, want the one probe", len(m.objects))
	}
}

func TestCheckConnectionAnswersACategoryForEachFailingStep(t *testing.T) {
	denied := &Error{Op: opPut, Category: CategoryAccessDenied, Status: 403, Code: "AccessDenied"}
	cases := []struct {
		name  string
		setup func(*memStore)
		want  Category
	}{
		{"put refused", func(m *memStore) { m.putErr = denied }, CategoryAccessDenied},
		{"list refused", func(m *memStore) {
			m.listErr = &Error{Op: opList, Category: CategoryAccessDenied, Status: 403}
		}, CategoryAccessDenied},
		{"get refused", func(m *memStore) {
			m.getErr = &Error{Op: opGet, Category: CategoryNotFound, Status: 404}
		}, CategoryNotFound},
		{"bucket missing", func(m *memStore) {
			m.putErr = &Error{Op: opPut, Category: CategoryBucketMissing, Status: 404}
		}, CategoryBucketMissing},
		{"the object read back opens under another passphrase", func(m *memStore) {
			m.afterPut = func(_ string, _ []byte) []byte {
				var other bytes.Buffer
				_ = Encrypt(context.Background(), &other, strings.NewReader("x"), "some other passphrase")
				return other.Bytes()
			}
		}, CategoryBadPassphrase},
		{"the object read back is not age at all", func(m *memStore) {
			m.afterPut = func(string, []byte) []byte { return []byte("<html>captive portal</html>") }
		}, CategoryOther},
		{"the object read back is another valid file", func(m *memStore) {
			m.afterPut = func(string, []byte) []byte {
				var other bytes.Buffer
				_ = Encrypt(context.Background(), &other, strings.NewReader("an older probe"), goodPassphrase)
				return other.Bytes()
			}
		}, CategoryOther},
	}
	for _, c := range cases {
		m := newMemStore()
		c.setup(m)
		err := CheckConnection(context.Background(), m, goodPassphrase)
		if err == nil {
			t.Errorf("%s: succeeded", c.name)
			continue
		}
		if got := CategoryOf(err); got != c.want {
			t.Errorf("%s: category = %s, want %s (err: %v)", c.name, got, c.want, err)
		}
	}
}

func TestCheckConnectionStopsAtTheFirstFailure(t *testing.T) {
	m := newMemStore()
	m.putErr = &Error{Op: opPut, Category: CategoryCannotConnect}
	_ = CheckConnection(context.Background(), m, goodPassphrase)
	if got := strings.Join(m.calls, ","); got != "put "+ProbeKey {
		t.Errorf("calls after a failed put = %s, want only the put", got)
	}
}

func TestCheckConnectionHonoursACancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m := newMemStore()
	if err := CheckConnection(ctx, m, goodPassphrase); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	if len(m.calls) != 0 {
		t.Errorf("a cancelled test still made calls: %v", m.calls)
	}
}

func TestCategoryOf(t *testing.T) {
	cases := []struct {
		err  error
		want Category
	}{
		{&Error{Category: CategoryWrongRegion}, CategoryWrongRegion},
		{&Error{Category: Category("made up")}, CategoryOther},
		{ErrWrongPassphrase, CategoryBadPassphrase},
		{ErrDamaged, CategoryOther},
		{errors.New("anything"), CategoryOther},
	}
	for _, c := range cases {
		if got := CategoryOf(c.err); got != c.want {
			t.Errorf("CategoryOf(%v) = %s, want %s", c.err, got, c.want)
		}
	}
}
