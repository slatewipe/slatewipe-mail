package book

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/slatewipe/slatewipe-mail/internal/mailbox"
	"github.com/slatewipe/slatewipe-mail/internal/slatewipe"
	"github.com/slatewipe/slatewipe-mail/internal/state"
)

const month = 25 * 24 * time.Hour

func day(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t.Add(10 * time.Hour)
}

func file(content string) mailbox.Attachment {
	return mailbox.Attachment{Name: content + ".pdf", Type: "application/pdf", Data: []byte("%PDF-" + content)}
}

func proven(date string, files ...mailbox.Attachment) mailbox.Mail {
	return mailbox.Mail{
		From: "Stadtwerke", Address: "bill@power.example", Subject: "Your invoice", Date: day(date),
		Invoices: files, Origin: mailbox.Origin{Proven: true},
	}
}

func seq(mails ...mailbox.Mail) func(func(mailbox.Mail, error) bool) {
	return func(yield func(mailbox.Mail, error) bool) {
		for _, m := range mails {
			if !yield(m, nil) {
				return
			}
		}
	}
}

func autoBooker(t *testing.T, api *fake) (*Booker, *strings.Builder) {
	t.Helper()
	b, out := booker(t, api, "")
	b.Targets[0].Auto = &Auto{Limit: "100.00", MaxAmount: 10000, Interval: month}
	return b, out
}

