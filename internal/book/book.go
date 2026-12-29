// Package book asks about each invoice and books it in a Slatewipe group.
package book

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/slatewipe/slatewipe-mail/internal/mailbox"
	"github.com/slatewipe/slatewipe-mail/internal/money"
	"github.com/slatewipe/slatewipe-mail/internal/slatewipe"
	"github.com/slatewipe/slatewipe-mail/internal/state"
	"github.com/slatewipe/slatewipe-mail/internal/terminal"
	"github.com/slatewipe/slatewipe-mail/internal/text"
)

// API is what booking needs from Slatewipe.
type API interface {
	Scan(ctx context.Context, f slatewipe.File, currency string) (slatewipe.Draft, error)
	FindExpense(ctx context.Context, groupID, id string) (exists, hasReceipt bool, err error)
	CreateExpense(ctx context.Context, groupID string, e slatewipe.Expense) error
	AttachReceipt(ctx context.Context, groupID, expenseID string, f slatewipe.File) error
}

type Booker struct {
	API     API
	Done    *state.Store
	Targets []Target // by mailbox.Mail.Rule
	Term    *terminal.Terminal
}

// Target is where the invoices of a rule go.
type Target struct {
	Group  slatewipe.Group
	PaidBy string // member ID
	Auto   *Auto  // nil: always ask
	Series string // see config.Rule.Series
}

func (t Target) series() string { return t.Group.ID + "\n" + t.Series }

// booking handles one mail.
type booking struct {
	*Booker
	Target
}

// Check finds problems with the settings before anything is scanned.
func (t Target) Check() error {
	for _, m := range t.Group.Members {
		if m.ID != t.PaidBy {
			continue
		}
		if m.Left {
			return fmt.Errorf("%s, who should pay, has left the group %q", m.Name, t.Group.Name)
		}
		return nil
	}
	return fmt.Errorf("paid_by %q is not a member of the group %q", t.PaidBy, t.Group.Name)
}

// New returns the mail with only the invoices that are not finished yet.
func (b *Booker) New(m mailbox.Mail) mailbox.Mail {
	var open []mailbox.Attachment
	for _, a := range m.Invoices {
		if s := b.Done.Stage(a.Key()); s != state.Done && s != state.Skipped {
			open = append(open, a)
		}
	}
	m.Invoices = open
	return m
}

