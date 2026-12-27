package alerts

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kerti/uruni/internal/db"
	"github.com/kerti/uruni/internal/email"
	"github.com/kerti/uruni/internal/offsite"
	"github.com/kerti/uruni/internal/store"
)

// ADR-058 section 3 (#1013): the four alert mails, from the server-side catalog, through
// the one layout, to a fake mailer.

const baseURL = "https://uruni.example.org"

// fakeMailer records every message and fails for the addresses in failFor.
type fakeMailer struct {
	mu      sync.Mutex
	sent    []email.Message
	failFor map[string]bool
}

func (m *fakeMailer) Send(_ context.Context, msg email.Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failFor[msg.To] {
		return &email.SendError{Code: email.CodeDial}
	}
	m.sent = append(m.sent, msg)
	return nil
}

func (m *fakeMailer) messages() []email.Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]email.Message(nil), m.sent...)
}

func (m *fakeMailer) to() []string {
	var out []string
	for _, msg := range m.messages() {
		out = append(out, msg.To)
	}
	return out
}

type fixture struct {
	t      *testing.T
	sqlDB  *sql.DB
	q      *store.Queries
	mailer *fakeMailer
	a      *Alerter
	logs   *strings.Builder
}

func newFixture(t *testing.T, zone string, emails ...string) *fixture {
	t.Helper()
	sqlDB, err := db.Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatalf("db.Open() = %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := db.Up(context.Background(), sqlDB, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatalf("db.Up() = %v", err)
	}
	f := &fixture{t: t, sqlDB: sqlDB, q: store.New(sqlDB), mailer: &fakeMailer{}, logs: &strings.Builder{}}
	if zone != "" {
		if _, err := sqlDB.Exec(`INSERT INTO fund (name, time_zone, report_slug, created_at) VALUES ('Kas', ?, 'aaaaaaaaaaaaaaaaaaaaaaaa', 1)`, zone); err != nil {
			t.Fatalf("inserting the fund: %v", err)
		}
	}
	for _, e := range emails {
		if _, err := sqlDB.Exec(`INSERT INTO "user" (email, password_hash, created_at) VALUES (?, 'x', 1)`, e); err != nil {
			t.Fatalf("inserting a user: %v", err)
		}
	}
	f.a = New(Config{Mailer: f.mailer, Enabled: true, Queries: f.q, BaseURL: baseURL, Logger: slog.New(slog.NewTextHandler(f.logs, nil))})
	return f
}

// alertsOff turns the alerts switch off for the user with this email.
func (f *fixture) alertsOff(address string) {
	f.t.Helper()
	if _, err := f.sqlDB.Exec(`INSERT INTO user_mail_settings (user_id, backup_alerts) SELECT id, 0 FROM "user" WHERE email = ?`, address); err != nil {
		f.t.Fatalf("switching alerts off: %v", err)
	}
}

// instant is 25 Desember 2026, 07:05 UTC: 14.05 in WIB, 15.05 in WITA, 16.05 in WIT.
var instantUTC = time.Date(2026, 12, 25, 7, 5, 0, 0, time.UTC)

func TestRestoreDoneFromAStoredDumpUsesTheCatalog(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "Asia/Makassar", "bendahara@example.org")
	taken := time.Date(2026, 12, 20, 22, 0, 0, 0, time.UTC) // 21 Desember, 06.00 WITA
	n := f.a.RestoreDone(context.Background(), RestoreDone{At: instantUTC, Kind: KindScheduled, BackupAt: taken, By: ActorApp})
	if n != 1 {
		t.Fatalf("RestoreDone() accepted %d, want 1", n)
	}
	msg := f.mailer.messages()[0]
	if msg.To != "bendahara@example.org" || msg.Subject != "Uruni: data dipulihkan dari cadangan" {
		t.Errorf("To, Subject = %q, %q", msg.To, msg.Subject)
	}
	for _, want := range []string{
		"Data di Uruni baru saja dipulihkan dari cadangan.",
		"Waktu: 25 Desember 2026, 15.05 WITA",
		"Cadangan: 21 Desember 2026, Harian",
		"Oleh: lewat aplikasi",
		"Kalau ini bukan dari Anda, segera ganti kata sandi, lalu periksa datanya: " + baseURL + "/. Selama data belum berubah, data sebelum pemulihan masih bisa dikembalikan di halaman Cadangan.",
		"Kabar pemulihan data selalu dikirim ke alamat yang dipakai untuk masuk ke Uruni.",
	} {
		if !strings.Contains(msg.Text, want) {
			t.Errorf("text part lacks %q:\n%s", want, msg.Text)
		}
	}
	if !strings.Contains(msg.HTML, "Waktu: 25 Desember 2026, 15.05 WITA") || !strings.Contains(msg.HTML, `href="`+baseURL+`/"`) {
		t.Errorf("HTML part lacks the instant or the link:\n%s", msg.HTML)
	}
}

