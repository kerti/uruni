package backup

import "testing"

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
	if info.Name != "uruni-20261002-003000-utc8-daily-fv2-0123456789ab.zip" || info.Kind != KindDaily || info.FormatVersion != 2 || info.Hash != "0123456789ab" {
		t.Errorf("dump = %+v", info)
	}
}