// Run goes through the mails until the user quits.
func (b *Booker) Run(ctx context.Context, mails []mailbox.Mail) error {
	for i, m := range mails {
		b.Term.Printf("\n%d/%d  %s · %q\n", i+1, len(mails), text.Clean(m.From), text.Clean(m.Subject))
		err := booking{b, b.Targets[m.Rule]}.mail(ctx, m)
		if errors.Is(err, terminal.ErrQuit) {
			b.Term.Printf("     The open invoices come up again next time.\n")
			return nil
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (b booking) mail(ctx context.Context, m mailbox.Mail) error {
	chosen, err := b.choose(ctx, m.Invoices)
	if err != nil {
		return err
	}
	for i, a := range m.Invoices {
		if !chosen[i] {
			if err := b.Done.Set(a.Key(), state.Skipped); err != nil {
				return err
			}
			continue
		}
		if err := b.invoice(ctx, m, a); err != nil {
			return err
		}
	}
	return nil
}

// choose asks which attachments are invoices, before any of them is scanned.
func (b booking) choose(ctx context.Context, files []mailbox.Attachment) ([]bool, error) {
	chosen := make([]bool, len(files))
	if len(files) == 1 {
		return []bool{true}, nil
	}
	for i, a := range files {
		b.Term.Printf("     %d) %s\n", i+1, text.Clean(a.Name))
	}
	for {
		answer, err := b.Term.Ask(ctx, "     Which are invoices? Numbers like \"1 3\", [a]ll, [n]one, [q]uit: ")
		if err != nil {
			return nil, err
		}
		switch answer {
		case "q":
			return nil, terminal.ErrQuit
		case "n":
			return chosen, nil
		case "a":
			for i := range chosen {
				chosen[i] = true
			}
			return chosen, nil
		}
		if picked, ok := numbers(answer, len(files)); ok {
			return picked, nil
		}
	}
}

func numbers(s string, n int) ([]bool, bool) {
	picked := make([]bool, n)
	fields := strings.FieldsFunc(s, func(r rune) bool { return r == ' ' || r == ',' })
	for _, f := range fields {
		var i int
		if _, err := fmt.Sscanf(f, "%d", &i); err != nil || fmt.Sprint(i) != f || i < 1 || i > n {
			return nil, false
		}
		picked[i-1] = true
	}
	return picked, len(fields) > 0
}

func (b booking) invoice(ctx context.Context, m mailbox.Mail, a mailbox.Attachment) error {
	key := a.Key()
	if s := b.Done.Stage(key); s == state.Done || s == state.Skipped {
		return nil // the same file was in an earlier mail of this run
	}
	b.Term.Printf("     %s\n", text.Clean(a.Name))
	file := slatewipe.File{Type: a.Type, Data: a.Data, Key: key}
	if finished, err := b.resume(ctx, m, file); finished || err != nil {
		return err
	}

	e, doubts, _, err := b.read(ctx, m, file)
	if err != nil {
		return err
	}
	for {
		b.show(e, doubts)
		options := "[b]ook  [e]dit  [s]kip  [q]uit"
		if len(doubts) > 0 {
			options = "[e]dit  [s]kip  [q]uit"
		}
		answer, err := b.Term.Ask(ctx, "     "+options+": ")
		if err != nil {
			return err
		}
		switch {
		case answer == "q":
			return terminal.ErrQuit
		case answer == "s":
			return b.Done.Set(key, state.Skipped)
		case answer == "e":
			if e, err = b.edit(ctx, e); err != nil {
				return err
			}
			doubts = nil // the user has looked at every field
		case answer == "b" && len(doubts) == 0:
			e.ID = expenseID(b.Group.ID, key)
			return b.book(ctx, m, e, file)
		}
	}
}

// resume handles an invoice that an earlier run booked, maybe not completely.
func (b booking) resume(ctx context.Context, m mailbox.Mail, file slatewipe.File) (finished bool, err error) {
	id := expenseID(b.Group.ID, file.Key)
	exists, hasReceipt, err := b.API.FindExpense(ctx, b.Group.ID, id)
	if err != nil {
		return false, err
	}
	if exists {
		if err := b.remember(m); err != nil {
			return false, err
		}
	}
	switch {
	case exists && hasReceipt:
		b.Term.Printf("     Already booked.\n")
		return true, b.Done.Set(file.Key, state.Done)
	case exists: // the last run was interrupted
		return true, b.attach(ctx, id, file)
	case b.Done.Stage(file.Key) == state.Booked:
		return true, b.deleted(file.Key)
	}
	return false, nil
}

// remember notes the booking for the interval of automatic rules.
func (b booking) remember(m mailbox.Mail) error {
	if m.Address == "" || m.Date.IsZero() {
		return nil
	}
	return b.Done.AddBooking(m.Address, b.series(), m.Date)
}

// read scans the invoice. Doubts have to be settled by editing. named tells
// whether the invoice says which currency it is in: if not, the amount is
// taken as the group's, which a person sees and a rule does not.
func (b booking) read(ctx context.Context, m mailbox.Mail, file slatewipe.File) (e slatewipe.Expense, doubts []string, named bool, err error) {
	b.Term.Printf("     Reading …\n")
	d, err := b.API.Scan(ctx, file, b.Group.Currency)
	apiErr, isAPIErr := errors.AsType[*slatewipe.Error](err)
	switch {
	case isAPIErr && apiErr.Status == http.StatusBadRequest && apiErr.Field == "pdfText":
		doubts = append(doubts, "This PDF is a scan without text. Fill in the fields yourself.")
	case isAPIErr && (apiErr.Status == http.StatusBadRequest || apiErr.Status == http.StatusRequestEntityTooLarge):
		doubts = append(doubts, "Slatewipe cannot read this file. Fill in the fields yourself.")
	case isAPIErr && apiErr.Type == "ai-consent-required":
		return e, nil, false, errors.New("allow the AI provider to read your receipts first: Slatewipe, Account, “AI for receipts”")
	case isAPIErr && apiErr.Status == http.StatusPaymentRequired && apiErr.Field == "receiptScans":
		return e, nil, false, errors.New("your scans for this month are used up")
	case err != nil:
		return e, nil, false, err
	}

	e = slatewipe.Expense{Title: title(d.Merchant), Category: d.Category, Amount: d.Total, Currency: b.Group.Currency, Date: d.Date}
	if e.Title == "" {
		e.Title = title(m.Subject)
	}
	if d.Currency != "" && d.Currency != b.Group.Currency {
		doubts = append(doubts, fmt.Sprintf("The invoice is about %s. Enter the amount in %s.", money.Format(d.Total, text.Clean(d.Currency)), b.Group.Currency))
		e.Amount = 0
	}
	for _, w := range d.Warnings {
		doubts = append(doubts, warning(w.Code))
	}
	if len(doubts) == 0 && (e.Amount <= 0 || !validDate(e.Date) || e.Title == "") {
		doubts = append(doubts, "Something is missing.")
	}
	return e, doubts, d.Currency != "", nil
}

func warning(code string) string {
	switch code {
	case "dateUnreadable":
		return "The date was not readable."
	case "totalComputed":
		return "The total was missing, this is the sum of the items."
	case "totalUnreadable":
		return "The total was not readable."
	case "itemsMismatch":
		return "The items do not add up to the total."
	}
	return "The AI was not sure."
}

func title(s string) string {
	return text.Clean(s) // at most 120 characters, like the API
}

func validDate(s string) bool {
	_, err := time.Parse(time.DateOnly, s)
	return err == nil
}

func (b booking) show(e slatewipe.Expense, doubts []string) {
	amount, date := "no amount", "no date"
	if e.Amount > 0 {
		amount = money.Format(e.Amount, e.Currency)
	}
	if e.Date != "" {
		date = text.Clean(e.Date)
	}
	line := fmt.Sprintf("%s   %s   %s", e.Title, amount, date)
	if e.Category != "" {
		line += "   " + text.Clean(e.Category)
	}
	b.Term.Printf("     %s\n", line)
	for _, d := range doubts {
		b.Term.Printf("     ! %s\n", d)
	}
	payer, among := "", []string{}
	for _, m := range b.Group.Members {
		if m.ID == b.PaidBy {
			payer = text.Clean(m.Name)
		}
		if !m.Left {
			among = append(among, text.Clean(m.Name))
		}
	}
	b.Term.Printf("     → %s: paid by %s, split equally between %s\n", text.Clean(b.Group.Name), payer, strings.Join(among, ", "))
}

// edit asks for each field; Enter keeps the value shown.
func (b booking) edit(ctx context.Context, e slatewipe.Expense) (slatewipe.Expense, error) {
	amount := ""
	if e.Amount > 0 {
		amount = strings.TrimSuffix(money.Format(e.Amount, e.Currency), " "+e.Currency)
	}
	date := ""
	if validDate(e.Date) {
		date = e.Date
	}
	var err error
	if _, err = b.Term.Field(ctx, "Title", e.Title, func(s string) error {
		if e.Title = title(s); e.Title == "" {
			return errors.New("the title is missing")
		}
		return nil
	}); err != nil {
		return e, err
	}
	if _, err = b.Term.Field(ctx, "Amount in "+e.Currency, amount, func(s string) (err error) {
		e.Amount, err = money.Parse(s, e.Currency)
		return err
	}); err != nil {
		return e, err
	}
	e.Date, err = b.Term.Field(ctx, "Date", date, func(s string) error {
		if !validDate(s) {
			return errors.New("write the date like 2026-12-20")
		}
		return nil
	})
	return e, err
}

func (b booking) book(ctx context.Context, m mailbox.Mail, e slatewipe.Expense, file slatewipe.File) error {
	e.PaidBy = []slatewipe.Payer{{MemberID: b.PaidBy, Amount: e.Amount}}
	e.Split = slatewipe.Split{Mode: "equal"}
	for _, member := range b.Group.Members {
		if !member.Left {
			e.Split.Entries = append(e.Split.Entries, slatewipe.SplitEntry{MemberID: member.ID})
		}
	}
	err := b.API.CreateExpense(ctx, b.Group.ID, e)
	if usedID(err) {
		return b.deleted(file.Key) // the ID was used, but the expense is gone
	}
	if err != nil {
		return err
	}
	if err := errors.Join(b.Done.Set(file.Key, state.Booked), b.remember(m)); err != nil {
		return err
	}
	return b.attach(ctx, e.ID, file)
}

func (b booking) attach(ctx context.Context, id string, file slatewipe.File) error {
	err := b.API.AttachReceipt(ctx, b.Group.ID, id, file)
	if apiErr, ok := errors.AsType[*slatewipe.Error](err); ok && noRoom(apiErr) {
		// Trying again would not help.
		b.Term.Printf("     Booked, but without the invoice. %s\n", text.Line(apiErr.Error()))
		return b.Done.Set(file.Key, state.Done)
	}
	if err != nil {
		return fmt.Errorf("booked, but the invoice is not attached yet, run this again: %w", err)
	}
	b.Term.Printf("     Booked, invoice attached.\n")
	return b.Done.Set(file.Key, state.Done)
}

// noRoom tells that Slatewipe will not take this file for the expense, now or
// on the next run: it is not readable, too large (a photo may have 3 MB, less
// than a scan takes), not in the plan, or the group has reached its limit of
// receipts (409 with the field). Waiting for it would stop every run at this
// invoice.
func noRoom(e *slatewipe.Error) bool {
	switch e.Status {
	case http.StatusBadRequest, http.StatusPaymentRequired, http.StatusRequestEntityTooLarge:
		return true
	case http.StatusConflict:
		return e.Field == "receipts" || e.Field == "receiptBytes"
	}
	return false
}

// usedID tells that the ID of the expense was used before and the expense is
// gone. Slatewipe answers 409 for other reasons too: a limit of the group
// (with the field) or a first attempt that is still running (with a type).
func usedID(err error) bool {
	e, ok := errors.AsType[*slatewipe.Error](err)
	return ok && e.Status == http.StatusConflict && e.Field == "" && e.Type == ""
}

// refused tells that Slatewipe will not take this expense on the next run
// either: it is not valid, the key may not write here, the group is gone or
// full. A server that is down or busy is not meant.
func refused(err error) bool {
	e, ok := errors.AsType[*slatewipe.Error](err)
	if !ok {
		return false
	}
	switch e.Status {
	case http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusUnprocessableEntity:
		return true
	case http.StatusConflict:
		return e.Field != ""
	}
	return false
}

func (b booking) deleted(key string) error {
	b.Term.Printf("     This was booked before and deleted in Slatewipe. Not booked again.\n")
	return b.Done.Set(key, state.Done)
}

// expenseID is always the same for a file in a group, so even without the list
// of finished invoices the same file is not booked twice.
func expenseID(groupID, key string) string {
	h := sha256.Sum256([]byte("slatewipe-mail\n" + groupID + "\n" + key))
	h[6], h[8] = h[6]&0x0f|0x80, h[8]&0x3f|0x80 // UUID version 8: own scheme
	return fmt.Sprintf("%x-%x-%x-%x-%x", h[0:4], h[4:6], h[6:8], h[8:10], h[10:16])
}
