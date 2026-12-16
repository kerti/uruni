package backup

import (
	"regexp"
	"strconv"
	"strings"
)

// remoteGenerationPattern matches an off-site object's name (ADR-053, "The remote
// object's name carries a key generation"): `<dump name without .zip>.k<N>.zip.age`.
var remoteGenerationPattern = regexp.MustCompile(`^(.+)\.k([1-9][0-9]{0,8})\.zip\.age$`)

// ParseRemoteName reads an object key from the off-site bucket. It reports the
// dump it holds (as parseDumpName would read the local file, with .zip back on)
// and the key generation N, or ok false for anything that is not exactly such a
// name: the connection-test object, a foreign file, a name a future version shapes
// differently. The caller ignores those everywhere.
//
// N has no leading zero and at most nine digits, so it always fits an int.
func ParseRemoteName(key string) (dump DumpInfo, generation int, ok bool) {
	m := remoteGenerationPattern.FindStringSubmatch(key)
	if m == nil || strings.Contains(m[1], "/") {
		return DumpInfo{}, 0, false
	}
	dump, ok = parseDumpName(m[1] + ".zip")
	if !ok {
		return DumpInfo{}, 0, false
	}
	n, err := strconv.Atoi(m[2])
	if err != nil {
		return DumpInfo{}, 0, false
	}
	return dump, n, true
}

// BuildRemoteName is ParseRemoteName's inverse: the object key a dump is stored
// under for key generation N, `<dump name without .zip>.k<N>.zip.age`. dumpName is
// a local dump's file name (it must parse as one) and generation at least 1; for
// anything else it answers ok false, so a caller can never build a key that
// ParseRemoteName would then ignore.
func BuildRemoteName(dumpName string, generation int) (key string, ok bool) {
	if generation < 1 || generation > maxRemoteGeneration {
		return "", false
	}
	if _, ok := parseDumpName(dumpName); !ok {
		return "", false
	}
	return strings.TrimSuffix(dumpName, ".zip") + ".k" + strconv.Itoa(generation) + ".zip.age", true
}

// maxRemoteGeneration is the largest N remoteGenerationPattern reads (nine digits).
const maxRemoteGeneration = 999999999
