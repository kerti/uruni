package main

import (
	"testing"

	"github.com/kerti/uruni/internal/config"
	"github.com/kerti/uruni/internal/email"
)

func TestNewMailerIsNoopWithMailOffAndSMTPWithItOn(t *testing.T) {
	m, err := newMailer(config.Mail{})
	if err != nil {
		t.Fatalf("newMailer(off) = %v", err)
	}
	if _, ok := m.(*email.NoopMailer); !ok {
		t.Errorf("mail off built %T, want *email.NoopMailer", m)
	}

	m, err = newMailer(config.Mail{Enabled: true, Host: "smtp.example.test", Port: 587, From: "uruni@example.test"})
	if err != nil {
		t.Fatalf("newMailer(on) = %v", err)
	}
	if _, ok := m.(*email.SMTPMailer); !ok {
		t.Errorf("mail on built %T, want *email.SMTPMailer", m)
	}
}
