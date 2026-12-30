package email

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/mail"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// ADR-058 section 1, M12: one attachment, as multipart/mixed, streamed.

const attachmentName = "uruni-20261225-070500-utc-scheduled-fv3-0123456789ab.k2.zip.age"

// fileOf writes n bytes that no text handling would leave alone, and returns the
// path and the bytes.
func fileOf(t *testing.T, n int) (string, []byte) {
	t.Helper()
	data := make([]byte, n)
	for i := range data {
		data[i] = byte(i*31 + i/251)
	}
	path := filepath.Join(t.TempDir(), "payload")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path, data
}

func attachedMessage(path string) Message {
	return Message{
		To: fakeTo, Subject: "Uruni: cadangan data", Text: "Baris satu\n.\nBaris tiga", HTML: "<p>isi</p>",
		Attachment: &Attachment{Name: attachmentName, Path: path},
	}
}

// parts reads a delivered message as a mixed mail: the alternatives' types and
// bodies, and the attachment's header and decoded bytes.
func parts(t *testing.T, raw string) (alternatives map[string]string, disposition string, file []byte) {
	t.Helper()
	m, err := mail.ReadMessage(strings.NewReader(raw))
	if err != nil {
		t.Fatalf("ReadMessage() = %v", err)
	}
	mediaType, params, err := mime.ParseMediaType(m.Header.Get("Content-Type"))
	if err != nil || mediaType != "multipart/mixed" {
		t.Fatalf("Content-Type = %q (%v), want multipart/mixed", m.Header.Get("Content-Type"), err)
	}
	mixed := multipart.NewReader(m.Body, params["boundary"])

	first, err := mixed.NextPart()
	if err != nil {
		t.Fatalf("first part: %v", err)
	}
	mediaType, params, err = mime.ParseMediaType(first.Header.Get("Content-Type"))
	if err != nil || mediaType != "multipart/alternative" {
		t.Fatalf("first part = %q (%v), want multipart/alternative", first.Header.Get("Content-Type"), err)
	}
	alternatives = map[string]string{}
	inner := multipart.NewReader(first, params["boundary"])
	for {
		p, err := inner.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("alternative: %v", err)
		}
		body, _ := io.ReadAll(p)
		kind, _, _ := mime.ParseMediaType(p.Header.Get("Content-Type"))
		alternatives[kind] = string(body)
	}

	second, err := mixed.NextPart()
	if err != nil {
		t.Fatalf("attachment part: %v", err)
	}
	if got := second.Header.Get("Content-Type"); got != "application/octet-stream" {
		t.Errorf("attachment Content-Type = %q", got)
	}
	if got := second.Header.Get("Content-Transfer-Encoding"); got != "base64" {
		t.Errorf("Content-Transfer-Encoding = %q", got)
	}
	encoded, err := io.ReadAll(second)
	if err != nil {
		t.Fatalf("reading the attachment: %v", err)
	}
	lines := strings.Split(strings.TrimSuffix(string(encoded), "\r\n"), "\r\n")
	for i, line := range lines {
		last := i == len(lines)-1
		if len(line) > 76 || (!last && len(line) != 76) {
			t.Fatalf("base64 line %d of %d is %d characters", i+1, len(lines), len(line))
		}
	}
	file, err = base64.StdEncoding.DecodeString(strings.Join(lines, ""))
	if err != nil {
		t.Fatalf("decoding the attachment: %v", err)
	}
	if _, err := mixed.NextPart(); err != io.EOF {
		t.Errorf("a third part, or a mixed boundary that never closed: %v", err)
	}
	return alternatives, second.Header.Get("Content-Disposition"), file
}

func TestSendAttachesAFileAsMultipartMixed(t *testing.T) {
	t.Parallel()
	// Empty, short of a line, exactly a line, one over, and past one chunk.
	for _, n := range []int{0, 56, 57, 58, attachmentChunk, attachmentChunk + 1, 3*attachmentChunk + 100} {
		s := newFakeServer(t, nil)
		path, data := fileOf(t, n)
		if err := testMailer(t, s, nil).Send(context.Background(), attachedMessage(path)); err != nil {
			t.Fatalf("%d bytes: Send() = %v", n, err)
		}
		raw, _ := s.received()
		if strings.Contains(strings.ReplaceAll(raw, "\r\n", ""), "\n") {
			t.Fatalf("%d bytes: a bare LF on the wire", n)
		}
		alternatives, disposition, file := parts(t, raw)
		if !bytes.Equal(file, data) {
			t.Errorf("%d bytes: the attachment decodes to %d other bytes", n, len(file))
		}
		if want := `attachment; filename="` + attachmentName + `"`; disposition != want {
			t.Errorf("Content-Disposition = %q, want %q", disposition, want)
		}
		if !strings.HasPrefix(alternatives["text/plain"], "Baris satu\r\n") || alternatives["text/html"] != "<p>isi</p>" {
			t.Errorf("alternatives = %q", alternatives)
		}
	}
}

