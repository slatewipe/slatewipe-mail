package mailbox

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

var (
	pdf   = []byte("%PDF-1.7\ninvoice")
	png   = append([]byte("\x89PNG\r\n\x1a\n"), 1, 2, 3)
	photo = append([]byte("\xff\xd8\xff\xe0"), bytes.Repeat([]byte{1}, minInline)...)
)

// part builds one part of a mail.
func part(contentType, disposition string, data []byte) string {
	return fmt.Sprintf("Content-Type: %s\r\nContent-Disposition: %s\r\nContent-Transfer-Encoding: base64\r\n\r\n%s\r\n",
		contentType, disposition, base64.StdEncoding.EncodeToString(data))
}

func build(subject string, parts ...string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "From: Stadtwerke <billing@example.com>\r\nSubject: %s\r\nDate: Sun, 20 Dec 2026 10:00:00 +0100\r\nMIME-Version: 1.0\r\n", subject)
	b.WriteString("Content-Type: multipart/mixed; boundary=outer\r\n\r\n--outer\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nHello\r\n")
	for _, p := range parts {
		b.WriteString("--outer\r\n" + p)
	}
	b.WriteString("--outer--\r\n")
	return b.String()
}

func TestParse(t *testing.T) {
	forwarded := "Content-Type: message/rfc822\r\nContent-Disposition: attachment\r\n\r\n" +
		strings.ReplaceAll(build("inner", part("application/pdf", `attachment; filename="inner.pdf"`, pdf)), "outer", "inner") + "\r\n"
	tests := map[string]struct {
		parts    []string
		invoices []string // name, type
		skipped  []string
	}{
		"PDF":                    {[]string{part("application/pdf", `attachment; filename="a.pdf"`, pdf)}, []string{"a.pdf application/pdf"}, nil},
		"PDF shown in the mail":  {[]string{part("application/pdf", `inline; filename="a.pdf"`, pdf)}, []string{"a.pdf application/pdf"}, nil},
		"PDF with a wrong type":  {[]string{part("application/octet-stream", `attachment; filename="a.pdf"`, pdf)}, []string{"a.pdf application/pdf"}, nil},
		"name only in the type":  {[]string{part(`application/pdf; name="b.pdf"`, "attachment", pdf)}, []string{"b.pdf application/pdf"}, nil},
		"no name":                {[]string{part("application/pdf", "attachment", pdf)}, []string{"attachment.pdf application/pdf"}, nil},
		"encoded name":           {[]string{part("application/pdf", `attachment; filename="=?utf-8?q?M=C3=A4rz.pdf?="`, pdf)}, []string{"März.pdf application/pdf"}, nil},
		"attached image":         {[]string{part("image/png", `attachment; filename="r.png"`, png)}, []string{"r.png image/png"}, nil},
		"logo":                   {[]string{part("image/png", `inline; filename="logo.png"`, png)}, nil, nil},
		"photo from Apple Mail":  {[]string{part("image/jpeg", `inline; filename="IMG_1.jpeg"`, photo)}, []string{"IMG_1.jpeg image/jpeg"}, nil},
		"program named like PDF": {[]string{part("application/pdf", `attachment; filename="a.pdf"`, []byte("MZ\x90\x00"))}, nil, []string{"a.pdf: not a readable PDF"}},
		"other files":            {[]string{part("text/calendar", `attachment; filename="a.ics"`, []byte("BEGIN:VCALENDAR"))}, nil, nil},
		"PDF too large":          {[]string{part("application/pdf", `attachment; filename="a.pdf"`, append(slices.Clone(pdf), make([]byte, maxPDF)...))}, nil, []string{"a.pdf: larger than 10 MB"}},
		"invoice and terms": {
			[]string{part("application/pdf", `attachment; filename="invoice.pdf"`, pdf), part("application/pdf", `attachment; filename="terms.pdf"`, append(slices.Clone(pdf), 'x'))},
			[]string{"invoice.pdf application/pdf", "terms.pdf application/pdf"}, nil,
		},
		"forwarded as attachment": {[]string{forwarded}, []string{"inner.pdf application/pdf"}, nil},
		"no attachment":           {nil, nil, nil},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			m, err := Parse(strings.NewReader(build("=?iso-8859-1?q?Rechnung_f=FCr_M=E4rz?=", tt.parts...)))
			if err != nil {
				t.Fatal(err)
			}
			if m.Subject != "Rechnung für März" || m.From != "Stadtwerke" || m.Date.Day() != 20 {
				t.Errorf("header = %q, %q, %v", m.Subject, m.From, m.Date)
			}
			var invoices, skipped []string
			for _, a := range m.Invoices {
				invoices = append(invoices, a.Name+" "+a.Type)
			}
			for _, s := range m.Skipped {
				skipped = append(skipped, s.Name+": "+s.Reason)
			}
			if !slices.Equal(invoices, tt.invoices) || !slices.Equal(skipped, tt.skipped) {
				t.Errorf("invoices %q, skipped %q; want %q, %q", invoices, skipped, tt.invoices, tt.skipped)
			}
		})
	}
}

