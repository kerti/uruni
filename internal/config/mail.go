package config

import (
	"fmt"
	"log/slog"
	"math"
	"net/mail"
	"os"
	"strconv"
	"strings"
	"time"
)

// Defaults for the mail limits (ADR-058).
const (
	// DefaultMailSendNowGap is URUNI_MAIL_SEND_NOW_GAP_MINUTES's default (M21).
	DefaultMailSendNowGap = 10 * time.Minute
	// DefaultMailMaxAttachmentMB is URUNI_MAIL_MAX_ATTACHMENT_MB's default.
	DefaultMailMaxAttachmentMB = 20
	// bytesPerMB is the MB in URUNI_MAIL_MAX_ATTACHMENT_MB: 1,048,576 bytes (M9).
	bytesPerMB = 1048576
)

// Mail is the mail settings, judged (ADR-058). The zero value is mail off.
type Mail struct {
	// Enabled is whether the operator set an SMTP host. Host, Port and From are
	// the values of a mail that is on, and empty or zero when it is off.
	Enabled  bool
	Host     string
	Port     int
	Username string
	// Password is the SMTP secret. It is here to be handed to the mailer and
	// goes nowhere else: no log, no error, no response.
	Password string
	// From is a bare address or a display-name form, as net/mail parses it.
	From string
	// MaxAttachmentBytes is URUNI_MAIL_MAX_ATTACHMENT_MB in bytes.
	MaxAttachmentBytes int64
	// SendNowGap is the least time between two "send a backup now" presses. Zero
	// is no limit: the treasurer may send as often as they ask (M21).
	SendNowGap time.Duration
}

// String, GoString and LogValue print the settings with the password redacted,
// so a %v, %+v, %#v or slog attribute of them never carries it.
func (m Mail) String() string {
	pw := ""
	if m.Password != "" {
		pw = "[redacted]"
	}
	return fmt.Sprintf("{Enabled:%t Host:%s Port:%d Username:%s Password:%s From:%s MaxAttachmentBytes:%d SendNowGap:%s}",
		m.Enabled, m.Host, m.Port, m.Username, pw, m.From, m.MaxAttachmentBytes, m.SendNowGap)
}

// GoString is String for %#v.
func (m Mail) GoString() string { return "config.Mail" + m.String() }

// LogValue is String for slog.
func (m Mail) LogValue() slog.Value { return slog.StringValue(m.String()) }

// loadMail reads the URUNI_SMTP_* variables, URUNI_EMAIL_FROM_ADDRESS and the
// two mail limits. With the host unset mail is off and the port and sender are
// not read, but the two limits still are: a bad one is a typo to be told about,
// not a setting to ignore until mail is turned on. No error carries a value of
// the password.
func loadMail(cfg *Config) error {
	var err error
	if cfg.Mail.SendNowGap, err = parseSendNowGap(os.Getenv("URUNI_MAIL_SEND_NOW_GAP_MINUTES")); err != nil {
		return err
	}
	if cfg.Mail.MaxAttachmentBytes, err = parseMaxAttachment(os.Getenv("URUNI_MAIL_MAX_ATTACHMENT_MB")); err != nil {
		return err
	}

	host := strings.TrimSpace(os.Getenv("URUNI_SMTP_HOST"))
	if host == "" {
		return nil
	}

	rawPort := strings.TrimSpace(os.Getenv("URUNI_SMTP_PORT"))
	port, err := strconv.Atoi(rawPort)
	if rawPort == "" {
		return invalid("URUNI_SMTP_PORT", "not set - with URUNI_SMTP_HOST set, want a port from 1 to 65535")
	}
	if err != nil || port < 1 || port > 65535 {
		return invalidValue("URUNI_SMTP_PORT", rawPort, "with URUNI_SMTP_HOST set, want a port from 1 to 65535")
	}

	// A trailing newline from a secret file is the common real case, and is
	// rescued; a line break inside the value would put a header of the
	// operator's typing into every mail, and is refused.
	from := strings.TrimSpace(os.Getenv("URUNI_EMAIL_FROM_ADDRESS"))
	if from == "" {
		return invalid("URUNI_EMAIL_FROM_ADDRESS", "not set - with URUNI_SMTP_HOST set, want one email address")
	}
	if strings.ContainsAny(from, "\r\n") {
		return invalid("URUNI_EMAIL_FROM_ADDRESS", "with URUNI_SMTP_HOST set, want one email address, on one line")
	}
	if _, err := mail.ParseAddress(from); err != nil {
		return invalid("URUNI_EMAIL_FROM_ADDRESS", "with URUNI_SMTP_HOST set, want one email address")
	}

	cfg.Mail.Enabled = true
	cfg.Mail.Host = host
	cfg.Mail.Port = port
	// Neither is trimmed beyond what a header needs: a password may hold spaces.
	cfg.Mail.Username = os.Getenv("URUNI_SMTP_USERNAME")
	cfg.Mail.Password = os.Getenv("URUNI_SMTP_PASSWORD")
	cfg.Mail.From = from
	return nil
}

func parseSendNowGap(raw string) (time.Duration, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultMailSendNowGap, nil
	}
	n, err := parseDigits(raw)
	if err != nil || n > int64(math.MaxInt64/time.Minute) {
		return 0, invalidValue("URUNI_MAIL_SEND_NOW_GAP_MINUTES", raw, "want a whole number of minutes, 0 for no limit")
	}
	return time.Duration(n) * time.Minute, nil
}

// parseMaxAttachment is the attachment ceiling in bytes. 0 is refused: no
// attachment could ever fit, so every backup would go as a "too big" mail and
// backups by mail would be a switch that does nothing; the way to not mail
// backups is to leave them off.
func parseMaxAttachment(raw string) (int64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultMailMaxAttachmentMB * bytesPerMB, nil
	}
	n, err := parseDigits(raw)
	if err != nil || n < 1 || n > math.MaxInt64/bytesPerMB {
		return 0, invalidValue("URUNI_MAIL_MAX_ATTACHMENT_MB", raw, "want a whole number of megabytes (1,048,576 bytes each), at least 1")
	}
	return n * bytesPerMB, nil
}

// parseDigits reads ASCII digits and nothing else, so "+5", "-0", " 5" and
// "1e1" are refused. A value too large for an int64 is an error too.
func parseDigits(s string) (int64, error) {
	if s == "" || strings.Trim(s, "0123456789") != "" {
		return 0, fmt.Errorf("not a whole number")
	}
	return strconv.ParseInt(s, 10, 64)
}
