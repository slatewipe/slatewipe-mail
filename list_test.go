package main

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/slatewipe/slatewipe-mail/internal/mailbox"
)

func TestList(t *testing.T) {
	invoice := mailbox.Attachment{Name: "a\x1b[1A.pdf", Data: []byte("%PDF-1")}
	mails := func(yield func(mailbox.Mail, error) bool) {
		_ = yield(mailbox.Mail{From: "Stadtwerke", Subject: "Your\ninvoice", Date: time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC), Invoices: []mailbox.Attachment{invoice}}, nil) &&
			yield(mailbox.Mail{From: "Ben", Subject: "Fwd", Invoices: []mailbox.Attachment{invoice}}, nil) &&
			yield(mailbox.Mail{}, errors.New("load mail 7: broken")) &&
			yield(mailbox.Mail{From: "Shop", Subject: "Hi", Skipped: []mailbox.Skipped{{Name: "x.pdf", Reason: "not a readable PDF"}}}, nil) &&
			yield(mailbox.Mail{From: "Shop", Subject: "News"}, nil)
	}
	var out strings.Builder
	err := list(&out, mails)
	want := `2026-12-20  Stadtwerke · "Your invoice" (rule 1)
            a[1A.pdf, 1 KB
no date     Ben · "Fwd" (rule 1)
            a[1A.pdf, 1 KB (same file as above, counts once)
!  load mail 7: broken
no date     Shop · "Hi" (rule 1)
            x.pdf: not a readable PDF
no date     Shop · "News" (rule 1)
            no invoice attached. Is it in the text? Then add body = true to the rule

1 invoice, up to 1 scan to read.
`
	if out.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", out.String(), want)
	}
	if err == nil || !strings.Contains(err.Error(), "1 mail could not be read") {
		t.Errorf("error = %v", err)
	}
}

func TestRunArguments(t *testing.T) {
	in, err := os.Open("go.mod") // not a terminal
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close() }()
	for want, args := range map[string][]string{
		"unknown argument": {"book"},
		"--days must be":   {"--days", "0"},
		"--max must be":    {"--max", "0"},
		"needs a terminal": {},
		"questions and":    {"init"},
		"argument \"x\"":   {"init", "x"},
	} {
		if err := run(t.Context(), args, in, &strings.Builder{}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want %q", args, err, want)
		}
	}
}

func TestVersion(t *testing.T) {
	old := version
	defer func() { version = old }()
	version = "1.2.3"
	var out strings.Builder
	if err := run(t.Context(), []string{"version"}, nil, &out); err != nil || out.String() != "slatewipe-mail 1.2.3\n" {
		t.Errorf("got %q, %v", out.String(), err)
	}
	version = ""
	if currentVersion() == "" {
		t.Error("a build without a release needs some version")
	}
}