// Without an attachment the mail is one multipart/alternative, byte for byte, but
// for the Date and Message-ID that differ in every mail.
func TestAMessageWithoutAnAttachmentIsAPlainAlternative(t *testing.T) {
	t.Parallel()
	got, err := buildMultipartMessage(fakeFrom, &mail.Address{Address: fakeTo}, Message{To: fakeTo, Subject: "Halo", Text: "a\nb", HTML: "<p>c</p>"})
	if err != nil {
		t.Fatal(err)
	}
	boundary := regexp.MustCompile(`uruni-[A-Za-z0-9_-]{22}`).FindString(string(got))
	stamp := regexp.MustCompile(`^Date: [^\r]+\r\nMessage-ID: <[0-9a-f]{32}@[^>\r]+>\r\n`)
	if !stamp.Match(got) {
		t.Fatalf("message starts %.120q, want Date and Message-ID", got)
	}
	got = stamp.ReplaceAll(got, nil)
	want := "From: " + fakeFrom + "\r\nTo: " + fakeTo + "\r\nSubject: Halo\r\nMIME-Version: 1.0\r\n" +
		`Content-Type: multipart/alternative; boundary="B"` + "\r\n\r\n" +
		"--B\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\na\r\nb\r\n" +
		"--B\r\nContent-Type: text/html; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n<p>c</p>\r\n--B--\r\n"
	if s := strings.ReplaceAll(string(got), boundary, "B"); s != want {
		t.Errorf("message =\n%q\nwant\n%q", s, want)
	}
}

func TestSendRefusesAnAttachmentNameThatCouldLeaveItsHeader(t *testing.T) {
	t.Parallel()
	s := newFakeServer(t, nil)
	path, _ := fileOf(t, 10)
	for _, name := range []string{"", "a\r\nBcc: x@example.test", "a\nb", "a\rb", `a"b`, `a\b`, "caf\u00e9.age", "a\tb"} {
		msg := attachedMessage(path)
		msg.Attachment.Name = name
		if err := testMailer(t, s, nil).Send(context.Background(), msg); CodeOf(err) != CodeInvalidMessage {
			t.Errorf("name %q = %v, want invalid_message", name, err)
		}
	}
	msg := attachedMessage(filepath.Join(t.TempDir(), "not-there"))
	if err := testMailer(t, s, nil).Send(context.Background(), msg); CodeOf(err) != CodeInvalidMessage {
		t.Errorf("a missing file = %v, want invalid_message", err)
	}
	if s.sawCommand("EHLO") {
		t.Error("a refused message reached the relay")
	}
}

// A file that fails half way must not be delivered as if it were whole: the final
// dot is never sent. A directory opens and then fails to read.
func TestAFileThatFailsToReadIsNeverDelivered(t *testing.T) {
	t.Parallel()
	s := newFakeServer(t, nil)
	msg := attachedMessage(t.TempDir())
	if err := testMailer(t, s, nil).Send(context.Background(), msg); CodeOf(err) != CodeData {
		t.Fatalf("Send() = %v, want data", err)
	}
	time.Sleep(100 * time.Millisecond)
	if raw, _ := s.received(); raw != "" {
		t.Errorf("the relay took a cut-off message as whole: %q", raw)
	}
}

// pipeRelay is a relay on a net.Pipe, which buffers nothing: every write by the
// mailer waits for this side to read it. During DATA it reads step bytes per
// pause, and stops reading for good after stallAfter bytes (0: never).
func pipeRelay(t *testing.T, m *SMTPMailer, step int, pause, answerAfter time.Duration, stallAfter int) (received *bytes.Buffer, done <-chan struct{}) {
	t.Helper()
	client, server := net.Pipe()
	m.dial = func(context.Context, string, string) (net.Conn, error) { return client, nil }
	stop := make(chan struct{})
	finished := make(chan struct{})
	t.Cleanup(func() { close(stop); _ = server.Close(); <-finished })
	received = &bytes.Buffer{}
	go func() {
		defer close(finished)
		defer func() { _ = server.Close() }()
		r := bufio.NewReader(server)
		say := func(s string) { _, _ = io.WriteString(server, s+"\r\n") }
		say("220 pipe")
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			switch strings.ToUpper(strings.Fields(line + " x")[0]) {
			case "DATA":
				say("354 go on")
				chunk := make([]byte, step)
				for !bytes.HasSuffix(received.Bytes(), []byte("\r\n.\r\n")) {
					if stallAfter > 0 && received.Len() >= stallAfter {
						<-stop
						return
					}
					time.Sleep(pause)
					n, err := io.ReadFull(r, chunk[:min(step, max(r.Buffered(), 1))])
					if err != nil {
						return
					}
					received.Write(chunk[:n])
				}
				time.Sleep(answerAfter)
				say("250 ok")
			case "QUIT":
				say("221 bye")
				return
			default:
				say("250 ok")
			}
		}
	}()
	return received, finished
}