func TestRestoreDoneNamesTheKindsAndAnUploadByItsOwnDate(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "Asia/Jakarta", "a@example.org")
	cases := []struct {
		name string
		ev   RestoreDone
		want string
	}{
		{"manual", RestoreDone{Kind: KindManual, BackupAt: instantUTC}, "Cadangan: 25 Desember 2026, Manual"},
		{"pre-restore", RestoreDone{Kind: KindPreRestore, BackupAt: instantUTC}, "Cadangan: 25 Desember 2026, Sebelum pemulihan"},
		{"upload", RestoreDone{Kind: KindUpload, BackupDay: "2026-11-30"}, "Cadangan: file yang diunggah, catatan terakhir 30 November 2026"},
		{"an upload with no date in it", RestoreDone{Kind: KindUpload}, "Cadangan: file yang diunggah"},
		{"a day that is not a date is dropped, never printed", RestoreDone{Kind: KindUpload, BackupDay: "<b>x</b>"}, "Cadangan: file yang diunggah"},
	}
	for _, c := range cases {
		f.mailer.sent = nil
		c.ev.At = instantUTC
		f.a.RestoreDone(context.Background(), c.ev)
		if got := f.mailer.messages()[0].Text; !strings.Contains(got, c.want+"\n") {
			t.Errorf("%s: text lacks %q:\n%s", c.name, c.want, got)
		}
	}
}

// The CLI phrase is in the catalog for the future `uruni restore` (M18), fixed.
func TestRestoreDoneByTheCommandLineUsesTheFixedPhrase(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "Asia/Jakarta", "a@example.org")
	f.a.RestoreDone(context.Background(), RestoreDone{At: instantUTC, Kind: KindUpload, By: ActorCLI})
	if got := f.mailer.messages()[0].Text; !strings.Contains(got, "Oleh: pengelola server, lewat baris perintah\n") {
		t.Errorf("text lacks the CLI phrase:\n%s", got)
	}
}

// The tripwire: sent to every login whatever its alerts switch.
func TestRestoreAlertsIgnoreTheAlertsSwitch(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "Asia/Jakarta", "quiet@example.org")
	f.alertsOff("quiet@example.org")

	if n := f.a.RestoreDone(context.Background(), RestoreDone{At: instantUTC, Kind: KindManual, BackupAt: instantUTC}); n != 1 {
		t.Errorf("RestoreDone() with alerts off accepted %d, want 1", n)
	}
	if n := f.a.RestoreUndone(context.Background(), instantUTC, instantUTC, nil); n != 1 {
		t.Errorf("RestoreUndone() with alerts off accepted %d, want 1", n)
	}
	if got := f.mailer.to(); len(got) != 2 {
		t.Errorf("recipients = %v, want the one login twice", got)
	}
}

// The logins before a restore are told as well as those after, once each however the
// two lists overlap (a guard: an in-app restore keeps the live login today).
func TestRestoreAlertReachesTheLoginsBeforeAndAfterOnceEach(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "Asia/Jakarta", "now@example.org", "Both@example.org")
	f.a.RestoreDone(context.Background(), RestoreDone{At: instantUTC, Kind: KindUpload, Also: []string{"before@example.org", "both@example.org", " "}})
	got := f.mailer.to()
	want := map[string]bool{"now@example.org": true, "Both@example.org": true, "before@example.org": true}
	if len(got) != len(want) {
		t.Fatalf("recipients = %v, want three, each once", got)
	}
	for _, g := range got {
		if !want[g] {
			t.Errorf("unexpected recipient %q", g)
		}
	}
}

func TestRestoreUndoneUsesTheCatalog(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "Asia/Jayapura", "a@example.org")
	restoredAt := time.Date(2026, 12, 24, 20, 0, 0, 0, time.UTC) // 25 Desember, 05.00 WIT
	f.a.RestoreUndone(context.Background(), instantUTC, restoredAt, nil)
	msg := f.mailer.messages()[0]
	if msg.Subject != "Uruni: data dikembalikan ke sebelum pemulihan" {
		t.Errorf("Subject = %q", msg.Subject)
	}
	for _, want := range []string{
		"Data di Uruni baru saja dikembalikan seperti sesaat sebelum pemulihan tanggal 25 Desember 2026.",
		"Waktu: 25 Desember 2026, 16.05 WIT",
		"Kalau ini bukan dari Anda, segera ganti kata sandi, lalu periksa datanya: " + baseURL + "/.",
		"Kabar pemulihan data selalu dikirim ke alamat yang dipakai untuk masuk ke Uruni.",
	} {
		if !strings.Contains(msg.Text, want) {
			t.Errorf("text lacks %q:\n%s", want, msg.Text)
		}
	}
}

