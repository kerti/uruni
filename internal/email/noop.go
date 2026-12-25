package email

import "context"

// NoopMailer discards every message. It is wired when mail is off (no SMTP host)
// and in the demo (URUNI_DEMO), whatever else is configured. Send returns
// nil, not an error, so a best-effort sender never logs a failure on every
// send when mail is deliberately off; and it logs nothing at all, the recipient
// least of all.
type NoopMailer struct{}

// NewNoopMailer is the Mailer for an instance with mail off.
func NewNoopMailer() *NoopMailer { return &NoopMailer{} }

// Send discards the message.
func (NoopMailer) Send(context.Context, Message) error { return nil }
