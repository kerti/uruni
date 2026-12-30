package email

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"os"
	"strings"
	"time"
)

// defaultSendTimeout bounds a Send whose context carries no deadline of its
// own. Without it a hung relay (a dead peer, one that accepts the connection
// and never answers) would block the caller for ever, since neither the dial
// nor the smtp.Client calls time out on their own.
const defaultSendTimeout = 30 * time.Second

// defaultAnswerTimeout is how long the relay may take to answer after the final
// dot of a mail with an attachment: it may scan or store the whole message first.
const defaultAnswerTimeout = 2 * time.Minute

// attachmentChunk is how much of a file goes out per deadline extension: whole
// 57-byte lines, about 40 kB of base64.
const (
	base64LineBytes = 57 // 76 characters once encoded
	attachmentChunk = 512 * base64LineBytes
)

// SMTPConfig configures an SMTPMailer. In development it points at Mailpit (no
// auth, no TLS); in production at the operator's relay.
type SMTPConfig struct {
	Host     string
	Port     int
	Username string // empty: no AUTH is attempted
	Password string
	From     string // a bare address or the display-name form
}

// String, GoString and LogValue print the config with the password redacted,
// so a %v, %+v, %#v or slog attribute of it never carries the secret.
func (c SMTPConfig) String() string {
	return fmt.Sprintf("{Host:%s Port:%d Username:%s Password:%s From:%s}", c.Host, c.Port, c.Username, redacted(c.Password), c.From)
}

// GoString is String for %#v.
func (c SMTPConfig) GoString() string { return "email.SMTPConfig" + c.String() }

// LogValue is String for slog.
func (c SMTPConfig) LogValue() slog.Value { return slog.StringValue(c.String()) }

func redacted(secret string) string {
	if secret == "" {
		return ""
	}
	return "[redacted]"
}

// SMTPMailer sends over the operator's relay with stdlib net/smtp.
type SMTPMailer struct {
	cfg SMTPConfig
	// envelope is the bare address used as the reverse-path (MAIL FROM). A
	// display-name From keeps that form in the From: header but must be reduced
	// to the bare address here, or the relay answers 501 (Balances #192).
	envelope string
	// sender is the From: header, its display name encoded when it is not ASCII.
	sender  string
	timeout time.Duration
	// answerTimeout bounds the wait after an attachment's final dot.
	answerTimeout time.Duration
	// dial is net.Dialer's DialContext; a test replaces it to stand in for a
	// relay whose address never answers the TCP handshake.
	dial func(ctx context.Context, network, address string) (net.Conn, error)
	// rootCAs is nil in production, so STARTTLS verifies against the system
	// roots; a test sets it to trust its own certificate.
	rootCAs *x509.CertPool
}

// String, GoString and LogValue print the mailer by its config, redacted: fmt
// does not call String on an unexported field, so without these a %v of the
// mailer would print the password.
func (m *SMTPMailer) String() string { return "SMTPMailer" + m.cfg.String() }

// GoString is String for %#v.
func (m *SMTPMailer) GoString() string { return "&email." + m.String() }

// LogValue is String for slog.
func (m *SMTPMailer) LogValue() slog.Value { return slog.StringValue(m.String()) }

// NewSMTPMailer refuses a configuration that cannot send: a missing host or
// port, or a From that is not one address. `serve` has judged the same already
// (config.Load); this is the mailer's own guard.
func NewSMTPMailer(cfg SMTPConfig) (*SMTPMailer, error) {
	if cfg.Host == "" {
		return nil, errors.New("smtp: host is required")
	}
	if cfg.Port == 0 {
		return nil, errors.New("smtp: port is required")
	}
	// A From carrying a line break is a header injection. The values come from
	// the operator, so refuse rather than guess; the one rescue is the trailing
	// newline a secret file leaves.
	cfg.From = strings.TrimSpace(cfg.From)
	if cfg.From == "" || hasLineBreak(cfg.From) {
		return nil, errors.New("smtp: from address is required, on one line")
	}
	addr, err := mail.ParseAddress(cfg.From)
	if err != nil {
		return nil, errors.New("smtp: from address is not an email address")
	}
	var d net.Dialer
	return &SMTPMailer{cfg: cfg, envelope: addr.Address, sender: toHeader(addr), timeout: defaultSendTimeout, answerTimeout: defaultAnswerTimeout, dial: d.DialContext}, nil
}

