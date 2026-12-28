// Package mailbox reads invoices from one folder of an IMAP mailbox. It only
// reads: nothing is moved, deleted or marked as seen.
package mailbox

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"iter"
	"net"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
)

const (
	timeout = 60 * time.Second
	// maxMail is more than mail providers accept.
	maxMail = 60 << 20
)

type Folder struct {
	c    *client.Client
	stop func() bool
}

// Open signs in and opens the folder read-only. The connection is encrypted
// from the start; without a valid certificate the password is not sent.
func Open(ctx context.Context, server, user, password, folder string) (*Folder, error) {
	return open(ctx, server, user, password, folder, nil)
}

func open(ctx context.Context, server, user, password, folder string, tlsConfig *tls.Config) (*Folder, error) {
	c, err := client.DialWithDialerTLS(&net.Dialer{Timeout: timeout}, server, tlsConfig)
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", server, err)
	}
	c.Timeout = timeout
	f := &Folder{c: c, stop: context.AfterFunc(ctx, func() { _ = c.Terminate() })}
	if err := c.Login(user, password); err != nil {
		f.Close()
		return nil, fmt.Errorf("sign in as %s: %w", user, err)
	}
	if _, err := c.Select(folder, true); err != nil { // true: EXAMINE, read-only
		f.Close()
		return nil, fmt.Errorf("open folder %q: %w", folder, err)
	}
	return f, nil
}

func (f *Folder) Close() {
	f.stop()
	_ = f.c.Logout()
}

// Mails returns the mails received since then, oldest first and one at a time.
// A mail that cannot be read is an error, but does not end the sequence;
// a lost connection does.
func (f *Folder) Mails(since time.Time) iter.Seq2[Mail, error] {
	return func(yield func(Mail, error) bool) {
		criteria := imap.NewSearchCriteria()
		criteria.Since = since
		uids, err := f.c.UidSearch(criteria)
		if err != nil {
			yield(Mail{}, fmt.Errorf("search mails: %w", err))
			return
		}
		for _, uid := range uids {
			m, err := f.fetch(uid)
			if !yield(m, err) || f.c.State() == imap.LogoutState {
				return
			}
		}
	}
}

func (f *Folder) fetch(uid uint32) (Mail, error) {
	size, err := f.one(uid, imap.FetchRFC822Size)
	if err != nil {
		return Mail{}, err
	}
	if size.Size > maxMail {
		return Mail{}, fmt.Errorf("mail %d is too large", uid)
	}
	section := &imap.BodySectionName{Peek: true} // Peek: stays unread
	msg, err := f.one(uid, section.FetchItem())
	if err != nil {
		return Mail{}, err
	}
	body := msg.GetBody(section)
	if body == nil {
		return Mail{}, fmt.Errorf("mail %d has no content", uid)
	}
	return Parse(body)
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
