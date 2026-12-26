package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kerti/uruni/internal/auth"
	"github.com/kerti/uruni/internal/backup"
	"github.com/kerti/uruni/internal/db"
	"github.com/kerti/uruni/internal/offsite"
)

// smtpSink is a relay that accepts everything and hands each message to the channel.
func smtpSink(t *testing.T) (port string, mails <-chan string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen() = %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	out := make(chan string, 10)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go sinkOne(conn, out)
		}
	}()
	_, port, _ = net.SplitHostPort(ln.Addr().String())
	return port, out
}

func sinkOne(conn net.Conn, out chan<- string) {
	defer func() { _ = conn.Close() }()
	say := func(s string) { _, _ = io.WriteString(conn, s+"\r\n") }
	say("220 sink")
	r := bufio.NewReader(conn)
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		switch strings.ToUpper(strings.TrimSpace(line)) {
		case "DATA":
			say("354 go on")
			var msg strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				msg.WriteString(l)
			}
			out <- msg.String()
			say("250 ok")
		case "QUIT":
			say("221 bye")
			return
		default:
			say("250 ok")
		}
	}
}

func wantMail(t *testing.T, mails <-chan string, subject string) {
	t.Helper()
	select {
	case m := <-mails:
		if !strings.Contains(m, "Subject: "+subject+"\r\n") {
			t.Fatalf("mail = %q, want the subject %q", m, subject)
		}
	case <-time.After(60 * time.Second):
		t.Fatalf("no mail with the subject %q", subject)
	}
}

// serve hands the one alerter to both of its users: the uploader, for the off-site
// alert, and the restore routes. Either left out would fail nowhere else.
func TestServeWiresTheAlertsIntoTheUploaderAndTheRestoreRoutes(t *testing.T) {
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

	const login, password = "bendahara@example.org", "a long enough password"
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
	if err := sqlDB.Close(); err != nil {
		t.Fatal(err)
	}

	// A day-old streak and a destination that refuses every call: the boot's own
	// listing fails, and the alert is due at once.
	settingsDir := offsite.DirFor(dbPath)
	//nolint:gosec // not credentials - fixed fixtures for a destination that is not there
	if err := offsite.SaveSettings(settingsDir, offsite.Settings{
		Endpoint: "https://127.0.0.1:1", Bucket: "uruni-backups", Region: "auto", PathStyle: true,
		AccessKey: "AKIASERVEALERTS01", SecretKey: "serve-alerts-secret", Passphrase: "a serve test passphrase", KeyGeneration: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if err := backup.SaveStreak(settingsDir, backup.Streak{Since: time.Now().Add(-25 * time.Hour)}); err != nil {
		t.Fatal(err)
	}

	done, _ := startServe(t)
	waitHealthy(t, base, done)
	wantMail(t, mails, "Uruni: cadangan di luar server gagal terkirim")

	var session *http.Cookie
	post := func(path, contentType string, body []byte) []byte {
		t.Helper()
		req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, base+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", contentType)
		if session != nil {
			req.AddCookie(session)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST %s = %v", path, err)
		}
		defer func() { _ = resp.Body.Close() }()
		got, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("POST %s = %d %s, %v", path, resp.StatusCode, got, err)
		}
		if session == nil {
			for _, c := range resp.Cookies() {
				if c.Value != "" {
					session = c
				}
			}
		}
		return got
	}
	asJSON := func(v map[string]string) []byte {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	post("/api/login", "application/json", asJSON(map[string]string{"email": login, "password": password}))
	zipBytes := post("/api/backup", "application/json", asJSON(map[string]string{"current_password": password}))
	var form bytes.Buffer
	mw := multipart.NewWriter(&form)
	part, err := mw.CreateFormFile("file", "backup.zip")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(zipBytes); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	var inspected struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(post("/api/restore/inspect", mw.FormDataContentType(), form.Bytes()), &inspected); err != nil {
		t.Fatal(err)
	}
	post("/api/restore/confirm", "application/json", asJSON(map[string]string{"token": inspected.Token, "current_password": password}))
	wantMail(t, mails, "Uruni: data dipulihkan dari cadangan")
}