func TestParseBarePDF(t *testing.T) { // scanners send mails that are nothing but the file
	m, err := Parse(strings.NewReader("From: scanner@example.com\r\nMIME-Version: 1.0\r\n" + part("application/pdf", `attachment; filename="scan.pdf"`, pdf)))
	if err != nil || len(m.Invoices) != 1 || !bytes.Equal(m.Invoices[0].Data, pdf) {
		t.Errorf("got %+v, %v", m, err)
	}
	if m.From != "scanner@example.com" {
		t.Errorf("from = %q", m.From)
	}
}

func TestParseForwardedTooDeep(t *testing.T) {
	inner := build("0", part("application/pdf", "attachment", pdf))
	for i := range maxDepth + 2 {
		inner = strings.ReplaceAll(build("x", "Content-Type: message/rfc822\r\n\r\n"+inner+"\r\n"), "outer", fmt.Sprintf("b%d", i))
	}
	m, err := Parse(strings.NewReader(inner))
	if err != nil || len(m.Invoices) != 0 {
		t.Errorf("got %d invoices, %v", len(m.Invoices), err)
	}
}

func TestKey(t *testing.T) {
	a, b := Attachment{Name: "a.pdf", Data: pdf}, Attachment{Name: "copy.pdf", Data: slices.Clone(pdf)}
	if a.Key() != b.Key() || a.Key() == (Attachment{Name: "a.pdf", Data: png}).Key() {
		t.Error("the key must depend on the content only")
	}
}

func FuzzParse(f *testing.F) {
	f.Add(build("x", part("application/pdf", `attachment; filename="a.pdf"`, pdf)))
	f.Fuzz(func(_ *testing.T, s string) { _, _ = Parse(strings.NewReader(s)) }) // must not panic
}

func TestDateInLocalZone(t *testing.T) {
	old := time.Local
	defer func() { time.Local = old }()
	time.Local = time.FixedZone("CET", 3600)
	raw := strings.Replace(build("x"), "Sun, 20 Dec 2026 10:00:00 +0100", "Thu, 26 Nov 2026 22:10:00 -0800", 1)
	m, err := Parse(strings.NewReader(raw))
	if err != nil || m.Date.Format(time.DateOnly) != "2026-11-27" {
		t.Errorf("got %s, %v", m.Date, err)
	}
	m, err = Parse(strings.NewReader(strings.Replace(raw, "Date: ", "X-Date: ", 1)))
	if err != nil || !m.Date.IsZero() {
		t.Errorf("without a date: %s, %v", m.Date, err)
	}
}

// A mail built to be slow: reading a part costs time for every level around
// it (ML104).
func TestParseTooComplex(t *testing.T) {
	nested := "Content-Type: text/plain\r\n\r\nHello\r\n"
	for i := range maxNesting + 5 {
		nested = fmt.Sprintf("Content-Type: multipart/mixed; boundary=b%d\r\n\r\n--b%d\r\n%s\r\n--b%d--\r\n", i, i, nested, i)
	}
	var many []string
	for range maxParts + 5 {
		many = append(many, "Content-Type: text/plain\r\n\r\nHello\r\n")
	}
	for name, raw := range map[string]string{
		"levels": "From: a@example.com\r\nMIME-Version: 1.0\r\n" + nested,
		"parts":  build("x", many...),
	} {
		if _, err := Parse(strings.NewReader(raw)); !errors.Is(err, errTooComplex) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	// What mail programs really send stays readable.
	usual := "Content-Type: text/plain\r\n\r\nHello\r\n"
	for i := range 6 {
		usual = fmt.Sprintf("Content-Type: multipart/mixed; boundary=b%d\r\n\r\n--b%d\r\n%s\r\n--b%d--\r\n", i, i, usual, i)
	}
	if _, err := Parse(strings.NewReader("From: a@example.com\r\nMIME-Version: 1.0\r\n" + usual)); err != nil {
		t.Errorf("six levels: %v", err)
	}
}