func TestOffsiteFailingUsesTheCatalogAndSkipsLoginsWithAlertsOff(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "Asia/Jakarta", "on@example.org", "off@example.org")
	f.alertsOff("off@example.org")
	since := time.Date(2026, 12, 24, 3, 0, 0, 0, time.UTC)

	if !f.a.OffsiteFailing(context.Background(), since, string(offsite.CategoryAccessDenied)) {
		t.Fatal("OffsiteFailing() = false with a send accepted")
	}
	if got := f.mailer.to(); len(got) != 1 || got[0] != "on@example.org" {
		t.Fatalf("recipients = %v, want only the login with alerts on", got)
	}
	msg := f.mailer.messages()[0]
	if msg.Subject != "Uruni: cadangan di luar server gagal terkirim" {
		t.Errorf("Subject = %q", msg.Subject)
	}
	for _, want := range []string{
		"Sejak 24 Desember 2026, 10.00 WIB, cadangan belum bisa dikirim ke bucket.",
		"Penyebab: Akses ditolak. Periksa access key dan secret key.",
		"Cadangan di server tetap dibuat seperti biasa. Periksa pengaturannya: " + baseURL + "/settings/offsite.",
		"Email ini dikirim sekali. Uruni akan mengabari lagi kalau pengiriman sudah pulih.",
		"Kabar seperti ini bisa dimatikan di halaman Cadangan.",
	} {
		if !strings.Contains(msg.Text, want) {
			t.Errorf("text lacks %q:\n%s", want, msg.Text)
		}
	}
}

// Every category the off-site client can name has its own sentence, and what a mail
// says for one it does not know, or for text someone typed, is the "other" sentence.
func TestEveryOffsiteCategoryHasASentenceAndAnythingElseReadsAsOther(t *testing.T) {
	t.Parallel()
	for _, c := range []offsite.Category{
		offsite.CategoryCannotConnect, offsite.CategoryAddressRefused, offsite.CategoryUseHTTPS, offsite.CategoryAccessDenied,
		offsite.CategoryBucketMissing, offsite.CategoryWrongRegion, offsite.CategoryClockSkew, offsite.CategoryNotFound,
		offsite.CategoryBadPassphrase, offsite.CategoryOther,
	} {
		if _, ok := categorySentences[string(c)]; !ok {
			t.Errorf("category %q has no sentence in the catalog", c)
		}
	}
	other := categorySentences["other"]
	for _, odd := range []string{"", "not_configured", "x\r\nBcc: evil@example.org", "<b>hi</b>"} {
		if got := categorySentence(odd); got != other {
			t.Errorf("categorySentence(%q) = %q, want the other sentence", odd, got)
		}
	}
}

// Nothing typed reaches a header: the subject is the catalog's, whatever the inputs,
// and the only address anywhere is the recipient's.
func TestNoTypedValueReachesAHeader(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "Asia/Jakarta", "a@example.org")
	hostile := "x\r\nBcc: evil@example.org\r\nSubject: pwned"
	f.a.RestoreDone(context.Background(), RestoreDone{At: instantUTC, Kind: BackupKind(hostile), BackupDay: hostile})
	f.a.RestoreUndone(context.Background(), instantUTC, instantUTC, nil)
	f.a.OffsiteFailing(context.Background(), instantUTC, hostile)
	f.a.OffsiteRecovered(context.Background(), instantUTC)

	subjects := map[string]bool{
		subjectRestoreDone: true, subjectRestoreUndone: true, subjectOffsiteFailing: true, subjectOffsiteBack: true,
	}
	msgs := f.mailer.messages()
	if len(msgs) != 4 {
		t.Fatalf("sent %d mails, want 4", len(msgs))
	}
	for _, m := range msgs {
		if !subjects[m.Subject] || strings.ContainsAny(m.Subject, "\r\n") {
			t.Errorf("Subject = %q, want one of the four catalog subjects", m.Subject)
		}
		if m.To != "a@example.org" {
			t.Errorf("To = %q", m.To)
		}
		if strings.Contains(m.Text, "evil") || strings.Contains(m.HTML, "evil") || strings.Contains(m.Text, "pwned") {
			t.Errorf("a typed value reached a body:\n%s", m.Text)
		}
	}
}

