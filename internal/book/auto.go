package book

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"slices"
	"time"

	"github.com/slatewipe/slatewipe-mail/internal/mailbox"
	"github.com/slatewipe/slatewipe-mail/internal/money"
	"github.com/slatewipe/slatewipe-mail/internal/slatewipe"
	"github.com/slatewipe/slatewipe-mail/internal/state"
	"github.com/slatewipe/slatewipe-mail/internal/text"
)

// maxAge is how much older than its mail an invoice may be. A larger gap
// probably means that the AI read another date.
const maxAge = 60 * 24 * time.Hour

// Auto says when an invoice may be booked without asking.
type Auto struct {
	Limit     string // as in the settings
	MaxAmount int64
	Interval  time.Duration // between two mails of a sender
	Trust     bool          // do not ask for a proven origin
}

// SetLimit reads the limit in the currency of the group.
func (a *Auto) SetLimit(currency string) (err error) {
	if a.MaxAmount, err = money.Parse(a.Limit, currency); err != nil {
		return fmt.Errorf("max_amount %q: %w", a.Limit, err)
	}
	return nil
}

// RunAuto books what the rules allow and lists what waits for the user. It
// prints nothing if there is nothing new, so that a cron job stays quiet.
// With dryRun it neither reads nor books an invoice.
func (b *Booker) RunAuto(ctx context.Context, mails iter.Seq2[mailbox.Mail, error], limit int, dryRun bool) error {
	var ready []mailbox.Mail
	booked, waiting, unreadable, more := 0, 0, 0, false
	wait := func(m mailbox.Mail, reason string) {
		waiting++
		b.head(m)
		b.Term.Printf("     Waits for you: %s.\n", text.Line(reason))
	}
	for m, err := range mails {
		if err != nil {
			unreadable++
			b.Term.Printf("!  %s\n", text.Clean(err.Error()))
			continue
		}
		if len(b.New(m).Invoices) == 0 {
			continue
		}
		if reason := b.asks(m); reason != "" {
			wait(m, reason)
			continue
		}
		if len(ready) == limit {
			more = true
			break
		}
		ready = append(ready, m)
	}
	var stopped error
	var planned []mailbox.Mail // of a dry run
	for _, m := range ready {
		if len(b.New(m).Invoices) == 0 {
			continue // the same file was in an earlier mail of this run
		}
		// Only now, because the mail before may be from the same sender.
		reason, err := b.tooSoon(m, planned, dryRun)
		if err == nil && reason == "" {
			b.head(m)
			if dryRun {
				b.Term.Printf("     %s\n     Would be read, and booked up to %s if the AI has no doubts.\n", text.Clean(m.Invoices[0].Name), b.Targets[m.Rule].Auto.Limit)
				booked++
				planned = append(planned, m)
				continue
			}
			if reason, err = (booking{b, b.Targets[m.Rule]}).auto(ctx, m); reason != "" {
				waiting++
				b.Term.Printf("     Waits for you: %s.\n", text.Line(reason))
			}
		} else if reason != "" {
			wait(m, reason)
		}
		if err != nil {
			stopped = err
			break
		}
		if reason == "" {
			booked++
		}
	}
	if booked+waiting > 0 {
		if dryRun {
			b.Term.Printf("\n%d to read, %d waiting.\n", booked, waiting)
		} else {
			b.Term.Printf("\n%d done, %d waiting.", booked, waiting)
			if waiting > 0 {
				b.Term.Printf(" To look at them, run: slatewipe-mail")
			}
			b.Term.Printf("\n")
		}
	}
	if more {
		b.Term.Printf("There are more than %d invoices to read, the rest comes next time (--max).\n", limit)
	}
	if stopped != nil {
		return stopped
	}
	if unreadable > 0 {
		return fmt.Errorf("mails that could not be read: %d", unreadable)
	}
	return nil
}

func (b *Booker) head(m mailbox.Mail) {
	date := "no date"
	if !m.Date.IsZero() {
		date = m.Date.Format(time.DateOnly)
	}
	b.Term.Printf("\n%s  %s <%s> · %q\n", date, text.Clean(m.From), text.Clean(m.Address), text.Clean(m.Subject))
}

