package config

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// The password a test sets, an obvious fake: it must never come back in an error.
const fakePassword = "not-a-real-password"

func mailEnv(extra map[string]string) map[string]string {
	e := map[string]string{
		"URUNI_BASE_URL":           testBaseURL,
		"URUNI_SMTP_HOST":          "smtp.example.test",
		"URUNI_SMTP_PORT":          "587",
		"URUNI_EMAIL_FROM_ADDRESS": "uruni@example.test",
		"URUNI_SMTP_PASSWORD":      fakePassword,
	}
	for k, v := range extra {
		e[k] = v
	}
	return e
}

func loadMailEnv(t *testing.T, extra map[string]string) (Config, error) {
	t.Helper()
	env(t, mailEnv(extra))
	return Load()
}

// With the host unset mail is off: the port and sender are not read, and the
// limits take their defaults (ADR-058).
func TestMailIsOffWithTheHostUnset(t *testing.T) {
	for name, extra := range map[string]map[string]string{
		"unset":                       {"URUNI_SMTP_HOST": ""},
		"only spaces":                 {"URUNI_SMTP_HOST": "   "},
		"junk port and from, no host": {"URUNI_SMTP_HOST": "", "URUNI_SMTP_PORT": "abc", "URUNI_EMAIL_FROM_ADDRESS": "not an address"},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, err := loadMailEnv(t, extra)
			if err != nil {
				t.Fatalf("Load() = %v, want nil", err)
			}
			if cfg.MailEnabled() || cfg.Mail.Host != "" || cfg.Mail.Port != 0 {
				t.Errorf("mail on with no host: %v", cfg.Mail)
			}
			if cfg.Mail.SendNowGap != 10*time.Minute || cfg.Mail.MaxAttachmentBytes != 20*1048576 {
				t.Errorf("limits = %v / %d, want 10m / 20 MB", cfg.Mail.SendNowGap, cfg.Mail.MaxAttachmentBytes)
			}
		})
	}
}

func TestMailIsOnWithAHostPortAndFrom(t *testing.T) {
	cfg, err := loadMailEnv(t, map[string]string{"URUNI_SMTP_USERNAME": "user", "URUNI_EMAIL_FROM_ADDRESS": "  Uruni <uruni@example.test>\n"})
	if err != nil {
		t.Fatalf("Load() = %v, want nil", err)
	}
	m := cfg.Mail
	if !cfg.MailEnabled() || !m.Enabled || m.Host != "smtp.example.test" || m.Port != 587 || m.Username != "user" ||
		m.Password != fakePassword || m.From != "Uruni <uruni@example.test>" {
		t.Errorf("Mail = %v, want the settings as given, from trimmed", m)
	}
}

func TestMailWithAHostRefusesAMissingOrBadPortOrFrom(t *testing.T) {
	for name, tc := range map[string]struct {
		extra map[string]string
		names string
	}{
		"no port":         {map[string]string{"URUNI_SMTP_PORT": ""}, "URUNI_SMTP_PORT"},
		"port zero":       {map[string]string{"URUNI_SMTP_PORT": "0"}, "URUNI_SMTP_PORT"},
		"port too big":    {map[string]string{"URUNI_SMTP_PORT": "65536"}, "URUNI_SMTP_PORT"},
		"port not number": {map[string]string{"URUNI_SMTP_PORT": "smtp"}, "URUNI_SMTP_PORT"},
		"no from":         {map[string]string{"URUNI_EMAIL_FROM_ADDRESS": ""}, "URUNI_EMAIL_FROM_ADDRESS"},
		"from not email":  {map[string]string{"URUNI_EMAIL_FROM_ADDRESS": "uruni"}, "URUNI_EMAIL_FROM_ADDRESS"},
		"from has CRLF":   {map[string]string{"URUNI_EMAIL_FROM_ADDRESS": "a@example.test\r\nBcc: x@example.test"}, "URUNI_EMAIL_FROM_ADDRESS"},
		"from has LF":     {map[string]string{"URUNI_EMAIL_FROM_ADDRESS": "a@example.test\nBcc: x@example.test"}, "URUNI_EMAIL_FROM_ADDRESS"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadMailEnv(t, tc.extra)
			if !errors.Is(err, ErrInvalidConfig) || !strings.Contains(err.Error(), tc.names) {
				t.Fatalf("Load() = %v, want ErrInvalidConfig naming %s", err, tc.names)
			}
			if strings.Contains(err.Error(), fakePassword) {
				t.Errorf("error carries the SMTP password: %v", err)
			}
		})
	}
}

func TestMailSendNowGap(t *testing.T) {
	for raw, want := range map[string]time.Duration{"": 10 * time.Minute, "0": 0, "1": time.Minute, "45": 45 * time.Minute, "007": 7 * time.Minute} {
		cfg, err := loadMailEnv(t, map[string]string{"URUNI_MAIL_SEND_NOW_GAP_MINUTES": raw})
		if err != nil || cfg.Mail.SendNowGap != want {
			t.Errorf("%q: gap = %v, err = %v, want %v", raw, cfg.Mail.SendNowGap, err, want)
		}
	}
	for _, raw := range []string{"-1", "-0", "+5", "1.5", "ten", "1e1", "99999999999999999999", "9223372036854775807"} {
		if _, err := loadMailEnv(t, map[string]string{"URUNI_MAIL_SEND_NOW_GAP_MINUTES": raw}); !errors.Is(err, ErrInvalidConfig) ||
			!strings.Contains(err.Error(), "URUNI_MAIL_SEND_NOW_GAP_MINUTES") {
			t.Errorf("%q: Load() = %v, want ErrInvalidConfig naming the variable", raw, err)
		}
	}
}

func TestMailMaxAttachmentIsInMebibytes(t *testing.T) {
	for raw, want := range map[string]int64{"": 20 * 1048576, "1": 1048576, "25": 25 * 1048576} {
		cfg, err := loadMailEnv(t, map[string]string{"URUNI_MAIL_MAX_ATTACHMENT_MB": raw})
		if err != nil || cfg.Mail.MaxAttachmentBytes != want {
			t.Errorf("%q: bytes = %d, err = %v, want %d", raw, cfg.Mail.MaxAttachmentBytes, err, want)
		}
	}
	for _, raw := range []string{"0", "-5", "1.5", "big", "+3", "9223372036854775807"} {
		if _, err := loadMailEnv(t, map[string]string{"URUNI_MAIL_MAX_ATTACHMENT_MB": raw}); !errors.Is(err, ErrInvalidConfig) ||
			!strings.Contains(err.Error(), "URUNI_MAIL_MAX_ATTACHMENT_MB") {
			t.Errorf("%q: Load() = %v, want ErrInvalidConfig naming the variable", raw, err)
		}
	}
}

// A typo in a limit is told about even with mail off.
func TestMailLimitsAreJudgedWithTheHostUnset(t *testing.T) {
	if _, err := loadMailEnv(t, map[string]string{"URUNI_SMTP_HOST": "", "URUNI_MAIL_SEND_NOW_GAP_MINUTES": "-1"}); err == nil {
		t.Error("Load() = nil, want a refusal of a negative gap with mail off")
	}
}

func TestMailPrintsWithoutThePassword(t *testing.T) {
	cfg, err := loadMailEnv(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{cfg.Mail.String(), cfg.Mail.GoString(), cfg.Mail.LogValue().String()} {
		if strings.Contains(s, fakePassword) {
			t.Errorf("a printed Mail carries the password: %s", s)
		}
	}
}