func TestOffsiteRecoveredUsesTheCatalogAndSkipsLoginsWithAlertsOff(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "Asia/Jakarta", "on@example.org", "off@example.org")
	f.alertsOff("off@example.org")
	if !f.a.OffsiteRecovered(context.Background(), instantUTC) {
		t.Error("OffsiteRecovered() = false with the send accepted, want done")
	}
	msgs := f.mailer.messages()
	if len(msgs) != 1 || msgs[0].To != "on@example.org" {
		t.Fatalf("mails = %v, want one, to the login with alerts on", f.mailer.to())
	}
	if msgs[0].Subject != "Uruni: cadangan di luar server terkirim lagi" {
		t.Errorf("Subject = %q", msgs[0].Subject)
	}
	want := "Cadangan di luar server sudah terkirim lagi pada 25 Desember 2026, 14.05 WIB. Tidak ada yang perlu dilakukan."
	if !strings.Contains(msgs[0].Text, want) || !strings.Contains(msgs[0].Text, "Kabar seperti ini bisa dimatikan di halaman Cadangan.") {
		t.Errorf("text:\n%s", msgs[0].Text)
	}
}

// M3: one accepted send makes the streak alerted, a recipient that failed beside it is
// logged and not retried; none accepted, or none to tell, is false so the next pass tries.
func TestOffsiteFailingReportsAcceptedOnlyWhenASendWas(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "Asia/Jakarta", "one@example.org", "two@example.org")
	f.mailer.failFor = map[string]bool{"one@example.org": true}
	if !f.a.OffsiteFailing(context.Background(), instantUTC, "other") {
		t.Error("OffsiteFailing() = false with one of two sends accepted, want true")
	}
	if got := f.mailer.to(); len(got) != 1 || got[0] != "two@example.org" {
		t.Errorf("accepted = %v", got)
	}
	if !strings.Contains(f.logs.String(), "code=dial") || strings.Contains(f.logs.String(), "example.org") {
		t.Errorf("log = %q, want the code and never an address", f.logs.String())
	}

	f.mailer.failFor = map[string]bool{"one@example.org": true, "two@example.org": true}
	if f.a.OffsiteFailing(context.Background(), instantUTC, "other") {
		t.Error("OffsiteFailing() = true with every send refused, want false")
	}

	f2 := newFixture(t, "Asia/Jakarta", "off@example.org")
	f2.alertsOff("off@example.org")
	if f2.a.OffsiteFailing(context.Background(), instantUTC, "other") {
		t.Error("OffsiteFailing() = true with no one to tell, want false")
	}
	if len(f2.mailer.messages()) != 0 {
		t.Error("mail sent to a login with alerts off")
	}
}

// Links come from BaseURL and nowhere else, and none carries a token; with no BaseURL a
// mail has no link and its sentence still reads whole.
func TestLinksComeOnlyFromBaseURL(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "Asia/Jakarta", "a@example.org")
	f.a.RestoreDone(context.Background(), RestoreDone{At: instantUTC, Kind: KindUpload})
	f.a.RestoreUndone(context.Background(), instantUTC, instantUTC, nil)
	f.a.OffsiteFailing(context.Background(), instantUTC, "other")
	f.a.OffsiteRecovered(context.Background(), instantUTC)
	urls := regexp.MustCompile(`https?://[^\s"<>]+`)
	seen := 0
	for _, m := range f.mailer.messages() {
		for _, body := range []string{m.Text, m.HTML} {
			for _, u := range urls.FindAllString(body, -1) {
				seen++
				if !strings.HasPrefix(u, baseURL+"/") || strings.ContainsAny(u, "?#") {
					t.Errorf("link %q is not a plain page of %s", u, baseURL)
				}
			}
		}
	}
	if seen == 0 {
		t.Fatal("no link found in any mail")
	}

	bare := newFixture(t, "Asia/Jakarta", "a@example.org")
	bare.a = New(Config{Mailer: bare.mailer, Enabled: true, Queries: bare.q})
	bare.a.RestoreDone(context.Background(), RestoreDone{At: instantUTC, Kind: KindUpload})
	bare.a.OffsiteFailing(context.Background(), instantUTC, "other")
	for _, m := range bare.mailer.messages() {
		if strings.Contains(m.Text, "http") || strings.Contains(m.HTML, "href") {
			t.Errorf("a link in a mail with no base URL:\n%s", m.Text)
		}
	}
	if got := bare.mailer.messages()[0].Text; !strings.Contains(got, "lalu periksa datanya. Selama data belum berubah") {
		t.Errorf("the sentence does not read whole without its link:\n%s", got)
	}
	if got := bare.mailer.messages()[1].Text; !strings.Contains(got, "Periksa pengaturannya.\n") {
		t.Errorf("the settings sentence does not read whole without its link:\n%s", got)
	}
}

