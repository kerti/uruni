package email

import (
	"strings"
	"testing"
)

// ADR-058 section 1: one layout, an HTML part and a plain-text part from the same
// content, every value escaped, and nothing typed in a header.

func sampleContent(value string) Content {
	return Content{
		Paragraphs: []Paragraph{
			P("Waktu: " + value),
			{Text("Periksa: "), Link("https://uruni.example.org/settings/offsite"), Text(".")},
		},
		Footer: "Kabar ini bisa dimatikan.",
	}
}

func TestComposeBuildsBothPartsFromTheSameContent(t *testing.T) {
	t.Parallel()
	msg, err := Compose("a@example.org", "Uruni: judul tetap", sampleContent("25 Desember 2026"))
	if err != nil {
		t.Fatalf("Compose() = %v", err)
	}
	if msg.To != "a@example.org" || msg.Subject != "Uruni: judul tetap" {
		t.Errorf("To, Subject = %q, %q", msg.To, msg.Subject)
	}
	for _, want := range []string{"Waktu: 25 Desember 2026", "Periksa: ", "https://uruni.example.org/settings/offsite", "Kabar ini bisa dimatikan."} {
		if !strings.Contains(msg.Text, want) {
			t.Errorf("text part lacks %q:\n%s", want, msg.Text)
		}
		if !strings.Contains(msg.HTML, want) {
			t.Errorf("HTML part lacks %q:\n%s", want, msg.HTML)
		}
	}
	if !strings.Contains(msg.HTML, `<a href="https://uruni.example.org/settings/offsite"`) {
		t.Errorf("the link is not an anchor:\n%s", msg.HTML)
	}
	if strings.Contains(msg.Text, "<") || strings.Contains(msg.Text, "&") {
		t.Errorf("text part holds markup:\n%s", msg.Text)
	}
	if !strings.HasPrefix(msg.Text, Brand+"\n") {
		t.Errorf("text part does not open with the name: %q", msg.Text)
	}
}

func TestComposeEscapesEveryValueInTheHTMLPart(t *testing.T) {
	t.Parallel()
	hostile := `<script>alert("x")</script> & <img src=x onerror=y>`
	msg, err := Compose("a@example.org", "Subjek", sampleContent(hostile))
	if err != nil {
		t.Fatalf("Compose() = %v", err)
	}
	for _, bad := range []string{"<script", "<img", `alert("x")`} {
		if strings.Contains(msg.HTML, bad) {
			t.Errorf("HTML part holds %q unescaped:\n%s", bad, msg.HTML)
		}
	}
	if !strings.Contains(msg.HTML, "&lt;script&gt;") || !strings.Contains(msg.HTML, "&amp;") {
		t.Errorf("HTML part does not show the value escaped:\n%s", msg.HTML)
	}
	// The plain part is plain: the same words, as typed.
	if !strings.Contains(msg.Text, hostile) {
		t.Errorf("text part changed the value:\n%s", msg.Text)
	}
}

func TestComposeRefusesALinkWithAScriptScheme(t *testing.T) {
	t.Parallel()
	msg, err := Compose("a@example.org", "Subjek", Content{Paragraphs: []Paragraph{{Link("javascript:alert(1)")}}})
	if err != nil {
		t.Fatalf("Compose() = %v", err)
	}
	if strings.Contains(msg.HTML, `href="javascript:`) {
		t.Errorf("a javascript: link reached an href:\n%s", msg.HTML)
	}
}

func TestComposeRefusesALineBreakInTheSubject(t *testing.T) {
	t.Parallel()
	for _, subject := range []string{"Uruni\r\nBcc: x@example.org", "Uruni\nBcc: x@example.org", "Uruni\rX"} {
		_, err := Compose("a@example.org", subject, sampleContent("x"))
		if CodeOf(err) != CodeInvalidMessage {
			t.Errorf("Compose(subject %q) = %v, want %s", subject, err, CodeInvalidMessage)
		}
	}
}

// The message a Compose builds is accepted by the SMTP builder as two alternatives,
// plain first and HTML last, with the subject as the only header the content shaped.
func TestComposedMessageIsMultipartAlternative(t *testing.T) {
	t.Parallel()
	msg, err := Compose("a@example.org", "Uruni: judul tetap", sampleContent("x"))
	if err != nil {
		t.Fatal(err)
	}
	rcpt, err := validate(msg)
	if err != nil {
		t.Fatalf("validate() = %v", err)
	}
	body, err := buildMultipartMessage("Uruni <noreply@example.org>", rcpt, msg)
	if err != nil {
		t.Fatalf("buildMultipartMessage() = %v", err)
	}
	s := string(body)
	head, _, _ := strings.Cut(s, "\r\n\r\n")
	if !strings.Contains(head, "multipart/alternative") || !strings.Contains(head, "Subject: Uruni: judul tetap") {
		t.Errorf("headers = %q", head)
	}
	plain, html := strings.Index(s, "text/plain"), strings.Index(s, "text/html")
	if plain < 0 || html < 0 || plain > html {
		t.Errorf("parts out of order or missing: plain at %d, html at %d", plain, html)
	}
}