func TestRunAuto(t *testing.T) {
	change := func(f func(*mailbox.Mail)) mailbox.Mail {
		m := proven("2026-12-20", invoice)
		f(&m)
		return m
	}
	draft := func(f func(*slatewipe.Draft)) fake {
		d := good
		f(&d)
		return fake{draft: d}
	}
	tests := map[string]struct {
		api            fake
		mail           mailbox.Mail
		booked, scans  int
		stage          state.Stage
		output, wantEr string
	}{
		"booked":              {fake{draft: good}, proven("2026-12-20", invoice), 1, 1, state.Done, "2026-12-20  Stadtwerke <bill@power.example>", ""},
		"exactly the limit":   {draft(func(d *slatewipe.Draft) { d.Total = 10000 }), proven("2026-12-20", invoice), 1, 1, state.Done, "1 done, 0 waiting", ""},
		"above the limit":     {draft(func(d *slatewipe.Draft) { d.Total = 10001 }), proven("2026-12-20", invoice), 0, 1, state.Waiting, "above 100.00 EUR", ""},
		"other currency":      {draft(func(d *slatewipe.Draft) { d.Currency = "USD" }), proven("2026-12-20", invoice), 0, 1, state.Waiting, "the AI was not sure", ""},
		"no total":            {draft(func(d *slatewipe.Draft) { d.Total = 0 }), proven("2026-12-20", invoice), 0, 1, state.Waiting, "the AI was not sure", ""},
		"date after the mail": {draft(func(d *slatewipe.Draft) { d.Date = "2027-01-05" }), proven("2026-12-20", invoice), 0, 1, state.Waiting, "date of the invoice", ""},
		"old date":            {draft(func(d *slatewipe.Draft) { d.Date = "2025-12-20" }), proven("2026-12-20", invoice), 0, 1, state.Waiting, "date of the invoice", ""},
		"scan without text":   {fake{scanErr: problem(400, "", "pdfText")}, proven("2026-12-20", invoice), 0, 1, state.Waiting, "the AI was not sure", ""},
		"refused":             {fake{draft: good, createErr: problem(400, "", "date")}, proven("2026-12-20", invoice), 0, 1, state.Waiting, "did not accept", ""},
		"no currency":         {draft(func(d *slatewipe.Draft) { d.Currency = "" }), proven("2026-12-20", invoice), 0, 1, state.Waiting, "does not say which currency", ""},
		"key may not write":   {fake{draft: good, createErr: problem(403, "", "")}, proven("2026-12-20", invoice), 0, 1, state.Waiting, "did not accept the expense: Slatewipe answered 403", ""},
		"group is gone":       {fake{draft: good, createErr: problem(404, "", "")}, proven("2026-12-20", invoice), 0, 1, state.Waiting, "did not accept", ""},
		"group is full":       {fake{draft: good, createErr: problem(409, "", "entries")}, proven("2026-12-20", invoice), 0, 1, state.Waiting, "did not accept", ""},
		"still being booked":  {fake{draft: good, createErr: problem(409, "idempotency-in-progress", "")}, proven("2026-12-20", invoice), 0, 1, state.New, "", "409"},
		"no scans left":       {fake{scanErr: problem(402, "", "receiptScans")}, proven("2026-12-20", invoice), 0, 1, state.New, "", "used up"},
		"server down":         {fake{draft: good, createErr: problem(503, "", "")}, proven("2026-12-20", invoice), 0, 1, state.New, "", "503"},
		"not proven": {fake{draft: good}, change(func(m *mailbox.Mail) { m.Origin = mailbox.Origin{Reason: "the mail is not signed"} }),
			0, 0, state.New, "the mail is not signed", ""},
		"never checked":       {fake{draft: good}, change(func(m *mailbox.Mail) { m.Origin = mailbox.Origin{} }), 0, 0, state.New, "nobody checked", ""},
		"several attachments": {fake{draft: good}, proven("2026-12-20", invoice, terms), 0, 0, state.New, "2 attachments", ""},
		"no date":             {fake{draft: good}, change(func(m *mailbox.Mail) { m.Date = time.Time{} }), 0, 0, state.New, "no date  Stadtwerke", ""},
		"from the future":     {fake{draft: good}, change(func(m *mailbox.Mail) { m.Date = time.Now().AddDate(0, 0, 3) }), 0, 0, state.New, "date of the mail", ""},
		"rule without auto":   {fake{draft: good}, change(func(m *mailbox.Mail) { m.Rule = 1 }), 0, 0, state.New, "does not say auto", ""},
		"no invoice":          {fake{draft: good}, proven("2026-12-20"), 0, 0, state.New, "", ""},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			b, out := autoBooker(t, &tt.api)
			err := b.RunAuto(t.Context(), seq(tt.mail), 10, false)
			if tt.wantEr == "" && err != nil || tt.wantEr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantEr)) {
				t.Fatalf("got error %v, want %q", err, tt.wantEr)
			}
			if tt.api.scans > 0 && tt.api.scanCurrency != group.Currency {
				t.Errorf("scanned for currency %q, the group has %q", tt.api.scanCurrency, group.Currency)
			}
			if len(tt.api.created) != tt.booked || tt.api.scans != tt.scans || b.Done.Stage(invoice.Key()) != tt.stage {
				t.Errorf("%d booked, %d scans, stage %q", len(tt.api.created), tt.api.scans, b.Done.Stage(invoice.Key()))
			}
			if !strings.Contains(out.String(), tt.output) {
				t.Errorf("output misses %q:\n%s", tt.output, out)
			}

			// The next run of the cron job neither books nor pays for it again.
			tt.api.scanErr, tt.api.createErr = nil, nil
			if err := b.RunAuto(t.Context(), seq(tt.mail), 10, false); err != nil {
				t.Fatal(err)
			}
			if tt.stage != state.New && tt.api.scans != tt.scans || len(tt.api.created) > 1 {
				t.Errorf("second run: %d scans, %d booked", tt.api.scans, len(tt.api.created))
			}
		})
	}
}

func TestAutoIsQuiet(t *testing.T) {
	b, out := autoBooker(t, &fake{draft: good})
	if err := b.Done.Set(invoice.Key(), state.Done); err != nil {
		t.Fatal(err)
	}
	if err := b.Done.Set(terms.Key(), state.Skipped); err != nil {
		t.Fatal(err)
	}
	if err := b.RunAuto(t.Context(), seq(proven("2026-12-20", invoice, terms)), 10, false); err != nil || out.String() != "" {
		t.Errorf("got %v, output %q", err, out)
	}
}

