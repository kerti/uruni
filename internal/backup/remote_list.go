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
// exact across a zone change), a name's own text breaking a tie as ListDumps does.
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
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Dump.When.Equal(out[j].Dump.When) {
			return out[i].Dump.When.After(out[j].Dump.When)
		}
		return out[i].Dump.Name > out[j].Dump.Name
	})
	return out
}

// RemoteListPrefix is the listing prefix that finds every generation of the dump
// an off-site key holds, and nothing else, so a restore need not list a whole
// bucket to learn one object's size. ok is false for a key that is not an
// off-site name.
func RemoteListPrefix(key string) (prefix string, ok bool) {
	dump, _, ok := ParseRemoteName(key)
	if !ok {
		return "", false
	}
	return strings.TrimSuffix(dump.Name, ".zip") + ".k", true
}
