package main

import (
	"github.com/kerti/uruni/internal/config"
	"github.com/kerti/uruni/internal/email"
)

// newMailer is the Mailer for judged mail settings (ADR-058): SMTP when the
// operator set a host, a NoopMailer when they did not.
func newMailer(m config.Mail) (email.Mailer, error) {
	if !m.Enabled {
		return email.NewNoopMailer(), nil
	}
	return email.NewSMTPMailer(email.SMTPConfig{Host: m.Host, Port: m.Port, Username: m.Username, Password: m.Password, From: m.From})
}
