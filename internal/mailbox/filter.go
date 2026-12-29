package mailbox

import (
	"bufio"
	"cmp"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-message"
	"github.com/emersion/go-message/mail"
	"github.com/emersion/go-message/textproto"
)

// Filter picks mails. An empty list allows everything; if both are set, both
// have to fit.
type Filter struct {
	From    []string // addresses, or domains including their subdomains
	Subject []string // the subject contains one of these, in any case
	Body    bool     // without an attachment, the text of the mail is the invoice
	// Attachment has patterns like "invoice*.pdf", in any case. Other files are
	// not invoices.
	Attachment []string
	Origin     bool // check where the mail comes from
}

// CheckPattern finds mistakes in a pattern of Filter.Attachment.
func CheckPattern(pattern string) error {
	_, err := path.Match(pattern, "")
	return err
}

func (f Filter) matchFile(name string) bool {
	// path.Match treats "/" as a border between folders, names have none.
	plain := func(s string) string { return strings.ToLower(strings.ReplaceAll(s, "/", "_")) }
	return len(f.Attachment) == 0 || slices.ContainsFunc(f.Attachment, func(pattern string) bool {
		ok, err := path.Match(plain(pattern), plain(name))
		return ok && err == nil
	})
}

// keepInvoices sorts out the files that do not fit the patterns.
func (f Filter) keepInvoices(m *Mail) {
	var keep []Attachment
	for _, a := range m.Invoices {
		if f.matchFile(a.Name) {
			keep = append(keep, a)
		} else {
			m.Skipped = append(m.Skipped, Skipped{a.Name, "does not fit “attachment” in the rule"})
		}
	}
	m.Invoices = keep
}

func (f Filter) Match(address, subject string) bool {
	address, subject = strings.ToLower(address), strings.ToLower(subject)
	from := len(f.From) == 0 || slices.ContainsFunc(f.From, func(want string) bool { return isFrom(address, strings.ToLower(want)) })
	return from && (len(f.Subject) == 0 || slices.ContainsFunc(f.Subject, func(want string) bool {
		return strings.Contains(subject, strings.ToLower(want))
	}))
}

// isFrom looks only at the address: anyone can write any name in front of it.
func isFrom(address, want string) bool {
	if want = strings.TrimPrefix(want, "@"); strings.Contains(want, "@") {
		return address == want
	}
	_, domain, _ := strings.CutLast(address, "@")
	return want != "" && (domain == want || strings.HasSuffix(domain, "."+want))
}

// Sender is someone who sent mails with attachments.
type Sender struct {
	Address string
	Mails   int
}

// Senders returns who sent PDFs or images to a folder, most mails first.
func (b *Mailbox) Senders(folder string, since time.Time) ([]Sender, error) {
	f, err := b.Open(folder)
	if err != nil {
		return nil, err
	}
	uids, err := f.search(since)
	if err != nil {
		return nil, err
	}
	heads, err := f.heads(uids)
	if err != nil {
		return nil, err
	}
	mails := map[string]int{}
	for _, h := range heads {
		if h.address != "" && h.hasFile {
			mails[strings.ToLower(h.address)]++
		}
	}
	var senders []Sender
	for address, n := range mails {
		senders = append(senders, Sender{address, n})
	}
	slices.SortFunc(senders, func(a, b Sender) int {
		return cmp.Or(cmp.Compare(b.Mails, a.Mails), cmp.Compare(a.Address, b.Address))
	})
	return senders, nil
}

// head is what we know about a mail without loading it.
type head struct {
	uid              uint32
	address, subject string
	hasFile          bool
}

// heads loads only sender, subject and structure, so a large inbox is quick
// and mails that do not fit the filter are never read.
func (f *Folder) heads(uids []uint32) ([]head, error) {
	section := &imap.BodySectionName{
		Specifier: imap.HeaderSpecifier, Fields: []string{"From", "Subject"},
		Peek: true,
	}
	items := []imap.FetchItem{imap.FetchUid, imap.FetchBodyStructure, section.FetchItem()}
	var heads []head
	for chunk := range slices.Chunk(uids, 500) {
		set := new(imap.SeqSet)
		set.AddNum(chunk...)
		messages := make(chan *imap.Message, 10)
		done := make(chan error, 1)
		go func() { done <- f.c.UidFetch(set, items, messages) }()
		for m := range messages {
			body := m.GetBody(section)
			if body == nil || !slices.Contains(chunk, m.Uid) {
				continue // an update of another mail
			}
			// A broken header leaves the fields empty, then only a filter without them fits.
			raw, _ := textproto.ReadHeader(bufio.NewReader(body))
			h := mail.Header{Header: message.Header{Header: raw}}
			e := head{uid: m.Uid, hasFile: hasFile(m.BodyStructure)}
			_, e.address = sender(h)
			e.subject, _ = h.Subject()
			heads = append(heads, e)
		}
		if err := <-done; err != nil {
			return nil, fmt.Errorf("load senders and subjects: %w", err)
		}
	}
	if len(uids) > 0 && len(heads) == 0 {
		return nil, errors.New("the mail server sent no senders and subjects")
	}
	return heads, nil
}

func hasFile(s *imap.BodyStructure) bool {
	found := false
	if s != nil {
		s.Walk(func(_ []int, part *imap.BodyStructure) bool {
			name, _ := part.Filename()
			kind := strings.ToLower(part.MIMEType + "/" + part.MIMESubType)
			found = found || kind == "application/pdf" || kind == "message/rfc822" ||
				strings.HasSuffix(strings.ToLower(name), ".pdf") ||
				strings.HasPrefix(kind, "image/") && part.Size >= minInline
			return true
		})
	}
	return found
}

func sender(h mail.Header) (name, address string) {
	from, _ := h.AddressList("From")
	if len(from) == 0 {
		return "", ""
	}
	return from[0].Name, from[0].Address
}
