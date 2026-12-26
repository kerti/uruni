// Package email sends mail (docs/ADR/058). A Mailer is wired behind an
// interface so the transport can change without touching a call site: SMTP when
// the operator has set a host, a no-op when they have not, and nothing else
// until a second transport is asked for. It is Balances' mailer, copied.
//
// Delivery is best effort: no queue, no retries. A caller logs a failed send by
// its Code (CodeOf), never by the error's text, which this package keeps free
// of the relay's words, the recipient and every secret.
package email

import "context"

// Message is what any Mailer sends: one recipient, a subject, an HTML part and a
// plain-text part, at least one of them non-empty, and optionally one file.
type Message struct {
	To      string
	Subject string
	HTML    string
	Text    string
	// Attachment, when set, is sent with the mail as multipart/mixed.
	Attachment *Attachment
}

// Attachment is one file sent with a Message. Name is what the recipient sees: a
// fixed-form name of the caller's, never typed text, since it goes into a header
// (printable ASCII, no quote). Path is read while the mail is sent, so the file
// is never held in memory whole.
type Attachment struct {
	Name string
	Path string
}

// Mailer sends one message. A caller treats the error as information to log,
// not as a reason to fail the request or the operation that asked for the mail.
type Mailer interface {
	Send(ctx context.Context, msg Message) error
}
