package alerts

import (
	"strconv"
	"time"

	"github.com/kerti/uruni/internal/email"
)

// The words of the backup mails (ADR-058: the four alerts of section 3, and the two
// mails of backups by mail in section 4), in Indonesian: the
// server-side twin of internal/report/report_copy.go, as web/src/copy/id.ts is the
// SPA's. One place, so a second language is one more value, not a hunt through the
// builders. The wording was approved by the maintainer on kerti/uruni#1013 and #1014.
//
// A subject is fixed copy and is never built from a value (ADR-058 section 1): each
// is a constant. Every value that does reach a body (an instant, a date, a kind,
// a failure category) is rendered here from a typed input or looked up in a table, so
// text a user typed never reaches a mail; the layout escapes whatever is left.
//
// Source files are ASCII (CLAUDE.md rule 10): a character beyond it is a \u escape.
const (
	subjectRestoreDone    = "Uruni: data dipulihkan dari cadangan"
	subjectRestoreUndone  = "Uruni: data dikembalikan ke sebelum pemulihan"
	subjectOffsiteFailing = "Uruni: cadangan di luar server gagal terkirim"
	subjectOffsiteBack    = "Uruni: cadangan di luar server terkirim lagi"
	subjectBackup         = "Uruni: cadangan data"
	subjectBackupTooBig   = "Uruni: cadangan terlalu besar untuk email"
)

// The footers: the restore alerts say where they always go, the off-site ones say
// where to switch them off, the backup mails say where they are set.
const (
	footerRestore = "Kabar pemulihan data selalu dikirim ke alamat yang dipakai untuk masuk ke Uruni."
	footerOffsite = "Kabar seperti ini bisa dimatikan di halaman Cadangan."
	footerBackup  = "Pengiriman cadangan lewat email bisa diatur di halaman Cadangan."
)

// The actor of a restore: the app, or (for the future `uruni restore`, M18) the
// server's operator at the command line. Fixed phrases only: never an OS user, a host
// name or a typed name.
const (
	byApp = "lewat aplikasi"
	byCLI = "pengelola server, lewat baris perintah"
)

// BackupKind is what a restore came from, for the "Cadangan:" line.
type BackupKind string

// The kinds a restore alert names. The first three are the dump kinds' own words
// (internal/backup.Kind); KindUpload is a file the treasurer brought.
const (
	KindScheduled  BackupKind = "scheduled"
	KindManual     BackupKind = "manual"
	KindPreRestore BackupKind = "pre_restore"
	KindUpload     BackupKind = "upload"
)

// uploadDated goes before the date of an uploaded file, which is its newest record's: the
// file does not say when it was taken.
const uploadDated = "catatan terakhir "

var kindWords = map[BackupKind]string{
	KindScheduled:  "Harian",
	KindManual:     "Manual",
	KindPreRestore: "Sebelum pemulihan",
	KindUpload:     "file yang diunggah",
}

// Actor is who did a restore.
type Actor int

// The two actors. ActorCLI is the catalog phrase for M18, ready for the
// command-line restore (M18, not built yet).
const (
	ActorApp Actor = iota
	ActorCLI
)

func (a Actor) phrase() string {
	if a == ActorCLI {
		return byCLI
	}
	return byApp
}

// The off-site failure sentences, in the words the Cadangan card already uses
// (copy.settings.offsite.categories, with runCategories where a failed run needs other
// words: web/src/copy/id.ts). Keyed by offsite.Category. A category not listed, and
// anything typed, reads as "other": a mail never echoes the value it was handed.
// The two maps are copied, not shared, because the SPA's is TypeScript; a test pins
// every offsite category to a sentence.
//
//nolint:gosec // G101 is the "secret key" in a sentence; these are words, not credentials
var categorySentences = map[string]string{
	"cannot_connect":  "Server bucket tidak bisa dihubungi. Periksa alamat endpoint.",
	"address_refused": "Alamat endpoint ini tidak diizinkan.",
	"use_https":       "Endpoint harus memakai https.",
	"access_denied":   "Akses ditolak. Periksa access key dan secret key.",
	"bucket_missing":  "Bucket dengan nama ini tidak ditemukan.",
	"wrong_region":    "Region tidak cocok dengan bucket ini.",
	"clock_skew":      "Jam server tidak cocok dengan penyedia penyimpanan. Minta pengelola server memeriksanya.",
	"not_found":       "Cadangan tidak ditemukan di bucket setelah diunggah.",
	"bad_passphrase":  "Cadangan yang terkirim tidak bisa dibuka dengan frasa sandi ini.",
	"other":           "Pengiriman gagal karena hal yang tidak terduga.",
}

func categorySentence(category string) string {
	if s, ok := categorySentences[category]; ok {
		return s
	}
	return categorySentences["other"]
}

var months = [12]string{
	"Januari", "Februari", "Maret", "April", "Mei", "Juni",
	"Juli", "Agustus", "September", "Oktober", "November", "Desember",
}

// longDate is "25 Desember 2026".
func longDate(t time.Time) string {
	return strconv.Itoa(t.Day()) + " " + months[t.Month()-1] + " " + strconv.Itoa(t.Year())
}

// longDateISO is longDate for a "YYYY-MM-DD" day; one that does not parse is
// dropped by the caller, never printed raw.
func longDateISO(iso string) (string, bool) {
	t, err := time.Parse(time.DateOnly, iso)
	if err != nil {
		return "", false
	}
	return longDate(t), true
}