// Both parts are present in every mail.
func TestEveryMailHasBothParts(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "Asia/Jakarta", "a@example.org")
	f.a.RestoreDone(context.Background(), RestoreDone{At: instantUTC, Kind: KindManual})
	f.a.RestoreUndone(context.Background(), instantUTC, instantUTC, nil)
	f.a.OffsiteFailing(context.Background(), instantUTC, "other")
	f.a.OffsiteRecovered(context.Background(), instantUTC)
	for _, m := range f.mailer.messages() {
		if m.Text == "" || m.HTML == "" || !strings.Contains(m.HTML, "<html") {
			t.Errorf("mail %q lacks a part", m.Subject)
		}
	}
}

// With mail off nothing is read and nothing is sent, and OffsiteFailing says false so
// the streak stays unalerted.
func TestMailOffSendsNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "Asia/Jakarta", "a@example.org")
	off := New(Config{Mailer: f.mailer, Enabled: false, Queries: f.q, BaseURL: baseURL})
	if off.Enabled() {
		t.Error("Enabled() = true with mail off")
	}
	if n := off.RestoreDone(context.Background(), RestoreDone{At: instantUTC}); n != 0 {
		t.Errorf("RestoreDone() = %d with mail off", n)
	}
	off.RestoreUndone(context.Background(), instantUTC, instantUTC, nil)
	if off.OffsiteFailing(context.Background(), instantUTC, "other") {
		t.Error("OffsiteFailing() = true with mail off")
	}
	if off.OffsiteRecovered(context.Background(), instantUTC) {
		t.Error("OffsiteRecovered() = true with mail off, want owed until mail is on")
	}
	if got := off.Recipients(context.Background()); got != nil {
		t.Errorf("Recipients() = %v with mail off", got)
	}
	ran := false
	off.Detach(context.Background(), func(context.Context) { ran = true })
	off.Wait()
	if ran || len(f.mailer.messages()) != 0 {
		t.Errorf("something ran or was sent with mail off (ran=%v, sent=%d)", ran, len(f.mailer.messages()))
	}

	var nilAlerter *Alerter
	if nilAlerter.Enabled() || nilAlerter.Recipients(context.Background()) != nil {
		t.Error("a nil Alerter is not mail off")
	}
	nilAlerter.Detach(context.Background(), func(context.Context) { t.Error("ran on a nil Alerter") })
	nilAlerter.Wait()
}

// Detach outlives the request that asked: a cancelled parent does not cancel the send.
func TestDetachSendsAfterTheRequestIsGone(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "Asia/Jakarta", "a@example.org")
	parent, cancel := context.WithCancel(context.Background())
	f.a.Detach(parent, func(ctx context.Context) {
		cancel() // the request ends while the send is still to be made
		f.a.RestoreDone(ctx, RestoreDone{At: instantUTC, Kind: KindUpload})
	})
	f.a.Wait()
	if len(f.mailer.messages()) != 1 {
		t.Errorf("sent %d mails after the request's context ended, want 1", len(f.mailer.messages()))
	}
}

// With no fund yet, an instant is in WIB and says so.
func TestNoFundReadsInWIB(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "", "a@example.org")
	f.a.OffsiteRecovered(context.Background(), instantUTC)
	if got := f.mailer.messages()[0].Text; !strings.Contains(got, "25 Desember 2026, 14.05 WIB") {
		t.Errorf("text:\n%s", got)
	}
}

// Logins that cannot be read are not "no one to tell": the recovery mail is still owed,
// so the uploader keeps the streak and tries again. A shutdown right after a good run
// cancels the read just so.
func TestOffsiteMailsAreStillOwedWhenTheLoginsCannotBeRead(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "Asia/Jakarta", "bendahara@example.org")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if f.a.OffsiteRecovered(ctx, instantUTC) {
		t.Error("OffsiteRecovered() = true with the logins unreadable, want false")
	}
	if f.a.OffsiteFailing(ctx, instantUTC, "other") {
		t.Error("OffsiteFailing() = true with the logins unreadable, want false")
	}
	if n := len(f.mailer.messages()); n != 0 {
		t.Errorf("sent %d mails, want none", n)
	}
}
