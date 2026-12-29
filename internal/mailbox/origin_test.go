package mailbox

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-message"
	"github.com/emersion/go-message/mail"
	"github.com/emersion/go-msgauth/dkim"
)

type signer struct {
	key ed25519.PrivateKey
	txt lookupTXT
}

func newSigner(t *testing.T) signer {
	t.Helper()
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	record := "v=DKIM1; k=ed25519; p=" + base64.StdEncoding.EncodeToString(public)
	return signer{private, func(domain string) ([]string, error) {
		if strings.HasPrefix(domain, "gone.") {
			return nil, &net.DNSError{Err: "no such host", IsNotFound: true}
		}
		if strings.HasPrefix(domain, "slow.") {
			return nil, &net.DNSError{Err: "timeout", IsTimeout: true}
		}
		return []string{record}, nil
	}}
}

func (s signer) sign(t *testing.T, raw, domain, selector string, fields ...string) string {
	t.Helper()
	if fields == nil {
		fields = []string{"From", "Subject", "Date"}
	}
	var out bytes.Buffer
	err := dkim.Sign(&out, strings.NewReader(raw), &dkim.SignOptions{Domain: domain, Selector: selector, Signer: s.key, HeaderKeys: fields})
	if err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestOrigin(t *testing.T) {
	s, stranger := newSigner(t), newSigner(t)
	raw := build("Invoice", part("application/pdf", `attachment; filename="a.pdf"`, pdf)) // from billing@example.com
	signed := s.sign(t, raw, "example.com", "s")
	tests := map[string]struct {
		mail   string
		reason string // empty: proven
	}{
		"signed":                  {signed, ""},
		"signed by a subdomain":   {s.sign(t, raw, "mail.example.com", "s"), ""},
		"also by the mailer":      {s.sign(t, signed, "mailer.example", "s"), ""},
		"not signed":              {raw, "not signed by the domain"},
		"only by the mailer":      {s.sign(t, raw, "mailer.example", "s"), "only signed by mailer.example, not"},
		"similar domain":          {s.sign(t, raw, "notexample.com", "s"), "only signed by notexample.com, not"},
		"signed by a stranger":    {stranger.sign(t, raw, "example.com", "s"), "not valid"},
		"changed attachment":      {strings.Replace(signed, base64.StdEncoding.EncodeToString(pdf), base64.StdEncoding.EncodeToString([]byte("%PDF-1.7\nfaked!!")), 1), "not valid"},
		"changed subject":         {strings.Replace(signed, "Subject: Invoice", "Subject: Other", 1), "not valid"},
		"changed date":            {strings.Replace(signed, "20 Dec", "21 Dec", 1), "not valid"},
		"second sender in front":  {"From: Shop <shop@evil.example>\r\n" + signed, "“From”"},
		"second subject in front": {"Subject: Invoice for you\r\n" + signed, "“Subject”"},
		"subject not signed":      {s.sign(t, raw, "example.com", "s", "From", "Date"), "does not cover"},
		"key removed":             {s.sign(t, raw, "example.com", "gone"), "not valid"},
		"DNS does not answer":     {s.sign(t, raw, "example.com", "slow"), "just now"},
		"note of a mail server":   {"Authentication-Results: mx.example; dkim=pass header.d=example.com; dmarc=pass\r\n" + raw, "not signed by the domain"},
		"two senders":             {s.sign(t, strings.Replace(raw, "<billing@example.com>", "<billing@example.com>, x@evil.example", 1), "example.com", "s"), "exactly one sender"},
		"second one is good":      {s.sign(t, stranger.sign(t, raw, "example.com", "s"), "example.com", "s"), ""},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			e, err := message.Read(strings.NewReader(tt.mail))
			if err != nil {
				t.Fatal(err)
			}
			got := checkOrigin([]byte(tt.mail), mail.Header{Header: e.Header}, s.txt)
			if got.Proven != (tt.reason == "") || !strings.Contains(got.Reason, tt.reason) {
				t.Errorf("got %+v, want %q", got, tt.reason)
			}
		})
	}
}