func pipeMailer(t *testing.T, timeout, answer time.Duration) *SMTPMailer {
	t.Helper()
	m, err := NewSMTPMailer(SMTPConfig{Host: "relay.example.test", Port: 25, From: fakeFrom})
	if err != nil {
		t.Fatal(err)
	}
	m.timeout, m.answerTimeout = timeout, answer
	return m
}

// The timeout is for a stall, not for the whole send: a large file on a slow
// link goes through though it takes several timeouts, and so does a relay that
// thinks for longer than one timeout after the final dot.
func TestASlowButMovingRelayTakesAnAttachment(t *testing.T) {
	t.Parallel()
	const timeout = 500 * time.Millisecond
	m := pipeMailer(t, timeout, 5*time.Second)
	pipeRelay(t, m, 4096, 20*time.Millisecond, 2*timeout, 0)
	path, _ := fileOf(t, 8*attachmentChunk)

	start := time.Now()
	if err := m.Send(context.Background(), attachedMessage(path)); err != nil {
		t.Fatalf("Send() = %v after %v", err, time.Since(start))
	}
	if took := time.Since(start); took < 2*timeout {
		t.Fatalf("the send took %v, too fast to prove anything", took)
	}
}

func TestAStalledRelayStillFailsAnAttachment(t *testing.T) {
	t.Parallel()
	const timeout = 300 * time.Millisecond
	m := pipeMailer(t, timeout, time.Minute)
	pipeRelay(t, m, 4096, 0, 0, 3*attachmentChunk)
	path, _ := fileOf(t, 8*attachmentChunk)

	start := time.Now()
	if err := m.Send(context.Background(), attachedMessage(path)); CodeOf(err) != CodeTimeout {
		t.Fatalf("Send() = %v, want timeout", err)
	}
	if took := time.Since(start); took > 10*timeout {
		t.Errorf("a stalled relay held the send %v", took)
	}
}

func TestARelayThatNeverAnswersTheFinalDotFails(t *testing.T) {
	t.Parallel()
	m := pipeMailer(t, time.Second, 300*time.Millisecond)
	pipeRelay(t, m, 4096, 0, 5*time.Second, 0)
	path, _ := fileOf(t, 1000)
	if err := m.Send(context.Background(), attachedMessage(path)); CodeOf(err) != CodeTimeout {
		t.Fatalf("Send() = %v, want timeout", err)
	}
}

// ctx bounds and cancels the whole of it, the per-chunk extensions included.
func TestAContextDeadlineAndCancelBoundAnAttachmentSend(t *testing.T) {
	t.Parallel()
	m := pipeMailer(t, time.Minute, time.Minute)
	pipeRelay(t, m, 4096, 20*time.Millisecond, 0, 0)
	path, _ := fileOf(t, 8*attachmentChunk)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := m.Send(ctx, attachedMessage(path)); CodeOf(err) != CodeTimeout {
		t.Fatalf("Send() = %v, want timeout", err)
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Errorf("the context's deadline was passed by: %v", took)
	}

	m = pipeMailer(t, time.Minute, time.Minute)
	pipeRelay(t, m, 4096, 0, 0, attachmentChunk)
	ctx, cancel = context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	if err := m.Send(ctx, attachedMessage(path)); CodeOf(err) != CodeCanceled {
		t.Fatalf("Send() = %v, want canceled", err)
	}
}

// A mail with no attachment keeps the one deadline over the whole send.
func TestAMailWithoutAnAttachmentKeepsItsOneDeadline(t *testing.T) {
	t.Parallel()
	m := pipeMailer(t, 300*time.Millisecond, time.Minute)
	pipeRelay(t, m, 4096, 0, 5*time.Second, 0)
	msg := Message{To: fakeTo, Subject: "Halo", Text: "isi"}
	if err := m.Send(context.Background(), msg); CodeOf(err) != CodeTimeout {
		t.Fatalf("Send() = %v, want timeout", err)
	}
}
