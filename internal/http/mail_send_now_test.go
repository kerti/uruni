package http

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kerti/uruni/internal/backup"
	"github.com/kerti/uruni/internal/backupmail"
	"github.com/kerti/uruni/internal/email"
	"github.com/kerti/uruni/internal/offsite"
)

// ADR-058 section 4 (#1014): POST /api/user/mail/send-now.

const sendNowURL = "/api/user/mail/send-now"

// fixtureSender hands the route whatever sender the fixture holds now, so a test
// can rebuild it with other limits.
type fixtureSender struct{ f *offsiteFixture }

func (s fixtureSender) SendNow(ctx context.Context, userID int64) (bool, error) {
	return s.f.sender.SendNow(ctx, userID)
}

func cheapEncrypt(_ context.Context, dst io.Writer, src io.Reader, _ string) error {
	_, err := io.Copy(dst, src)
	return err
}

func (f *offsiteFixture) rebuildSender(tweak func(*backupmail.Config)) {
	cfg := f.senderCfg
	tweak(&cfg)
	f.sender = backupmail.New(cfg)
}

func (f *offsiteFixture) sendNow(password string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.do(http.MethodPost, sendNowURL, map[string]any{"current_password": password})
}

// writeDump puts a dump of size bytes, taken at when, in the backup directory.
func (f *offsiteFixture) writeDump(when time.Time, size int) {
	f.t.Helper()
	name := backup.BuildDumpName(when, backup.KindScheduled, 3, markedHash)
	if err := os.WriteFile(filepath.Join(f.backupDir, name), make([]byte, size), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func wantSendNowAnswer(t *testing.T, rec *httptest.ResponseRecorder, status int, code, what string) {
	t.Helper()
	if rec.Code != status {
		t.Errorf("%s = %d %s, want %d %s", what, rec.Code, rec.Body.String(), status, code)
		return
	}
	if got := decodeError(t, rec).Code; got != code {
		t.Errorf("%s = %s, want %s", what, got, code)
	}
}

// Each refusal is reachable only when the one before passed.
func TestSendNowRefusesInOrder(t *testing.T) {
	t.Parallel()
	off := newMailFixture(t, false)
	wantSendNowAnswer(t, off.do(http.MethodPost, sendNowURL, map[string]any{"password": "x"}), http.StatusBadRequest, "invalid_argument", "a misnamed field with mail off")
	wantSendNowAnswer(t, off.sendNow("not-the-password"), http.StatusConflict, "mail_not_enabled", "mail off")
	if strings.Contains(off.logs.String(), sendNowRefusedEvent) {
		t.Error("mail being off spent a password attempt")
	}

	f := newMailFixture(t, true)
	wantSendNowAnswer(t, f.sendNow("not-the-password"), http.StatusForbidden, "wrong_current_password", "a wrong password, nothing else in place")
	if !strings.Contains(f.logs.String(), sendNowRefusedEvent) {
		t.Error("a wrong password left no security event")
	}
	wantSendNowAnswer(t, f.sendNow(ofPassword), http.StatusConflict, "send_now_needs_passphrase", "no passphrase and no backup")
	f.setPassphrase(ofPassphrase)
	wantSendNowAnswer(t, f.sendNow(ofPassword), http.StatusConflict, "send_now_no_backup", "no backup")
	if n := f.mailRowCount(); n != 0 {
		t.Errorf("refusals made %d rows", n)
	}

	f.writeDump(time.Now().Add(-time.Hour), 10)
	wantSendNowAnswer(t, f.sendNow("not-the-password"), http.StatusForbidden, "wrong_current_password", "a wrong password with all in place")
	if len(f.mailer.messages()) != 0 {
		t.Error("a wrong password sent something")
	}
}

// The password gate is the downloads' throttle: a wrong one spends an attempt.
func TestSendNowSharesThePasswordBudget(t *testing.T) {
	t.Parallel()
	f := newMailFixture(t, true)
	f.holdWait = true
	f.setPassphrase(ofPassphrase)
	f.writeDump(time.Now().Add(-time.Hour), 10)
	for i := 0; i < loginRateLimitMaxAttempts; i++ {
		f.clk.advance(passwordWaitMax)
		wantSendNowAnswer(t, f.sendNow("guess"), http.StatusForbidden, "wrong_current_password", "guess "+strconv.Itoa(i+1))
	}
	wantSendNowAnswer(t, f.sendNow(ofPassword), http.StatusTooManyRequests, "too_many_requests", "after the budget")
	wantSendNowAnswer(t, f.putPassphrase(secondPassphrase, ofPassword), http.StatusTooManyRequests, "too_many_requests", "the passphrase route after it")
	if len(f.mailer.messages()) != 0 {
		t.Error("something was sent")
	}
}

func TestSendNowAnswersTheSettingsAndWhetherTheFileWasAttached(t *testing.T) {
	t.Parallel()
	for _, attached := range []bool{true, false} {
		f := newMailFixture(t, true)
		f.setPassphrase(ofPassphrase)
		now := time.Date(2026, 9, 21, 14, 13, 20, 0, time.UTC)
		f.rebuildSender(func(c *backupmail.Config) {
			c.Now = func() time.Time { return now }
			if !attached {
				c.MaxAttachmentBytes = 5
			}
		})
		f.writeDump(now.Add(-time.Hour), 10)

		// A user on the defaults, with no row.
		rec := f.sendNow(ofPassword)
		want := `{"backup_alerts":true,"backups_by_mail":"off","last_mailed_at":"2026-09-21T14:13:20Z","attached":` + strconv.FormatBool(attached) + `}`
		if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != want {
			t.Errorf("POST = %d %s, want 200 %s", rec.Code, rec.Body.String(), want)
		}
		sent := f.mailer.messages()
		if len(sent) != 1 || sent[0].To != ofLogin || (sent[0].Attachment != nil) != attached {
			t.Fatalf("sent = %+v", sent)
		}
		if attached {
			wireFixture{t: t}.write("mail-send-now", rec.Body.Bytes())
		}

		// The GET says the same, without `attached`.
		if got := strings.TrimSpace(f.do(http.MethodGet, mailURL, nil).Body.String()); got != `{"backup_alerts":true,"backups_by_mail":"off","last_mailed_at":"2026-09-21T14:13:20Z"}` {
			t.Errorf("GET = %s", got)
		}
	}
}

func TestSendNowTooSoonSaysWhenToTryAgain(t *testing.T) {
	t.Parallel()
	f := newMailFixture(t, true)
	f.setPassphrase(ofPassphrase)
	mailed := time.Unix(1_790_000_000, 0)
	clock := mailed.Add(90*time.Second + 500*time.Millisecond)
	f.rebuildSender(func(c *backupmail.Config) { c.Now = func() time.Time { return clock } })
	f.writeDump(mailed.Add(-time.Hour), 10)
	// A scheduled mail's mark counts too.
	f.plantMarks(f.theUserID(), "daily", 1)

	rec := f.sendNow(ofPassword)
	wantSendNowAnswer(t, rec, http.StatusTooManyRequests, "send_now_too_soon", "inside the gap")
	// 600 s less 90.5 s, rounded up to whole seconds.
	if got := rec.Header().Get("Retry-After"); got != "510" {
		t.Errorf("Retry-After = %q, want 510", got)
	}
	if len(f.mailer.messages()) != 0 {
		t.Error("something was sent")
	}

	// Gap 0 is no limit.
	f.rebuildSender(func(c *backupmail.Config) { c.Now = func() time.Time { return clock }; c.SendNowGap = 0 })
	for i := range 2 {
		if rec := f.sendNow(ofPassword); rec.Code != http.StatusOK {
			t.Errorf("send %d with no gap = %d %s", i+1, rec.Code, rec.Body.String())
		}
	}
}

func TestSendNowFailureCarriesItsCodeAndIsRecorded(t *testing.T) {
	t.Parallel()
	f := newMailFixture(t, true)
	f.setPassphrase(ofPassphrase)
	f.writeDump(time.Now().Add(-time.Hour), 10)
	f.mailer.err = &email.SendError{Code: email.CodeRcpt}

	rec := f.sendNow(ofPassword)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("POST = %d %s, want 502", rec.Code, rec.Body.String())
	}
	assertNoSecret(t, "a failed send", rec)
	if e := decodeError(t, rec); e.Code != "send_now_failed" || e.Category != "rcpt" {
		t.Errorf("error = %+v, want send_now_failed / rcpt", e)
	}
	m, _ := f.mailMarks(f.theUserID())
	if m.failCode.String != "rcpt" || m.mailedAt.Valid {
		t.Errorf("row = %+v", m)
	}
}

// An unreadable settings file has a code of its own; an invalid one reads as no
// passphrase, as putMail has it.
func TestSendNowWithAnUnusableSettingsFile(t *testing.T) {
	t.Parallel()
	f := newMailFixture(t, true)
	f.writeDump(time.Now().Add(-time.Hour), 10)
	if err := os.MkdirAll(f.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(f.dir, offsite.SettingsFileName)
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	wantSendNowAnswer(t, f.sendNow(ofPassword), http.StatusConflict, "send_now_needs_passphrase", "an invalid file")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	wantSendNowAnswer(t, f.sendNow(ofPassword), http.StatusConflict, "offsite_settings_unreadable", "an unreadable file")
	if n := f.mailRowCount(); n != 0 {
		t.Errorf("%d rows recorded", n)
	}
}

// The settings routes and the sender share one lock and nothing holds it while a
// mail is on its way, so a passphrase change goes through mid-send, and the marks
// are then left clear.
func TestThePassphraseCanChangeWhileASendIsInFlight(t *testing.T) {
	t.Parallel()
	f := newMailFixture(t, true)
	f.setPassphrase(ofPassphrase)
	f.writeDump(time.Now().Add(-time.Hour), 10)
	f.mailer.block, f.mailer.arrived = make(chan struct{}), make(chan struct{})

	answered := make(chan *httptest.ResponseRecorder, 1)
	go func() { answered <- f.sendNow(ofPassword) }()
	<-f.mailer.arrived
	if rec := f.putPassphrase(secondPassphrase, ofPassword); rec.Code != http.StatusOK {
		t.Fatalf("passphrase change mid-send = %d %s", rec.Code, rec.Body.String())
	}
	close(f.mailer.block)
	rec := <-answered
	if rec.Code != http.StatusOK {
		t.Fatalf("send = %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "last_mailed_at") {
		t.Errorf("answer = %s, want no mark: the passphrase changed", rec.Body.String())
	}
}

// P6: a press behind a mail that is still going out gets its own answer.
func TestSendNowWhileAnotherMailIsStillSending(t *testing.T) {
	t.Parallel()
	f := newMailFixture(t, true)
	f.setPassphrase(ofPassphrase)
	f.rebuildSender(func(c *backupmail.Config) { c.InProgressWait = 20 * time.Millisecond })
	f.writeDump(time.Now().Add(-time.Hour), 10)
	f.mailer.block, f.mailer.arrived = make(chan struct{}), make(chan struct{})

	answered := make(chan *httptest.ResponseRecorder, 1)
	go func() { answered <- f.sendNow(ofPassword) }()
	<-f.mailer.arrived
	wantSendNowAnswer(t, f.sendNow(ofPassword), http.StatusConflict, "send_now_in_progress", "a second press")
	close(f.mailer.block)
	if rec := <-answered; rec.Code != http.StatusOK {
		t.Errorf("the first press = %d %s", rec.Code, rec.Body.String())
	}
}

// The route answers after the relay has, past the server's short write deadline.
func TestSendNowOutlivesTheServersWriteTimeout(t *testing.T) {
	t.Parallel()
	f := newMailFixture(t, true)
	f.setPassphrase(ofPassphrase)
	f.writeDump(time.Now().Add(-time.Hour), 10)
	f.mailer.block, f.mailer.arrived = make(chan struct{}), make(chan struct{})
	srv := newTimeoutServer(t, f.router)

	go func() {
		<-f.mailer.arrived
		time.Sleep(delay)
		close(f.mailer.block)
	}()
	req, err := http.NewRequest(http.MethodPost, srv.URL+sendNowURL, strings.NewReader(`{"current_password":"`+ofPassword+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(requestCookie("session", f.cookie))
	resp, err := noKeepAliveClient().Do(req)
	if err != nil {
		t.Fatalf("POST slower than the base WriteTimeout = %v, want the handler's answer", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("POST = %d, want 200", resp.StatusCode)
	}
}