func TestAutoInterval(t *testing.T) {
	other := proven("2026-12-21", file("other"))
	other.Address = "bill@water.example"
	mails := []mailbox.Mail{
		proven("2026-11-20", file("november")),
		proven("2026-12-20", file("december")),
		other,
		proven("2026-12-20", file("december")), // the same file again
		proven("2027-01-05", file("reminder")), // not booked, and not later either
		proven("2027-01-20", file("january")),
	}
	for _, m := range mails {
		if m.Date.After(time.Now()) {
			// Keep the distances, but stay in the past.
			for i := range mails {
				mails[i].Date = mails[i].Date.AddDate(-1, 0, 0)
			}
			break
		}
	}
	api := &fake{draft: good}
	api.draft.Date = mails[0].Date.Format(time.DateOnly)
	b, out := autoBooker(t, api)
	dates := func(from, to int) {
		for i := from; i < to; i++ {
			api.draft.Date = mails[i].Date.Format(time.DateOnly)
			if err := b.RunAuto(t.Context(), seq(mails[i]), 10, false); err != nil {
				t.Fatal(err)
			}
		}
	}
	dates(0, len(mails))
	if len(api.created) != 4 || api.scans != 4 || b.Done.Stage(file("reminder").Key()) != state.Waiting {
		t.Errorf("%d booked, %d scans, output:\n%s", len(api.created), api.scans, out)
	}
	// Turned off, two on the same day are fine.
	b.Targets[0].Auto.Interval = 0
	mails = []mailbox.Mail{proven("2026-12-20", file("one")), proven("2026-12-20", file("two"))}
	api.draft.Date = "2026-12-20"
	if err := b.RunAuto(t.Context(), seq(mails...), 10, false); err != nil || len(api.created) != 6 {
		t.Errorf("got %v, %d booked", err, len(api.created))
	}
}

func TestAutoAfterBookingByHand(t *testing.T) {
	api := &fake{draft: good}
	b, _ := autoBooker(t, api)
	hand, _ := booker(t, api, "b\n")
	hand.Done = b.Done
	if err := hand.Run(t.Context(), []mailbox.Mail{proven("2026-12-01", invoice)}); err != nil {
		t.Fatal(err)
	}
	b.Term = hand.Term
	if err := b.RunAuto(t.Context(), seq(proven("2026-12-20", file("reminder"))), 10, false); err != nil || len(api.created) != 1 {
		t.Errorf("got %v, %d booked", err, len(api.created))
	}
}

func TestAutoInterrupted(t *testing.T) {
	api := &fake{draft: good, attachTo: errors.New("lost")}
	b, _ := autoBooker(t, api)
	m := proven("2026-12-20", invoice)
	if err := b.RunAuto(t.Context(), seq(m), 10, false); err == nil || b.Done.Stage(invoice.Key()) != state.Booked {
		t.Fatalf("got %v, stage %q", err, b.Done.Stage(invoice.Key()))
	}
	api.attachTo = nil
	if err := b.RunAuto(t.Context(), seq(m), 10, false); err != nil || b.Done.Stage(invoice.Key()) != state.Done || len(api.created) != 1 {
		t.Errorf("got %v, stage %q, %d booked", err, b.Done.Stage(invoice.Key()), len(api.created))
	}
}

func TestAutoDryRun(t *testing.T) {
	b, out := autoBooker(t, &fake{})
	b.API = nil // must not be used
	mails := seq(proven("2026-12-01", file("december")), proven("2026-12-15", file("reminder")))
	if err := b.RunAuto(t.Context(), mails, 10, true); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"booked up to 100.00 if", "less than 25 days apart", "1 to read, 1 waiting"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output misses %q:\n%s", want, out)
		}
	}
	if s := b.Done.Stage(file("reminder").Key()); s != state.New {
		t.Errorf("a dry run saved %q", s)
	}
}

func TestAutoLimitAndUnreadable(t *testing.T) {
	api := &fake{draft: good}
	b, out := autoBooker(t, api)
	b.Targets[0].Auto.Interval = 0
	mails := func(yield func(mailbox.Mail, error) bool) {
		if !yield(mailbox.Mail{}, errors.New("load mail 7: broken")) {
			return
		}
		for i := range 3 {
			if !yield(proven("2026-12-20", file(fmt.Sprint(i))), nil) {
				return
			}
		}
	}
	err := b.RunAuto(t.Context(), mails, 2, false)
	if err == nil || len(api.created) != 2 || !strings.Contains(out.String(), "more than 2") || !strings.Contains(out.String(), "load mail 7") {
		t.Errorf("got %v, %d booked:\n%s", err, len(api.created), out)
	}
}

