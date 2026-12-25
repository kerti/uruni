package email

import (
	"bytes"
	"fmt"
	htmltemplate "html/template"
	"strings"
)

// The one layout every mail goes through (ADR-058 section 1): an HTML part and a
// plain-text part built from the same Content, so the two always say the same thing.
// The HTML half is html/template, so every value is escaped for the place it lands
// in (text, or an href) and nothing a caller passes can add markup. A subject is
// not part of Content: it is fixed copy the caller names, and nothing here puts a
// value into a header.

// Part is one run of a paragraph: text, or a link. A link shows its own address, as
// plain text does, so a reader whose client strips the markup loses nothing. Exactly
// one field is set; use Text and Link.
type Part struct {
	text string
	url  string
}

// Text is a run of plain words.
func Text(s string) Part { return Part{text: s} }

// Link is a link to url. The caller builds url from the configured public address
// and never from a request (ADR-058 section 6); html/template refuses a scheme
// other than http, https and mailto in an href.
func Link(url string) Part { return Part{url: url} }

// Paragraph is a line of the body: its parts, in order.
type Paragraph []Part

// P is a paragraph of one run of plain words.
func P(s string) Paragraph { return Paragraph{Text(s)} }

// Content is a mail's body.
type Content struct {
	Paragraphs []Paragraph
	// Footer is the small print under the body, one sentence. May be empty.
	Footer string
}

// Brand is the name at the head of every mail. Not copy a caller changes.
const Brand = "Uruni"

// Compose renders c into a Message for to, with the subject as given. The subject is
// the caller's fixed copy; Compose refuses one with a line break, which is the check
// that holds if something typed ever reaches it.
func Compose(to, subject string, c Content) (Message, error) {
	if hasLineBreak(subject) {
		return Message{}, &SendError{CodeInvalidMessage}
	}
	html, err := renderHTML(c)
	if err != nil {
		return Message{}, err
	}
	return Message{To: to, Subject: subject, HTML: html, Text: renderText(c)}, nil
}

func renderText(c Content) string {
	var b strings.Builder
	b.WriteString(Brand)
	b.WriteString("\n\n")
	for _, p := range c.Paragraphs {
		for _, part := range p {
			b.WriteString(part.text)
			b.WriteString(part.url)
		}
		b.WriteString("\n\n")
	}
	if c.Footer != "" {
		b.WriteString("--\n")
		b.WriteString(c.Footer)
		b.WriteString("\n")
	}
	return b.String()
}

// The colours are the design system's: Forest for the name, a quiet ink for the
// body, a muted tone for the footer. Inline, because mail clients drop a style block.
var layoutTemplate = htmltemplate.Must(htmltemplate.New("mail").Parse(`<!DOCTYPE html>
<html lang="id">
<head><meta charset="utf-8"><title>{{.Brand}}</title></head>
<body style="margin:0;padding:24px;background:#f6f7f4;font-family:-apple-system,Segoe UI,Roboto,Helvetica,Arial,sans-serif;color:#1f2a27;">
<div style="max-width:560px;margin:0 auto;background:#ffffff;border-radius:12px;padding:24px;">
<p style="margin:0 0 16px 0;font-size:18px;font-weight:600;color:#1F5D50;">{{.Brand}}</p>
{{range .Paragraphs}}<p style="margin:0 0 12px 0;font-size:15px;line-height:1.5;">{{range .}}{{if .URL}}<a href="{{.URL}}" style="color:#1F5D50;">{{.URL}}</a>{{else}}{{.Text}}{{end}}{{end}}</p>
{{end}}{{if .Footer}}<p style="margin:16px 0 0 0;padding-top:12px;border-top:1px solid #e3e7e2;font-size:13px;line-height:1.5;color:#6b756f;">{{.Footer}}</p>
{{end}}</div>
</body>
</html>
`))

// layoutPart and layoutData give the template exported names to read.
type layoutPart struct{ Text, URL string }

type layoutData struct {
	Brand      string
	Paragraphs [][]layoutPart
	Footer     string
}

func renderHTML(c Content) (string, error) {
	data := layoutData{Brand: Brand, Footer: c.Footer}
	for _, p := range c.Paragraphs {
		row := make([]layoutPart, 0, len(p))
		for _, part := range p {
			row = append(row, layoutPart{Text: part.text, URL: part.url})
		}
		data.Paragraphs = append(data.Paragraphs, row)
	}
	var buf bytes.Buffer
	if err := layoutTemplate.Execute(&buf, data); err != nil {
		return "", fmt.Errorf("email: rendering the layout: %w", err)
	}
	return buf.String(), nil
}
