package mailbox

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/emersion/go-message"
	_ "github.com/emersion/go-message/charset" // subjects and names in old encodings
	"github.com/emersion/go-message/mail"

	"github.com/slatewipe/slatewipe-mail/internal/mailtext"
)

const (
	// Limits of the Slatewipe API.
	maxPDF   = 10 << 20
	maxImage = 5 << 20
	// minInline separates logos from photos: Apple Mail embeds both.
	minInline = 100 << 10
	maxText   = 2 << 20
	// maxDepth limits mails forwarded inside mails.
	maxDepth = 5
	// maxNesting and maxParts limit what a mail may be built of. Reading a
	// part costs time for every level around it: a small mail with thousands
	// of levels would keep every run busy for minutes. Real mails have a
	// handful of levels and parts.
	maxNesting = 20
	maxParts   = 500
)

// errTooComplex is returned for a mail that is built to be slow to read.
var errTooComplex = errors.New("the mail has too many parts or levels")

type Mail struct {
	From, Subject string
	Address       string // of the sender, in lower case
	Date          time.Time
	Invoices      []Attachment
	Skipped       []Skipped
	Rule          int    // index of the filter that selected it
	Origin        Origin // only checked if the filter asks for it

	header      mail.Header
	id          string // Message-ID
	plain, html string
	parts       int // read so far, of forwarded mails too
}

// Attachment is a file that Slatewipe can read.
type Attachment struct {
	Name string
	Type string // from the content, not from what the mail says
	Data []byte
	mail string // the invoice is the text of the mail with this ID
}

// FromText tells that the invoice is the text of the mail, not a file in it.
// Such an invoice is told from a copy only by the Message-ID of its mail.
func (a Attachment) FromText() bool { return a.mail != "" }

// Skipped is an attachment that looks like an invoice but cannot be used.
type Skipped struct{ Name, Reason string }

// Key identifies an invoice by its content, so that the same file counts once,
// even if it arrives twice or was forwarded.
func (a Attachment) Key() string {
	if a.mail != "" { // not the PDF: later versions may write it differently
		sum := sha256.Sum256([]byte("mail\n" + a.mail))
		return hex.EncodeToString(sum[:])
	}
	sum := sha256.Sum256(a.Data)
	return hex.EncodeToString(sum[:])
}

// UseText makes the text of the mail the invoice.
func (m *Mail) UseText() {
	body := mailtext.Choose(m.plain, m.html)
	if body == "" {
		return
	}
	id := m.id
	if id == "" {
		id = m.Date.UTC().String() + "\n" + m.Subject + "\n" + body
	}
	head := "From: " + m.From + "\nSubject: " + m.Subject + "\n"
	if !m.Date.IsZero() {
		head += "Date: " + m.Date.Format(time.DateOnly) + "\n"
	}
	m.Invoices = []Attachment{{Name: "text of the mail", Type: "application/pdf", Data: mailtext.PDF(head + "\n" + body), mail: id}}
}

// Parse reads a mail and picks the attachments that may be invoices.
func Parse(r io.Reader) (Mail, error) {
	e, err := message.Read(r)
	if e == nil {
		return Mail{}, fmt.Errorf("read mail: %w", err)
	}
	var m Mail
	h := mail.Header{Header: e.Header}
	m.Subject, _ = h.Subject()
	date, _ := h.Date()
	m.Date = date.Local() // the day as the user knows it, not as in the zone of the sender
	m.id, _ = h.MessageID()
	name, address := sender(h)
	m.From, m.Address = cmp.Or(name, address), strings.ToLower(address)
	m.header = h
	return m, m.collect(e, 0)
}

func (m *Mail) collect(e *message.Entity, depth int) error {
	err := e.Walk(func(path []int, part *message.Entity, err error) error {
		// An unknown charset only garbles some letters of the text.
		if err != nil && !message.IsUnknownCharset(err) && !message.IsUnknownEncoding(err) {
			return err
		}
		if m.parts++; len(path) > maxNesting || m.parts > maxParts {
			return errTooComplex
		}
		declared, _, _ := part.Header.ContentType()
		if strings.HasPrefix(declared, "multipart/") {
			return nil
		}
		if declared == "message/rfc822" && depth < maxDepth {
			inner, err := message.Read(part.Body)
			if inner == nil {
				return err
			}
			return m.collect(inner, depth+1)
		}
		return m.add(part)
	})
	if err != nil {
		return fmt.Errorf("read mail: %w", err)
	}
	return nil
}

func (m *Mail) addText(part *message.Entity, data []byte) {
	declared, _, _ := part.Header.ContentType()
	// maxText for all of the text: the parts are appended one by one.
	if disposition, _, _ := part.Header.ContentDisposition(); disposition == "attachment" || len(m.plain)+len(m.html)+len(data) > maxText {
		return
	}
	switch declared {
	case "text/html":
		m.html += string(data)
	case "text/plain", "":
		m.plain += string(data) + "\n"
	}
}

func (m *Mail) add(part *message.Entity) error {
	data, err := io.ReadAll(io.LimitReader(part.Body, maxPDF+1))
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return err
	}
	ah := mail.AttachmentHeader{Header: part.Header}
	name, _ := ah.Filename()
	kind := http.DetectContentType(data)
	limit := maxImage
	switch kind {
	case "application/pdf":
		limit = maxPDF
	case "image/jpeg", "image/png", "image/webp":
		disposition, _, _ := part.Header.ContentDisposition()
		if disposition != "attachment" && len(data) < minInline {
			return nil // a logo
		}
	default:
		if strings.HasSuffix(strings.ToLower(name), ".pdf") {
			m.Skipped = append(m.Skipped, Skipped{name, "not a readable PDF"})
		}
		m.addText(part, data)
		return nil
	}
	if name == "" {
		name = "attachment." + kind[strings.LastIndex(kind, "/")+1:]
	}
	if len(data) > limit {
		m.Skipped = append(m.Skipped, Skipped{name, fmt.Sprintf("larger than %d MB", limit>>20)})
		return nil
	}
	m.Invoices = append(m.Invoices, Attachment{Name: name, Type: kind, Data: data})
	return nil
}