// Send is smtp.SendMail's sequence (dial, EHLO, opportunistic STARTTLS, AUTH,
// MAIL, RCPT, DATA) on the lower-level Client, so the connection is dialled with
// ctx and bounded by a deadline: smtp.SendMail takes no context and never times
// out. Every failure is a *SendError, so a caller logs its code and nothing
// else.
//
// The timeout bounds a whole send without an attachment. With one it bounds the
// handshake, and then every chunk of progress earns it again, so a large file on
// a slow uplink goes through while a stalled relay still fails; the answer after
// the final dot gets answerTimeout. ctx bounds and cancels all of it.
func (m *SMTPMailer) Send(ctx context.Context, msg Message) error {
	rcpt, err := validate(msg)
	if err != nil {
		return err
	}
	var body, tail []byte
	var file *os.File
	if msg.Attachment == nil {
		body, err = buildMultipartMessage(m.sender, rcpt, msg)
	} else {
		body, tail, err = buildMixedMessage(m.sender, rcpt, msg)
		if err == nil {
			// Opened before anything is dialled: a file that is not there is this
			// side's fault and reaches no relay.
			file, err = os.Open(msg.Attachment.Path)
		}
	}
	if err != nil {
		return &SendError{CodeInvalidMessage}
	}
	if file != nil {
		defer func() { _ = file.Close() }()
	}

	// The deadline is set before the dial so that it bounds the dial too: a relay
	// whose SYN goes unanswered would otherwise hold the caller for the OS's
	// connect timeout before the 30 s even began.
	deadline := time.Now().Add(m.timeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	dialCtx, cancelDial := context.WithDeadline(ctx, deadline)
	conn, err := m.dial(dialCtx, "tcp", net.JoinHostPort(m.cfg.Host, fmt.Sprint(m.cfg.Port)))
	cancelDial()
	if err != nil {
		return failed(ctx, CodeDial, err)
	}

	if err := conn.SetDeadline(deadline); err != nil {
		_ = conn.Close()
		return failed(ctx, CodeDial, err)
	}

	// The deadline bounds the worst case; a context cancelled sooner (the request
	// that asked for this send hung up) aborts the connection at once.
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-done:
		}
	}()

	client, err := smtp.NewClient(conn, m.cfg.Host)
	if err != nil {
		_ = conn.Close()
		return failed(ctx, CodeGreeting, err)
	}
	defer client.Close() //nolint:errcheck // best-effort cleanup; the outcome is already decided

	// Opportunistic: used when offered, and verified. A relay that offers it and
	// then fails the handshake is an error, never a silent downgrade to clear
	// text, which would send the password across the network.
	if ok, _ := client.Extension("STARTTLS"); ok {
		tlsCfg := &tls.Config{ServerName: m.cfg.Host, RootCAs: m.rootCAs, MinVersion: tls.VersionTLS12}
		if err := client.StartTLS(tlsCfg); err != nil {
			return failed(ctx, CodeStartTLS, err)
		}
	}

	if m.cfg.Username != "" {
		if ok, _ := client.Extension("AUTH"); !ok {
			return failed(ctx, CodeAuthUnsupported, nil)
		}
		// net/smtp's PlainAuth refuses to send the password over an unencrypted
		// connection to anything but localhost.
		auth := smtp.PlainAuth("", m.cfg.Username, m.cfg.Password, m.cfg.Host)
		if err := client.Auth(auth); err != nil {
			return failed(ctx, CodeAuth, err)
		}
	}

	if err := client.Mail(m.envelope); err != nil {
		return failed(ctx, CodeMailFrom, err)
	}
	if err := client.Rcpt(rcpt.Address); err != nil {
		return failed(ctx, CodeRcpt, err)
	}
	w, err := client.Data()
	if err != nil {
		return failed(ctx, CodeData, err)
	}
	if file == nil {
		if _, err := w.Write(body); err != nil {
			_ = w.Close()
			return failed(ctx, CodeData, err)
		}
	} else {
		extend := func(d time.Duration) error {
			next := time.Now().Add(d)
			if dl, ok := ctx.Deadline(); ok && dl.Before(next) {
				next = dl
			}
			return conn.SetDeadline(next)
		}
		// On a failure w is left open: closing it would send the final dot, and the
		// relay would deliver a cut-off file as a whole mail. The deferred Close
		// drops the connection instead.
		if err := writeAttached(w, body, file, tail, func() error { return extend(m.timeout) }); err != nil {
			return failed(ctx, CodeData, err)
		}
		if err := extend(m.answerTimeout); err != nil {
			return failed(ctx, CodeData, err)
		}
	}
	if err := w.Close(); err != nil {
		return failed(ctx, CodeData, err)
	}

	// The relay has accepted the message. A QUIT that then fails says nothing
	// about delivery, and reporting it as a failure would be a lie.
	_ = client.Quit()
	return nil
}