// asks returns why the user has to decide about a mail, before anything of it
// goes to the AI.
func (b *Booker) asks(m mailbox.Mail) string {
	auto := b.Targets[m.Rule].Auto
	if auto == nil {
		return "the rule does not say auto = true"
	}
	for _, a := range m.Invoices {
		if b.Done.Stage(a.Key()) == state.Waiting {
			return "you have not decided yet since an earlier run"
		}
	}
	switch {
	case len(m.Invoices) != 1:
		return fmt.Sprintf("it has %d attachments that may be the invoice", len(m.Invoices))
	case !auto.Trust && !m.Origin.Proven:
		if m.Origin.Reason == "" {
			return "nobody checked where the mail comes from"
		}
		return m.Origin.Reason
	case !auto.Trust && m.Invoices[0].FromText() && !m.Origin.ID:
		return "the signature does not cover the Message-ID, and only that tells this mail from a copy of it"
	case m.Date.IsZero() || m.Date.After(time.Now().Add(24*time.Hour)):
		return "the date of the mail is missing or in the future"
	}
	return ""
}

// tooSoon catches reminders and corrected invoices: they are other files, but
// the money is due only once. It is remembered, otherwise a reminder would be
// booked as soon as enough days have passed.
func (b *Booker) tooSoon(m mailbox.Mail, planned []mailbox.Mail, dryRun bool) (string, error) {
	t, key := b.Targets[m.Rule], m.Invoices[0].Key()
	if b.Done.Stage(key) == state.Booked {
		return "", nil // only the attachment is missing
	}
	soon := slices.ContainsFunc(planned, func(p mailbox.Mail) bool {
		return p.Address == m.Address && b.Targets[p.Rule].series() == t.series() && m.Date.Sub(p.Date).Abs() < t.Auto.Interval
	})
	if !soon && !b.Done.BookedWithin(m.Address, t.series(), m.Date, t.Auto.Interval) {
		return "", nil
	}
	reason := fmt.Sprintf("another invoice of this kind was booked less than %d days apart", int(t.Auto.Interval.Hours()/24))
	if dryRun {
		return reason, nil
	}
	return reason, b.Done.Set(key, state.Waiting)
}

// auto reads one invoice and books it, or returns why it waits.
func (b booking) auto(ctx context.Context, m mailbox.Mail) (string, error) {
	a := m.Invoices[0]
	b.Term.Printf("     %s\n", text.Clean(a.Name))
	file := slatewipe.File{Type: a.Type, Data: a.Data, Key: a.Key()}
	if finished, err := b.resume(ctx, m, file); finished || err != nil {
		return "", err
	}
	e, doubts, named, err := b.read(ctx, m, file)
	if err != nil {
		return "", err
	}
	b.show(e, doubts)
	reason := ""
	switch {
	case len(doubts) > 0:
		reason = "the AI was not sure"
	case !named:
		reason = "the invoice does not say which currency it is in"
	case e.Amount > b.Auto.MaxAmount:
		reason = "the amount is above " + money.Format(b.Auto.MaxAmount, b.Group.Currency)
	case !plausible(e.Date, m.Date):
		reason = "the date of the invoice does not fit the mail"
	}
	if reason == "" {
		e.ID = expenseID(b.Group.ID, file.Key)
		err = b.book(ctx, m, e, file)
		// Trying the same file again would fail every day and cost scans.
		if !refused(err) || b.Done.Stage(file.Key) == state.Booked {
			return "", err
		}
		reason = "Slatewipe did not accept the expense: " + text.Line(err.Error())
	}
	// The money of a waiting invoice is due as well: a reminder that follows it
	// must not be booked by the rule while the user has not decided.
	return reason, errors.Join(b.Done.Set(file.Key, state.Waiting), b.remember(m))
}

func plausible(invoice string, mail time.Time) bool {
	day, err := time.Parse(time.DateOnly, invoice)
	return err == nil && !day.After(mail.Add(24*time.Hour)) && mail.Sub(day) <= maxAge
}