func TestSetLimit(t *testing.T) {
	a := Auto{Limit: "120.00"}
	if err := a.SetLimit("EUR"); err != nil || a.MaxAmount != 12000 {
		t.Errorf("got %d, %v", a.MaxAmount, err)
	}
	if err := a.SetLimit("JPY"); err == nil {
		t.Error("yen have no decimals")
	}
}

func TestAutoWithoutVerifying(t *testing.T) {
	api := &fake{draft: good}
	b, _ := autoBooker(t, api)
	b.Targets[0].Auto.Trust = true
	m := proven("2026-12-20", invoice)
	m.Origin = mailbox.Origin{}
	reminder := proven("2026-12-24", file("reminder")) // the other conditions stay
	reminder.Origin = mailbox.Origin{}
	if err := b.RunAuto(t.Context(), seq(m, reminder), 10, false); err != nil || len(api.created) != 1 {
		t.Errorf("got %v, %d booked", err, len(api.created))
	}
}

func TestAutoSeries(t *testing.T) { // two subscriptions paid with PayPal
	api := &fake{draft: good}
	b, out := autoBooker(t, api)
	b.Targets[0].Series = "spotify"
	b.Targets[1] = b.Targets[0]
	b.Targets[1].Series = "netflix"
	spotify, netflix, again := proven("2026-12-20", file("spotify")), proven("2026-12-20", file("netflix")), proven("2026-12-22", file("again"))
	netflix.Rule = 1
	if err := b.RunAuto(t.Context(), seq(spotify, netflix, again), 10, false); err != nil || len(api.created) != 2 {
		t.Errorf("got %v, %d booked:\n%s", err, len(api.created), out)
	}
	if b.Done.Stage(file("again").Key()) != state.Waiting {
		t.Error("the second one of a series must wait")
	}
}

// A waiting invoice is about money too: the reminder that follows it must not
// be booked by the rule before the user has decided (ML106).
func TestWaitingCountsForTheInterval(t *testing.T) {
	expensive := good
	expensive.Total = 10001
	api := &fake{draft: expensive}
	b, out := autoBooker(t, api)
	if err := b.RunAuto(t.Context(), seq(proven("2026-12-20", invoice)), 10, false); err != nil {
		t.Fatal(err)
	}
	if b.Done.Stage(invoice.Key()) != state.Waiting {
		t.Fatalf("the first invoice is %q:\n%s", b.Done.Stage(invoice.Key()), out)
	}
	api.draft = good
	if err := b.RunAuto(t.Context(), seq(proven("2026-12-27", terms)), 10, false); err != nil {
		t.Fatal(err)
	}
	if len(api.created) != 0 || b.Done.Stage(terms.Key()) != state.Waiting || !strings.Contains(out.String(), "less than") {
		t.Errorf("%d booked, the reminder is %q:\n%s", len(api.created), b.Done.Stage(terms.Key()), out)
	}
}

// The text of a mail is told from a copy by its Message-ID alone: a rule books
// it only if the sender signed that as well (ML107).
func TestAutoTextNeedsASignedID(t *testing.T) {
	const raw = "From: Shop <shop@example.com>\r\nSubject: Receipt\r\nDate: Sun, 20 Dec 2026 10:00:00 +0100\r\n" +
		"Message-ID: <1@example.com>\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nTotal 84.60 EUR\r\n"
	for name, tt := range map[string]struct {
		origin mailbox.Origin
		booked int
		output string
	}{
		"ID signed":     {mailbox.Origin{Proven: true, ID: true}, 1, "1 done"},
		"ID not signed": {mailbox.Origin{Proven: true}, 0, "does not cover the Message-ID"},
	} {
		t.Run(name, func(t *testing.T) {
			m, err := mailbox.Parse(strings.NewReader(raw))
			if err != nil {
				t.Fatal(err)
			}
			m.UseText()
			m.Origin = tt.origin
			api := &fake{draft: good}
			b, out := autoBooker(t, api)
			if err := b.RunAuto(t.Context(), seq(m), 10, false); err != nil {
				t.Fatal(err)
			}
			if len(api.created) != tt.booked || api.scans != tt.booked || !strings.Contains(out.String(), tt.output) {
				t.Errorf("%d booked, %d scans:\n%s", len(api.created), api.scans, out)
			}
		})
	}
}