// writeAttached streams head, the file as base64 in 76-character lines, and tail
// to w, calling progress before each write.
func writeAttached(w io.Writer, head []byte, file io.Reader, tail []byte, progress func() error) error {
	write := func(p []byte) error {
		if err := progress(); err != nil {
			return err
		}
		_, err := w.Write(p)
		return err
	}
	if err := write(head); err != nil {
		return err
	}
	in := make([]byte, attachmentChunk)
	out := make([]byte, 0, attachmentChunk/base64LineBytes*(76+2))
	for {
		n, readErr := io.ReadFull(file, in)
		out = out[:0]
		for i := 0; i < n; i += base64LineBytes {
			out = base64.StdEncoding.AppendEncode(out, in[i:min(i+base64LineBytes, n)])
			out = append(out, '\r', '\n')
		}
		if len(out) > 0 {
			if err := write(out); err != nil {
				return err
			}
		}
		if errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrUnexpectedEOF) {
			return write(tail)
		}
		if readErr != nil {
			return readErr
		}
	}
}

// failed is the SendError for code, unless the context ended or the deadline
// passed, which is the more useful thing to say whatever step it interrupted.
func failed(ctx context.Context, code Code, cause error) error {
	var netErr net.Error
	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		code = CodeCanceled
	case errors.Is(ctx.Err(), context.DeadlineExceeded), errors.Is(cause, context.DeadlineExceeded),
		errors.As(cause, &netErr) && netErr.Timeout():
		code = CodeTimeout
	}
	return &SendError{Code: code}
}

// validate refuses a message that is not one mail to one address, and returns
// the recipient for RCPT TO and the To: header. The address must be plain ASCII
// with no quoting, space or angle bracket: net/smtp checks RCPT TO for line
// breaks only, and a quoted local part such as "a> NOTIFY=NEVER"@host would put
// words of the caller's choosing into the command. A line break in To or Subject is a header
// injection (ADR-058): nothing a user typed reaches a header, and this is
// the check that holds when something one day does.
func validate(msg Message) (*mail.Address, error) {
	if msg.To == "" || msg.Subject == "" || hasLineBreak(msg.To) || hasLineBreak(msg.Subject) {
		return nil, &SendError{CodeInvalidMessage}
	}
	if msg.HTML == "" && msg.Text == "" {
		return nil, &SendError{CodeInvalidMessage}
	}
	if a := msg.Attachment; a != nil && !usableAttachment(a) {
		return nil, &SendError{CodeInvalidMessage}
	}
	addr, err := mail.ParseAddress(msg.To)
	if err != nil {
		return nil, &SendError{CodeInvalidMessage}
	}
	for _, r := range addr.Address {
		if r > 0x7E || r <= ' ' || strings.ContainsRune(`"<>()[]\,;:`, r) {
			return nil, &SendError{CodeInvalidMessage}
		}
	}
	return addr, nil
}

// usableAttachment reports whether a's name may stand inside a quoted header
// parameter: printable ASCII with no quote or backslash, so no line break and
// nothing that closes the quotes early.
func usableAttachment(a *Attachment) bool {
	if a.Name == "" || a.Path == "" {
		return false
	}
	for _, r := range a.Name {
		if r < ' ' || r > 0x7E || r == '"' || r == '\\' {
			return false
		}
	}
	return true
}

// buildMultipartMessage is a whole mail with no attachment: multipart/alternative.
func buildMultipartMessage(from string, to *mail.Address, msg Message) ([]byte, error) {
	boundary, err := randomBoundary()
	if err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	if err := writeHeaders(&buf, from, to, msg.Subject, "multipart/alternative", boundary); err != nil {
		return nil, err
	}
	writeAlternatives(&buf, boundary, msg)
	return buf.Bytes(), nil
}

