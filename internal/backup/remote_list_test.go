package backup

import (
	"testing"

	"github.com/kerti/uruni/internal/offsite"
)

func obj(key string, size int64) offsite.ObjectInfo { return offsite.ObjectInfo{Key: key, Size: size} }

// ADR-053: one row per dump, from the object with the highest N present, in the
// name's instant order, foreign names ignored.
func TestLatestRemoteDumpsKeepsTheHighestGenerationPerDump(t *testing.T) {
	t.Parallel()
	const (
		a = "uruni-20261001-003000-daily-fv2-aaaaaaaaaaaa"
		b = "uruni-20261003-003000-daily-fv2-bbbbbbbbbbbb"
		c = "uruni-20261002-003000-daily-fv2-cccccccccccc"
	)
	got := LatestRemoteDumps([]offsite.ObjectInfo{
		obj(a+".k1.zip.age", 10), obj(a+".k3.zip.age", 30), obj(a+".k2.zip.age", 20),
		obj(b+".k2.zip.age", 22),
		obj(c+".k1.zip.age", 11),
		obj("uruni-connection-test.age", 5),
		obj("notes.txt", 5),
		obj(a+".zip", 5), // a local dump's name is not an object name
		obj(b+".k0.zip.age", 5),
	})
	want := []struct {
		key string
		gen int
		sz  int64
	}{
		{b + ".k2.zip.age", 2, 22}, // newest first
		{c + ".k1.zip.age", 1, 11},
		{a + ".k3.zip.age", 3, 30}, // the highest N, whatever order they listed in
	}
	if len(got) != len(want) {
		t.Fatalf("LatestRemoteDumps = %d rows (%+v), want %d", len(got), got, len(want))
	}
	for i, w := range want {
		if got[i].Key != w.key || got[i].KeyGeneration != w.gen || got[i].Size != w.sz {
			t.Errorf("row %d = %q N=%d size=%d, want %q N=%d size=%d", i, got[i].Key, got[i].KeyGeneration, got[i].Size, w.key, w.gen, w.sz)
		}
	}
	if got[0].Dump.Name != b+".zip" {
		t.Errorf("row 0 dump name = %q, want the dump's local name", got[0].Dump.Name)
	}
}

// A zone change keeps the order exact: the instant, not the wall-clock digits.
func TestLatestRemoteDumpsSortsByInstantAcrossZones(t *testing.T) {
	t.Parallel()
	// 00:30 WIT (UTC+9) on the 2nd is 15:30 UTC on the 1st; 23:00 WIB (UTC+7) on
	// the 1st is 16:00 UTC, which is later although its digits are smaller.
	const (
		wit = "uruni-20261002-003000-utc9-daily-fv2-aaaaaaaaaaaa"
		wib = "uruni-20261001-230000-daily-fv2-bbbbbbbbbbbb"
	)
	got := LatestRemoteDumps([]offsite.ObjectInfo{obj(wit+".k1.zip.age", 1), obj(wib+".k1.zip.age", 1)})
	if len(got) != 2 || got[0].Dump.Name != wib+".zip" || got[1].Dump.Name != wit+".zip" {
		t.Fatalf("order = %+v, want the WIB dump (the later instant) first", got)
	}
}

func TestLatestRemoteDumpsOfNothingIsAnEmptyList(t *testing.T) {
	t.Parallel()
	for _, in := range [][]offsite.ObjectInfo{nil, {obj("uruni-connection-test.age", 1)}} {
		if got := LatestRemoteDumps(in); got == nil || len(got) != 0 {
			t.Errorf("LatestRemoteDumps(%v) = %#v, want a non-nil empty list", in, got)
		}
	}
}

func TestRemoteListPrefixCoversEveryGenerationOfOneDumpOnly(t *testing.T) {
	t.Parallel()
	const stem = "uruni-20261001-003000-utc8-daily-fv2-aaaaaaaaaaaa"
	prefix, ok := RemoteListPrefix(stem + ".zip")
	if !ok || prefix != stem+".k" {
		t.Fatalf("RemoteListPrefix = %q, %v, want %q", prefix, ok, stem+".k")
	}
	for _, name := range []string{"notes.txt", stem + ".k4.zip.age", stem, "../" + stem + ".zip"} {
		if _, ok := RemoteListPrefix(name); ok {
			t.Errorf("RemoteListPrefix(%q) accepted a name that is not a dump's plain name", name)
		}
	}
}

// RemoteDumpNamed picks the highest generation of the one dump asked for, old or new name.
func TestRemoteDumpNamedPicksTheHighestGenerationOfThatDump(t *testing.T) {
	t.Parallel()
	const (
		old     = "uruni-20261001-003000-utc8-daily-fv2-aaaaaaaaaaaa" // an object an earlier version uploaded
		current = "uruni-20261224-012345-utc-scheduled-fv3-bbbbbbbbbbbb"
	)
	objects := []offsite.ObjectInfo{
		obj(old+".k1.zip.age", 10), obj(old+".k3.zip.age", 30), obj(old+".k2.zip.age", 20),
		obj(current+".k2.zip.age", 22), obj("uruni-connection-test.age", 5),
	}
	got, ok := RemoteDumpNamed(objects, old+".zip")
	if !ok || got.Key != old+".k3.zip.age" || got.KeyGeneration != 3 || got.Size != 30 {
		t.Errorf("RemoteDumpNamed(old) = %+v, %v, want the k3 object", got, ok)
	}
	got, ok = RemoteDumpNamed(objects, current+".zip")
	if !ok || got.Key != current+".k2.zip.age" || got.KeyGeneration != 2 {
		t.Errorf("RemoteDumpNamed(new) = %+v, %v, want the k2 object", got, ok)
	}
	if _, ok := RemoteDumpNamed(objects, "uruni-20261001-003000-utc8-daily-fv2-cccccccccccc.zip"); ok {
		t.Error("RemoteDumpNamed found a dump the listing does not hold")
	}
	// The bare name never matches a key: only a plain dump name asks for an object.
	if _, ok := RemoteDumpNamed(objects, old+".k3.zip.age"); ok {
		t.Error("RemoteDumpNamed matched an object key")
	}
}
