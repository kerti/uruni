package backup

import (
	"sort"
	"strings"

	"github.com/kerti/uruni/internal/offsite"
)

// RemoteDump is one row of the bucket's restore list (ADR-053, "Restore from the
// bucket, inside the app"): a dump, and the one object that stands for it.
type RemoteDump struct {
	Key           string   // the object to fetch: what a restore is asked for
	Dump          DumpInfo // what the name says; Dump.Name is the dump's local file name
	KeyGeneration int      // the N in Key
	Size          int64    // the listed size of Key, ciphertext
}

// LatestRemoteDumps turns a bucket listing into the restore list: one row per
// dump, using the object with the highest key generation present for it (not the
// current one: on a fresh host, or just after a passphrase change, nothing exists
// under the current N yet, and the highest N is the newest passphrase that dump
// was ever written under), newest first by the name's instant (ADR-041 keeps that
// exact across a zone change), ties broken as ListDumps does (newerDump).
// A key that does not parse as an off-site name is ignored: the connection-test
// object, a foreign file, a name a future version shapes differently.
func LatestRemoteDumps(objects []offsite.ObjectInfo) []RemoteDump {
	best := map[string]RemoteDump{}
	for _, o := range objects {
		dump, n, ok := ParseRemoteName(o.Key)
		if !ok {
			continue
		}
		if cur, seen := best[dump.Name]; seen && cur.KeyGeneration >= n {
			continue
		}
		best[dump.Name] = RemoteDump{Key: o.Key, Dump: dump, KeyGeneration: n, Size: o.Size}
	}
	out := make([]RemoteDump, 0, len(best))
	for _, d := range best {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return newerDump(out[i].Dump, out[j].Dump) })
	return out
}

// RemoteListPrefix is the listing prefix that finds every generation of one dump, and
// nothing else, so a restore need not list a whole bucket to learn one object's size.
// name is the dump's plain file name (what Cadangan lists and a restore is asked for);
// ok is false for anything that is not one. An old "daily" name is a dump name too, so
// the objects an earlier version uploaded are found by the name they were stored under.
func RemoteListPrefix(name string) (prefix string, ok bool) {
	if _, ok := parseDumpName(name); !ok {
		return "", false
	}
	return strings.TrimSuffix(name, ".zip") + ".k", true
}

// RemoteDumpNamed picks, from a listing, the object that stands for the dump called name:
// the one with the highest key generation present (as LatestRemoteDumps does for every
// dump). ok is false when the listing holds no object for it.
func RemoteDumpNamed(objects []offsite.ObjectInfo, name string) (RemoteDump, bool) {
	var best RemoteDump
	found := false
	for _, o := range objects {
		dump, n, ok := ParseRemoteName(o.Key)
		if !ok || dump.Name != name || (found && best.KeyGeneration >= n) {
			continue
		}
		best, found = RemoteDump{Key: o.Key, Dump: dump, KeyGeneration: n, Size: o.Size}, true
	}
	return best, found
}
