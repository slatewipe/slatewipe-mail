package mailbox

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/backend/memory"
	"github.com/emersion/go-imap/server"
)

// serve starts an IMAP server with the folder "Rechnungen für uns".
func serve(t *testing.T, mails map[string]time.Time, folders ...string) (string, *tls.Config, *memory.Mailbox) {
	t.Helper()
	be := memory.New()
	user, err := be.Login(nil, "username", "password")
	if err != nil {
		t.Fatal(err)
	}
	if err = user.CreateMailbox("Rechnungen für uns"); err != nil {
		t.Fatal(err)
	}
	for _, name := range folders {
		if err = user.CreateMailbox(name); err != nil {
			t.Fatal(err)
		}
	}
	box, err := user.GetMailbox("Rechnungen für uns")
	if err != nil {
		t.Fatal(err)
	}
	for raw, date := range mails {
		if err = box.CreateMessage(nil, date, strings.NewReader(raw)); err != nil {
			t.Fatal(err)
		}
	}
	web := httptest.NewTLSServer(nil) // only for its certificate
	t.Cleanup(web.Close)
	l, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: web.TLS.Certificates, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	s := server.New(be)
	go func() { _ = s.Serve(l) }()
	t.Cleanup(func() { _ = s.Close() })
	roots := x509.NewCertPool()
	roots.AddCert(web.Certificate())
	stored, ok := box.(*memory.Mailbox)
	if !ok {
		t.Fatalf("mailbox is a %T", box)
	}
	return l.Addr().String(), &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}, stored
}

func TestFolder(t *testing.T) {
	now := time.Now()
	addr, tlsConfig, box := serve(t, map[string]time.Time{
		build("new", part("application/pdf", `attachment; filename="a.pdf"`, pdf)): now.AddDate(0, 0, -1),
		build("old", part("application/pdf", `attachment; filename="b.pdf"`, pdf)): now.AddDate(0, 0, -200),
	})
	b, err := signIn(t.Context(), addr, "username", "password", tlsConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	f, err := b.Open("Rechnungen für uns")
	if err != nil {
		t.Fatal(err)
	}
	var subjects []string
	for m, err := range f.Mails(now.AddDate(0, 0, -90), []Filter{{}}) {
		if err != nil {
			t.Fatal(err)
		}
		subjects = append(subjects, m.Subject)
		if len(m.Invoices) != 1 {
			t.Errorf("%s: %d invoices", m.Subject, len(m.Invoices))
		}
	}
	if len(subjects) != 1 || subjects[0] != "new" {
		t.Errorf("subjects = %q, want only the new mail", subjects)
	}
	for _, m := range box.Messages {
		for _, flag := range m.Flags {
			if flag == imap.SeenFlag {
				t.Error("the mail was marked as seen")
			}
		}
	}
}

func TestOpenFails(t *testing.T) {
	addr, tlsConfig, _ := serve(t, nil)
	tests := map[string]struct {
		password, folder string
		tls              *tls.Config
		want             string
	}{
		"wrong password":        {"secret123", "INBOX", tlsConfig, "sign in as username"},
		"unknown folder":        {"password", "Nope", tlsConfig, `open folder "Nope"`},
		"untrusted certificate": {"secret123", "INBOX", nil, "certificate"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			b, err := signIn(t.Context(), addr, "username", tt.password, tt.tls)
			if err == nil {
				defer b.Close()
				_, err = b.Open(tt.folder)
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("got %v, want %q", err, tt.want)
			}
			if strings.Contains(err.Error(), "secret123") {
				t.Errorf("the error shows the password: %v", err)
			}
		})
	}
}

func TestCanceled(t *testing.T) {
	addr, tlsConfig, _ := serve(t, map[string]time.Time{build("a"): time.Now()})
	ctx, cancel := context.WithCancel(t.Context())
	b, err := signIn(ctx, addr, "username", "password", tlsConfig)
	if err != nil {
		t.Fatal(err)
	}
	f, err := b.Open("Rechnungen für uns")
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	time.Sleep(50 * time.Millisecond)
	for _, err := range f.Mails(time.Now().AddDate(0, 0, -1), []Filter{{}}) {
		if err == nil {
			t.Error("reading went on after the interruption")
		}
	}
}

func TestFind(t *testing.T) {
	addr, tlsConfig, _ := serve(t, nil, "INBOX.Slatewipe", "Work/Bills", "Home/Bills", "Slate")
	b, err := signIn(t.Context(), addr, "username", "password", tlsConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	for name, want := range map[string]string{
		"INBOX.Slatewipe": "INBOX.Slatewipe", "Rechnungen für uns": "Rechnungen für uns", "slate": "Slate",
		"bills": "", "Nope": "",
	} {
		if got, err := b.Find(name); got != want || (err != nil) != (want == "") {
			t.Errorf("Find(%q) = %q, %v, want %q", name, got, err, want)
		}
	}
}