// instant is "25 Desember 2026, 14.05 WIB": the date and the time of day in the
// fund's zone, with the zone's own name so the reader never has to guess it.
func instant(t time.Time, zoneLabel string) string {
	return longDate(t) + ", " + two(t.Hour()) + "." + two(t.Minute()) + " " + zoneLabel
}

func two(n int) string {
	if n < 10 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}

// zoneLabels is the fund zone's name as the app writes it (WIB, WITA, WIT).
var zoneLabels = map[string]string{
	"Asia/Jakarta":  "WIB",
	"Asia/Makassar": "WITA",
	"Asia/Jayapura": "WIT",
}

// withLink is a sentence of lead, then ": <link>" when there is a link, then tail.
// Without a link (the instance has no public address, ADR-058 section 6: an app
// without one sends no link) the colon and the link are dropped and the sentence
// reads on from lead to tail.
func withLink(lead string, link string, tail string) email.Paragraph {
	p := email.Paragraph{email.Text(lead)}
	if link != "" {
		p = append(p, email.Text(": "), email.Link(link))
	}
	return append(p, email.Text(tail))
}

const notYou = "Kalau ini bukan dari Anda, segera ganti kata sandi, lalu periksa datanya"

func restoreDoneContent(at, backupLine string, by Actor, link string) email.Content {
	paras := []email.Paragraph{
		email.P("Data di Uruni baru saja dipulihkan dari cadangan."),
		email.P("Waktu: " + at),
	}
	if backupLine != "" {
		paras = append(paras, email.P("Cadangan: "+backupLine))
	}
	paras = append(paras,
		email.P("Oleh: "+by.phrase()),
		withLink(notYou, link, ". Selama data belum berubah, data sebelum pemulihan masih bisa dikembalikan di halaman Cadangan."),
	)
	return email.Content{Paragraphs: paras, Footer: footerRestore}
}

func restoreUndoneContent(at, restoredOn, link string) email.Content {
	first := "Data di Uruni baru saja dikembalikan seperti sesaat sebelum pemulihan"
	if restoredOn != "" {
		first += " tanggal " + restoredOn
	}
	return email.Content{
		Paragraphs: []email.Paragraph{
			email.P(first + "."),
			email.P("Waktu: " + at),
			withLink(notYou, link, "."),
		},
		Footer: footerRestore,
	}
}

func offsiteFailingContent(since, category, link string) email.Content {
	return email.Content{
		Paragraphs: []email.Paragraph{
			email.P("Sejak " + since + ", cadangan belum bisa dikirim ke bucket."),
			email.P("Penyebab: " + categorySentence(category)),
			withLinkPlain("Cadangan di server tetap dibuat seperti biasa. Periksa pengaturannya", link),
			email.P("Email ini dikirim sekali. Uruni akan mengabari lagi kalau pengiriman sudah pulih."),
		},
		Footer: footerOffsite,
	}
}

// withLinkPlain is withLink for a sentence that ends at the link.
func withLinkPlain(lead, link string) email.Paragraph {
	return withLink(lead, link, ".")
}

func offsiteRecoveredContent(at string) email.Content {
	return email.Content{
		Paragraphs: []email.Paragraph{
			email.P("Cadangan di luar server sudah terkirim lagi pada " + at + ". Tidak ada yang perlu dilakukan."),
		},
		Footer: footerOffsite,
	}
}

// sizeMB is a size as the app writes it: one decimal, a comma, MB of 1,048,576
// bytes (M9), rounded half up in integers. Anything smaller than 0,1 reads as 0,1:
// "0,0 MB" would say the file is empty.
func sizeMB(size int64) string {
	const mb = 1048576
	tenths := max((size*10+mb/2)/mb, 1)
	return strconv.FormatInt(tenths/10, 10) + "," + strconv.FormatInt(tenths%10, 10) + " MB"
}

// backupFacts are the three lines both backup mails carry.
func backupFacts(created string, kind BackupKind, size int64) []email.Paragraph {
	return []email.Paragraph{
		email.P("Dibuat: " + created),
		email.P("Jenis: " + kindWords[kind]),
		email.P("Ukuran: " + sizeMB(size)),
	}
}

func backupContent(created string, kind BackupKind, size int64, link string) email.Content {
	paras := []email.Paragraph{email.P("Cadangan data Uruni terlampir di email ini.")}
	paras = append(paras, backupFacts(created, kind, size)...)
	paras = append(paras, withLinkPlain("File ini dikunci dengan frasa sandi cadangan. Untuk memulihkannya, buka halaman Cadangan, pilih Pulihkan dari file, lalu masukkan frasa sandinya", link))
	return email.Content{Paragraphs: paras, Footer: footerBackup}
}

func backupTooBigContent(created string, kind BackupKind, size int64, link string) email.Content {
	paras := []email.Paragraph{email.P("Cadangan terbaru terlalu besar untuk dilampirkan, jadi email ini tidak membawa file.")}
	paras = append(paras, backupFacts(created, kind, size)...)
	paras = append(paras, withLink("Cadangannya tetap tersimpan di server. Unduh dari halaman Cadangan", link,
		". Supaya selalu ada salinan di luar server, atur juga cadangan di luar server."))
	return email.Content{Paragraphs: paras, Footer: footerBackup}
}
