package main

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/mail"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kerti/uruni/internal/auth"
	"github.com/kerti/uruni/internal/backup"
	"github.com/kerti/uruni/internal/db"
	"github.com/kerti/uruni/internal/offsite"
)

// bucketStub stands where the off-site bucket would: it counts connections, and
// drops each at once, or holds it unanswered while hang is set.
type bucketStub struct {
	ln    net.Listener
	conns atomic.Int64
	hang  atomic.Bool
}

func newBucketStub(t *testing.T) *bucketStub {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen() = %v", err)
	}
	b := &bucketStub{ln: ln}
	var mu sync.Mutex
	var held []net.Conn
	t.Cleanup(func() {
		_ = ln.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range held {
			_ = c.Close()
		}
	})
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			b.conns.Add(1)
			if !b.hang.Load() {
				_ = conn.Close()
				continue
			}
			mu.Lock()
			held = append(held, conn)
			mu.Unlock()
		}
	}()
	return b
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// plainText is the text part of a mail with an attachment, decoded.
func plainText(t *testing.T, raw string) string {
	t.Helper()
	msg, err := mail.ReadMessage(strings.NewReader(raw))
	if err != nil {
		t.Fatalf("ReadMessage() = %v", err)
	}
	// The first part of the mixed mail is the alternative, whose first part is the
	// text; NextPart decodes quoted-printable.
	contentType, body := msg.Header.Get("Content-Type"), msg.Body
	for range 2 {
		_, params, err := mime.ParseMediaType(contentType)
		if err != nil {
			t.Fatalf("Content-Type %q: %v", contentType, err)
		}
		part, err := multipart.NewReader(body, params["boundary"]).NextPart()
		if err != nil {
			t.Fatalf("NextPart() = %v", err)
		}
		contentType, body = part.Header.Get("Content-Type"), part
	}
	text, err := io.ReadAll(body)
	if err != nil {
		t.Fatalf("reading the text part: %v", err)
	}
	return string(text)
}

// backupMail waits for one mail with an attachment and returns it whole.
func backupMail(t *testing.T, mails <-chan string) string {
	t.Helper()
	select {
	case m := <-mails:
		if !strings.Contains(m, "Subject: Uruni: cadangan data\r\n") {
			t.Fatalf("mail = %q, want the backup mail", m)
		}
		return m
	case <-time.After(60 * time.Second):
		t.Fatal("no backup mail")
		return ""
	}
}

// attachedBytes is the attachment of a mail as smtpSink took it.
func attachedBytes(t *testing.T, m string) []byte {
	t.Helper()
	_, after, ok := strings.Cut(m, "Content-Disposition: attachment;")
	if !ok {
		t.Fatalf("no attachment in %q", m)
	}
	_, body, _ := strings.Cut(after, "\r\n\r\n")
	body, _, _ = strings.Cut(body, "\r\n--")
	data, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(body, "\r\n", ""))
	if err != nil {
		t.Fatalf("decoding the attachment: %v", err)
	}
	return data
}

