// Package mailbox reads invoices from one folder of an IMAP mailbox. It only
// reads: nothing is moved, deleted or marked as seen.
package mailbox

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"iter"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
)

const (
	timeout = 60 * time.Second
	// maxMail is more than mail providers accept.
	maxMail = 60 << 20
)

// Mailbox is a signed-in connection. Close it when done.
type Mailbox struct {
	c    *client.Client
	stop func() bool
	txt  lookupTXT
}

// SignIn connects with encryption from the start; without a valid certificate
// the password is not sent.
func SignIn(ctx context.Context, server, user, password string) (*Mailbox, error) {
	return signIn(ctx, server, user, password, nil)
}

func signIn(ctx context.Context, server, user, password string, tlsConfig *tls.Config) (*Mailbox, error) {
	c, err := client.DialWithDialerTLS(&net.Dialer{Timeout: timeout}, server, tlsConfig)
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", server, err)
	}
	c.Timeout = timeout
	b := &Mailbox{c: c, stop: context.AfterFunc(ctx, func() { _ = c.Terminate() }), txt: lookup(ctx)}
	if err := c.Login(user, password); err != nil {
		b.Close()
		return nil, fmt.Errorf("sign in as %s: %w", user, err)
	}
	return b, nil
}

func (b *Mailbox) Close() {
	b.stop()
	_ = b.c.Logout()
}

// Find returns the full name of a folder. Some servers keep all folders inside
// the inbox: there, "Slatewipe" is "INBOX.Slatewipe".
func (b *Mailbox) Find(name string) (string, error) {
	folders := make(chan *imap.MailboxInfo, 10)
	done := make(chan error, 1)
	go func() { done <- b.c.List("", "*", folders) }()
	var similar []string
	exact := false
	for f := range folders {
		last := f.Name
		if f.Delimiter != "" {
			last = f.Name[strings.LastIndex(f.Name, f.Delimiter)+1:]
		}
		if f.Name == name {
			exact = true
		} else if strings.EqualFold(last, name) {
			similar = append(similar, f.Name)
		}
	}
	if err := <-done; err != nil {
		return "", fmt.Errorf("list folders: %w", err)
	}
	switch {
	case exact:
		return name, nil
	case len(similar) == 1:
		return similar[0], nil
	case len(similar) > 1:
		return "", fmt.Errorf("there are several folders with this name: %s", strings.Join(similar, ", "))
	}
	return "", fmt.Errorf("there is no folder %q", name)
}

// Open opens a folder read-only.
func (b *Mailbox) Open(folder string) (*Folder, error) {
	if _, err := b.c.Select(folder, true); err != nil { // true: EXAMINE
		return nil, fmt.Errorf("open folder %q: %w", folder, err)
	}
	return &Folder{b.c, b.txt}, nil
}

// Folder is valid until its mailbox is closed.
type Folder struct {
	c   *client.Client
	txt lookupTXT
}

func (f *Folder) search(since time.Time) ([]uint32, error) {
	criteria := imap.NewSearchCriteria()
	criteria.Since = since
	uids, err := f.c.UidSearch(criteria)
	if err != nil {
		return nil, fmt.Errorf("search mails: %w", err)
	}
	slices.Sort(uids)
	return uids, nil
}

// Mails returns the mails received since then that fit one of the filters,
// oldest first and one at a time. Mail.Rule is the first filter that fits.
// A mail that cannot be read is an error, but does not end the sequence;
// a lost connection does.
func (f *Folder) Mails(since time.Time, filters []Filter) iter.Seq2[Mail, error] {
	return func(yield func(Mail, error) bool) {
		uids, err := f.search(since)
		if err != nil {
			yield(Mail{}, err)
			return
		}
		heads, err := f.heads(uids)
		if err != nil {
			yield(Mail{}, err)
			return
		}
		for _, h := range heads {
			rule := slices.IndexFunc(filters, func(f Filter) bool { return f.Match(h.address, h.subject) })
			if rule < 0 {
				continue
			}
			m, err := f.load(h.uid, filters[rule])
			m.Rule = rule
			if !yield(m, err) || f.c.State() == imap.LogoutState {
				return
			}
		}
	}
}

func (f *Folder) load(uid uint32, filter Filter) (Mail, error) {
	raw, err := f.fetch(uid)
	if err != nil {
		return Mail{}, err
	}
	m, err := Parse(bytes.NewReader(raw))
	if err != nil {
		return m, err
	}
	if len(m.Invoices) > 0 {
		filter.keepInvoices(&m)
	} else if filter.Body {
		m.useText()
	}
	if filter.Origin && len(m.Invoices) > 0 {
		m.Origin = checkOrigin(raw, m.header, f.txt)
	}
	return m, nil
}

func (f *Folder) fetch(uid uint32) ([]byte, error) {
	size, err := f.one(uid, imap.FetchRFC822Size)
	if err != nil {
		return nil, err
	}
	if size.Size > maxMail {
		return nil, fmt.Errorf("mail %d is too large", uid)
	}
	section := &imap.BodySectionName{Peek: true} // Peek: stays unread
	msg, err := f.one(uid, section.FetchItem())
	if err != nil {
		return nil, err
	}
	body := msg.GetBody(section)
	if body == nil {
		return nil, fmt.Errorf("mail %d has no content", uid)
	}
	raw, err := io.ReadAll(body)
	if err != nil {
		return nil, fmt.Errorf("load mail %d: %w", uid, err)
	}
	return raw, nil
}

func (f *Folder) one(uid uint32, item imap.FetchItem) (*imap.Message, error) {
	set := new(imap.SeqSet)
	set.AddNum(uid)
	messages := make(chan *imap.Message, 10)
	done := make(chan error, 1)
	go func() { done <- f.c.UidFetch(set, []imap.FetchItem{item, imap.FetchUid}, messages) }()
	var found *imap.Message
	for m := range messages {
		if m.Uid == uid { // servers may send updates of other mails in between
			found = m
		}
	}
	if err := <-done; err != nil {
		return nil, fmt.Errorf("load mail %d: %w", uid, err)
	}
	if found == nil {
		return nil, errors.New("a mail was removed from the folder in the meantime")
	}
	return found, nil
}
