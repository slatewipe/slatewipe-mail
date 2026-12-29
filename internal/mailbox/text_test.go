package mailbox

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

const receipt = "From: PayPal <service@paypal.example>\r\nSubject: Beleg\r\nMessage-ID: <1@paypal.example>\r\nDate: Sat, 26 Dec 2026 10:00:00 +0100\r\n" +
	"MIME-Version: 1.0\r\nContent-Type: text/html; charset=iso-8859-1\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n" +
	"<p>Sie haben 12,99 EUR f=FCr Spotify gezahlt</p>\r\n"

func TestTextInvoice(t *testing.T) {
	attached := build("Invoice", part("application/pdf", `attachment; filename="a.pdf"`, pdf))
	addr, tlsConfig, _ := serve(t, map[string]time.Time{receipt: time.Now(), attached: time.Now()})
	b, err := signIn(t.Context(), addr, "username", "password", tlsConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	f, err := b.Open("Rechnungen für uns")
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []bool{false, true} {
		for m, err := range f.Mails(time.Now().AddDate(0, 0, -1), []Filter{{Body: body}}) {
			switch {
			case err != nil:
				t.Fatal(err)
			case m.Subject == "Invoice":
				if len(m.Invoices) != 1 || !bytes.Equal(m.Invoices[0].Data, pdf) {
					t.Error("an attachment goes before the text")
				}
			case !body && len(m.Invoices) != 0:
				t.Error("the text must only be used if the rule says so")
			case body && (len(m.Invoices) != 1 || !bytes.Contains(m.Invoices[0].Data, []byte(`(Sie haben 12,99 EUR f\374r Spotify gezahlt)`)) ||
				!bytes.Contains(m.Invoices[0].Data, []byte("Date: 2026-12-26"))):
				t.Errorf("got %d invoices", len(m.Invoices))
			}
		}
	}
}

func TestTextKey(t *testing.T) {
	key := func(raw string) string {
		m, err := Parse(strings.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		m.UseText()
		if len(m.Invoices) != 1 {
			t.Fatalf("%d invoices", len(m.Invoices))
		}
		return m.Invoices[0].Key()
	}
	noID := strings.Replace(receipt, "Message-ID", "X-Other", 1)
	if key(receipt) != key(strings.Replace(receipt, "gezahlt", "bezahlt", 1)) {
		t.Error("the same mail must keep its key")
	}
	if key(receipt) == key(strings.Replace(receipt, "<1@", "<2@", 1)) || key(noID) == key(strings.Replace(noID, "26 Dec", "26 Nov", 1)) {
		t.Error("next month's receipt is another invoice")
	}
}