// serve builds the backup sender, runs it, tells it of the scheduler's ticks, and
// shares one settings lock between it and the routes. Any of those left out would
// fail nowhere else.
func TestServeWiresBackupsByMail(t *testing.T) {
	dir := t.TempDir()
	base := bootEnv(t, dir)
	port, mails := smtpSink(t)
	// make passes the developer's own .env on: a demo refuses this database and sends no mail.
	t.Setenv("URUNI_DEMO", "")
	t.Setenv("URUNI_SMTP_USERNAME", "")
	t.Setenv("URUNI_SMTP_PASSWORD", "")
	t.Setenv("URUNI_SMTP_HOST", "127.0.0.1")
	t.Setenv("URUNI_SMTP_PORT", port)
	t.Setenv("URUNI_EMAIL_FROM_ADDRESS", "uruni@example.org")
	t.Setenv("URUNI_MAIL_SEND_NOW_GAP_MINUTES", "")
	t.Setenv("URUNI_MAIL_MAX_ATTACHMENT_MB", "")

	// The scheduler's passes come when the test says. Registered before serve starts,
	// so it is put back after serve has stopped.
	ticks := make(chan struct{})
	original := runScheduler
	t.Cleanup(func() { runScheduler = original })
	runScheduler = func(ctx context.Context, _ *sql.DB, _, _ string, _ *slog.Logger, hooks backup.SchedulerHooks) {
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticks:
				hooks.AfterTick(backup.TickResult{})
			}
		}
	}

	const login, password = "bendahara@example.org", "a long enough password"
	const passphrase = "a serve test passphrase"
	dbPath := filepath.Join(dir, "uruni.db")
	sqlDB, err := db.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Up(context.Background(), sqlDB, quietLogger()); err != nil {
		t.Fatal(err)
	}
	if _, err := auth.New(sqlDB).Register(context.Background(), login, password); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.Exec(`INSERT INTO fund (name, report_slug, created_at) VALUES ('Kas', 'aaaaaaaaaaaaaaaaaaaaaaaa', 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.Exec(`INSERT INTO user_mail_settings (user_id, backups_by_mail) SELECT id, 'daily' FROM "user"`); err != nil {
		t.Fatal(err)
	}
	if _, err := backup.WriteDump(context.Background(), sqlDB, filepath.Join(dir, "uploads"), filepath.Join(dir, "backups"), backup.KindScheduled, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatal(err)
	}

	bucket := newBucketStub(t)
	settings := offsite.Settings{ //nolint:gosec // not credentials - fixed fixtures for a destination that is not there
		Endpoint: "https://" + bucket.ln.Addr().String(), Bucket: "uruni-backups", Region: "auto", PathStyle: true,
		AccessKey: "AKIASERVEMAILS001", SecretKey: "serve-mail-secret", Passphrase: passphrase, KeyGeneration: 3,
	}
	if err := offsite.SaveSettings(offsite.DirFor(dbPath), settings); err != nil {
		t.Fatal(err)
	}

	done, _ := startServe(t)
	waitHealthy(t, base, done)

	var session *http.Cookie
	request := func(ctx context.Context, method, path string, body any) (*http.Response, []byte, error) {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, nil, err
		}
		req, err := http.NewRequestWithContext(ctx, method, base+path, strings.NewReader(string(raw)))
		if err != nil {
			return nil, nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		if session != nil {
			req.AddCookie(session)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, nil, err
		}
		defer func() { _ = resp.Body.Close() }()
		got, err := io.ReadAll(resp.Body)
		return resp, got, err
	}
	call := func(method, path string, body any, status int) (*http.Response, string) {
		t.Helper()
		resp, got, err := request(context.Background(), method, path, body)
		if err != nil || resp.StatusCode != status {
			var code int
			if resp != nil {
				code = resp.StatusCode
			}
			t.Fatalf("%s %s = %d %s, %v; want %d", method, path, code, got, err, status)
		}
		return resp, string(got)
	}
	resp, _ := call(http.MethodPost, "/api/login", map[string]string{"email": login, "password": password}, http.StatusOK)
	for _, c := range resp.Cookies() {
		if c.Value != "" {
			session = c
		}
	}

	eventually(t, "the boot listing", func() bool {
		_, body := call(http.MethodGet, "/api/offsite/status", nil, http.StatusOK)
		return strings.Contains(body, `"category"`)
	})
	again := map[string]string{"current_password": password}

	// One lock: a save listing a bucket that never answers holds it, so a send that
	// has already gone cannot write its marks, and answers only once it is freed.
	bucket.hang.Store(true)
	before := bucket.conns.Load()
	saving, abandon := context.WithCancel(context.Background())
	defer abandon()
	saved := make(chan struct{})
	go func() {
		defer close(saved)
		_, _, _ = request(saving, http.MethodPut, "/api/offsite", map[string]any{
			"endpoint": settings.Endpoint, "bucket": "uruni-elsewhere", "region": "auto", "path_style": true,
			"access_key": "", "secret_key": "", "current_password": password,
		})
	}()
	eventually(t, "the save's listing", func() bool { return bucket.conns.Load() > before })

	answered := make(chan string, 1)
	go func() {
		resp, got, err := request(context.Background(), http.MethodPost, "/api/user/mail/send-now", again)
		if err != nil {
			answered <- err.Error()
			return
		}
		answered <- resp.Status + " " + string(got)
	}()
	backupMail(t, mails)
	select {
	case got := <-answered:
		t.Fatalf("send now answered while a save held the settings lock: %s", got)
	case <-time.After(time.Second):
	}
	abandon()
	<-saved
	select {
	case got := <-answered:
		if !strings.HasPrefix(got, "200 ") || !strings.Contains(got, `"attached":true`) || !strings.Contains(got, `"last_mailed_at"`) {
			t.Errorf("send now = %s", got)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("send now never answered")
	}
	bucket.hang.Store(false)

	// The minimum gap is wired, and a changed passphrase does not reset it (P8). The
	// change wakes the uploader; its connection is let through before the tick's.
	resp, body := call(http.MethodPost, "/api/user/mail/send-now", again, http.StatusTooManyRequests)
	if !strings.Contains(body, "send_now_too_soon") || resp.Header.Get("Retry-After") == "" {
		t.Errorf("a second send = %s, Retry-After %q", body, resp.Header.Get("Retry-After"))
	}
	woken := bucket.conns.Load()
	const second = "a second serve passphrase"
	call(http.MethodPut, "/api/backups/passphrase", map[string]string{"passphrase": second, "current_password": password}, http.StatusOK)
	eventually(t, "the uploader's run under the new passphrase", func() bool { return bucket.conns.Load() > woken })
	call(http.MethodPost, "/api/user/mail/send-now", again, http.StatusTooManyRequests)

	// An ordinary tick: the sender mails the dump under the new passphrase, and the
	// uploader is still told.
	listed := bucket.conns.Load()
	ticks <- struct{}{}
	m := backupMail(t, mails)
	if !strings.Contains(m, `.k4.zip.age"`) {
		t.Errorf("the attachment's name lacks the key generation: %q", m)
	}
	if text := plainText(t, m); !strings.Contains(text, "https://uruni.test/settings/backup") {
		t.Errorf("no link to the Cadangan page: %q", text)
	}
	var plain strings.Builder
	if err := offsite.Decrypt(context.Background(), &plain, strings.NewReader(string(attachedBytes(t, m))), second, 1<<20); err != nil {
		t.Errorf("decrypting the attachment: %v", err)
	}
	eventually(t, "the uploader's run", func() bool { return bucket.conns.Load() > listed })
}