func TestTextAndOriginOnServer(t *testing.T) {
	s := newSigner(t)
	addr, tlsConfig, _ := serve(t, map[string]time.Time{s.sign(t, build("Payment to Spotify"), "example.com", "s"): time.Now()})
	b, err := signIn(t.Context(), addr, "username", "password", tlsConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	b.txt = s.txt
	f, err := b.Open("Rechnungen für uns")
	if err != nil {
		t.Fatal(err)
	}
	for m, err := range f.Mails(time.Now().AddDate(0, 0, -1), []Filter{{Body: true, Origin: true}}) {
		if err != nil || len(m.Invoices) != 1 || !m.Origin.Proven {
			t.Errorf("got %d invoices, %+v, %v", len(m.Invoices), m.Origin, err)
		}
	}
}

func TestSameOwner(t *testing.T) {
	for _, tt := range []struct {
		a, b string
		want bool
	}{
		{"Power.example", "power.example", true},
		{"mail.power.example", "power.example", true},
		{"a.power.example", "b.power.example", true},
		{"power.co.uk", "water.co.uk", false},
		{"anna.github.io", "ben.github.io", false},
		{"example", "power.example", false},
		{"", "", false},
	} {
		if got := sameOwner(tt.a, tt.b); got != tt.want {
			t.Errorf("%q, %q: got %v", tt.a, tt.b, got)
		}
	}
}

func TestAttachmentAndOriginOnServer(t *testing.T) {
	s := newSigner(t)
	raw := build("Invoice",
		part("application/pdf", `attachment; filename="RECHNUNG_12/2026.pdf"`, pdf),
		part("application/pdf", `attachment; filename="AGB.pdf"`, append(bytes.Clone(pdf), 'x')))
	addr, tlsConfig, _ := serve(t, map[string]time.Time{s.sign(t, raw, "example.com", "s"): time.Now()})
	b, err := signIn(t.Context(), addr, "username", "password", tlsConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	b.txt = s.txt
	f, err := b.Open("Rechnungen für uns")
	if err != nil {
		t.Fatal(err)
	}
	for name, tt := range map[string]struct {
		filter          Filter
		files, skipped  int
		proven, checked bool
	}{
		"fits":        {Filter{Attachment: []string{"rechnung*.pdf"}, Origin: true}, 1, 1, true, true},
		"none fits":   {Filter{Attachment: []string{"invoice*"}, Origin: true, Body: true}, 0, 2, false, false},
		"no patterns": {Filter{}, 2, 0, false, false},
	} {
		n := 0
		for m, err := range f.Mails(time.Now().AddDate(0, 0, -1), []Filter{tt.filter}) {
			if err != nil {
				t.Fatal(err)
			}
			n++
			if len(m.Invoices) != tt.files || len(m.Skipped) != tt.skipped || m.Origin.Proven != tt.proven || (m.Origin != Origin{}) != tt.checked || m.Address != "billing@example.com" {
				t.Errorf("%s: %d invoices, %v, %+v, %s", name, len(m.Invoices), m.Skipped, m.Origin, m.Address)
			}
		}
		if n != 1 {
			t.Errorf("%s: %d mails", name, n)
		}
	}
}

// Whoever has a signed mail can send it again under a new Message-ID, unless
// the sender signed that too (ML107).
func TestOriginCoversTheID(t *testing.T) {
	s := newSigner(t)
	raw := strings.Replace(build("Invoice", part("application/pdf", `attachment; filename="a.pdf"`, pdf)),
		"MIME-Version", "Message-ID: <1@example.com>\r\nMIME-Version", 1)
	for name, tt := range map[string]struct {
		mail string
		id   bool
	}{
		"ID signed":           {s.sign(t, raw, "example.com", "s", "From", "Subject", "Date", "Message-ID"), true},
		"ID not signed":       {s.sign(t, raw, "example.com", "s"), false},
		"second one signs it": {s.sign(t, s.sign(t, raw, "example.com", "s"), "example.com", "s", "From", "Subject", "Date", "Message-ID"), true},
	} {
		e, err := message.Read(strings.NewReader(tt.mail))
		if err != nil {
			t.Fatal(err)
		}
		if got := checkOrigin([]byte(tt.mail), mail.Header{Header: e.Header}, s.txt); !got.Proven || got.ID != tt.id {
			t.Errorf("%s: got %+v", name, got)
		}
	}
}
