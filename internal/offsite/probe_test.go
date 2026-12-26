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
	if r, err := CheckConnection(context.Background(), m, goodPassphrase); err != nil || !r.OK() {
		t.Fatalf("CheckConnection() = %+v, %v; want every step to work", r, err)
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
	if r, err := CheckConnection(context.Background(), m, goodPassphrase); err != nil || !r.OK() {
		t.Fatalf("CheckConnection() = %+v, %v; want every step to work", r, err)
	}
	if len(m.objects) != 1 {
		t.Errorf("bucket holds %d objects after two runs, want the one probe", len(m.objects))
	}
}

// Each step is answered on its own (ADR-057 section 5): one that fails never hides
// how the others went. "" is a step that worked, "-" one that was not tried.
func TestCheckConnectionAnswersEachStepOnItsOwn(t *testing.T) {
	refused := func(op string, c Category) error { return &Error{Op: op, Category: c, Status: 403} }
	comesBackAs := func(plain, passphrase string) func(string, []byte) []byte {
		return func(string, []byte) []byte {
			var other bytes.Buffer
			_ = Encrypt(context.Background(), &other, strings.NewReader(plain), passphrase)
			return other.Bytes()
		}
	}
	cases := []struct {
		name           string
		setup          func(*memStore)
		put, list, get string
	}{
		{"everything works", func(*memStore) {}, "", "", ""},
		{"put refused", func(m *memStore) { m.putErr = refused(opPut, CategoryAccessDenied) }, "access_denied", "", "-"},
		{"put refused, with a probe from an earlier test there", func(m *memStore) {
			m.objects[ProbeKey] = comesBackAs("an older probe", goodPassphrase)("", nil)
			m.putErr = refused(opPut, CategoryAccessDenied)
		}, "access_denied", "", "-"},
		{"list refused", func(m *memStore) { m.listErr = refused(opList, CategoryAccessDenied) }, "", "access_denied", ""},
		{"get refused", func(m *memStore) { m.getErr = refused(opGet, CategoryAccessDenied) }, "", "", "access_denied"},
		{"nothing reachable", func(m *memStore) {
			m.putErr, m.listErr = refused(opPut, CategoryCannotConnect), refused(opList, CategoryCannotConnect)
		}, "cannot_connect", "cannot_connect", "-"},
		{"two steps fail for their own reasons", func(m *memStore) {
			m.listErr, m.getErr = refused(opList, CategoryAccessDenied), refused(opGet, CategoryNotFound)
		}, "", "access_denied", "not_found"},
		{"it opens under another passphrase", func(m *memStore) { m.afterPut = comesBackAs("x", "some other passphrase") }, "", "", "bad_passphrase"},
		{"it is not age at all", func(m *memStore) {
			m.afterPut = func(string, []byte) []byte { return []byte("<html>captive portal</html>") }
		}, "", "", "other"},
		{"it is another valid file", func(m *memStore) { m.afterPut = comesBackAs("an older probe", goodPassphrase) }, "", "", "other"},
	}
	say := func(r StepResult) string {
		switch {
		case !r.Tried:
			return "-"
		case r.Err == nil:
			return ""
		default:
			return string(CategoryOf(r.Err))
		}
	}
	for _, c := range cases {
		m := newMemStore()
		c.setup(m)
		r, err := CheckConnection(context.Background(), m, goodPassphrase)
		if err != nil {
			t.Errorf("%s: err = %v, want a report", c.name, err)
			continue
		}
		if put, list, get := say(r.Put), say(r.List), say(r.Get); put != c.put || list != c.list || get != c.get {
			t.Errorf("%s: put %q list %q get %q, want %q %q %q", c.name, put, list, get, c.put, c.list, c.get)
		}
		if want := c.put+c.list+c.get == ""; r.OK() != want {
			t.Errorf("%s: OK() = %v, want %v", c.name, r.OK(), want)
		}
	}
}

func TestCheckConnectionHonoursACancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m := newMemStore()
	if _, err := CheckConnection(ctx, m, goodPassphrase); !errors.Is(err, context.Canceled) {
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
