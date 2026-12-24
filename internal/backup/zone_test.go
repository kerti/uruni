package backup

import (
	"fmt"
	"time"

	"github.com/kerti/uruni/internal/tz"
)

// jakarta, makassar and jayapura are the fund's three zones as locations, for
// fixtures that name an instant by its wall clock. Tests never lean on the
// machine's zone: CI is UTC.
var (
	jakarta  = mustZone(tz.Jakarta)
	makassar = mustZone(tz.Makassar)
	jayapura = mustZone(tz.Jayapura)
)

func mustZone(name string) *time.Location {
	loc, err := tz.Load(name)
	if err != nil {
		panic(err)
	}
	return loc
}

// legacyDumpName builds a dump name the way every version before ADR-057 did: stamped in
// zone (one of tz.Names()) with that zone's token (none for WIB), and the old word for
// the scheduled kind, "daily". BuildDumpName no longer writes these, but a server that
// ran before ADR-057 still holds them, so tests fabricate them to prove they read.
func legacyDumpName(when time.Time, zone, kindWord string, formatVersion int64, hash12 string) string {
	loc := mustZone(zone)
	token := map[string]string{tz.Jakarta: "", tz.Makassar: "-utc8", tz.Jayapura: "-utc9"}[zone]
	t := when.In(loc)
	return fmt.Sprintf("uruni-%s-%s%s-%s-fv%d-%s.zip", t.Format("20060102"), t.Format("150405"), token, kindWord, formatVersion, hash12)
}
