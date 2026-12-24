package backup

import (
	"strings"
	"testing"
	"time"
)

func TestParseRemoteName(t *testing.T) {
	t.Parallel()
	const dump = "uruni-20261002-003000-utc8-daily-fv2-0123456789ab"
	cases := []struct {
		key  string
		gen  int
		want bool
	}{
		{dump + ".k1.zip.age", 1, true},
		{dump + ".k3.zip.age", 3, true},
		{dump + ".k42.zip.age", 42, true},
		{dump + ".k999999999.zip.age", 999999999, true},
		{"uruni-20261002-003000-pre-restore-fv2-0123456789ab.k2.zip.age", 2, true},
		{"uruni-20261002-003000-daily-fv2-0123456789ab.k1.zip.age", 1, true}, // WIB carries no token
		{"uruni-20261002-003000-utc-scheduled-fv3-0123456789ab.k2.zip.age", 2, true},
		{"uruni-20261002-003000-utc-pre-restore-fv3-0123456789ab.k2.zip.age", 2, true},

		// Everything below is ignored everywhere (ADR-053).
		{"uruni-connection-test.age", 0, false},
		{dump + ".zip", 0, false},         // a local dump, not a remote object
		{dump + ".zip.age", 0, false},     // no generation
		{dump + ".k0.zip.age", 0, false},  // generations start at 1
		{dump + ".k01.zip.age", 0, false}, // no leading zero
		{dump + ".k-1.zip.age", 0, false},
		{dump + ".k1000000000.zip.age", 0, false}, // ten digits: out of range
		{dump + ".kx.zip.age", 0, false},
		{dump + ".k1.zip.age.bak", 0, false},
		{"x/" + dump + ".k1.zip.age", 0, false},
		{"uruni-20261002-003000-utc8-weekly-fv2-0123456789ab.k1.zip.age", 0, false},
		{"uruni-20261002-003000-utc-pre_restore-fv3-0123456789ab.k1.zip.age", 0, false}, // the underscore is the wire's alone
		{"uruni-20261002-003000-utc8-daily-fv2-0123456789AB.k1.zip.age", 0, false},
		{"uruni-20261002-003000-utc8-daily-fv2-short.k1.zip.age", 0, false},
		{"notes.txt", 0, false},
		{"", 0, false},
	}
	for _, c := range cases {
		info, gen, ok := ParseRemoteName(c.key)
		if ok != c.want || gen != c.gen {
			t.Errorf("ParseRemoteName(%q) = _, %d, %v; want %d, %v", c.key, gen, ok, c.gen, c.want)
		}
		if ok && info.Name == "" {
			t.Errorf("ParseRemoteName(%q) returned an empty dump", c.key)
		}
	}
}

func TestParseRemoteNameReadsTheDumpItHolds(t *testing.T) {
	t.Parallel()
	info, gen, ok := ParseRemoteName("uruni-20261002-003000-utc8-daily-fv2-0123456789ab.k7.zip.age")
	if !ok || gen != 7 {
		t.Fatalf("ok = %v, gen = %d", ok, gen)
	}
	if info.Name != "uruni-20261002-003000-utc8-daily-fv2-0123456789ab.zip" || info.Kind != KindScheduled || info.FormatVersion != 2 || info.Hash != "0123456789ab" {
		t.Errorf("dump = %+v", info)
	}
}

func TestBuildRemoteNameRoundTripsThroughParseRemoteName(t *testing.T) {
	t.Parallel()
	when := jakartaTime(2026, 10, 2, 0, 30, 0)
	// A new name, and one written before ADR-057 in each of the three zones with the old
	// "daily" word: both survive the trip.
	locals := map[string]Kind{
		BuildDumpName(when, KindScheduled, 2, "0123456789abcdef"):  KindScheduled,
		BuildDumpName(when, KindManual, 2, "0123456789abcdef"):     KindManual,
		BuildDumpName(when, KindPreRestore, 2, "0123456789abcdef"): KindPreRestore,
	}
	for _, zone := range []string{"Asia/Jakarta", "Asia/Makassar", "Asia/Jayapura"} {
		locals[legacyDumpName(when, zone, "daily", 2, "0123456789ab")] = KindScheduled
		locals[legacyDumpName(when, zone, "pre-restore", 2, "0123456789ab")] = KindPreRestore
	}
	for local, kind := range locals {
		for _, n := range []int{1, 2, 42, 999999999} {
			key, ok := BuildRemoteName(local, n)
			if !ok {
				t.Fatalf("BuildRemoteName(%q, %d) refused a good name", local, n)
			}
			dump, gen, ok := ParseRemoteName(key)
			if !ok || gen != n || dump.Name != local || !dump.When.Equal(when) || dump.Kind != kind {
				t.Errorf("ParseRemoteName(%q) = %+v, %d, %v; want the dump %q at N=%d", key, dump, gen, ok, local, n)
			}
		}
	}
	if key, _ := BuildRemoteName("uruni-20261002-003000-daily-fv2-0123456789ab.zip", 1); key != "uruni-20261002-003000-daily-fv2-0123456789ab.k1.zip.age" {
		t.Errorf("BuildRemoteName = %q, want the ADR's shape", key)
	}
}

func TestBuildRemoteNameRefusesWhatParseRemoteNameWouldIgnore(t *testing.T) {
	t.Parallel()
	const good = "uruni-20261002-003000-daily-fv2-0123456789ab.zip"
	for _, n := range []int{0, -1, 1000000000} {
		if key, ok := BuildRemoteName(good, n); ok {
			t.Errorf("BuildRemoteName(good, %d) = %q, want a refusal", n, key)
		}
	}
	for _, name := range []string{"", "notes.txt", "uruni-20261002-003000-daily-fv2-0123456789ab", "../uruni-20261002-003000-daily-fv2-0123456789ab.zip", "uruni-20261002-003000-daily-fv2-0123456789ab.sqlite"} {
		if key, ok := BuildRemoteName(name, 1); ok {
			t.Errorf("BuildRemoteName(%q, 1) = %q, want a refusal", name, key)
		}
	}
}

// Every name this app writes falls under the listing prefix, or a prefixed
// listing would miss it and the catch-up would upload it again forever (#976).
func TestBuildRemoteNameStartsWithTheListingPrefix(t *testing.T) {
	t.Parallel()
	name := BuildDumpName(time.Date(2026, 10, 2, 0, 30, 0, 0, time.UTC), KindScheduled, 2, "0123456789abcdef")
	key, ok := BuildRemoteName(name, 1)
	if !ok || !strings.HasPrefix(key, RemoteNamePrefix) {
		t.Fatalf("BuildRemoteName(%q, 1) = %q, %v; want a key starting with %q", name, key, ok, RemoteNamePrefix)
	}
}