// buildMixedMessage is a mail with an attachment, as what goes before the file's
// base64 and what goes after it: multipart/mixed holding the same
// multipart/alternative, then the file.
func buildMixedMessage(from string, to *mail.Address, msg Message) (head, tail []byte, err error) {
	mixed, err := randomBoundary()
	if err != nil {
		return nil, nil, err
	}
	alternative, err := randomBoundary()
	if err != nil {
		return nil, nil, err
	}

	var buf bytes.Buffer
	if err := writeHeaders(&buf, from, to, msg.Subject, "multipart/mixed", mixed); err != nil {
		return nil, nil, err
	}
	buf.WriteString("--" + mixed + "\r\n")
	buf.WriteString(`Content-Type: multipart/alternative; boundary="` + alternative + `"` + "\r\n\r\n")
	writeAlternatives(&buf, alternative, msg)
	buf.WriteString("--" + mixed + "\r\n")
	buf.WriteString("Content-Type: application/octet-stream\r\n")
	buf.WriteString("Content-Transfer-Encoding: base64\r\n")
	buf.WriteString(`Content-Disposition: attachment; filename="` + msg.Attachment.Name + `"` + "\r\n\r\n")
	return buf.Bytes(), []byte("--" + mixed + "--\r\n"), nil
}

func writeHeaders(buf *bytes.Buffer, from string, to *mail.Address, subject, contentType, boundary string) error {
	id, err := messageID(from)
	if err != nil {
		return err
	}
	headers := []string{
		// RFC 5322 requires Date and asks for Message-ID; not every relay adds them.
		"Date: " + time.Now().UTC().Format(time.RFC1123Z),
		"Message-ID: " + id,
		"From: " + from,
		"To: " + toHeader(to),
		// Q-encoded when it is not ASCII, unchanged when it is.
		"Subject: " + mime.QEncoding.Encode("utf-8", subject),
		"MIME-Version: 1.0",
		"Content-Type: " + contentType + `; boundary="` + boundary + `"`,
	}
	for _, h := range headers {
		buf.WriteString(h)
		buf.WriteString("\r\n")
	}
	buf.WriteString("\r\n")
	return nil
}

// messageID is a fresh identifier in the domain of from, the operator's sender. A
// domain that is not plain ASCII is replaced, since a header may hold nothing else.
func messageID(from string) (string, error) {
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	domain := "localhost"
	if addr, err := mail.ParseAddress(from); err == nil {
		d := addr.Address[strings.LastIndex(addr.Address, "@")+1:]
		if d != "" && strings.Trim(d, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789.-") == "" {
			domain = d
		}
	}
	return "<" + hex.EncodeToString(random) + "@" + domain + ">", nil
}

// writeAlternatives is the text and HTML parts and the closing boundary. Plain
// first and HTML last: the last alternative a client can show is the one it
// prefers.
func writeAlternatives(buf *bytes.Buffer, boundary string, msg Message) {
	if msg.Text != "" {
		writePart(buf, boundary, "text/plain; charset=utf-8", msg.Text)
	}
	if msg.HTML != "" {
		writePart(buf, boundary, "text/html; charset=utf-8", msg.HTML)
	}
	buf.WriteString("--")
	buf.WriteString(boundary)
	buf.WriteString("--\r\n")
}

// toHeader is the bare address, or with a display name the form String gives,
// which Q-encodes a name that is not ASCII.
func toHeader(addr *mail.Address) string {
	if addr.Name == "" {
		return addr.Address
	}
	return addr.String()
}

func writePart(buf *bytes.Buffer, boundary, contentType, body string) {
	buf.WriteString("--")
	buf.WriteString(boundary)
	buf.WriteString("\r\n")
	buf.WriteString("Content-Type: ")
	buf.WriteString(contentType)
	buf.WriteString("\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n")
	// Normalised first, so a body that already has CRLF does not gain a second CR.
	// A lone CR becomes a line break too: textproto's dot writer stuffs a dot only
	// after LF, so "\r.\r" would reach the relay unstuffed, and a relay that takes
	// <CR>.<CR><LF> as the end of DATA would end the message there (SMTP
	// smuggling).
	body = strings.ReplaceAll(body, "\r\n", "\n")
	body = strings.ReplaceAll(body, "\r", "\n")
	body = strings.ReplaceAll(body, "\n", "\r\n")
	// Neither call can fail: a bytes.Buffer takes every write.
	qp := quotedprintable.NewWriter(buf)
	_, _ = qp.Write([]byte(body))
	_ = qp.Close()
	buf.WriteString("\r\n")
}

func hasLineBreak(s string) bool { return strings.ContainsAny(s, "\r\n") }

func randomBoundary() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "uruni-" + base64.RawURLEncoding.EncodeToString(b), nil
}
